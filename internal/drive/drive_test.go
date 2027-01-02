package drive

import (
	"bytes"
	"context"
	"errors"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Alumos/foyer/internal/database/dbtest"
	p115 "github.com/Alumos/foyer/p115client-go"
)

// fake115 代替 115。没有设置的函数返回成功。
type fake115 struct {
	scans  []chan p115.QRStatus // 每张二维码各用一个
	codes  atomic.Int64
	login  p115.Login
	space  func(p115.Credentials) (p115.Space, error)
	link   func(pickCode, userAgent string) (p115.Link, error)
	spaces atomic.Int32
}

type fakeClient struct {
	*fake115
	cred p115.Credentials
}

func (f *fake115) dial(cred p115.Credentials) Client { return fakeClient{f, cred} }

func (c fakeClient) NewQRCode(context.Context) (p115.QRCode, error) {
	return p115.QRCode{UID: "qr", Time: c.codes.Add(1) - 1}, nil
}
func (fakeClient) QRImage(context.Context, p115.QRCode) ([]byte, error) {
	return []byte("png"), nil
}
func (c fakeClient) QRStatus(ctx context.Context, qr p115.QRCode) (p115.QRStatus, error) {
	select {
	case status := <-c.scans[qr.Time]:
		return status, nil
	case <-ctx.Done():
		return 0, ctx.Err()
	}
}
func (c fakeClient) Login(context.Context, p115.QRCode, string) (p115.Login, error) {
	return c.login, nil
}
func (c fakeClient) Space(context.Context) (p115.Space, error) {
	c.spaces.Add(1)
	if c.space != nil {
		return c.space(c.cred)
	}
	return p115.Space{Total: 100, Used: 40}, nil
}
func (fakeClient) List(context.Context, string, int, int) (p115.Page, error) { return p115.Page{}, nil }
func (fakeClient) Mkdir(context.Context, string, string) (string, error)     { return "", nil }
func (fakeClient) Rename(context.Context, string, string) error              { return nil }
func (fakeClient) RenameMany(context.Context, map[string]string) error       { return nil }
func (fakeClient) Move(context.Context, []string, string) error              { return nil }
func (fakeClient) Delete(context.Context, []string) error                    { return nil }
func (c fakeClient) Link(_ context.Context, pickCode, userAgent string) (p115.Link, error) {
	return c.link(pickCode, userAgent)
}
func (c fakeClient) Links(_ context.Context, pickCodes []string, userAgent string) (map[string]p115.Link, error) {
	out := map[string]p115.Link{}
	for _, pick := range pickCodes {
		link, err := c.link(pick, userAgent)
		if err != nil {
			return nil, err
		}
		out[pick] = link
	}
	return out, nil
}

func newService(t *testing.T, pool *pgxpool.Pool, key []byte, fake *fake115) *Service {
	t.Helper()
	s, err := New(t.Context(), pool, slog.New(slog.DiscardHandler), key, fake.dial)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func testKey(b byte) []byte { return bytes.Repeat([]byte{b}, keySize) }

func person(userID, seid string) p115.Login {
	return p115.Login{UserID: userID, UserName: "备用", Credentials: p115.Credentials{UID: userID + "_R1", SEID: seid}}
}

func account(t *testing.T, s *Service, id int64) Account {
	t.Helper()
	accounts, err := s.Accounts(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	for _, a := range accounts {
		if a.ID == id {
			return a
		}
	}
	t.Fatalf("没有账号 %d", id)
	return Account{}
}

func TestLoadKeyCreatesOnceAndRejectsDamage(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "data")
	first, err := LoadKey(dir)
	if err != nil {
		t.Fatal(err)
	}
	second, err := LoadKey(dir)
	if err != nil || !bytes.Equal(first, second) {
		t.Fatalf("第二次读到的密钥不同: %v", err)
	}
	path := filepath.Join(dir, "secret.key")
	info, err := os.Stat(path)
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("密钥文件权限不对: %v %v", info.Mode(), err)
	}
	if err := os.WriteFile(path, []byte("short"), 0o600); err != nil {
		t.Fatal(err)
	}
	// 不能悄悄换一个新密钥，否则已有凭据全部作废。
	if _, err := LoadKey(dir); err == nil {
		t.Fatal("损坏的密钥应当报错")
	}
}

