package server

import (
	"context"
	"log/slog"
	"net/http"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/Alumos/foyer/internal/database/dbtest"
	"github.com/Alumos/foyer/internal/drive"
	"github.com/Alumos/foyer/internal/library"
	p115 "github.com/Alumos/foyer/p115client-go"
)

// mediaDrive 是空网盘，新建的目录依次编号。
type mediaDrive struct{ made []p115.File }

func (d *mediaDrive) List(_ context.Context, _ int64, dir string, _, _ int) (p115.Page, error) {
	if dir == p115.RootID {
		return p115.Page{Files: d.made, Total: len(d.made)}, nil
	}
	return p115.Page{Path: []p115.Folder{{ID: p115.RootID}, {ID: dir, Name: "目录" + dir}}}, nil
}
func (d *mediaDrive) BackgroundList(ctx context.Context, account int64, dir string, offset, limit int) (p115.Page, error) {
	return d.List(ctx, account, dir, offset, limit)
}
func (d *mediaDrive) Mkdir(_ context.Context, _ int64, parent, name string) (string, error) {
	id := string(rune('1' + len(d.made)))
	d.made = append(d.made, p115.File{ID: id, ParentID: parent, Name: name, Dir: true})
	return id, nil
}

func (d *mediaDrive) BackgroundMkdir(ctx context.Context, account int64, parent, name string) (string, error) {
	return d.Mkdir(ctx, account, parent, name)
}
func (d *mediaDrive) BackgroundMove(context.Context, int64, []string, string) error    { return nil }
func (d *mediaDrive) BackgroundRename(context.Context, int64, map[string]string) error { return nil }
func (d *mediaDrive) BackgroundDelete(context.Context, int64, []string) error          { return nil }
func (d *mediaDrive) BackgroundLinks(context.Context, int64, []string, string) (map[string]p115.Link, error) {
	return nil, nil
}

func TestMedia(t *testing.T) {
	pool, log := dbtest.Open(t), slog.New(slog.DiscardHandler)
	drives, err := drive.New(t.Context(), pool, log, make([]byte, 32), nil)
	if err != nil {
		t.Fatal(err)
	}
	scans := library.NewScanner(pool, &mediaDrive{}, log)
	scans.Enqueue = func(context.Context, pgx.Tx, int64, int, time.Time) error { return nil }
	if _, err := pool.Exec(t.Context(), `INSERT INTO drive_accounts (user_id, name, app, credentials, status) VALUES ('1', 'n', 'tv', '', 'ok')`); err != nil {
		t.Fatal(err)
	}
	h := New(Options{Pool: pool, Drive: drives, Scans: scans, Log: log, Web: fstest.MapFS{"index.html": {}}})
	b := newBrowser(t, h, "192.0.2.1")
	expect(t, b.do("GET", "/api/scans", nil), http.StatusUnauthorized, "setup_required")
	b.do("POST", "/api/setup", credentials{Name: "admin", Password: "long enough"})

	const account = "/api/drive/accounts/1"
	type body = map[string]any
	for _, c := range []struct {
		method, path string
		in           any
		status       int
		code         string
	}{
		{"POST", account + "/scan", nil, http.StatusConflict, "media_not_enabled"},
		{"POST", account + "/media", nil, http.StatusNoContent, ""},
		{"PUT", account + "/media/other", body{"dir": "8"}, http.StatusUnprocessableEntity, "invalid_change"},
		{"PUT", account + "/media/library", body{"dir": "x"}, http.StatusUnprocessableEntity, "invalid_change"},
		{"PUT", account + "/media/library", body{"dir": "1"}, http.StatusUnprocessableEntity, "folder_conflict"},
		{"PUT", account + "/media/library", body{"dir": "8"}, http.StatusNoContent, ""},
		{"PATCH", "/api/libraries/101", body{"name": "a/b"}, http.StatusUnprocessableEntity, "invalid_change"},
		{"PATCH", "/api/libraries/101", body{"name": "综艺"}, http.StatusConflict, "name_taken"},
		{"PATCH", "/api/libraries/105", body{"enabled": false}, http.StatusUnprocessableEntity, "library_fallback"},
		{"PATCH", "/api/libraries/101", body{"name": " 动画 ", "enabled": false}, http.StatusNoContent, ""},
		{"PUT", "/api/libraries/order", body{"ids": []int{101}}, http.StatusUnprocessableEntity, "invalid_change"},
		{"POST", account + "/scan", nil, http.StatusNoContent, ""},
		{"POST", account + "/scan", nil, http.StatusConflict, "scan_active"},
		{"PUT", account + "/media/library", body{"dir": "9"}, http.StatusConflict, "scan_active"},
		{"POST", "/api/scans/1/stop", nil, http.StatusNoContent, ""},
		{"POST", "/api/scans/1/resume", nil, http.StatusNoContent, ""},
		{"POST", "/api/scans/1/resume", nil, http.StatusConflict, "scan_stale"},
		{"POST", "/api/scans/9/resume", nil, http.StatusNotFound, "not_found"},
		{"POST", account + "/resume", nil, http.StatusNoContent, ""},
		{"POST", "/api/drive/accounts/9/resume", nil, http.StatusNotFound, "not_found"},
		{"GET", "/api/tasks/files?status=x", nil, http.StatusUnprocessableEntity, "invalid_status"},
	} {
		w := b.do(c.method, c.path, c.in)
		if c.code != "" {
			expect(t, w, c.status, c.code)
		} else if w.Code != c.status {
			t.Errorf("%s %s 得到 %d %s", c.method, c.path, w.Code, w.Body)
		}
	}
	for path, want := range map[string]string{
		"/api/media/folders": `"role":"library","dirId":"8","path":"目录8","custom":true`,
		"/api/libraries":     `"name":"动画","enabled":false`,
		"/api/scans":         `"status":"queued"`,
		"/api/drive/stopped": `[]`,
		"/api/tasks/files":   `{"files":[],"counts":{}}`,
	} {
		if got := b.do("GET", path, nil).Body.String(); !strings.Contains(got, want) {
			t.Errorf("%s 得到 %s，应包含 %s", path, got, want)
		}
	}
}
