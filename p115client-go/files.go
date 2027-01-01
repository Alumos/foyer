package p115

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"strconv"
	"time"
)

// RootID 是根目录。
const RootID = "0"

// MaxPageSize 是 115 目前允许的最大分页。
const MaxPageSize = 1150

type File struct {
	ID       string
	ParentID string
	Name     string
	Dir      bool
	Size     int64
	SHA1     string
	PickCode string
	// Duration 只有 115 识别出的视频才有。
	Duration time.Duration
}

type Folder struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

type Page struct {
	Files []File
	Total int
	// Path 从根目录到当前目录。
	Path []Folder
}

// List 列出目录的一页，目录在前，按名称排序。
func (c *Client) List(ctx context.Context, dir string, offset, limit int) (Page, error) {
	const op = "列目录"
	var out struct {
		CID   id     `json:"cid"`
		Count number `json:"count"`
		Path  []struct {
			CID  id     `json:"cid"`
			Name string `json:"name"`
		} `json:"path"`
		Data []struct {
			FID      id     `json:"fid"`
			CID      id     `json:"cid"`
			PID      id     `json:"pid"`
			Name     string `json:"n"`
			Size     number `json:"s"`
			SHA1     string `json:"sha"`
			PickCode string `json:"pc"`
			Seconds  number `json:"play_long"`
		} `json:"data"`
	}
	err := c.call(ctx, request{op: op, url: "https://webapi.115.com/files", query: url.Values{
		"aid": {"1"}, "cid": {dir}, "offset": {strconv.Itoa(offset)}, "limit": {strconv.Itoa(min(limit, MaxPageSize))},
		"show_dir": {"1"}, "o": {"file_name"}, "asc": {"1"}, "fc_mix": {"0"}, "custom_order": {"1"},
		"record_open_time": {"0"}, "format": {"json"},
	}}, &out)
	if err != nil {
		return Page{}, err
	}
	// 目录不存在时 115 会改为返回根目录。
	if string(out.CID) != dir {
		return Page{}, &Error{Op: op, Status: 200, Message: "目录不存在", kind: ErrNotFound}
	}
	page := Page{Total: int(out.Count), Files: make([]File, 0, len(out.Data))}
	for _, p := range out.Path {
		page.Path = append(page.Path, Folder{ID: string(p.CID), Name: p.Name})
	}
	for _, d := range out.Data {
		f := File{Name: d.Name, PickCode: d.PickCode}
		if d.FID == "" {
			f.ID, f.ParentID, f.Dir = string(d.CID), string(d.PID), true
		} else {
			f.ID, f.ParentID = string(d.FID), string(d.CID)
			f.Size, f.SHA1 = int64(d.Size), d.SHA1
			f.Duration = time.Duration(d.Seconds) * time.Second
		}
		page.Files = append(page.Files, f)
	}
	return page, nil
}

// Link 是一个临时直链，只能用换取时的 User-Agent 访问。
type Link struct {
	URL     string
	Expires time.Time // 零值表示地址里没有写明
}

// Link 换取直链。userAgent 必须是最终下载者的，可以为空。
func (c *Client) Link(ctx context.Context, pickCode, userAgent string) (Link, error) {
	const op = "换取直链"
	payload, err := json.Marshal(map[string]string{"pickcode": pickCode})
	if err != nil {
		return Link{}, err
	}
	key := newM115Key()
	var out struct {
		Data json.RawMessage `json:"data"`
	}
	err = c.call(ctx, request{op: op, url: "https://proapi.115.com/app/chrome/downurl", userAgent: &userAgent,
		query: url.Values{"t": {strconv.FormatInt(time.Now().Unix(), 10)}},
		form:  url.Values{"data": {key.encode(payload)}}}, &out)
	if err != nil {
		return Link{}, err
	}
	notFound := &Error{Op: op, Status: 200, Message: "没有返回地址", kind: ErrNotFound}
	var text string
	if json.Unmarshal(out.Data, &text) != nil || text == "" {
		return Link{}, notFound
	}
	plain, err := key.decode(text)
	if err != nil {
		return Link{}, fmt.Errorf("115 %s: %w", op, err)
	}
	var files object[map[string]struct {
		URL object[struct {
			URL string `json:"url"`
		}] `json:"url"`
	}]
	if err := json.Unmarshal(plain, &files); err != nil {
		return Link{}, fmt.Errorf("115 %s: 解析响应: %w", op, err)
	}
	for _, f := range files.V {
		if f.URL.V.URL == "" {
			break
		}
		u, err := url.Parse(f.URL.V.URL)
		if err != nil {
			return Link{}, fmt.Errorf("115 %s: 地址无效", op)
		}
		// f=3 的地址还要带 115 的 Cookie，302 做不到。
		if u.Query().Get("f") == "3" {
			return Link{}, &Error{Op: op, Status: 200, Message: "地址要求携带 Cookie，无法直连"}
		}
		link := Link{URL: f.URL.V.URL}
		if t, err := strconv.ParseInt(u.Query().Get("t"), 10, 64); err == nil && t > 0 {
			link.Expires = time.Unix(t, 0)
		}
		return link, nil
	}
	return Link{}, notFound
}
