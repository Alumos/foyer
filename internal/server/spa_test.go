package server

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/fstest"
)

func TestSPA(t *testing.T) {
	web := fstest.MapFS{
		"index.html":       {Data: []byte("<html>foyer</html>")},
		"assets/app-1a.js": {Data: []byte("console.log(1)")},
		"favicon.svg":      {Data: []byte("<svg/>")},
	}
	h := New(nil, nil, "test", web)

	tests := []struct {
		path, body, cache string
		status            int
	}{
		{"/", "foyer", "no-cache", 200},
		{"/index.html", "foyer", "no-cache", 200},
		{"/system", "foyer", "no-cache", 200},
		{"/assets/app-1a.js", "console.log", "public, max-age=31536000, immutable", 200},
		{"/assets/old-9z.js", "", "", 404},
		{"/favicon.svg", "<svg/>", "", 200},
		{"/api/nope", "not_found", "no-store", 404},
	}
	for _, tt := range tests {
		t.Run(tt.path, func(t *testing.T) {
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, tt.path, nil))
			if rec.Code != tt.status || !strings.Contains(rec.Body.String(), tt.body) {
				t.Fatalf("得到 %d %q", rec.Code, rec.Body.String())
			}
			if got := rec.Header().Get("Cache-Control"); got != tt.cache {
				t.Errorf("Cache-Control = %q，应为 %q", got, tt.cache)
			}
		})
	}
}

func TestSPAWithoutBuild(t *testing.T) {
	rec := httptest.NewRecorder()
	New(nil, nil, "test", fstest.MapFS{}).ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/", nil))
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("得到 %d", rec.Code)
	}
}
