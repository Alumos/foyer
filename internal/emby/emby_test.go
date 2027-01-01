package emby

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Alumos/foyer/internal/auth"
	"github.com/Alumos/foyer/internal/database/dbtest"
	"github.com/Alumos/foyer/internal/library"
	p115 "github.com/Alumos/foyer/p115client-go"
)

type fakeLinks struct{ err error }

func (f *fakeLinks) Link(_ context.Context, account int64, pickCode, userAgent string) (string, error) {
	return fmt.Sprintf("https://cdn.example/%s?ua=%s", pickCode, userAgent), f.err
}

// player 模拟一个播放器：带前缀、带令牌、有固定的 User-Agent。
type player struct {
	t       *testing.T
	handler http.Handler
	token   string
}

func (p *player) do(method, path, body string, headers ...string) *httptest.ResponseRecorder {
	p.t.Helper()
	r := httptest.NewRequest(method, path, strings.NewReader(body))
	r.Header.Set("User-Agent", "SenPlayer/5.0")
	r.Header.Set("Content-Type", "application/json")
	if p.token != "" {
		r.Header.Set("X-Emby-Token", p.token)
	}
	for i := 0; i < len(headers); i += 2 {
		r.Header.Set(headers[i], headers[i+1])
	}
	w := httptest.NewRecorder()
	p.handler.ServeHTTP(w, r)
	return w
}

func (p *player) get(path string, out any) {
	p.t.Helper()
	w := p.do("GET", path, "")
	if w.Code != 200 {
		p.t.Fatalf("GET %s 得到 %d %s", path, w.Code, w.Body)
	}
	if err := json.Unmarshal(w.Body.Bytes(), out); err != nil {
		p.t.Fatalf("GET %s: %v", path, err)
	}
}

func (p *player) status(want int, method, path, body string) {
	p.t.Helper()
	if w := p.do(method, path, body); w.Code != want {
		p.t.Fatalf("%s %s 得到 %d %s，应为 %d", method, path, w.Code, w.Body, want)
	}
}

type itemJSON struct {
	ID, Name, Type string
	RunTimeTicks   int64
	ProductionYear int
	UserData       struct {
		PlaybackPositionTicks int64
		PlayCount             int
		Played                bool
	}
	MediaSources []struct {
		ID, Container, DirectStreamURL          string
		SupportsDirectPlay, SupportsTranscoding bool
	}
}

type itemsJSON struct {
	Items            []itemJSON
	TotalRecordCount int
}

