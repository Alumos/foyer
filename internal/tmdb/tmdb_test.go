package tmdb

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
)

func serve(t *testing.T, key string, h http.HandlerFunc) *Client {
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	return New(func(context.Context) (*http.Client, string, error) { return srv.Client(), key, nil }).At(srv.URL)
}

func TestWork(t *testing.T) {
	c := serve(t, "short", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/tv/7" || r.URL.Query().Get("api_key") != "short" || r.Header.Get("Authorization") != "" {
			t.Errorf("请求 %s", r.URL)
		}
		io.WriteString(w, `{"id":7,"name":"某剧","original_name":"Show","first_air_date":"2011-04-17","poster_path":"/abc.jpg","original_language":"en",
			"type":"Scripted","genres":[{"id":18}],"origin_country":["US"],"production_countries":[{"iso_3166_1":"GB"}],
			"seasons":[{"season_number":1,"episode_count":10,"air_date":"2011-04-17"},{"season_number":2,"episode_count":3,"air_date":null}],
			"alternative_titles":{"results":[{"title":"别名"}]},"translations":{"translations":[{"data":{"name":"译名"}},{"data":{"name":""}}]}}`)
	})
	got, err := c.Work(t.Context(), KindSeries, 7)
	want := Work{Kind: KindSeries, ID: 7, Title: "某剧", OriginalTitle: "Show", Names: []string{"别名", "译名"}, Year: 2011, Poster: "abc.jpg",
		Genres: []int{18}, Type: "Scripted", Language: "en", Countries: []string{"US"}, Seasons: []Season{{1, 10, 2011}, {2, 3, 0}}}
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Errorf("得到 %+v，%v", got, err)
	}
}

func TestErrors(t *testing.T) {
	status := 0
	c := serve(t, "a.b.topsecret", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer a.b.topsecret" || strings.Contains(r.URL.String(), "topsecret") {
			t.Error("长密钥应放在请求头")
		}
		w.WriteHeader(status)
	})
	for code, want := range map[int]error{401: ErrUnauthorized, 404: ErrNotFound, 429: ErrUnavailable, 500: ErrUnavailable, 302: ErrUnavailable} {
		if status = code; !errors.Is(c.Check(t.Context()), want) {
			t.Errorf("HTTP %d 应为 %v", code, want)
		}
	}
	if err := serve(t, "", nil).Check(t.Context()); !errors.Is(err, ErrNoKey) {
		t.Errorf("没有密钥：%v", err)
	}
	// 连不上时，错误里不能有密钥。
	broken := New(func(context.Context) (*http.Client, string, error) {
		return &http.Client{Transport: roundTrip(func(*http.Request) (*http.Response, error) { return nil, errors.New("断网") })}, "topsecret", nil
	})
	if err := broken.Check(t.Context()); !errors.Is(err, ErrUnavailable) || strings.Contains(err.Error(), "topsecret") {
		t.Errorf("连不上：%v", err)
	}
	if _, _, err := broken.Poster(t.Context(), "../x.jpg"); !errors.Is(err, ErrNotFound) {
		t.Errorf("海报地址没有检查：%v", err)
	}
}

type roundTrip func(*http.Request) (*http.Response, error)

func (f roundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }
