package p115

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/rsa"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"
)

var testCred = Credentials{UID: "u_secret", CID: "c_secret", SEID: "s_secret", KID: "k_secret"}

type roundTrip func(*http.Request) (*http.Response, error)

func (f roundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

// fake 用处理函数代替 115。
func fake(h http.HandlerFunc) *Client {
	return New(roundTrip(func(r *http.Request) (*http.Response, error) {
		w := httptest.NewRecorder()
		h(w, r)
		return w.Result(), nil
	}), testCred)
}

func reply(status int, body string) *Client {
	return fake(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(status)
		io.WriteString(w, body)
	})
}

// m115Server 换上测试密钥，模拟服务端的解密和加密。
type m115Server struct{ key *rsa.PrivateKey }

func newM115Server(t *testing.T) m115Server {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 1024)
	if err != nil {
		t.Fatal(err)
	}
	old := m115Modulus
	m115Modulus = key.N
	t.Cleanup(func() { m115Modulus = old })
	return m115Server{key}
}

func (s m115Server) exp(block []byte) []byte {
	n := new(big.Int).SetBytes(block)
	return n.Exp(n, s.key.D, s.key.N).FillBytes(make([]byte, 128))
}

func (s m115Server) open(t *testing.T, text string) (m115Key, []byte) {
	t.Helper()
	data, err := base64.StdEncoding.DecodeString(text)
	if err != nil {
		t.Fatal(err)
	}
	var buf []byte
	for chunk := range slices.Chunk(data, 128) {
		block := s.exp(chunk)
		if block[0] != 0 || block[1] != 2 {
			t.Fatalf("填充不对: % x", block[:2])
		}
		buf = append(buf, block[2+bytes.IndexByte(block[2:], 0)+1:]...)
	}
	key, body := m115Key(buf[:16]), buf[16:]
	xorBytes(body, clientKey)
	slices.Reverse(body)
	xorBytes(body, deriveKey(key[:], 4))
	return key, body
}

func (s m115Server) seal(key m115Key, plain []byte) string {
	seed := newM115Key()
	body := bytes.Clone(plain)
	xorBytes(body, deriveKey(key[:], 4))
	slices.Reverse(body)
	xorBytes(body, deriveKey(seed[:], 12))
	var out []byte
	for chunk := range slices.Chunk(append(seed[:], body...), 117) {
		block := bytes.Repeat([]byte{0xff}, 128)
		block[0], block[1], block[127-len(chunk)] = 0, 1, 0
		copy(block[128-len(chunk):], chunk)
		out = append(out, s.exp(block)...)
	}
	return base64.StdEncoding.EncodeToString(out)
}

func TestM115(t *testing.T) {
	s := newM115Server(t)
	for _, size := range []int{1, 2, 3, 4, 100, 101, 102, 500} {
		plain := make([]byte, size)
		rand.Read(plain)
		key := newM115Key()
		gotKey, got := s.open(t, key.encode(plain))
		if gotKey != key || !bytes.Equal(got, plain) {
			t.Errorf("长度 %d: 服务端解出的内容不一致", size)
		}
		if got, err := key.decode(s.seal(key, plain)); err != nil || !bytes.Equal(got, plain) {
			t.Errorf("长度 %d: 客户端解出的内容不一致: %v", size, err)
		}
	}
	for _, bad := range []string{"", "!", "AAAA", base64.StdEncoding.EncodeToString(make([]byte, 128))} {
		if _, err := newM115Key().decode(bad); err == nil {
			t.Errorf("%q 应该报错", bad)
		}
	}
}

