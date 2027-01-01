package app

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net"
	"net/http"
	"path/filepath"
	"testing"
	"testing/fstest"
	"time"

	embeddedpostgres "github.com/fergusstrange/embedded-postgres/v2"

	"github.com/Alumos/foyer/internal/config"
)

// TestRun 用真实的 PostgreSQL 走完整个生命周期：迁移、健康检查、任务队列、
// 优雅退出、重复启动，以及数据库掉线时的表现。
func TestRun(t *testing.T) {
	cache, err := filepath.Abs("../../.dev/postgres/cache")
	if err != nil {
		t.Fatal(err)
	}
	pg := embeddedpostgres.NewDatabase(embeddedpostgres.DefaultConfig().
		Port(0).Database("foyer").CachePath(cache).RuntimePath(t.TempDir()))
	if err := pg.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = pg.Close() })

	// 第二次启动验证迁移可以重复执行。
	for range 2 {
		base, stop := start(t, pg.ConnectionURL())
		waitFor(t, base+"/healthz", func(status int, _ map[string]any) bool { return status == 200 })
		waitFor(t, base+"/api/system", func(_ int, body map[string]any) bool {
			return body["database"] == true && body["queue"] == true && body["version"] == "test"
		})
		stop()
	}

	base, stop := start(t, pg.ConnectionURL())
	if err := pg.Stop(); err != nil {
		t.Fatal(err)
	}
	waitFor(t, base+"/healthz", func(status int, _ map[string]any) bool { return status == 503 })
	waitFor(t, base+"/api/system", func(_ int, body map[string]any) bool { return body["database"] == false })
	stop()
}

func start(t *testing.T, databaseURL string) (base string, stop func()) {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := l.Addr().String()
	l.Close()

	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() {
		done <- Run(ctx, config.Config{DatabaseURL: databaseURL, ListenAddr: addr},
			slog.New(slog.NewTextHandler(io.Discard, nil)), "test", fstest.MapFS{})
	}()
	waitFor(t, "http://"+addr+"/healthz", func(int, map[string]any) bool { return true })

	return "http://" + addr, func() {
		t.Helper()
		cancel()
		select {
		case err := <-done:
			if err != nil {
				t.Errorf("退出时报错: %v", err)
			}
		case <-time.After(30 * time.Second):
			t.Fatal("没有在 30 秒内退出")
		}
	}
}

func waitFor(t *testing.T, url string, ok func(status int, body map[string]any) bool) {
	t.Helper()
	client := http.Client{Timeout: 5 * time.Second}
	deadline := time.Now().Add(30 * time.Second)
	var last any
	for time.Now().Before(deadline) {
		res, err := client.Get(url)
		if err == nil {
			var body map[string]any
			_ = json.NewDecoder(res.Body).Decode(&body)
			res.Body.Close()
			if ok(res.StatusCode, body) {
				return
			}
			last = []any{res.StatusCode, body}
		} else {
			last = err
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatalf("%s 一直没有达到预期，最后一次: %v", url, last)
}