func TestAccounts(t *testing.T) {
	pool := dbtest.Open(t)
	ctx := t.Context()
	reset := func(t *testing.T) {
		if _, err := pool.Exec(ctx, `TRUNCATE drive_accounts, items CASCADE`); err != nil {
			t.Fatal(err)
		}
	}
	add := func(t *testing.T, s *Service, l p115.Login) int64 {
		t.Helper()
		id, err := s.save(ctx, l, "tv")
		if err != nil {
			t.Fatal(err)
		}
		return id
	}

	t.Run("凭据加密，换密钥后要求重新扫码", func(t *testing.T) {
		reset(t)
		fake := &fake115{}
		s := newService(t, pool, testKey(1), fake)
		id := add(t, s, person("100", "secret-seid"))
		var sealed []byte
		if err := pool.QueryRow(ctx, `SELECT credentials FROM drive_accounts`).Scan(&sealed); err != nil {
			t.Fatal(err)
		}
		if bytes.Contains(sealed, []byte("secret-seid")) {
			t.Fatal("凭据没有加密")
		}
		if _, err := s.open("200", sealed); err == nil {
			t.Fatal("密文不该能用在别的账号上")
		}
		other := newService(t, pool, testKey(2), fake)
		if err := other.Check(ctx, id); !errors.Is(err, p115.ErrLoginRequired) {
			t.Fatalf("应当要求登录: %v", err)
		}
		if got := account(t, s, id).Status; got != StatusLoginRequired {
			t.Fatalf("状态是 %s", got)
		}
	})

	t.Run("重复扫码更新同一账号", func(t *testing.T) {
		reset(t)
		var used string
		s := newService(t, pool, testKey(1), &fake115{space: func(c p115.Credentials) (p115.Space, error) {
			used = c.SEID
			return p115.Space{Total: 100, Used: 40}, nil
		}})
		first, second := add(t, s, person("100", "old")), add(t, s, person("100", "new"))
		if first != second {
			t.Fatal("同一个 115 用户出现了两个账号")
		}
		if err := s.Check(ctx, first); err != nil {
			t.Fatal(err)
		}
		a := account(t, s, first)
		if used != "new" || a.SpaceTotal != 100 || a.SpaceUsed != 40 || a.CheckedAt == nil {
			t.Fatalf("没有用新凭据或没有更新空间: %q %+v", used, a)
		}
	})

	t.Run("风控只暂停该账号的后台任务", func(t *testing.T) {
		reset(t)
		blocked := true
		fake := &fake115{space: func(c p115.Credentials) (p115.Space, error) {
			if blocked && c.SEID == "a" {
				return p115.Space{}, p115.ErrBlocked
			}
			return p115.Space{Total: 1}, nil
		}}
		s := newService(t, pool, testKey(1), fake)
		a, b := add(t, s, person("100", "a")), add(t, s, person("200", "b"))
		if err := s.CheckAll(ctx); err != nil {
			t.Fatal(err)
		}
		if got := account(t, s, a); got.Status != StatusBlocked || got.BlockedUntil == nil {
			t.Fatalf("没有记下风控: %+v", got)
		}
		if got := account(t, s, b); got.Status != StatusOK || got.CheckedAt == nil {
			t.Fatalf("别的账号受了影响: %+v", got)
		}

		before := fake.spaces.Load()
		if err := s.CheckAll(ctx); err != nil {
			t.Fatal(err)
		}
		if got := fake.spaces.Load(); got != before {
			t.Fatalf("暂停期内又请求了 %d 次", got-before)
		}
		// 用户主动检查仍可尝试，成功后恢复。
		blocked = false
		if err := s.Check(ctx, a); err != nil {
			t.Fatal(err)
		}
		if got := account(t, s, a); got.Status != StatusOK || got.BlockedUntil != nil {
			t.Fatalf("没有恢复: %+v", got)
		}
	})

	t.Run("旧请求的失败不影响新凭据", func(t *testing.T) {
		reset(t)
		s := newService(t, pool, testKey(1), &fake115{})
		id := add(t, s, person("100", "old"))
		old, err := s.connect(ctx, id, false)
		if err != nil {
			t.Fatal(err)
		}
		add(t, s, person("100", "new"))
		s.record(ctx, old, p115.ErrLoginRequired)
		if got := account(t, s, id).Status; got != StatusOK {
			t.Fatalf("状态是 %s", got)
		}
	})

	t.Run("扫码", func(t *testing.T) {
		reset(t)
		loginPoll = time.Millisecond
		fake := &fake115{scans: []chan p115.QRStatus{make(chan p115.QRStatus), make(chan p115.QRStatus)}, login: person("100", "a")}
		s := newService(t, pool, testKey(1), fake)
		if _, _, err := s.StartLogin(ctx, "toaster"); !errors.Is(err, ErrInvalidApp) {
			t.Fatalf("应当拒绝未知客户端: %v", err)
		}
		replaced, _, err := s.StartLogin(ctx, "tv")
		if err != nil {
			t.Fatal(err)
		}
		id, image, err := s.StartLogin(ctx, "tv")
		if err != nil || string(image) != "png" {
			t.Fatalf("没有二维码: %v", err)
		}
		if _, err := s.LoginStatus(replaced); !errors.Is(err, ErrNoLogin) {
			t.Fatalf("旧的扫码应当作废: %v", err)
		}
		fake.scans[1] <- p115.QRScanned
		waitStatus(t, s, id, LoginScanned)
		fake.scans[1] <- p115.QRAllowed
		waitStatus(t, s, id, LoginDone)
		accounts, err := s.Accounts(ctx)
		if err != nil || len(accounts) != 1 || accounts[0].App != "tv" || accounts[0].SpaceTotal != 100 {
			t.Fatalf("账号不对: %+v %v", accounts, err)
		}
	})

	t.Run("删除", func(t *testing.T) {
		reset(t)
		s := newService(t, pool, testKey(1), &fake115{})
		id, kept := add(t, s, person("100", "a")), add(t, s, person("200", "b"))
		for _, account := range []int64{id, kept} {
			if _, err := pool.Exec(ctx, `
				WITH f AS (INSERT INTO drive_files (account_id, file_id, pick_code, name, size, sha1)
					VALUES ($1, '1', 'pc', 'x.mkv', 1, '') RETURNING id),
				i AS (INSERT INTO items (type, title) VALUES ('movie', 'x') RETURNING id)
				INSERT INTO item_files (item_id, file_id) SELECT i.id, f.id FROM i, f`, account); err != nil {
				t.Fatal(err)
			}
		}
		if err := s.Remove(ctx, id); err != nil {
			t.Fatal(err)
		}
		var items int
		if err := pool.QueryRow(ctx, `SELECT count(*) FROM items`).Scan(&items); err != nil || items != 1 {
			t.Fatalf("剩下 %d 个条目，应只留另一个账号的: %v", items, err)
		}
		if err := s.Remove(ctx, id); !errors.Is(err, ErrNoAccount) {
			t.Fatalf("重复删除: %v", err)
		}
	})

	t.Run("直链合并并缓存", func(t *testing.T) {
		reset(t)
		var calls atomic.Int32
		release := make(chan struct{})
		fake := &fake115{link: func(pickCode, userAgent string) (p115.Link, error) {
			calls.Add(1)
			<-release
			return p115.Link{URL: pickCode + "/" + userAgent, Expires: time.Now().Add(time.Hour)}, nil
		}}
		s := newService(t, pool, testKey(1), fake)
		id := add(t, s, person("100", "a"))

		// 第一个请求方中途断开，其余的仍要拿到结果。
		gone, leave := context.WithCancel(ctx)
		left := make(chan error, 1)
		go func() {
			_, err := s.Link(gone, id, "pc", "A")
			left <- err
		}()
		for calls.Load() == 0 {
			time.Sleep(time.Millisecond)
		}
		var wg sync.WaitGroup
		for range 5 {
			wg.Go(func() {
				if url, err := s.Link(ctx, id, "pc", "A"); err != nil || url != "pc/A" {
					t.Errorf("直链 %q %v", url, err)
				}
			})
		}
		leave()
		if err := <-left; !errors.Is(err, context.Canceled) {
			t.Fatalf("断开的请求返回 %v", err)
		}
		close(release)
		wg.Wait()
		if got := calls.Load(); got != 1 {
			t.Fatalf("向 115 请求了 %d 次", got)
		}
		if url, err := s.Link(ctx, id, "pc", "B"); err != nil || url != "pc/B" || calls.Load() != 2 {
			t.Fatalf("不同 User-Agent 不能共用直链: %q %v", url, err)
		}
	})

	t.Run("快到期的直链不缓存", func(t *testing.T) {
		reset(t)
		var calls atomic.Int32
		s := newService(t, pool, testKey(1), &fake115{link: func(string, string) (p115.Link, error) {
			calls.Add(1)
			return p115.Link{URL: "x", Expires: time.Now().Add(30 * time.Second)}, nil
		}})
		id := add(t, s, person("100", "a"))
		for range 2 {
			if _, err := s.Link(ctx, id, "pc", "A"); err != nil {
				t.Fatal(err)
			}
		}
		if calls.Load() != 2 {
			t.Fatalf("请求了 %d 次", calls.Load())
		}
	})
}