func TestLink(t *testing.T) {
	s := newM115Server(t)
	link := func(ua, answer string) (Link, error) {
		return fake(func(w http.ResponseWriter, r *http.Request) {
			if got := r.Header["User-Agent"]; len(got) != 1 || got[0] != ua {
				t.Errorf("User-Agent = %q，应为 %q", got, ua)
			}
			key, body := s.open(t, r.FormValue("data"))
			if string(body) != `{"pickcode":"pc1"}` {
				t.Errorf("请求内容 = %s", body)
			}
			fmt.Fprintf(w, `{"state":true,"data":%q}`, s.seal(key, []byte(answer)))
		}).Link(t.Context(), "pc1", ua)
	}

	got, err := link("SenPlayer/1", `{"9":{"file_size":"5","url":{"url":"https://cdn.example/a.mkv?t=1800000000&f=1"}}}`)
	if err != nil || got.URL != "https://cdn.example/a.mkv?t=1800000000&f=1" || got.Expires.Unix() != 1800000000 {
		t.Errorf("得到 %+v, %v", got, err)
	}
	if _, err := link("", `{"9":{"url":{"url":"https://cdn.example/a.mkv"}}}`); err != nil {
		t.Errorf("空 User-Agent: %v", err)
	}
	if _, err := link("x", `{"9":{"url":{"url":"https://cdn.example/a.mkv?f=3"}}}`); err == nil {
		t.Error("需要 Cookie 的地址应该报错")
	}
	for _, answer := range []string{`{"9":{"url":false}}`, `[]`, `{}`} {
		if _, err := link("x", answer); !errors.Is(err, ErrNotFound) {
			t.Errorf("%s: 得到 %v", answer, err)
		}
	}
	if _, err := reply(200, `{"state":true,"data":[]}`).Link(t.Context(), "pc1", ""); !errors.Is(err, ErrNotFound) {
		t.Errorf("没有数据: 得到 %v", err)
	}
}

func TestLinks(t *testing.T) {
	s := newM115Server(t)
	got, err := fake(func(w http.ResponseWriter, r *http.Request) {
		key, body := s.open(t, r.FormValue("data"))
		if string(body) != `{"pickcode":"pc1,pc2,pc3"}` {
			t.Errorf("请求内容 = %s", body)
		}
		fmt.Fprintf(w, `{"state":true,"data":%q}`, s.seal(key, []byte(`{"9":{"pick_code":"pc2","url":{"url":"https://cdn.example/b"}},
			"8":{"pick_code":"pc1","url":{"url":"https://cdn.example/a"}},"7":{"pick_code":"pc3","url":false}}`)))
	}).Links(t.Context(), []string{"pc1", "pc2", "pc3"}, "Foyer")
	if err != nil || len(got) != 2 || got["pc1"].URL != "https://cdn.example/a" || got["pc2"].URL != "https://cdn.example/b" {
		t.Errorf("得到 %+v, %v", got, err)
	}
}

func TestShare(t *testing.T) {
	share := Share{Code: "sw1", Password: "ab12"}
	page, err := fake(func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		if r.URL.Path != "/share/snap" || q.Get("share_code") != "sw1" || q.Get("receive_code") != "ab12" || q.Get("cid") != "0" {
			t.Errorf("请求 %s", r.URL)
		}
		io.WriteString(w, `{"state":true,"data":{"count":2,"list":[{"cid":"5","n":"文件夹","fc":0},{"fid":"6","cid":"0","n":"a.iso","s":"10","sha":"X","fc":1}]}}`)
	}).ListShare(t.Context(), share, RootID, 0, 10)
	if err != nil || page.Total != 2 || len(page.Files) != 2 || !page.Files[0].Dir || page.Files[0].ID != "5" ||
		page.Files[1].Dir || page.Files[1].ID != "6" || page.Files[1].Size != 10 || page.Files[1].SHA1 != "X" {
		t.Errorf("得到 %+v, %v", page, err)
	}
	err = fake(func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		if want := (url.Values{"share_code": {"sw1"}, "receive_code": {"ab12"}, "file_id": {"5,6"}, "cid": {"99"}}); r.URL.Path != "/share/receive" || r.PostForm.Encode() != want.Encode() {
			t.Errorf("请求 %s %v", r.URL.Path, r.PostForm)
		}
		io.WriteString(w, `{"state":true}`)
	}).ReceiveShare(t.Context(), share, []string{"5", "6"}, "99")
	if err != nil {
		t.Error(err)
	}
}

