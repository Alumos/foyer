// Package settings 保存 TMDb、代理和 AI 服务商的设置。密钥加密存库，不往外返回原文。
package settings

import (
	"context"
	"crypto/cipher"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Alumos/foyer/internal/drive"
)

var (
	ErrNotFound = errors.New("没有这个 AI 服务商")
	ErrBadURL   = errors.New("地址无效")
	ErrBadOrder = errors.New("顺序要包含全部服务商")
	ErrNeedKey  = errors.New("换了地址，要重新填写密钥")
)

type Service struct {
	pool *pgxpool.Pool
	aead cipher.AEAD
	log  *slog.Logger

	mu         sync.Mutex
	transports map[string]*http.Transport // 键是代理地址，空的是直连
}

func New(pool *pgxpool.Pool, key []byte, log *slog.Logger) (*Service, error) {
	aead, err := drive.NewAEAD(key)
	if err != nil {
		return nil, fmt.Errorf("密钥无效: %w", err)
	}
	return &Service{pool: pool, aead: aead, log: log, transports: map[string]*http.Transport{}}, nil
}

// 名称一起认证，密文换到别的设置上就解不开。
func (s *Service) put(ctx context.Context, name string, v any) error {
	plain, err := json.Marshal(v)
	if err != nil {
		return err
	}
	if _, err := s.pool.Exec(ctx, `
		INSERT INTO settings (name, value) VALUES ($1, $2) ON CONFLICT (name) DO UPDATE SET value = EXCLUDED.value`,
		name, s.aead.Seal(nil, nil, plain, []byte("setting:"+name))); err != nil {
		return fmt.Errorf("保存设置: %w", err)
	}
	return nil
}

// get 没有设置过时不改动 v。
func (s *Service) get(ctx context.Context, name string, v any) error {
	var sealed []byte
	err := s.pool.QueryRow(ctx, `SELECT value FROM settings WHERE name = $1`, name).Scan(&sealed)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("读取设置: %w", err)
	}
	plain, err := s.aead.Open(nil, nil, sealed, []byte("setting:"+name))
	if err != nil {
		// 密钥文件换过或丢失，当作没有填，重新填写即可。
		s.log.Warn("设置无法解密，需要重新填写", "name", name)
		return nil
	}
	return json.Unmarshal(plain, v)
}

func (s *Service) TMDbKey(ctx context.Context) (key string, err error) {
	err = s.get(ctx, "tmdb", &key)
	return key, err
}

func (s *Service) SetTMDbKey(ctx context.Context, key string) error { return s.put(ctx, "tmdb", key) }

// Proxy 只用于 TMDb 和 AI，115 始终直连。
type Proxy struct {
	URL  string `json:"url"`
	TMDb bool   `json:"tmdb"`
	AI   bool   `json:"ai"`
}

func (s *Service) proxy(ctx context.Context) (p Proxy, err error) {
	p = Proxy{TMDb: true, AI: true}
	err = s.get(ctx, "proxy", &p)
	return p, err
}

// Proxy 返回的地址里，密码已经遮住。
func (s *Service) Proxy(ctx context.Context) (Proxy, error) {
	p, err := s.proxy(ctx)
	p.URL = redact(p.URL)
	return p, err
}

// SetProxy 保存代理，地址为空时不用代理。地址和遮住密码后的一样，说明没有改过。
func (s *Service) SetProxy(ctx context.Context, p Proxy) error {
	old, err := s.proxy(ctx)
	if err != nil {
		return err
	}
	if p.URL == redact(old.URL) {
		p.URL = old.URL
	}
	if p.URL != "" {
		u, err := url.Parse(p.URL)
		if err != nil || u.Host == "" || u.Scheme != "http" && u.Scheme != "https" && u.Scheme != "socks5" {
			return ErrBadURL
		}
	}
	return s.put(ctx, "proxy", p)
}

func redact(raw string) string {
	u, err := url.Parse(raw)
	if err != nil {
		return ""
	}
	return u.Redacted()
}

// AutoOrganize 返回有没有打开自动整理，默认关闭。
func (s *Service) AutoOrganize(ctx context.Context) (on bool, err error) {
	err = s.get(ctx, "auto_organize", &on)
	return on, err
}

func (s *Service) SetAutoOrganize(ctx context.Context, on bool) error {
	return s.put(ctx, "auto_organize", on)
}

// TMDbClient 返回访问 TMDb 用的连接和密钥，没填时密钥为空。
func (s *Service) TMDbClient(ctx context.Context) (*http.Client, string, error) {
	key, err := s.TMDbKey(ctx)
	if err != nil {
		return nil, "", err
	}
	p, err := s.proxy(ctx)
	if err != nil {
		return nil, "", err
	}
	return s.client(p.URL, p.TMDb, 30*time.Second), key, nil
}

func (s *Service) aiClient(ctx context.Context) (*http.Client, error) {
	p, err := s.proxy(ctx)
	if err != nil {
		return nil, err
	}
	return s.client(p.URL, p.AI, 2*time.Minute), nil
}

func (s *Service) client(proxy string, use bool, timeout time.Duration) *http.Client {
	if !use {
		proxy = ""
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	t := s.transports[proxy]
	if t == nil {
		t = http.DefaultTransport.(*http.Transport).Clone()
		t.Proxy = nil // 只用这里设置的代理，不读环境变量。
		if u, err := url.Parse(proxy); err == nil && proxy != "" {
			t.Proxy = http.ProxyURL(u)
		}
		s.transports[proxy] = t
	}
	// 密钥不跟着跳转到别的地址。
	return &http.Client{Transport: t, Timeout: timeout, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
}