func waitStatus(t *testing.T, s *Service, id, want string) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		got, err := s.LoginStatus(id)
		if err != nil {
			t.Fatal(err)
		}
		if got == want {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("状态停在 %s，应为 %s", got, want)
		}
		time.Sleep(time.Millisecond)
	}
}

// 后台请求按账号限速，互不影响；取消后立即返回。
func TestBackgroundPace(t *testing.T) {
	s := &Service{pace: 50 * time.Millisecond, next: map[int64]time.Time{}}
	start := time.Now()
	for range 3 {
		if err := s.wait(t.Context(), 1); err != nil {
			t.Fatal(err)
		}
	}
	if got := time.Since(start); got < 100*time.Millisecond {
		t.Errorf("三次请求只用了 %s", got)
	}
	s.pace = time.Hour
	if err := s.wait(t.Context(), 2); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Millisecond)
	defer cancel()
	if err := s.wait(ctx, 2); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("取消后 %v", err)
	}
}

func TestBackgroundLinks(t *testing.T) {
	pool := dbtest.Open(t)
	fail := error(nil)
	s := newService(t, pool, testKey(1), &fake115{link: func(pickCode, userAgent string) (p115.Link, error) {
		return p115.Link{URL: pickCode + "/" + userAgent}, fail
	}})
	s.pace = time.Millisecond
	id, err := s.save(t.Context(), p115.Login{UserID: "1", Credentials: p115.Credentials{UID: "u"}}, "tv")
	if err != nil {
		t.Fatal(err)
	}
	links, err := s.BackgroundLinks(t.Context(), id, []string{"a", "b"}, "Foyer")
	if err != nil || len(links) != 2 || links["b"].URL != "b/Foyer" {
		t.Errorf("得到 %v，%v", links, err)
	}
	// 触发风控后，账号暂停，后面的请求不再发给 115。
	fail = p115.ErrBlocked
	if _, err := s.BackgroundLinks(t.Context(), id, []string{"a"}, "Foyer"); !errors.Is(err, p115.ErrBlocked) {
		t.Errorf("风控：%v", err)
	}
	fail = nil
	if _, err := s.BackgroundLinks(t.Context(), id, []string{"a"}, "Foyer"); !errors.Is(err, ErrPaused) {
		t.Errorf("暂停期内：%v", err)
	}
}

func (fakeClient) Upload(context.Context, string, string, io.Reader) (p115.File, error) {
	return p115.File{}, nil
}