func TestErrors(t *testing.T) {
	for _, c := range []struct {
		status int
		body   string
		want   error
	}{
		{200, `{"state":false,"errno":99,"error":"请重新登录"}`, ErrLoginRequired},
		{200, `{"state":false,"errNo":"990001","error":"登陆超时"}`, ErrLoginRequired},
		{200, `{"state":0,"code":40101032,"message":"请重新登录"}`, ErrLoginRequired},
		{200, `{"state":false,"errno":911,"error":"请验证账号"}`, ErrBlocked},
		{405, `<html>blocked</html>`, ErrBlocked},
		{429, ``, ErrBlocked},
		{200, `{"state":false,"errno":990003,"error":"操作失败"}`, nil},
		{200, `<html></html>`, nil},
		{502, ``, nil},
	} {
		_, err := reply(c.status, c.body).List(t.Context(), RootID, 0, 10)
		if err == nil {
			t.Errorf("%d %s: 应该报错", c.status, c.body)
		}
		for _, kind := range []error{ErrLoginRequired, ErrBlocked, ErrNotFound} {
			if errors.Is(err, kind) != (kind == c.want) {
				t.Errorf("%d %s: 得到 %v", c.status, c.body, err)
			}
		}
	}
}

func TestList(t *testing.T) {
	const body = `{"state":true,"cid":%s,"count":"4","path":[{"cid":0,"name":"根目录"},{"cid":"12","name":"影视"}],"data":[
		{"cid":3012345678901234567,"pid":"12","n":"剧集","pc":"d1","t":"1800000000"},
		{"fid":"3012345678901234568","cid":12,"n":"a.mkv","s":"73014444032","sha":"AB","pc":"p1","play_long":5400.5,"t":"2027-01-15 16:00","sta":1},
		{"fid":"3","cid":12,"n":"b.mkv","sha":"CD","sta":"0"},{"fid":"4","cid":12,"n":"c.mkv","sha":"","sta":1}]}`
	page, err := reply(200, fmt.Sprintf(body, `"12"`)).List(t.Context(), "12", 0, 50)
	if err != nil {
		t.Fatal(err)
	}
	want := []File{
		{ID: "3012345678901234567", ParentID: "12", Name: "剧集", Dir: true, Complete: true, PickCode: "d1", Modified: time.Unix(1800000000, 0)},
		{ID: "3012345678901234568", ParentID: "12", Name: "a.mkv", Size: 73014444032, SHA1: "AB", PickCode: "p1", Duration: 90 * time.Minute,
			Complete: true, Modified: time.Unix(1800000000, 0)},
		// 状态不是 1，或者没有 SHA1，都是还没传完。
		{ID: "3", ParentID: "12", Name: "b.mkv", SHA1: "CD"},
		{ID: "4", ParentID: "12", Name: "c.mkv"},
	}
	// 时区写法不同，统一后再比较。
	for i := range page.Files {
		if !page.Files[i].Modified.IsZero() {
			page.Files[i].Modified = page.Files[i].Modified.Local()
		}
	}
	if !slices.Equal(page.Files, want) || page.Total != 4 || len(page.Path) != 2 || page.Path[1] != (Folder{"12", "影视"}) {
		t.Errorf("得到 %+v", page)
	}
	// 目录不存在时 115 返回根目录，不能当成这个目录的内容。
	if _, err := reply(200, fmt.Sprintf(body, `0`)).List(t.Context(), "12", 0, 50); !errors.Is(err, ErrNotFound) {
		t.Errorf("目录不存在: 得到 %v", err)
	}
}

