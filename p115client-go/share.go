package p115

import (
	"context"
	"net/url"
	"strconv"
	"strings"
)

// Share 是别人的分享：链接里的分享码和访问码。
type Share struct {
	Code     string
	Password string
}

// ListShare 列出分享里一个目录的一页。从 RootID 开始。
func (c *Client) ListShare(ctx context.Context, share Share, dir string, offset, limit int) (Page, error) {
	var out struct {
		Data struct {
			Count number `json:"count"`
			List  []struct {
				FID    id     `json:"fid"`
				CID    id     `json:"cid"`
				Name   string `json:"n"`
				Size   number `json:"s"`
				SHA1   string `json:"sha"`
				IsFile number `json:"fc"`
			} `json:"list"`
		} `json:"data"`
	}
	err := c.call(ctx, request{op: "查看分享", url: "https://webapi.115.com/share/snap", query: url.Values{
		"share_code": {share.Code}, "receive_code": {share.Password}, "cid": {dir},
		"offset": {strconv.Itoa(offset)}, "limit": {strconv.Itoa(limit)},
	}}, &out)
	if err != nil {
		return Page{}, err
	}
	page := Page{Total: int(out.Data.Count), Files: make([]File, 0, len(out.Data.List))}
	for _, d := range out.Data.List {
		f := File{ID: string(d.FID), ParentID: dir, Name: d.Name, Size: int64(d.Size), SHA1: d.SHA1, Complete: true}
		if d.IsFile == 0 {
			f.ID, f.Dir = string(d.CID), true
		}
		page.Files = append(page.Files, f)
	}
	return page, nil
}

// ReceiveShare 把分享里的文件或目录转存到自己网盘的 parent 下。
func (c *Client) ReceiveShare(ctx context.Context, share Share, fileIDs []string, parent string) error {
	return c.call(ctx, request{op: "转存", url: "https://webapi.115.com/share/receive", form: url.Values{
		"share_code": {share.Code}, "receive_code": {share.Password}, "file_id": {strings.Join(fileIDs, ",")}, "cid": {parent},
	}}, &struct{}{})
}
