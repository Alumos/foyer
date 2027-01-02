// Package drive 管理 115 账号：凭据、状态、扫码登录和直链，不涉及 HTTP。
package drive

import (
	"context"
	"crypto/cipher"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"golang.org/x/sync/singleflight"

	p115 "github.com/Alumos/foyer/p115client-go"
)

const (
	StatusOK            = "ok"
	StatusLoginRequired = "login_required"
	StatusBlocked       = "blocked"

	// CheckInterval 是后台检查账号的间隔。
	CheckInterval = 30 * time.Minute
	// 触发风控后，这段时间内不让后台任务使用该账号。
	blockPause = 30 * time.Minute
	// 后台任务对同一个账号两次请求之间的间隔。
	backgroundInterval = 2 * time.Second
)

var (
	ErrNoAccount = errors.New("没有这个 115 账号")
	// ErrPaused 表示账号刚触发风控，后台任务应当稍后再来。
	ErrPaused = errors.New("115 账号因风控暂停后台任务")
)

// Client 是 Foyer 用到的 115 接口，由 *p115.Client 实现。
type Client interface {
	NewQRCode(ctx context.Context) (p115.QRCode, error)
	QRImage(ctx context.Context, qr p115.QRCode) ([]byte, error)
	QRStatus(ctx context.Context, qr p115.QRCode) (p115.QRStatus, error)
	Login(ctx context.Context, qr p115.QRCode, app string) (p115.Login, error)
	Space(ctx context.Context) (p115.Space, error)
	List(ctx context.Context, dir string, offset, limit int) (p115.Page, error)
	Link(ctx context.Context, pickCode, userAgent string) (p115.Link, error)
	Links(ctx context.Context, pickCodes []string, userAgent string) (map[string]p115.Link, error)
	Mkdir(ctx context.Context, parent, name string) (string, error)
	Rename(ctx context.Context, fileID, name string) error
	RenameMany(ctx context.Context, names map[string]string) error
	Move(ctx context.Context, fileIDs []string, parent string) error
	Delete(ctx context.Context, fileIDs []string) error
	Upload(ctx context.Context, parent, name string, content io.Reader) (p115.File, error)
}

type Account struct {
	ID           int64      `json:"id"`
	UserID       string     `json:"userId"`
	Name         string     `json:"name"`
	App          string     `json:"app"`
	Status       string     `json:"status"`
	BlockedUntil *time.Time `json:"blockedUntil,omitempty"`
	SpaceTotal   int64      `json:"spaceTotal"`
	SpaceUsed    int64      `json:"spaceUsed"`
	CheckedAt    *time.Time `json:"checkedAt,omitempty"`
}

type Service struct {
	ctx  context.Context // 服务停止时取消，扫码在请求之外继续进行
	pool *pgxpool.Pool
	log  *slog.Logger
	aead cipher.AEAD
	dial func(p115.Credentials) Client

	mu    sync.Mutex
	login *login // 同一时间只保留一次扫码

	// 115 要求改动一个一个来。管理员很少同时操作，所有账号共用一把锁就够。
	changing chan struct{}

	paceMu sync.Mutex
	pace   time.Duration
	next   map[int64]time.Time // 每个账号下一次后台请求的最早时间

	linkMu sync.Mutex
	links  map[linkKey]cachedLink
	flight singleflight.Group
}

// New 的 dial 为 nil 时连接真实的 115。
func New(ctx context.Context, pool *pgxpool.Pool, log *slog.Logger, key []byte, dial func(p115.Credentials) Client) (*Service, error) {
	aead, err := NewAEAD(key)
	if err != nil {
		return nil, fmt.Errorf("密钥无效: %w", err)
	}
	if dial == nil {
		dial = func(cred p115.Credentials) Client { return p115.New(nil, cred) }
	}
	return &Service{ctx: ctx, pool: pool, log: log, aead: aead, dial: dial, changing: make(chan struct{}, 1),
		pace: backgroundInterval, next: map[int64]time.Time{}, links: map[linkKey]cachedLink{}}, nil
}