func TestManage(t *testing.T) {
	var path string
	var form url.Values
	c := fake(func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		path, form = r.URL.Path, r.PostForm
		io.WriteString(w, `{"state":true,"errno":"","cid":"99"}`)
	})
	check := func(err error, wantPath string, want url.Values) {
		t.Helper()
		if err != nil || path != wantPath || form.Encode() != want.Encode() {
			t.Errorf("%v %s %v，应为 %s %v", err, path, form, wantPath, want)
		}
	}
	created, err := c.Mkdir(t.Context(), "0", "影视")
	check(err, "/files/add", url.Values{"pid": {"0"}, "cname": {"影视"}})
	if created != "99" {
		t.Errorf("新目录 %q", created)
	}
	check(c.Rename(t.Context(), "5", "a.mkv"), "/files/batch_rename", url.Values{"files_new_name[5]": {"a.mkv"}})
	// 不写明同名策略时，115 会直接覆盖文件。
	check(c.Move(t.Context(), []string{"5", "6"}, "99"), "/files/move", url.Values{"pid": {"99"}, "fid[0]": {"5"}, "fid[1]": {"6"},
		"conflict_policy": {`{"5":{"action":"keep_both"},"6":{"action":"keep_both"}}`}})
	check(c.Delete(t.Context(), []string{"5"}), "/rb/delete", url.Values{"fid[0]": {"5"}})
	if err := reply(200, `{"state":false,"errno":990009}`).Delete(t.Context(), []string{"5"}); !errors.Is(err, ErrBusy) {
		t.Errorf("繁忙: %v", err)
	}
}

func TestUpload(t *testing.T) {
	ticket := `{"host":"http://x.oss-cn-shenzhen.aliyuncs.com","object":"o1","policy":"p1","accessid":"a1","callback":"c1","signature":"s1"}`
	c := New(roundTrip(func(r *http.Request) (*http.Response, error) {
		answer := ticket
		if r.URL.Host == "uplb.115.com" {
			if r.FormValue("filename") != "测试.srt" || r.FormValue("target") != "U_1_99" || r.Header.Get("Cookie") == "" {
				t.Errorf("申请上传 %v", r.Form)
			}
		} else {
			if r.URL.String() != "https://x.oss-cn-shenzhen.aliyuncs.com/" || r.Header.Get("Cookie") != "" {
				t.Errorf("凭据发给了 %s", r.URL.Host)
			}
			file, _, err := r.FormFile("file")
			if err != nil {
				t.Fatal(err)
			}
			data, _ := io.ReadAll(file)
			if string(data) != "内容" || r.FormValue("key") != "o1" || r.FormValue("signature") != "s1" {
				t.Errorf("上传了 %q %v", data, r.Form)
			}
			answer = `{"state":true,"data":{"file_id":"7","cid":"99","file_name":"测试.srt","file_size":"6","sha1":"AB","pick_code":"p"}}`
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(answer))}, nil
	}), testCred)
	got, err := c.Upload(t.Context(), "99", "测试.srt", strings.NewReader("内容"))
	if want := (File{ID: "7", ParentID: "99", Name: "测试.srt", Size: 6, SHA1: "AB", PickCode: "p", Complete: true}); err != nil || got != want {
		t.Errorf("得到 %+v，%v", got, err)
	}
	ticket = `{"host":"http://evil.example","object":"o1"}`
	if _, err := c.Upload(t.Context(), "99", "测试.srt", strings.NewReader("内容")); err == nil {
		t.Error("不认识的存储地址应该报错")
	}
	ticket = `{"state":false,"errno":99}`
	if _, err := c.Upload(t.Context(), "99", "测试.srt", strings.NewReader("内容")); !errors.Is(err, ErrLoginRequired) {
		t.Errorf("登录失效：%v", err)
	}
}

