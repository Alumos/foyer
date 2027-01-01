package server

import (
	"bytes"
	"cmp"
	"context"
	"crypto/rand"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"testing/fstest"

	embeddedpostgres "github.com/fergusstrange/embedded-postgres/v2"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Alumos/foyer/internal/database"
)

func openDatabase(t *testing.T) *pgxpool.Pool {
	t.Helper()
	cache, err := filepath.Abs(cmp.Or(os.Getenv("FOYER_POSTGRES_CACHE"), "../../.dev/postgres/cache"))
	if err != nil {
		t.Fatal(err)
	}
	pg := embeddedpostgres.NewDatabase(embeddedpostgres.DefaultConfig().
		Port(0).Database("foyer").CachePath(cache).RuntimePath(t.TempDir()))
	if err := pg.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = pg.Close() })
	pool, err := database.Open(t.Context(), pg.ConnectionURL())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	if err := database.Migrate(t.Context(), pool, slog.New(slog.DiscardHandler)); err != nil {
		t.Fatal(err)
	}
	return pool
}

// browser 只保存 Cookie，地址和协议由每个请求指定。
type browser struct {
	t       *testing.T
	handler http.Handler
	addr    string
	cookies map[string]*http.Cookie
}

func newBrowser(t *testing.T, h http.Handler, addr string) *browser {
	return &browser{t: t, handler: h, addr: addr, cookies: map[string]*http.Cookie{}}
}

func (b *browser) do(method, path string, body any, headers ...string) *httptest.ResponseRecorder {
	b.t.Helper()
	var payload bytes.Buffer
	if body != nil {
		if err := json.NewEncoder(&payload).Encode(body); err != nil {
			b.t.Fatal(err)
		}
	}
	r := httptest.NewRequestWithContext(context.Background(), method, path, &payload)
	r.RemoteAddr = b.addr + ":40000"
	for i := 0; i < len(headers); i += 2 {
		r.Header.Set(headers[i], headers[i+1])
	}
	for _, c := range b.cookies {
		r.AddCookie(c)
	}
	w := httptest.NewRecorder()
	b.handler.ServeHTTP(w, r)
	for _, c := range w.Result().Cookies() {
		if c.MaxAge < 0 {
			delete(b.cookies, c.Name)
		} else {
			b.cookies[c.Name] = c
		}
	}
	return w
}

func expect(t *testing.T, w *httptest.ResponseRecorder, status int, code string) {
	t.Helper()
	var body struct{ Error string }
	_ = json.Unmarshal(w.Body.Bytes(), &body)
	if w.Code != status || body.Error != code {
		t.Fatalf("得到 %d %q，应为 %d %q", w.Code, body.Error, status, code)
	}
}