const accountColumns = `id, user_id, name, app, status, blocked_until, space_total, space_used, checked_at`

func scanAccount(row pgx.CollectableRow) (a Account, err error) {
	err = row.Scan(&a.ID, &a.UserID, &a.Name, &a.App, &a.Status, &a.BlockedUntil, &a.SpaceTotal, &a.SpaceUsed, &a.CheckedAt)
	return a, err
}

func (s *Service) Accounts(ctx context.Context) ([]Account, error) {
	rows, err := s.pool.Query(ctx, `SELECT `+accountColumns+` FROM drive_accounts ORDER BY id`)
	if err != nil {
		return nil, fmt.Errorf("查询 115 账号: %w", err)
	}
	accounts, err := pgx.CollectRows(rows, scanAccount)
	if err != nil {
		return nil, fmt.Errorf("查询 115 账号: %w", err)
	}
	return accounts, nil
}

// Remove 删除 Foyer 里的账号和它的影片条目，不影响 115 上的登录和文件。
func (s *Service) Remove(ctx context.Context, id int64) error {
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		// 先删只属于这个账号的条目；删账号时文件记录会跟着删除，之后就找不到了。
		if _, err := tx.Exec(ctx, `
			DELETE FROM items i WHERE EXISTS (
				SELECT FROM item_files l JOIN drive_files f ON f.id = l.file_id WHERE l.item_id = i.id AND f.account_id = $1
			) AND NOT EXISTS (
				SELECT FROM item_files l JOIN drive_files f ON f.id = l.file_id WHERE l.item_id = i.id AND f.account_id <> $1
			)`, id); err != nil {
			return err
		}
		tag, err := tx.Exec(ctx, `DELETE FROM drive_accounts WHERE id = $1`, id)
		if err == nil && tag.RowsAffected() == 0 {
			return ErrNoAccount
		}
		return err
	})
	if err != nil {
		return fmt.Errorf("删除 115 账号: %w", err)
	}
	s.dropLinks(id)
	return nil
}

func (s *Service) save(ctx context.Context, l p115.Login, app string) (id int64, err error) {
	sealed, err := s.seal(l.UserID, l.Credentials)
	if err != nil {
		return 0, err
	}
	err = s.pool.QueryRow(ctx, `
		INSERT INTO drive_accounts (user_id, name, app, credentials, status) VALUES ($1, $2, $3, $4, 'ok')
		ON CONFLICT (user_id) DO UPDATE SET name = EXCLUDED.name, app = EXCLUDED.app,
			credentials = EXCLUDED.credentials, status = 'ok', blocked_until = NULL
		RETURNING id`, l.UserID, l.UserName, app, sealed).Scan(&id)
	if err != nil {
		return 0, fmt.Errorf("保存 115 账号: %w", err)
	}
	return id, nil
}

// session 是用某一份凭据访问 115 的过程，用来把结果记回同一份凭据。
type session struct {
	Client
	id     int64
	sealed []byte
}

// connect 取出凭据。background 为真时，风控暂停期内返回 ErrPaused；用户主动的操作仍可尝试。
func (s *Service) connect(ctx context.Context, id int64, background bool) (*session, error) {
	var userID string
	var sealed []byte
	var paused bool
	err := s.pool.QueryRow(ctx, `
		SELECT user_id, credentials, coalesce(blocked_until > now(), false) FROM drive_accounts WHERE id = $1`, id).
		Scan(&userID, &sealed, &paused)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNoAccount
	}
	if err != nil {
		return nil, fmt.Errorf("查询 115 账号: %w", err)
	}
	if background && paused {
		return nil, ErrPaused
	}
	se := &session{id: id, sealed: sealed}
	cred, err := s.open(userID, sealed)
	if err != nil {
		// 密钥文件换过或丢失，重新扫码即可恢复。
		s.log.Warn("115 凭据无法解密，需要重新扫码", "account", id)
		s.record(ctx, se, p115.ErrLoginRequired)
		return nil, p115.ErrLoginRequired
	}
	se.Client = s.dial(cred)
	return se, nil
}

