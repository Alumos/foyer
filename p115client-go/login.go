package p115

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"slices"
	"strconv"
)

// Apps 是可以登录的客户端。同一种客户端只能有一个在线，新登录会挤掉旧的。
var Apps = []string{"wechatmini", "alipaymini", "tv", "qandroid", "android", "ios", "web"}

// QRCode 是一次扫码登录。
type QRCode struct {
	UID  string
	Time int64
	Sign string
}

type QRStatus int

const (
	QRWaiting  QRStatus = 0
	QRScanned  QRStatus = 1
	QRAllowed  QRStatus = 2
	QRExpired  QRStatus = -1
	QRCanceled QRStatus = -2
)

// Login 是扫码登录的结果。
type Login struct {
	UserID      string
	UserName    string
	Credentials Credentials
}

func (c *Client) NewQRCode(ctx context.Context) (QRCode, error) {
	var out struct {
		Data struct {
			UID  string `json:"uid"`
			Time number `json:"time"`
			Sign string `json:"sign"`
		} `json:"data"`
	}
	err := c.call(ctx, request{op: "取二维码", url: "https://qrcodeapi.115.com/api/1.0/web/1.0/token"}, &out)
	if err == nil && out.Data.UID == "" {
		err = errors.New("115 取二维码: 响应里没有二维码")
	}
	return QRCode{UID: out.Data.UID, Time: int64(out.Data.Time), Sign: out.Data.Sign}, err
}

// QRImage 返回二维码的 PNG 图片。
func (c *Client) QRImage(ctx context.Context, qr QRCode) ([]byte, error) {
	return c.send(ctx, request{op: "取二维码图片", url: "https://qrcodeapi.115.com/api/1.0/mac/1.0/qrcode",
		query: url.Values{"uid": {qr.UID}}})
}

// QRStatus 是长轮询，状态不变时约 30 秒才返回。
func (c *Client) QRStatus(ctx context.Context, qr QRCode) (QRStatus, error) {
	var out struct {
		Data object[struct {
			Status number `json:"status"`
		}] `json:"data"`
	}
	err := c.call(ctx, request{op: "查扫码状态", url: "https://qrcodeapi.115.com/get/status/", query: url.Values{
		"uid": {qr.UID}, "time": {strconv.FormatInt(qr.Time, 10)}, "sign": {qr.Sign},
	}}, &out)
	if errors.Is(err, ErrQRExpired) {
		return QRExpired, nil
	}
	return QRStatus(out.Data.V.Status), err
}

// Login 在状态变为 QRAllowed 之后调用一次，换取凭据。
func (c *Client) Login(ctx context.Context, qr QRCode, app string) (Login, error) {
	if !slices.Contains(Apps, app) {
		return Login{}, errors.New("115 登录: 不支持的客户端")
	}
	var out struct {
		Data struct {
			UserID   id          `json:"user_id"`
			UserName string      `json:"user_name"`
			Cookie   Credentials `json:"cookie"`
		} `json:"data"`
	}
	err := c.call(ctx, request{op: "登录", url: "https://passportapi.115.com/app/1.0/" + app + "/1.0/login/qrcode",
		form: url.Values{"account": {qr.UID}, "app": {app}}}, &out)
	if err != nil {
		return Login{}, err
	}
	d := out.Data
	if d.UserID == "" || d.Cookie.UID == "" || d.Cookie.SEID == "" {
		return Login{}, errors.New("115 登录: 响应里没有凭据")
	}
	return Login{UserID: string(d.UserID), UserName: d.UserName, Credentials: d.Cookie}, nil
}

// LoggedIn 报告凭据是否仍然有效。
func (c *Client) LoggedIn(ctx context.Context) (bool, error) {
	const op = "检查登录状态"
	data, err := c.send(ctx, request{op: op, url: "https://my.115.com/",
		query: url.Values{"ct": {"guide"}, "ac": {"status"}}})
	// 凭据无效时会跳转到登录页。
	if e, ok := errors.AsType[*Error](err); ok && e.Status == http.StatusFound {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	// 这里的 state 就是登录状态，false 不代表请求失败。
	var out struct {
		State *flag `json:"state"`
	}
	if json.Unmarshal(data, &out) != nil || out.State == nil {
		return false, newError(op, 200, 0, "返回的内容无法识别")
	}
	return bool(*out.State), nil
}

// Space 是网盘空间，单位字节。
type Space struct{ Total, Used int64 }

func (c *Client) Space(ctx context.Context) (Space, error) {
	type size struct {
		Size number `json:"size"`
	}
	var out struct {
		Data struct {
			Info struct {
				Total size `json:"all_total"`
				Used  size `json:"all_use"`
			} `json:"space_info"`
		} `json:"data"`
	}
	err := c.call(ctx, request{op: "读取空间", url: "https://webapi.115.com/files/index_info",
		query: url.Values{"count_space_nums": {"0"}}}, &out)
	info := out.Data.Info
	return Space{Total: int64(info.Total.Size), Used: int64(info.Used.Size)}, err
}
