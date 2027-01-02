package p115

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/url"
	"strings"
)

// Upload 把一个文件传到 parent 目录，返回传好的文件。
//
// 用的是网页端的简单上传：一次传完，不能秒传，也不能断点续传，只适合小文件。同名时 115 两个都保留。
func (c *Client) Upload(ctx context.Context, parent, name string, content io.Reader) (File, error) {
	const op = "上传"
	data, err := c.send(ctx, request{op: op, url: "https://uplb.115.com/3.0/sampleinitupload.php",
		form: url.Values{"filename": {name}, "target": {"U_1_" + parent}}})
	if err != nil {
		return File{}, err
	}
	// 成功时没有 state 字段，直接给出存储地址和签名。
	var ticket struct {
		Host      string `json:"host"`
		Object    string `json:"object"`
		Policy    string `json:"policy"`
		AccessID  string `json:"accessid"`
		Callback  string `json:"callback"`
		Signature string `json:"signature"`
	}
	if json.Unmarshal(data, &ticket) != nil || ticket.Host == "" || ticket.Object == "" {
		var none struct{}
		if err := decode(op, data, &none); err != nil {
			return File{}, err
		}
		return File{}, newError(op, http.StatusOK, 0, "没有返回存储地址")
	}
	host, err := storageURL(ticket.Host)
	if err != nil {
		return File{}, err
	}

	var body bytes.Buffer
	form := multipart.NewWriter(&body)
	for _, field := range [][2]string{{"key", ticket.Object}, {"policy", ticket.Policy}, {"OSSAccessKeyId", ticket.AccessID},
		{"success_action_status", "200"}, {"callback", ticket.Callback}, {"signature", ticket.Signature}} {
		if err := form.WriteField(field[0], field[1]); err != nil {
			return File{}, err
		}
	}
	part, err := form.CreateFormFile("file", "file") // 名称以申请时的为准。
	if err != nil {
		return File{}, err
	}
	if _, err := io.Copy(part, content); err != nil {
		return File{}, fmt.Errorf("115 %s: 读取内容: %w", op, err)
	}
	if err := form.Close(); err != nil {
		return File{}, err
	}
	if data, err = c.send(ctx, request{op: op, url: host, body: &body, contentType: form.FormDataContentType(), anonymous: true}); err != nil {
		return File{}, err
	}
	var out struct {
		Data struct {
			FileID   id     `json:"file_id"`
			CID      id     `json:"cid"`
			Name     string `json:"file_name"`
			Size     number `json:"file_size"`
			SHA1     string `json:"sha1"`
			PickCode string `json:"pick_code"`
		} `json:"data"`
	}
	if err := decode(op, data, &out); err != nil {
		return File{}, err
	}
	if out.Data.FileID == "" {
		return File{}, newError(op, http.StatusOK, 0, "没有返回文件编号")
	}
	return File{ID: string(out.Data.FileID), ParentID: string(out.Data.CID), Name: out.Data.Name, Size: int64(out.Data.Size),
		SHA1: out.Data.SHA1, PickCode: out.Data.PickCode, Complete: true}, nil
}

// storageURL 检查存储地址，只接受阿里云的域名，一律用 HTTPS。
func storageURL(raw string) (string, error) {
	u, err := url.Parse(raw)
	if err != nil || !strings.HasSuffix(u.Hostname(), ".aliyuncs.com") {
		return "", newError("上传", http.StatusOK, 0, "存储地址不认识")
	}
	return "https://" + u.Hostname() + "/", nil
}