// record 按一次 115 请求的结果更新账号状态。
//
// 只在凭据没有换过时更新：重新扫码之前发出的请求，不能把新凭据标成失效。
func (s *Service) record(ctx context.Context, se *session, result error) {
	// 请求方断开后也要记下来。
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	var err error
	switch {
	case result == nil:
		_, err = s.pool.Exec(ctx, `
			UPDATE drive_accounts SET status = 'ok', blocked_until = NULL
			WHERE id = $1 AND credentials = $2 AND status <> 'ok'`, se.id, se.sealed)
	case errors.Is(result, p115.ErrLoginRequired):
		_, err = s.pool.Exec(ctx, `
			UPDATE drive_accounts SET status = 'login_required', blocked_until = NULL
			WHERE id = $1 AND credentials = $2`, se.id, se.sealed)
	case errors.Is(result, p115.ErrBlocked):
		s.log.Warn("115 触发风控，暂停该账号的后台任务", "account", se.id, "error", result)
		_, err = s.pool.Exec(ctx, `
			UPDATE drive_accounts SET status = 'blocked', blocked_until = $3
			WHERE id = $1 AND credentials = $2`, se.id, se.sealed, time.Now().Add(blockPause))
	}
	if err != nil {
		s.log.Warn("更新 115 账号状态失败", "account", se.id, "error", err)
	}
}

// Check 向 115 核对登录状态并更新空间，由用户触发。
func (s *Service) Check(ctx context.Context, id int64) error { return s.check(ctx, id, false) }

func (s *Service) check(ctx context.Context, id int64, background bool) error {
	se, err := s.connect(ctx, id, background)
	if err != nil {
		return err
	}
	space, err := se.Space(ctx)
	s.record(ctx, se, err)
	if err != nil {
		return err
	}
	if _, err := s.pool.Exec(ctx, `
		UPDATE drive_accounts SET space_total = $3, space_used = $4, checked_at = now()
		WHERE id = $1 AND credentials = $2`, id, se.sealed, space.Total, space.Used); err != nil {
		return fmt.Errorf("更新 115 空间: %w", err)
	}
	return nil
}

