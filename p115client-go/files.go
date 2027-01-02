package p115

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"strconv"
	"strings"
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
	// Complete 表示文件已经传完，目录总是 true。
	Complete bool
	Modified time.Time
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
			Modified id     `json:"t"`
			// 传完的文件是 1。没有这个字段时只看 SHA1。
			State *number `json:"sta"`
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
		f := File{Name: d.Name, PickCode: d.PickCode, Modified: parseTime(string(d.Modified))}
		if d.FID == "" {
			f.ID, f.ParentID, f.Dir, f.Complete = string(d.CID), string(d.PID), true, true
		} else {
			f.ID, f.ParentID = string(d.FID), string(d.CID)
			f.Size, f.SHA1 = int64(d.Size), d.SHA1
			f.Duration = time.Duration(d.Seconds) * time.Second
			f.Complete = d.SHA1 != "" && (d.State == nil || *d.State == 1)
		}
		page.Files = append(page.Files, f)
	}
	return page, nil
}

// 目录给的是时间戳，文件给的是不带时区的北京时间。
func parseTime(s string) time.Time {
	if n, err := strconv.ParseInt(s, 10, 64); err == nil {
		return time.Unix(n, 0)
	}
	t, _ := time.ParseInLocation("2006-01-02 15:04", s, time.FixedZone("UTC+8", 8*60*60))
	return t
}

// Mkdir 新建目录，返回新目录的 ID。
func (c *Client) Mkdir(ctx context.Context, parent, name string) (string, error) {
	var out struct {
		CID id `json:"cid"`
	}
	err := c.call(ctx, request{op: "新建目录", url: "https://webapi.115.com/files/add",
		form: url.Values{"pid": {parent}, "cname": {name}}}, &out)
	return string(out.CID), err
}

// Rename 改名。文件名必须带原来的扩展名：115 不允许改扩展名，不带时会截掉最后一个句点之后的内容。
func (c *Client) Rename(ctx context.Context, fileID, name string) error {
	return c.RenameMany(ctx, map[string]string{fileID: name})
}

// RenameMany 一次改多个名称，键是文件编号，规则和 Rename 相同。
func (c *Client) RenameMany(ctx context.Context, names map[string]string) error {
	form := url.Values{}
	for fileID, name := range names {
		form.Set("files_new_name["+fileID+"]", name)
	}
	return c.call(ctx, request{op: "改名", url: "https://webapi.115.com/files/batch_rename", form: form}, &struct{}{})
}

// Move 把文件或目录移到 parent 下。同名时两个都保留；115 对文件的默认做法是直接覆盖，而且不能恢复。
func (c *Client) Move(ctx context.Context, fileIDs []string, parent string) error {
	form, policy := url.Values{"pid": {parent}}, map[string]map[string]string{}
	for i, fileID := range fileIDs {
		form.Set(fmt.Sprintf("fid[%d]", i), fileID)
		policy[fileID] = map[string]string{"action": "keep_both"}
	}
	data, err := json.Marshal(policy)
	if err != nil {
		return err
	}
	form.Set("conflict_policy", string(data))
	return c.call(ctx, request{op: "移动", url: "https://webapi.115.com/files/move", form: form}, &struct{}{})
}

// Delete 把文件或目录移到 115 回收站。
func (c *Client) Delete(ctx context.Context, fileIDs []string) error {
	form := url.Values{}
	for i, fileID := range fileIDs {
		form.Set(fmt.Sprintf("fid[%d]", i), fileID)
	}
	return c.call(ctx, request{op: "删除", url: "https://webapi.115.com/rb/delete", form: form}, &struct{}{})
}

// Link 是一个临时直链，只能用换取时的 User-Agent 访问。
type Link struct {
	URL     string
	Expires time.Time // 零值表示地址里没有写明
}

// Link 换取直链。userAgent 必须是最终下载者的，可以为空。
func (c *Client) Link(ctx context.Context, pickCode, userAgent string) (Link, error) {
	links, err := c.Links(ctx, []string{pickCode}, userAgent)
	if err != nil {
		return Link{}, err
	}
	for _, link := range links {
		return link, nil
	}
	return Link{}, &Error{Op: linkOp, Status: 200, Message: "没有返回地址", kind: ErrNotFound}
}

const linkOp = "换取直链"

// Links 一次换取多个文件的直链，键是提取码。没有返回地址的不在结果里。
func (c *Client) Links(ctx context.Context, pickCodes []string, userAgent string) (map[string]Link, error) {
	payload, err := json.Marshal(map[string]string{"pickcode": strings.Join(pickCodes, ",")})
	if err != nil {
		return nil, err
	}
	key := newM115Key()
	var out struct {
		Data json.RawMessage `json:"data"`
	}
	err = c.call(ctx, request{op: linkOp, url: "https://proapi.115.com/app/chrome/downurl", userAgent: &userAgent,
		query: url.Values{"t": {strconv.FormatInt(time.Now().Unix(), 10)}},
		form:  url.Values{"data": {key.encode(payload)}}}, &out)
	if err != nil {
		return nil, err
	}
	links := map[string]Link{}
	var text string
	if json.Unmarshal(out.Data, &text) != nil || text == "" {
		return links, nil
	}
	plain, err := key.decode(text)
	if err != nil {
		return nil, fmt.Errorf("115 %s: %w", linkOp, err)
	}
	var files object[map[string]struct {
		PickCode string `json:"pick_code"`
		URL      object[struct {
			URL string `json:"url"`
		}] `json:"url"`
	}]
	if err := json.Unmarshal(plain, &files); err != nil {
		return nil, fmt.Errorf("115 %s: 解析响应: %w", linkOp, err)
	}
	for _, f := range files.V {
		if f.URL.V.URL == "" {
			continue
		}
		u, err := url.Parse(f.URL.V.URL)
		if err != nil {
			return nil, fmt.Errorf("115 %s: 地址无效", linkOp)
		}
		// f=3 的地址还要带 115 的 Cookie，302 做不到。
		if u.Query().Get("f") == "3" {
			return nil, &Error{Op: linkOp, Status: 200, Message: "地址要求携带 Cookie，无法直连"}
		}
		link := Link{URL: f.URL.V.URL}
		if t, err := strconv.ParseInt(u.Query().Get("t"), 10, 64); err == nil && t > 0 {
			link.Expires = time.Unix(t, 0)
		}
		links[f.PickCode] = link
	}
	return links, nil
}
