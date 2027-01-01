// Package auth 管理用户、密码、会话和登录限速，不涉及 HTTP。
package auth

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net/netip"
	"strings"
	"sync/atomic"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

const (
	RoleAdmin = "admin"

	// SessionTTL 从最近一次使用算起。
	SessionTTL = 30 * 24 * time.Hour
	// 会话最多每小时续期一次，避免每个请求都写数据库。
	renewAfter = time.Hour

	// 两种会话不能互用：Emby 令牌会出现在播放地址里。
	KindWeb  = "web"
	KindEmby = "emby"

	maxNameRunes     = 64
	minPasswordRunes = 8
	maxPasswordBytes = 1024
)

var (
	ErrSetupDone       = errors.New("已经有用户，不能再创建管理员")
	ErrInvalidName     = errors.New("账号不符合要求")
	ErrInvalidPassword = errors.New("密码不符合要求")
	ErrBadCredentials  = errors.New("账号或密码不正确")
	ErrNoSession       = errors.New("没有有效的会话")
)

// LimitedError 表示输错次数过多。
type LimitedError struct{ RetryAfter time.Duration }

func (e *LimitedError) Error() string { return "登录尝试过多" }

type User struct {
	ID   int64  `json:"-"`
	Name string `json:"name"`
	Role string `json:"role"`
}

// Grant 是登录成功的结果。两个令牌都只在这里出现一次，不能写进日志。
type Grant struct {
	User   User
	Token  string
	Device string
}

type Service struct {
	pool     *pgxpool.Pool
	limiter  limiter
	hashing  chan struct{}
	noUser   string
	hasUsers atomic.Bool
}

func New(pool *pgxpool.Pool) *Service {
	return &Service{
		pool:    pool,
		limiter: limiter{full: map[string]time.Time{}},
		// 每次哈希占约 19 MiB 内存，限制同时进行的数量。
		hashing: make(chan struct{}, 4),
		// 账号不存在时也照样算一次，耗时才一致。
		noUser: hashPassword(rand.Text()),
	}
}

// NeedsSetup 报告是否还没有任何用户。
func (s *Service) NeedsSetup(ctx context.Context) (bool, error) {
	if s.hasUsers.Load() {
		return false, nil
	}
	var exists bool
	if err := s.pool.QueryRow(ctx, `SELECT EXISTS (SELECT FROM users)`).Scan(&exists); err != nil {
		return false, fmt.Errorf("查询用户: %w", err)
	}
	if exists {
		s.hasUsers.Store(true)
	}
	return !exists, nil
}

// CreateAdmin 创建第一个用户并登录。已有用户时返回 ErrSetupDone。
func (s *Service) CreateAdmin(ctx context.Context, name, password string) (Grant, error) {
	needed, err := s.NeedsSetup(ctx)
	if err != nil {
		return Grant{}, err
	}
	if !needed {
		return Grant{}, ErrSetupDone
	}
	name = strings.TrimSpace(name)
	if !validName(name) {
		return Grant{}, ErrInvalidName
	}
	if utf8.RuneCountInString(password) < minPasswordRunes || len(password) > maxPasswordBytes {
		return Grant{}, ErrInvalidPassword
	}
	release, err := s.acquireHashing(ctx)
	if err != nil {
		return Grant{}, err
	}
	hash := hashPassword(password)
	release()

	user := User{Name: name, Role: RoleAdmin}
	err = pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		// 锁住整张表再检查，并发请求只有一个能看到空表。
		if _, err := tx.Exec(ctx, `LOCK TABLE users IN SHARE ROW EXCLUSIVE MODE`); err != nil {
			return err
		}
		return tx.QueryRow(ctx, `
			INSERT INTO users (name, password_hash, role)
			SELECT $1, $2, $3 WHERE NOT EXISTS (SELECT FROM users)
			RETURNING id`, name, hash, user.Role).Scan(&user.ID)
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return Grant{}, ErrSetupDone
	}
	if err != nil {
		return Grant{}, fmt.Errorf("创建管理员: %w", err)
	}
	return s.grant(ctx, user, newDevice(user.ID, hash))
}

// Device 是登录 Emby 协议的客户端。
type Device struct{ Client, ID, Name string }

// LoginEmby 校验账号密码并建立 Emby 会话。同一设备重新登录时，旧会话作废。
func (s *Service) LoginEmby(ctx context.Context, name, password string, device Device, addr netip.Addr) (Grant, error) {
	user, _, err := s.verify(ctx, name, password, "", addr)
	if err != nil {
		return Grant{}, err
	}
	if device.ID != "" {
		if _, err := s.pool.Exec(ctx,
			`DELETE FROM sessions WHERE kind = 'emby' AND user_id = $1 AND client = $2 AND device_id = $3`,
			user.ID, device.Client, device.ID); err != nil {
			return Grant{}, fmt.Errorf("清理旧会话: %w", err)
		}
	}
	token, err := s.newSession(ctx, user.ID, KindEmby, device)
	return Grant{User: user, Token: token}, err
}

// Login 校验账号密码并建立网页会话。device 是该浏览器以前登录成功时拿到的设备令牌，可以为空。
//
// 登录过的浏览器单独计数，其余按来源地址计数。这样即使反向代理后面所有人是同一个地址，
// 别人故意输错也不会挡住管理员常用的浏览器。
func (s *Service) Login(ctx context.Context, name, password, device string, addr netip.Addr) (Grant, error) {
	user, device, err := s.verify(ctx, name, password, device, addr)
	if err != nil {
		return Grant{}, err
	}
	return s.grant(ctx, user, device)
}

