package settings

import (
	"bytes"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/Alumos/foyer/internal/ai"
	"github.com/Alumos/foyer/internal/database/dbtest"
)

func TestSettings(t *testing.T) {
	pool, log, ctx := dbtest.Open(t), slog.New(slog.DiscardHandler), t.Context()
	s, err := New(pool, make([]byte, 32), log)
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(err)

	// 环境变量里的代理不起作用，只认设置里的。
	t.Setenv("HTTPS_PROXY", "http://env.invalid:1")
	target, _ := http.NewRequest("GET", "https://api.example.com", nil)
	proxyOf := func(c *http.Client) string {
		proxy := c.Transport.(*http.Transport).Proxy
		if proxy == nil {
			return ""
		}
		u, _ := proxy(target)
		return u.String()
	}
	client, key, err := s.TMDbClient(ctx)
	if err != nil || key != "" || proxyOf(client) != "" {
		t.Fatalf("没有设置时：%q %q %v", key, proxyOf(client), err)
	}

	must(s.SetTMDbKey(ctx, "topsecret"))
	must(s.SetProxy(ctx, Proxy{URL: "socks5://u:topsecret@127.0.0.1:1080", TMDb: true}))
	if client, key, _ = s.TMDbClient(ctx); key != "topsecret" || proxyOf(client) != "socks5://u:topsecret@127.0.0.1:1080" {
		t.Errorf("TMDb：%q %q", key, proxyOf(client))
	}
	if client, _ = s.aiClient(ctx); proxyOf(client) != "" {
		t.Error("AI 没有打开代理")
	}
	shown, _ := s.Proxy(ctx)
	if strings.Contains(shown.URL, "topsecret") {
		t.Errorf("代理密码没有遮住：%s", shown.URL)
	}
	shown.AI = true
	must(s.SetProxy(ctx, shown))
	if client, _ = s.aiClient(ctx); proxyOf(client) != "socks5://u:topsecret@127.0.0.1:1080" {
		t.Errorf("没改地址时丢了密码：%s", proxyOf(client))
	}
	for _, bad := range []string{"127.0.0.1:1080", "ftp://a", "http://"} {
		if err := s.SetProxy(ctx, Proxy{URL: bad}); !errors.Is(err, ErrBadURL) {
			t.Errorf("%s：%v", bad, err)
		}
	}
	must(s.SetProxy(ctx, Proxy{}))

	// 主用出错时换备用；模型返回的内容可能带代码块。
	requests := []string{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests = append(requests, r.Header.Get("Authorization")+" "+r.URL.Path)
		body, _ := io.ReadAll(r.Body)
		switch {
		case strings.HasPrefix(r.URL.Path, "/down"):
			w.WriteHeader(http.StatusInternalServerError)
		case strings.HasSuffix(r.URL.Path, "/models"):
			io.WriteString(w, `{"data":[{"id":"b"},{"id":"a"},{"id":"b"}]}`)
		case bytes.Contains(body, []byte("response_format")):
			w.WriteHeader(http.StatusBadRequest)
		default:
			io.WriteString(w, `{"choices":[{"message":{"content":"<think>{x}</think>`+"```json\\n"+`{\"certain\":true,\"kind\":\"movie\",\"title\":\"某片\",\"year\":2001}`+"\\n```"+`"}}]}`)
		}
	}))
	defer srv.Close()
	if _, err := s.Identify(ctx, []string{"a.mkv"}); !errors.Is(err, ai.ErrNotConfigured) {
		t.Errorf("没有服务商：%v", err)
	}
	must(s.SaveProvider(ctx, Provider{Name: "备用", BaseURL: srv.URL + "/v1/", Model: "m", Enabled: true}, "key2"))
	must(s.SaveProvider(ctx, Provider{Name: "主用", BaseURL: srv.URL + "/down", Model: "m", Enabled: true}, "key1"))
	must(s.SortProviders(ctx, []int64{2, 1}))
	answer, err := s.Identify(ctx, []string{"a.mkv"})
	if err != nil || answer.Title != "某片" || answer.Year != 2001 {
		t.Errorf("识别 %+v，%v", answer, err)
	}
	if want := []string{"Bearer key1 /down/chat/completions", "Bearer key2 /v1/chat/completions", "Bearer key2 /v1/chat/completions"}; !slices.Equal(requests, want) {
		t.Errorf("请求 %q", requests)
	}
	models, err := s.Models(ctx, 1, srv.URL+"/v1", "")
	if err != nil || !slices.Equal(models, []string{"a", "b"}) {
		t.Errorf("模型 %q，%v", models, err)
	}

	// 换了地址不能沿用旧密钥。
	if _, err := s.Models(ctx, 1, "https://other.example.com/v1", ""); !errors.Is(err, ErrNeedKey) {
		t.Errorf("换地址取模型：%v", err)
	}
	if err := s.SaveProvider(ctx, Provider{ID: 1, Name: "x", BaseURL: "https://other.example.com/v1", Model: "m"}, ""); !errors.Is(err, ErrNeedKey) {
		t.Errorf("换地址保存：%v", err)
	}
	must(s.SaveProvider(ctx, Provider{ID: 1, Name: "改名", BaseURL: srv.URL + "/v1", Model: "n"}, ""))
	must(s.RemoveProvider(ctx, 2))
	providers, _ := s.Providers(ctx)
	if len(providers) != 1 || providers[0].Name != "改名" || providers[0].Enabled {
		t.Errorf("服务商 %+v", providers)
	}

	// 库里没有明文；换了密钥文件当作没填。
	var leaked bool
	must(pool.QueryRow(ctx, `SELECT EXISTS (SELECT FROM settings WHERE position('topsecret'::bytea IN value) > 0)
		OR EXISTS (SELECT FROM ai_providers WHERE position('key2'::bytea IN api_key) > 0)`).Scan(&leaked))
	if leaked {
		t.Error("数据库里有明文密钥")
	}
	other, _ := New(pool, bytes.Repeat([]byte{1}, 32), log)
	if key, err := other.TMDbKey(ctx); key != "" || err != nil {
		t.Errorf("换密钥文件后：%q %v", key, err)
	}
}