func TestPlayer(t *testing.T) {
	pool := dbtest.Open(t)
	ctx := t.Context()
	accounts, lib, links := auth.New(pool), library.New(pool), &fakeLinks{}
	password := rand.Text()
	web, err := accounts.CreateAdmin(ctx, "Admin", password)
	if err != nil {
		t.Fatal(err)
	}
	var account int64
	if err := pool.QueryRow(ctx, `INSERT INTO drive_accounts (user_id, name, app, credentials, status)
		VALUES ('1', 'x', 'tv', '', 'ok') RETURNING id`).Scan(&account); err != nil {
		t.Fatal(err)
	}
	files := []p115.File{
		{ID: "11", Name: "City.Walk.2023.1080p.mkv", PickCode: "pc1", Size: 1e9, Duration: 100 * time.Minute},
		{ID: "12", Name: "海边的夏天 (2022).mp4", PickCode: "pc2", Size: 2e9, Duration: 90 * time.Minute},
	}
	for _, want := range []int{2, 0} { // 重复添加不产生新条目
		if added, err := lib.Add(ctx, account, files); err != nil || added != want {
			t.Fatalf("添加了 %d 部 %v，应为 %d", added, err, want)
		}
	}

	var logs bytes.Buffer
	log := slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
	site := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte("网页")) })
	p := &player{t: t, handler: New(accounts, lib, links, log, "server-1").Wrap(site)}

	// 登录
	var info struct{ ID string }
	p.get("/emby/System/Info/Public", &info)
	if info.ID != "server-1" {
		t.Fatalf("服务器编号 %q", info.ID)
	}
	p.status(401, "GET", "/emby/Items", "")
	header := `MediaBrowser Client="SenPlayer", Device="%E6%89%8B%E6%9C%BA", DeviceId="d1", Version="5"`
	signIn := func(pw string) *httptest.ResponseRecorder {
		body, _ := json.Marshal(map[string]string{"Username": "admin", "Pw": pw})
		return p.do("POST", "/emby/Users/AuthenticateByName", string(body), "X-Emby-Authorization", header)
	}
	if w := signIn("wrong password"); w.Code != 401 {
		t.Fatalf("错误密码得到 %d", w.Code)
	}
	var session struct {
		AccessToken string
		User        struct{ ID string }
	}
	for range 2 { // 同一设备重复登录只留一个会话
		if err := json.Unmarshal(signIn(password).Body.Bytes(), &session); err != nil || session.AccessToken == "" {
			t.Fatalf("登录失败: %v", err)
		}
	}
	var count int
	var device string
	if err := pool.QueryRow(ctx, `SELECT count(*), max(device_name) FROM sessions WHERE kind = 'emby'`).Scan(&count, &device); err != nil {
		t.Fatal(err)
	}
	if count != 1 || device != "手机" {
		t.Fatalf("有 %d 个会话，设备 %q", count, device)
	}

	// 两种会话不能互用
	p.token = web.Token
	p.status(401, "GET", "/emby/Items", "")
	if _, _, err := accounts.Session(ctx, auth.KindWeb, session.AccessToken); err == nil {
		t.Fatal("Emby 令牌不该能登录网页")
	}
	p.token = session.AccessToken
	me := "/emby/Users/" + session.User.ID

	// 列表
	var list itemsJSON
	p.get(me+"/Views", &list)
	if len(list.Items) != 1 {
		t.Fatalf("媒体库: %+v", list)
	}
	p.get(me+"/Items?ParentId="+list.Items[0].ID+"&SortBy=ProductionYear,SortName&SortOrder=Descending&Limit=1", &list)
	if list.TotalRecordCount != 2 || len(list.Items) != 1 || list.Items[0].Name != "City Walk" || list.Items[0].ProductionYear != 2023 {
		t.Fatalf("列表: %+v", list)
	}
	movie := list.Items[0]
	if movie.RunTimeTicks != int64(100*60*1e7) || movie.Type != "Movie" {
		t.Fatalf("条目: %+v", movie)
	}
	for query, want := range map[string]int{
		"Recursive=true&IncludeItemTypes=Movie": 2, "recursive=true&includeitemtypes=Series": 0,
		"SearchTerm=CITY": 1, "Ids=" + movie.ID: 1, "Ids=abc": 0, "ParentId=999": 0,
		"Recursive=true&Filters=IsFavorite": 0, "Recursive=true&Filters=IsUnplayed": 2,
	} {
		p.get("/emby/Items?"+query, &list)
		if len(list.Items) != want {
			t.Errorf("%s 得到 %d 个，应为 %d", query, len(list.Items), want)
		}
	}
	var latest []itemJSON
	p.get(me+"/Items/Latest?ParentId=1", &latest)
	if len(latest) != 2 {
		t.Fatalf("最新: %+v", latest)
	}

	// 播放：不分大小写，跳转时用播放器自己的 User-Agent
	var playback itemJSON
	p.get("/emby/items/"+movie.ID+"/PLAYBACKINFO", &playback)
	source := playback.MediaSources[0]
	if !source.SupportsDirectPlay || source.SupportsTranscoding || source.Container != "mkv" {
		t.Fatalf("播放信息: %+v", source)
	}
	token := p.token
	p.token = "" // 地址自带令牌
	for _, path := range []string{
		source.DirectStreamURL, "/emby" + source.DirectStreamURL,
		"/emby/Videos/" + movie.ID + "/stream?static=true&API_KEY=" + token,
		"/Items/" + movie.ID + "/Download?api_key=" + token,
	} {
		for _, method := range []string{"GET", "HEAD"} {
			w := p.do(method, path, "")
			if got := w.Header().Get("Location"); w.Code != 302 || got != "https://cdn.example/pc1?ua=SenPlayer/5.0" {
				t.Errorf("%s %s 得到 %d %q", method, path, w.Code, got)
			}
			if got := w.Header().Get("Cache-Control"); got != "private, max-age=60" {
				t.Errorf("跳转的 Cache-Control = %q", got)
			}
		}
	}
	p.status(401, "GET", "/emby/Videos/"+movie.ID+"/stream", "")
	p.token = token
	links.err = p115.ErrBlocked
	if w := p.do("GET", "/emby/Videos/"+movie.ID+"/stream", ""); w.Code != 503 || w.Header().Get("Cache-Control") != "" {
		t.Errorf("换取失败不该被缓存: %d %q", w.Code, w.Header().Get("Cache-Control"))
	}

	// 进度
	report := func(event string, at time.Duration) {
		t.Helper()
		p.status(204, "POST", "/emby/Sessions/Playing"+event, fmt.Sprintf(`{"ItemId":%q,"PositionTicks":%d}`, movie.ID, ticks(at)))
	}
	state := func() itemJSON {
		t.Helper()
		var it itemJSON
		p.get(me+"/Items/"+movie.ID, &it)
		return it
	}
	resumable := func() int {
		t.Helper()
		p.get(me+"/Items/Resume?MediaTypes=Video", &list)
		return len(list.Items)
	}
	report("", 0)
	report("/Progress", 30*time.Minute)
	report("/Stopped", 31*time.Minute)
	if got := state().UserData; got.PlaybackPositionTicks != ticks(31*time.Minute) || got.Played || resumable() != 1 {
		t.Fatalf("中途停止: %+v", got)
	}
	report("/Stopped", 95*time.Minute)
	if got := state().UserData; !got.Played || got.PlayCount != 1 || got.PlaybackPositionTicks != 0 || resumable() != 0 {
		t.Fatalf("看完: %+v", got)
	}
	report("/Stopped", time.Minute)
	if got := state().UserData; got.PlaybackPositionTicks != 0 || !got.Played {
		t.Fatalf("刚开头就停: %+v", got)
	}
	p.status(200, "DELETE", me+"/PlayedItems/"+movie.ID, "")
	if state().UserData.Played {
		t.Fatal("没有标记为未看")
	}
	p.status(404, "POST", "/emby/Sessions/Playing/Stopped", `{"ItemId":"5","PositionTicks":1}`)
	p.status(403, "GET", "/emby/Users/"+strings.Repeat("0", 31)+"9/Items", "")

	// 和网页共存
	for path, want := range map[string]string{"/library": "网页", "/api/session": "网页", "/": "网页"} {
		if w := p.do("GET", path, ""); w.Body.String() != want {
			t.Errorf("%s 没有交给网页: %s", path, w.Body)
		}
	}
	if w := p.do("GET", "/users/me", "", "Accept", "text/html,*/*"); w.Body.String() != "网页" {
		t.Error("浏览器打开的地址应当交给网页")
	}
	p.status(404, "GET", "/emby/Unknown/Thing?api_key="+token, "")
	if !strings.Contains(logs.String(), "/unknown/thing") {
		t.Error("没有记下缺少的接口")
	}
	if strings.Contains(logs.String(), token) || strings.Contains(logs.String(), "cdn.example") {
		t.Error("日志泄露了令牌或直链")
	}

	// 退出后令牌失效
	p.status(204, "POST", "/emby/Sessions/Logout", "")
	p.status(401, "GET", "/emby/Items", "")
}