func (s *Service) verify(ctx context.Context, name, password, device string, addr netip.Addr) (User, string, error) {
	name = strings.TrimSpace(name)
	user, hash, found, err := s.findUser(ctx, name)
	if err != nil {
		return User{}, "", err
	}
	key := addrKey(addr)
	if found && validDevice(device, user.ID, hash) {
		key = "device:" + device
	} else {
		device = ""
	}
	if wait := s.limiter.take(key, time.Now()); wait > 0 {
		return User{}, "", &LimitedError{RetryAfter: wait}
	}

	release, err := s.acquireHashing(ctx)
	if err != nil {
		return User{}, "", err
	}
	ok := verifyPassword(hash, password)
	release()
	if !found || !ok {
		return User{}, "", ErrBadCredentials
	}
	s.limiter.refund(key)
	if device == "" {
		device = newDevice(user.ID, hash)
	}
	return user, device, nil
}

// findUser 找不到账号时返回一个不会匹配的哈希。
func (s *Service) findUser(ctx context.Context, name string) (user User, hash string, found bool, err error) {
	if !validName(name) {
		return User{}, s.noUser, false, nil
	}
	err = s.pool.QueryRow(ctx,
		`SELECT id, name, role, password_hash FROM users WHERE lower(name) = lower($1)`, name).
		Scan(&user.ID, &user.Name, &user.Role, &hash)
	if errors.Is(err, pgx.ErrNoRows) {
		return User{}, s.noUser, false, nil
	}
	if err != nil {
		return User{}, "", false, fmt.Errorf("查询用户: %w", err)
	}
	return user, hash, true, nil
}

func (s *Service) grant(ctx context.Context, user User, device string) (Grant, error) {
	token, err := s.newSession(ctx, user.ID, KindWeb, Device{Client: "web"})
	return Grant{User: user, Token: token, Device: device}, err
}

func (s *Service) newSession(ctx context.Context, userID int64, kind string, device Device) (token string, err error) {
	if _, err := s.pool.Exec(ctx, `DELETE FROM sessions WHERE expires_at <= now()`); err != nil {
		return "", fmt.Errorf("清理过期会话: %w", err)
	}
	token = rand.Text()
	if _, err := s.pool.Exec(ctx, `
		INSERT INTO sessions (user_id, token_hash, kind, client, device_id, device_name, expires_at)
		VALUES ($1, $2, $3, $4, nullif($5, ''), nullif($6, ''), $7)`,
		userID, tokenHash(token), kind, device.Client, device.ID, device.Name, time.Now().Add(sessionTTL(kind))); err != nil {
		return "", fmt.Errorf("建立会话: %w", err)
	}
	return token, nil
}

// 电视上重新输密码很麻烦，播放器的会话留得久一些。
func sessionTTL(kind string) time.Duration {
	if kind == KindEmby {
		return 365 * 24 * time.Hour
	}
	return SessionTTL
}

// Session 返回令牌对应的用户，令牌必须属于 kind 这种会话。renewed 为真时会话刚刚续期，Cookie 也要跟着续。
func (s *Service) Session(ctx context.Context, kind, token string) (user User, renewed bool, err error) {
	if token == "" {
		return User{}, false, ErrNoSession
	}
	var id int64
	var lastSeen time.Time
	err = s.pool.QueryRow(ctx, `
		SELECT s.id, s.last_seen_at, u.id, u.name, u.role
		FROM sessions s JOIN users u ON u.id = s.user_id
		WHERE s.token_hash = $1 AND s.kind = $2 AND s.expires_at > now()`, tokenHash(token), kind).
		Scan(&id, &lastSeen, &user.ID, &user.Name, &user.Role)
	if errors.Is(err, pgx.ErrNoRows) {
		return User{}, false, ErrNoSession
	}
	if err != nil {
		return User{}, false, fmt.Errorf("查询会话: %w", err)
	}
	if time.Since(lastSeen) < renewAfter {
		return user, false, nil
	}
	if _, err := s.pool.Exec(ctx,
		`UPDATE sessions SET last_seen_at = now(), expires_at = $2 WHERE id = $1`,
		id, time.Now().Add(sessionTTL(kind))); err != nil {
		return User{}, false, fmt.Errorf("续期会话: %w", err)
	}
	return user, true, nil
}

func (s *Service) Logout(ctx context.Context, token string) error {
	if _, err := s.pool.Exec(ctx, `DELETE FROM sessions WHERE token_hash = $1`, tokenHash(token)); err != nil {
		return fmt.Errorf("删除会话: %w", err)
	}
	return nil
}

func (s *Service) acquireHashing(ctx context.Context) (release func(), err error) {
	select {
	case s.hashing <- struct{}{}:
		return func() { <-s.hashing }, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func validName(name string) bool {
	return name != "" && utf8.RuneCountInString(name) <= maxNameRunes &&
		!strings.ContainsFunc(name, unicode.IsControl)
}

// 令牌有 128 位以上的随机性，普通哈希就够，不需要慢哈希。
func tokenHash(token string) []byte {
	sum := sha256.Sum256([]byte(token))
	return sum[:]
}

// 设备令牌只用来区分限速，不能代替密码。签名密钥取自密码哈希，改密码后自动失效，也不用另存密钥。
func newDevice(userID int64, passwordHash string) string {
	nonce := rand.Text()
	return nonce + "." + signDevice(nonce, userID, passwordHash)
}

func validDevice(device string, userID int64, passwordHash string) bool {
	nonce, sig, ok := strings.Cut(device, ".")
	return ok && hmac.Equal([]byte(sig), []byte(signDevice(nonce, userID, passwordHash)))
}

func signDevice(nonce string, userID int64, passwordHash string) string {
	mac := hmac.New(sha256.New, []byte(passwordHash))
	fmt.Fprintf(mac, "foyer-device:%d:%s", userID, nonce)
	return hex.EncodeToString(mac.Sum(nil))
}