func TestAuth(t *testing.T) {
	pool := openDatabase(t)
	var logs bytes.Buffer
	password := rand.Text()
	admin := credentials{Name: "Admin", Password: password}
	wrong := credentials{Name: "Admin", Password: rand.Text()}

	// 每个用例都是新的服务和空的数据库。
	fresh := func(t *testing.T) http.Handler {
		t.Helper()
		if _, err := pool.Exec(t.Context(), `TRUNCATE users CASCADE`); err != nil {
			t.Fatal(err)
		}
		return New(pool, nil, slog.New(slog.NewTextHandler(&logs, nil)), "test",
			fstest.MapFS{"index.html": {Data: []byte("<html>")}})
	}

	t.Run("并发创建只成功一个", func(t *testing.T) {
		h := fresh(t)
		const n = 12
		codes := make([]int, n)
		var wg sync.WaitGroup
		for i := range n {
			wg.Go(func() {
				b := newBrowser(t, h, "192.0.2.1")
				codes[i] = b.do("POST", "/api/setup", credentials{Name: rand.Text(), Password: password}).Code
			})
		}
		wg.Wait()
		created := 0
		for _, code := range codes {
			switch code {
			case http.StatusCreated:
				created++
			case http.StatusConflict:
			default:
				t.Errorf("意外的状态码 %d", code)
			}
		}
		var users int
		if err := pool.QueryRow(t.Context(), `SELECT count(*) FROM users`).Scan(&users); err != nil {
			t.Fatal(err)
		}
		if created != 1 || users != 1 {
			t.Fatalf("成功 %d 个，数据库里 %d 个，都应为 1", created, users)
		}
	})

	t.Run("创建时检查输入", func(t *testing.T) {
		b := newBrowser(t, fresh(t), "192.0.2.1")
		expect(t, b.do("POST", "/api/setup", credentials{Name: "  ", Password: password}), 422, "invalid_name")
		expect(t, b.do("POST", "/api/setup", credentials{Name: "a\x00b", Password: password}), 422, "invalid_name")
		expect(t, b.do("POST", "/api/setup", credentials{Name: "admin", Password: "1234567"}), 422, "invalid_password")
		expect(t, b.do("POST", "/api/setup", "x"), 400, "bad_request")
	})

	t.Run("未登录被拒", func(t *testing.T) {
		b := newBrowser(t, fresh(t), "192.0.2.1")
		expect(t, b.do("GET", "/api/system", nil), 401, "setup_required")
		expect(t, b.do("POST", "/api/setup", admin), 201, "")

		stranger := newBrowser(t, b.handler, "192.0.2.2")
		for _, path := range []string{"/api/system", "/api/session", "/api/not-written-yet"} {
			expect(t, stranger.do("GET", path, nil), 401, "login_required")
		}
		stranger.cookies[sessionCookie] = &http.Cookie{Name: sessionCookie, Value: rand.Text()}
		expect(t, stranger.do("GET", "/api/system", nil), 401, "login_required")

		for _, path := range []string{"/healthz", "/"} {
			if code := stranger.do("GET", path, nil).Code; code != 200 {
				t.Errorf("%s 不登录也应能访问，得到 %d", path, code)
			}
		}
	})

	t.Run("登录与退出", func(t *testing.T) {
		b := newBrowser(t, fresh(t), "192.0.2.1")
		expect(t, b.do("POST", "/api/setup", admin), 201, "")
		if w := b.do("GET", "/api/session", nil); w.Code != 200 || strings.TrimSpace(w.Body.String()) != `{"name":"Admin","role":"admin"}` {
			t.Fatalf("会话返回 %d %s", w.Code, w.Body)
		}
		expect(t, b.do("GET", "/api/not-written-yet", nil), 404, "not_found")

		old := b.cookies[sessionCookie]
		if w := b.do("DELETE", "/api/session", nil); w.Code != 204 {
			t.Fatalf("退出返回 %d", w.Code)
		}
		if b.cookies[sessionCookie] != nil {
			t.Error("退出后 Cookie 还在")
		}
		b.cookies[sessionCookie] = old
		expect(t, b.do("GET", "/api/system", nil), 401, "login_required")

		delete(b.cookies, sessionCookie)
		expect(t, b.do("POST", "/api/session", credentials{Name: " aDMIN ", Password: password}), 200, "")
		if w := b.do("GET", "/api/system", nil); w.Code != 200 {
			t.Fatalf("登录后仍不能访问，得到 %d", w.Code)
		}
	})

	t.Run("会话过期与续期", func(t *testing.T) {
		b := newBrowser(t, fresh(t), "192.0.2.1")
		expect(t, b.do("POST", "/api/setup", admin), 201, "")
		exec := func(sql string) {
			t.Helper()
			if _, err := pool.Exec(t.Context(), sql); err != nil {
				t.Fatal(err)
			}
		}
		exec(`UPDATE sessions SET last_seen_at = now() - interval '2 hours', expires_at = now() + interval '1 day'`)
		if w := b.do("GET", "/api/session", nil); w.Code != 200 || len(w.Result().Cookies()) != 1 {
			t.Fatalf("应当续期，得到 %d，%d 个 Cookie", w.Code, len(w.Result().Cookies()))
		}
		var renewed bool
		if err := pool.QueryRow(t.Context(), `SELECT expires_at > now() + interval '29 days' FROM sessions`).Scan(&renewed); err != nil || !renewed {
			t.Fatalf("数据库里没有续期: %v", err)
		}
		exec(`UPDATE sessions SET expires_at = now()`)
		expect(t, b.do("GET", "/api/session", nil), 401, "login_required")
	})

	t.Run("账号不存在与密码错误相同", func(t *testing.T) {
		b := newBrowser(t, fresh(t), "192.0.2.1")
		expect(t, b.do("POST", "/api/setup", admin), 201, "")
		stranger := newBrowser(t, b.handler, "192.0.2.2")
		bad := stranger.do("POST", "/api/session", wrong)
		missing := stranger.do("POST", "/api/session", credentials{Name: "nobody", Password: password})
		expect(t, bad, 401, "bad_credentials")
		if missing.Code != bad.Code || missing.Body.String() != bad.Body.String() {
			t.Errorf("两种回应不同：%d %s / %d %s", bad.Code, bad.Body, missing.Code, missing.Body)
		}
	})

	t.Run("限速不挡住登录过的浏览器", func(t *testing.T) {
		const proxy = "192.0.2.1"
		b := newBrowser(t, fresh(t), proxy)
		expect(t, b.do("POST", "/api/setup", admin), 201, "")
		if w := b.do("DELETE", "/api/session", nil); w.Code != 204 {
			t.Fatalf("退出返回 %d", w.Code)
		}

		attacker := newBrowser(t, b.handler, proxy)
		attacker.cookies[deviceCookie] = &http.Cookie{Name: deviceCookie, Value: "forged.token"}
		var w *httptest.ResponseRecorder
		for range 20 {
			if w = attacker.do("POST", "/api/session", wrong); w.Code == http.StatusTooManyRequests {
				break
			}
		}
		expect(t, w, 429, "too_many_attempts")
		if w.Header().Get("Retry-After") == "" {
			t.Error("缺少 Retry-After")
		}
		// 机会用完后，猜对密码也不放行。
		expect(t, attacker.do("POST", "/api/session", admin), 429, "too_many_attempts")
		// 其他地址不受影响。
		expect(t, newBrowser(t, b.handler, "192.0.2.9").do("POST", "/api/session", admin), 200, "")
		// 同一地址后面，管理员用过的浏览器照常登录。
		expect(t, b.do("POST", "/api/session", admin), 200, "")
		// 登录过的浏览器自己也有限制。
		for range 20 {
			if w = b.do("POST", "/api/session", wrong); w.Code == http.StatusTooManyRequests {
				break
			}
		}
		expect(t, w, 429, "too_many_attempts")
	})

	t.Run("Cookie 属性", func(t *testing.T) {
		b := newBrowser(t, fresh(t), "192.0.2.1")
		w := b.do("POST", "/api/setup", admin)
		secure := b.do("POST", "/api/session", admin, "X-Forwarded-Proto", "https")
		for _, tc := range []struct {
			res    *http.Response
			secure bool
		}{{w.Result(), false}, {secure.Result(), true}} {
			if len(tc.res.Cookies()) != 2 {
				t.Fatalf("应有 2 个 Cookie，得到 %d", len(tc.res.Cookies()))
			}
			for _, c := range tc.res.Cookies() {
				if !c.HttpOnly || c.SameSite != http.SameSiteStrictMode || c.Secure != tc.secure {
					t.Errorf("%s 属性不对：HttpOnly=%v SameSite=%v Secure=%v", c.Name, c.HttpOnly, c.SameSite, c.Secure)
				}
			}
		}
	})

	t.Run("拒绝跨站请求", func(t *testing.T) {
		b := newBrowser(t, fresh(t), "192.0.2.1")
		for _, header := range [][]string{{"Sec-Fetch-Site", "cross-site"}, {"Origin", "http://evil.example"}} {
			if w := b.do("POST", "/api/setup", admin, header...); w.Code != 403 {
				t.Errorf("%v 应被拒绝，得到 %d", header, w.Code)
			}
		}
		// 内网 HTTP 下浏览器只带 Origin。
		expect(t, b.do("POST", "/api/setup", admin, "Origin", "http://example.com"), 201, "")
	})

	t.Run("令牌不落库也不进日志", func(t *testing.T) {
		b := newBrowser(t, fresh(t), "192.0.2.1")
		expect(t, b.do("POST", "/api/setup", admin), 201, "")
		token := b.cookies[sessionCookie].Value
		var stored int
		if err := pool.QueryRow(t.Context(), `SELECT count(*) FROM sessions WHERE token_hash = $1`, []byte(token)).Scan(&stored); err != nil || stored != 0 {
			t.Errorf("数据库里有明文令牌: %v", err)
		}
		all, _ := io.ReadAll(&logs)
		for _, secret := range []string{password, wrong.Password, token, b.cookies[deviceCookie].Value} {
			if bytes.Contains(all, []byte(secret)) {
				t.Error("日志里出现了密码或令牌")
			}
		}
	})
}
