package server

import (
	"log/slog"
	"net/http"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/Alumos/foyer/internal/database/dbtest"
	"github.com/Alumos/foyer/internal/drive"
	"github.com/Alumos/foyer/internal/library"
	"github.com/Alumos/foyer/internal/settings"
	"github.com/Alumos/foyer/internal/tmdb"
)

func TestIdentify(t *testing.T) {
	pool, log := dbtest.Open(t), slog.New(slog.DiscardHandler)
	drives, err := drive.New(t.Context(), pool, log, make([]byte, 32), nil)
	if err != nil {
		t.Fatal(err)
	}
	options, err := settings.New(pool, make([]byte, 32), log)
	if err != nil {
		t.Fatal(err)
	}
	movies := tmdb.New(options.TMDbClient)
	h := New(Options{Pool: pool, Drive: drives, Scans: library.NewScanner(pool, &mediaDrive{}, log), Settings: options, TMDb: movies,
		Identify: library.NewIdentifier(pool, &mediaDrive{}, movies, options, log), Organize: library.NewOrganizer(pool, &mediaDrive{}, log), Log: log, Web: fstest.MapFS{"index.html": {}}})
	b := newBrowser(t, h, "192.0.2.1")
	b.do("POST", "/api/setup", credentials{Name: "admin", Password: "long enough"})

	type body = map[string]any
	provider := body{"name": "服务商", "baseUrl": "https://ai.example.com/v1", "key": "topsecret", "model": "m", "enabled": true}
	for _, c := range []struct {
		method, path string
		in           any
		status       int
		code         string
	}{
		{"POST", "/api/settings/tmdb/check", nil, http.StatusConflict, "tmdb_no_key"},
		{"PUT", "/api/settings/tmdb", body{"key": "a b"}, http.StatusUnprocessableEntity, "invalid_change"},
		{"PUT", "/api/settings/tmdb", body{"key": " topsecret "}, http.StatusNoContent, ""},
		{"PUT", "/api/settings/proxy", body{"url": "x"}, http.StatusUnprocessableEntity, "invalid_url"},
		{"PUT", "/api/settings/proxy", body{"url": "http://u:topsecret@127.0.0.1:9", "tmdb": true}, http.StatusNoContent, ""},
		{"POST", "/api/ai/providers", body{"name": "x", "baseUrl": "https://a"}, http.StatusUnprocessableEntity, "invalid_change"},
		{"POST", "/api/ai/providers", provider, http.StatusNoContent, ""},
		{"PUT", "/api/ai/providers/1", body{"name": "x", "baseUrl": "https://b", "model": "m"}, http.StatusUnprocessableEntity, "need_key"},
		{"PUT", "/api/ai/providers/9", body{"name": "x", "baseUrl": "https://b", "model": "m"}, http.StatusNotFound, "not_found"},
		{"PUT", "/api/ai/order", body{"ids": []int{}}, http.StatusUnprocessableEntity, "invalid_change"},
		{"GET", "/api/tmdb/search?kind=movie", nil, http.StatusUnprocessableEntity, "invalid_change"},
		{"GET", "/api/tmdb/posters/x.svg", nil, http.StatusNotFound, "not_found"},
		{"POST", "/api/pending/match", body{"kind": "movie", "tmdbId": 1}, http.StatusUnprocessableEntity, "invalid_change"},
		{"POST", "/api/pending/match", body{"kind": "series", "tmdbId": 1, "files": []body{{"id": 1}}}, http.StatusUnprocessableEntity, "need_episode"},
		{"PUT", "/api/organize/settings", body{"auto": true}, http.StatusNoContent, ""},
		{"POST", "/api/organize/confirm", body{"ids": []int{}}, http.StatusUnprocessableEntity, "invalid_change"},
		{"POST", "/api/organize/confirm", body{"ids": []int{1}}, http.StatusNoContent, ""},
		{"POST", "/api/organize/undo", body{"ids": []int{1}}, http.StatusConflict, "cannot_undo"},
		{"POST", "/api/organize/match", body{"kind": "movie", "tmdbId": 0}, http.StatusUnprocessableEntity, "invalid_change"},
		{"PUT", "/api/works/9/library", body{"libraryId": 101}, http.StatusNotFound, "not_found"},
		{"POST", "/api/organize/subtitles", []body{{"id": 1, "videoId": 2}}, http.StatusConflict, "pending_changed"},
	} {
		w := b.do(c.method, c.path, c.in)
		if c.code != "" {
			expect(t, w, c.status, c.code)
		} else if w.Code != c.status {
			t.Errorf("%s %s 得到 %d %s", c.method, c.path, w.Code, w.Body)
		}
	}
	for path, want := range map[string]string{
		"/api/settings/tmdb":  `{"saved":true}`,
		"/api/settings/proxy": `{"url":"http://u:xxxxx@127.0.0.1:9","tmdb":true,"ai":false}`,
		"/api/ai/providers":   `[{"id":1,"name":"服务商","baseUrl":"https://ai.example.com/v1","model":"m","enabled":true}]`,
		"/api/pending":        `[]`,

		"/api/organize/settings": `{"auto":true,"readOnly":false}`,
		"/api/organize/plans":    `{"total":0,"ready":[],"items":[]}`,
		"/api/organize/records":  `{"total":0,"items":[]}`,
		"/api/organize/problems": `[]`,
	} {
		if got := strings.TrimSpace(b.do("GET", path, nil).Body.String()); got != want {
			t.Errorf("%s 得到 %s，应为 %s", path, got, want)
		}
	}
}
