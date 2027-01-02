package server

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/Alumos/foyer/internal/database/dbtest"
	"github.com/Alumos/foyer/internal/drive"
	p115 "github.com/Alumos/foyer/p115client-go"
)

// fileClient 只实现文件操作，并记下改动。
type fileClient struct {
	drive.Client
	changes *[]string
}

func (c fileClient) List(_ context.Context, dir string, offset, _ int) (p115.Page, error) {
	return p115.Page{Total: 300, Path: []p115.Folder{{ID: "0", Name: "根目录"}, {ID: dir, Name: "影视"}},
		Files: []p115.File{{ID: "7", Name: "a.mkv", Size: int64(offset)}}}, nil
}
func (c fileClient) note(parts ...string) error {
	*c.changes = append(*c.changes, strings.Join(parts, " "))
	return nil
}
func (c fileClient) Mkdir(_ context.Context, parent, name string) (string, error) {
	return "", c.note("mkdir", parent, name)
}
func (c fileClient) RenameMany(context.Context, map[string]string) error { return nil }

func (c fileClient) Rename(_ context.Context, id, name string) error {
	return c.note("rename", id, name)
}
func (c fileClient) Move(_ context.Context, ids []string, parent string) error {
	return c.note("move", strings.Join(ids, ","), parent)
}
func (c fileClient) Delete(_ context.Context, ids []string) error {
	return c.note("delete", strings.Join(ids, ","))
}
func (c fileClient) Login(context.Context, p115.QRCode, string) (p115.Login, error) {
	return p115.Login{UserID: "1", UserName: "n"}, nil
}
func (c fileClient) NewQRCode(context.Context) (p115.QRCode, error)       { return p115.QRCode{}, nil }
func (c fileClient) QRImage(context.Context, p115.QRCode) ([]byte, error) { return nil, nil }
func (c fileClient) QRStatus(context.Context, p115.QRCode) (p115.QRStatus, error) {
	return p115.QRAllowed, nil
}
func (c fileClient) Space(context.Context) (p115.Space, error) { return p115.Space{}, nil }

func TestDriveFiles(t *testing.T) {
	pool := dbtest.Open(t)
	var changes []string
	log := slog.New(slog.DiscardHandler)
	drives, err := drive.New(t.Context(), pool, log, make([]byte, 32),
		func(p115.Credentials) drive.Client { return fileClient{changes: &changes} })
	if err != nil {
		t.Fatal(err)
	}
	h := New(Options{Pool: pool, Drive: drives, Log: log, Web: fstest.MapFS{"index.html": {}}})
	b := newBrowser(t, h, "192.0.2.1")
	expect(t, b.do("GET", "/api/drive/accounts/1/files", nil), http.StatusUnauthorized, "setup_required")
	b.do("POST", "/api/setup", credentials{Name: "admin", Password: "long enough"})
	var id string
	w := b.do("POST", "/api/drive/logins", map[string]string{"app": "tv"})
	id = strings.Split(w.Body.String(), `"`)[3]
	for !strings.Contains(b.do("GET", "/api/drive/logins/"+id, nil).Body.String(), "done") {
		if t.Context().Err() != nil {
			t.Fatal("没有登录")
		}
	}

	const base = "/api/drive/accounts/1/files"
	body := b.do("GET", base+"?dir=12&offset=200", nil).Body.String()
	if want := `{"files":[{"id":"7","name":"a.mkv","dir":false,"size":200}],"total":300,"path":[{"id":"12","name":"影视"}]}`; strings.TrimSpace(body) != want {
		t.Fatalf("列表 %s", body)
	}
	expect(t, b.do("GET", "/api/drive/accounts/9/files", nil), http.StatusNotFound, "not_found")

	for _, c := range []struct {
		path string
		in   fileChange
		ok   bool
	}{
		{"/folder", fileChange{Parent: "0", Name: "新目录"}, true},
		{"/folder", fileChange{Parent: "0", Name: "a/b"}, false},
		{"/folder", fileChange{Parent: "x", Name: "a"}, false},
		{"/rename", fileChange{IDs: []string{"7"}, Name: "b.mkv"}, true},
		{"/rename", fileChange{IDs: []string{"7", "8"}, Name: "b.mkv"}, false},
		{"/rename", fileChange{IDs: []string{"7"}, Name: " "}, false},
		{"/move", fileChange{IDs: []string{"7", "8"}, Parent: "0"}, true},
		{"/move", fileChange{IDs: []string{"7"}, Parent: "7"}, false},
		{"/delete", fileChange{IDs: []string{"7"}}, true},
		{"/delete", fileChange{IDs: []string{"0"}}, false},
		{"/delete", fileChange{}, false},
	} {
		w := b.do("POST", base+c.path, c.in)
		if c.ok && w.Code != http.StatusNoContent {
			t.Errorf("%s %+v 得到 %d", c.path, c.in, w.Code)
		} else if !c.ok {
			expect(t, w, http.StatusUnprocessableEntity, "invalid_change")
		}
	}
	if want := []string{"mkdir 0 新目录", "rename 7 b.mkv", "move 7,8 0", "delete 7"}; !slices.Equal(changes, want) {
		t.Errorf("改动 %q，应为 %q", changes, want)
	}
}

func (fileClient) Upload(context.Context, string, string, io.Reader) (p115.File, error) {
	return p115.File{}, nil
}
