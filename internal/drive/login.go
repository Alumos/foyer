package drive

import (
	"context"
	"crypto/rand"
	"errors"
	"slices"
	"time"

	p115 "github.com/Alumos/foyer/p115client-go"
)

const (
	LoginWaiting  = "waiting"
	LoginScanned  = "scanned"
	LoginDone     = "done"
	LoginExpired  = "expired"
	LoginCanceled = "canceled"
	LoginFailed   = "failed"

	loginTimeout = 5 * time.Minute
	// 连续失败这么多次才放弃，长轮询偶尔断开很正常。
	loginMaxErrors = 5
)

var (
	ErrNoLogin    = errors.New("没有这次扫码")
	ErrInvalidApp = errors.New("不支持的 115 客户端")
)

// 重试和两次查询之间的间隔，测试会改短。
var loginPoll = time.Second

type login struct {
	id     string
	cancel context.CancelFunc
	status string
}

// StartLogin 取一张新的二维码，并在后台等待扫码。之前没完成的扫码随之作废。
func (s *Service) StartLogin(ctx context.Context, app string) (id string, image []byte, err error) {
	if !slices.Contains(p115.Apps, app) {
		return "", nil, ErrInvalidApp
	}
	client := s.dial(p115.Credentials{})
	qr, err := client.NewQRCode(ctx)
	if err != nil {
		return "", nil, err
	}
	image, err = client.QRImage(ctx, qr)
	if err != nil {
		return "", nil, err
	}

	waitCtx, cancel := context.WithTimeout(s.ctx, loginTimeout)
	l := &login{id: rand.Text(), cancel: cancel, status: LoginWaiting}
	s.mu.Lock()
	if s.login != nil {
		s.login.cancel()
	}
	s.login = l
	s.mu.Unlock()

	go func() {
		defer cancel()
		status := s.awaitScan(waitCtx, client, qr, app, l)
		s.setLogin(l, status)
	}()
	return l.id, image, nil
}

// LoginStatus 返回扫码进行到哪一步。
func (s *Service) LoginStatus(id string) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.login == nil || s.login.id != id {
		return "", ErrNoLogin
	}
	return s.login.status, nil
}

// CancelLogin 放弃一次扫码，之后再确认也不会添加账号。
func (s *Service) CancelLogin(id string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.login != nil && s.login.id == id {
		s.login.cancel()
		s.login = nil
	}
}

func (s *Service) setLogin(l *login, status string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	l.status = status
}

func (s *Service) awaitScan(ctx context.Context, client Client, qr p115.QRCode, app string, l *login) string {
	failures := 0
	for {
		status, err := client.QRStatus(ctx, qr)
		switch {
		case ctx.Err() != nil:
			return LoginExpired
		case err != nil:
			failures++
			if failures >= loginMaxErrors || errors.Is(err, p115.ErrBlocked) {
				s.log.Warn("等待 115 扫码失败", "error", err)
				return LoginFailed
			}
		case status == p115.QRAllowed:
			return s.finishLogin(ctx, client, qr, app)
		case status == p115.QRExpired:
			return LoginExpired
		case status == p115.QRCanceled:
			return LoginCanceled
		case status == p115.QRScanned:
			failures = 0
			s.setLogin(l, LoginScanned)
		default:
			failures = 0
		}
		select {
		case <-ctx.Done():
			return LoginExpired
		case <-time.After(loginPoll):
		}
	}
}

func (s *Service) finishLogin(ctx context.Context, client Client, qr p115.QRCode, app string) string {
	result, err := client.Login(ctx, qr, app)
	if err != nil {
		s.log.Warn("115 登录失败", "error", err)
		return LoginFailed
	}
	id, err := s.save(ctx, result, app)
	if err != nil {
		s.log.Warn("115 登录失败", "error", err)
		return LoginFailed
	}
	s.log.Info("已添加 115 账号", "account", id)
	// 空间读不到不影响登录，之后的定期检查会补上。
	if err := s.Check(ctx, id); err != nil {
		s.log.Warn("读取 115 空间失败", "account", id, "error", err)
	}
	return LoginDone
}