// CheckAll 是后台的定期检查。跳过登录失效的、正在暂停的和刚检查过的账号。
func (s *Service) CheckAll(ctx context.Context) error {
	rows, err := s.pool.Query(ctx, `
		SELECT id FROM drive_accounts
		WHERE status <> 'login_required' AND (checked_at IS NULL OR checked_at < $1) ORDER BY id`,
		time.Now().Add(-CheckInterval/2))
	if err != nil {
		return fmt.Errorf("查询 115 账号: %w", err)
	}
	ids, err := pgx.CollectRows(rows, pgx.RowTo[int64])
	if err != nil {
		return fmt.Errorf("查询 115 账号: %w", err)
	}
	for _, id := range ids {
		if err := s.check(ctx, id, true); err != nil && !errors.Is(err, ErrPaused) && !errors.Is(err, ErrNoAccount) {
			s.log.Warn("检查 115 账号失败", "account", id, "error", err)
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
	}
	return nil
}

// List 列出目录，由用户触发。
func (s *Service) List(ctx context.Context, id int64, dir string, offset, limit int) (p115.Page, error) {
	return s.list(ctx, id, dir, offset, limit, false)
}

// BackgroundList 供后台任务列目录：按账号限速，风控暂停期内返回 ErrPaused。
func (s *Service) BackgroundList(ctx context.Context, id int64, dir string, offset, limit int) (p115.Page, error) {
	if err := s.wait(ctx, id); err != nil {
		return p115.Page{}, err
	}
	return s.list(ctx, id, dir, offset, limit, true)
}

// wait 等到这个账号可以发下一次后台请求。
func (s *Service) wait(ctx context.Context, id int64) error {
	s.paceMu.Lock()
	now := time.Now()
	at := s.next[id]
	if at.Before(now) {
		at = now
	}
	s.next[id] = at.Add(s.pace)
	s.paceMu.Unlock()
	timer := time.NewTimer(at.Sub(now))
	defer timer.Stop()
	select {
	case <-timer.C:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (s *Service) list(ctx context.Context, id int64, dir string, offset, limit int, background bool) (p115.Page, error) {
	se, err := s.connect(ctx, id, background)
	if err != nil {
		return p115.Page{}, err
	}
	page, err := se.List(ctx, dir, offset, limit)
	s.record(ctx, se, err)
	return page, err
}

// Mkdir、Rename、Move、Delete 由用户触发，会改动网盘里的文件。

// Mkdir 返回新目录的 ID。
func (s *Service) Mkdir(ctx context.Context, id int64, parent, name string) (dir string, err error) {
	err = s.change(ctx, id, false, func(c Client) (err error) { dir, err = c.Mkdir(ctx, parent, name); return err })
	return dir, err
}

func (s *Service) Rename(ctx context.Context, id int64, fileID, name string) error {
	return s.change(ctx, id, false, func(c Client) error { return c.Rename(ctx, fileID, name) })
}

func (s *Service) Move(ctx context.Context, id int64, fileIDs []string, parent string) error {
	return s.change(ctx, id, false, func(c Client) error { return c.Move(ctx, fileIDs, parent) })
}

// Delete 把文件移到 115 回收站。
func (s *Service) Delete(ctx context.Context, id int64, fileIDs []string) error {
	return s.change(ctx, id, false, func(c Client) error { return c.Delete(ctx, fileIDs) })
}

// BackgroundMkdir、BackgroundMove、BackgroundRename、BackgroundDelete 和 BackgroundUpload 供后台任务使用：按账号限速，风控暂停期内返回 ErrPaused。
func (s *Service) BackgroundMkdir(ctx context.Context, id int64, parent, name string) (dir string, err error) {
	if err := s.wait(ctx, id); err != nil {
		return "", err
	}
	err = s.change(ctx, id, true, func(c Client) (err error) { dir, err = c.Mkdir(ctx, parent, name); return err })
	return dir, err
}

func (s *Service) BackgroundMove(ctx context.Context, id int64, fileIDs []string, parent string) error {
	if err := s.wait(ctx, id); err != nil {
		return err
	}
	return s.change(ctx, id, true, func(c Client) error { return c.Move(ctx, fileIDs, parent) })
}

// BackgroundRename 一次改多个名称，键是文件编号。
func (s *Service) BackgroundRename(ctx context.Context, id int64, names map[string]string) error {
	if err := s.wait(ctx, id); err != nil {
		return err
	}
	return s.change(ctx, id, true, func(c Client) error { return c.RenameMany(ctx, names) })
}

// BackgroundDelete 把文件移到 115 回收站。
func (s *Service) BackgroundDelete(ctx context.Context, id int64, fileIDs []string) error {
	if err := s.wait(ctx, id); err != nil {
		return err
	}
	return s.change(ctx, id, true, func(c Client) error { return c.Delete(ctx, fileIDs) })
}

// BackgroundUpload 传一个小文件到 parent。
func (s *Service) BackgroundUpload(ctx context.Context, id int64, parent, name string, content io.Reader) (file p115.File, err error) {
	if err := s.wait(ctx, id); err != nil {
		return p115.File{}, err
	}
	err = s.change(ctx, id, true, func(c Client) (err error) { file, err = c.Upload(ctx, parent, name, content); return err })
	return file, err
}

func (s *Service) change(ctx context.Context, id int64, background bool, do func(Client) error) error {
	select {
	case s.changing <- struct{}{}:
		defer func() { <-s.changing }()
	case <-ctx.Done():
		return ctx.Err()
	}
	se, err := s.connect(ctx, id, background)
	if err != nil {
		return err
	}
	err = do(se.Client)
	s.record(ctx, se, err)
	return err
}
