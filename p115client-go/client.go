// Package p115 访问 115 网盘接口，只实现 Foyer 用得到的部分。
//
// 接口行为参考 ChenyangGao/p115client 和 SheltonZhu/115driver。
// 这里不限速也不重试，由调用方统一决定。
package p115

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

const (
	defaultUserAgent = "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/140.0.0.0 Safari/537.36"
	maxResponse      = 32 << 20
)

// Credentials 是登录后的 Cookie，等同于账号密码，不能写进日志。
type Credentials struct {
	UID  string `json:"UID"`
	CID  string `json:"CID"`
	SEID string `json:"SEID"`
	KID  string `json:"KID,omitempty"`
}

func (Credentials) String() string   { return "[115 凭据]" }
func (Credentials) GoString() string { return "[115 凭据]" }

func (c Credentials) cookie() string {
	s := "UID=" + c.UID + "; CID=" + c.CID + "; SEID=" + c.SEID
	if c.KID != "" {
		s += "; KID=" + c.KID
	}
	return s
}

// Client 可以并发使用。
type Client struct {
	http *http.Client
	cred Credentials
}

// direct 始终直连。Go 的默认连接会读环境变量里的代理，凭据不应该经过它。
var direct = func() *http.Transport {
	t := http.DefaultTransport.(*http.Transport).Clone()
	t.Proxy = nil
	return t
}()

// New 的 transport 为 nil 时直连 115，不使用任何代理。扫码登录之前 cred 留空。
func New(transport http.RoundTripper, cred Credentials) *Client {
	if transport == nil {
		transport = direct
	}
	return &Client{cred: cred, http: &http.Client{
		Transport: transport,
		// 扫码状态是长轮询，约 30 秒返回。
		Timeout: 75 * time.Second,
		// 凭据不跟着跳转到别的地址。
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}}
}

type request struct {
	op        string
	url       string
	query     url.Values
	form      url.Values // 不为空时用 POST
	userAgent *string    // 为空时用浏览器的

	body        io.Reader // 不为空时用 POST，代替 form
	contentType string
	anonymous   bool // 不带凭据，用于 115 以外的地址
}

func (c *Client) send(ctx context.Context, r request) ([]byte, error) {
	method, body := http.MethodGet, io.Reader(nil)
	if r.form != nil {
		method, body = http.MethodPost, strings.NewReader(r.form.Encode())
		r.contentType = "application/x-www-form-urlencoded"
	} else if r.body != nil {
		method, body = http.MethodPost, r.body
	}
	target := r.url
	if r.query != nil {
		target += "?" + r.query.Encode()
	}
	req, err := http.NewRequestWithContext(ctx, method, target, body)
	if err != nil {
		return nil, err
	}
	if r.contentType != "" {
		req.Header.Set("Content-Type", r.contentType)
	}
	// 设为空字符串时 Go 不发送这个头，正好对应播放器没有 User-Agent 的情况。
	req.Header.Set("User-Agent", defaultUserAgent)
	if r.userAgent != nil {
		req.Header.Set("User-Agent", *r.userAgent)
	}
	if !r.anonymous && c.cred != (Credentials{}) {
		req.Header.Set("Cookie", c.cred.cookie())
	}
	res, err := c.http.Do(req)
	if err != nil {
		// url.Error 带完整地址，里面可能有扫码签名。
		var ue *url.Error
		if errors.As(err, &ue) {
			err = ue.Err
		}
		return nil, fmt.Errorf("115 %s: %w", r.op, err)
	}
	defer res.Body.Close()
	data, err := io.ReadAll(io.LimitReader(res.Body, maxResponse))
	if err != nil {
		return nil, fmt.Errorf("115 %s: %w", r.op, err)
	}
	if res.StatusCode != http.StatusOK {
		return nil, newError(r.op, res.StatusCode, 0, http.StatusText(res.StatusCode))
	}
	return data, nil
}

// call 检查通用的状态字段，并把整个响应解析到 out。
func (c *Client) call(ctx context.Context, r request, out any) error {
	data, err := c.send(ctx, r)
	if err != nil {
		return err
	}
	return decode(r.op, data, out)
}

func decode(op string, data []byte, out any) error {
	var head struct {
		State   flag   `json:"state"`
		Errno   number `json:"errno"`
		ErrNo   number `json:"errNo"`
		Code    number `json:"code"`
		Error   any    `json:"error"`
		Msg     any    `json:"msg"`
		Message any    `json:"message"`
	}
	if err := json.Unmarshal(data, &head); err != nil {
		return newError(op, http.StatusOK, 0, "返回的内容无法识别")
	}
	if !head.State {
		code, message := 0, ""
		for _, n := range []number{head.Errno, head.ErrNo, head.Code} {
			if code == 0 {
				code = int(n)
			}
		}
		for _, v := range []any{head.Error, head.Msg, head.Message} {
			if s, ok := v.(string); ok && message == "" {
				message = s
			}
		}
		return newError(op, http.StatusOK, code, message)
	}
	if err := json.Unmarshal(data, out); err != nil {
		return fmt.Errorf("115 %s: 解析响应: %w", op, err)
	}
	return nil
}

// object 兼容 115 用 []、false 或空字符串表示“没有”的对象。
type object[T any] struct{ V T }

func (o *object[T]) UnmarshalJSON(b []byte) error {
	if len(b) == 0 || b[0] != '{' {
		return nil
	}
	return json.Unmarshal(b, &o.V)
}

// flag 兼容 true、1 和 "1"。
type flag bool

func (f *flag) UnmarshalJSON(b []byte) error {
	s := string(bytes.Trim(b, `"`))
	*f = s == "true" || s == "1"
	return nil
}

// number 兼容数字、带引号的数字和小数。无法识别的当作 0。
type number int64

func (n *number) UnmarshalJSON(b []byte) error {
	s := string(bytes.Trim(b, `"`))
	if i, err := strconv.ParseInt(s, 10, 64); err == nil {
		*n = number(i)
	} else if f, err := strconv.ParseFloat(s, 64); err == nil {
		*n = number(f)
	}
	return nil
}

// id 保留原样的文本：115 的 ID 有 19 位，有时带引号，有时不带。
type id string

func (i *id) UnmarshalJSON(b []byte) error {
	if s := string(bytes.Trim(b, `"`)); s != "null" {
		*i = id(s)
	}
	return nil
}