func TestLogin(t *testing.T) {
	c := fake(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasSuffix(r.URL.Path, "/token"):
			io.WriteString(w, `{"state":1,"data":{"uid":"q1","time":1800000000,"sign":"s1"}}`)
		case r.URL.Path == "/get/status/":
			if r.URL.RawQuery != "sign=s1&time=1800000000&uid=q1" {
				t.Errorf("查询参数 = %s", r.URL.RawQuery)
			}
			io.WriteString(w, `{"state":1,"data":{"status":2}}`)
		case r.URL.Path == "/app/1.0/tv/1.0/login/qrcode":
			if r.FormValue("account") != "q1" {
				t.Errorf("account = %q", r.FormValue("account"))
			}
			io.WriteString(w, `{"state":1,"data":{"user_id":123,"user_name":"n","cookie":{"UID":"a","CID":"b","SEID":"c","KID":"d"}}}`)
		default:
			t.Errorf("意外的请求 %s", r.URL.Path)
		}
	})
	qr, err := c.NewQRCode(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if status, err := c.QRStatus(t.Context(), qr); err != nil || status != QRAllowed {
		t.Fatalf("状态 %v, %v", status, err)
	}
	got, err := c.Login(t.Context(), qr, "tv")
	if err != nil || got != (Login{"123", "n", Credentials{"a", "b", "c", "d"}}) {
		t.Errorf("得到 %+v, %v", got, err)
	}
	if _, err := c.Login(t.Context(), qr, "../x"); err == nil {
		t.Error("不认识的客户端应该报错")
	}
	// 长轮询超时返回空数组，过期返回错误码。
	if status, err := reply(200, `{"state":1,"data":[]}`).QRStatus(t.Context(), qr); err != nil || status != QRWaiting {
		t.Errorf("等待中: %v, %v", status, err)
	}
	if status, err := reply(200, `{"state":0,"code":40199002}`).QRStatus(t.Context(), qr); err != nil || status != QRExpired {
		t.Errorf("过期: %v, %v", status, err)
	}
}

func TestLoggedInAndSpace(t *testing.T) {
	for body, want := range map[string]bool{`{"state":true}`: true, `{"state":false}`: false} {
		if got, err := reply(200, body).LoggedIn(t.Context()); err != nil || got != want {
			t.Errorf("%s: %v, %v", body, got, err)
		}
	}
	if got, err := reply(302, ``).LoggedIn(t.Context()); err != nil || got {
		t.Errorf("跳转到登录页: %v, %v", got, err)
	}
	for _, body := range []string{`{}`, `<html>`} {
		if _, err := reply(200, body).LoggedIn(t.Context()); err == nil {
			t.Errorf("%s: 认不出的响应不能当作已退出", body)
		}
	}
	got, err := reply(200, `{"state":true,"data":{"space_info":{"all_total":{"size":1.0e15},"all_use":{"size":"42"}}}}`).Space(t.Context())
	if err != nil || got != (Space{1e15, 42}) {
		t.Errorf("得到 %+v, %v", got, err)
	}
}

func TestNoSecretsInErrors(t *testing.T) {
	c := New(roundTrip(func(r *http.Request) (*http.Response, error) {
		if !strings.Contains(r.Header.Get("Cookie"), "SEID=s_secret") {
			t.Error("没有带上凭据")
		}
		return nil, context.DeadlineExceeded
	}), testCred)
	_, err := c.QRStatus(t.Context(), QRCode{UID: "q", Sign: "sign_secret"})
	text := fmt.Sprintf("%v %+v %#v %v", err, testCred, testCred, Login{Credentials: testCred})
	if !errors.Is(err, context.DeadlineExceeded) || strings.Contains(text, "secret") {
		t.Errorf("泄露了凭据: %s", text)
	}
}

// 115 始终直连，环境变量里有代理也不用。
func TestDirect(t *testing.T) {
	c := New(nil, testCred)
	if transport, ok := c.http.Transport.(*http.Transport); !ok || transport.Proxy != nil {
		t.Fatal("默认连接不能使用代理")
	}
}
