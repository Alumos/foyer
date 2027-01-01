// Command p115 用真实账号验证 p115client-go：扫码登录、列目录、换直链，
// 并检查直链在什么条件下能被播放器访问。
//
// 凭据存在 .dev/p115/，不提交。输出里没有凭据和完整直链。
package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"time"

	p115 "github.com/Alumos/foyer/p115client-go"
)

const (
	stateDir = ".dev/p115"
	playerUA = "SenPlayer/5.0"
	// 找影片时最多看这么多个目录，每次间隔一秒，避免触发风控。
	maxFolders = 15
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	dir := p115.RootID
	if len(os.Args) > 1 {
		dir = os.Args[1]
	}
	if err := run(ctx, dir); err != nil {
		fmt.Fprintln(os.Stderr, "失败:", err)
		os.Exit(1)
	}
}

func run(ctx context.Context, dir string) error {
	client, err := signIn(ctx)
	if err != nil {
		return err
	}
	space, err := client.Space(ctx)
	if err != nil {
		return err
	}
	fmt.Printf("空间: 已用 %.1f GB，共 %.1f GB\n", float64(space.Used)/1e9, float64(space.Total)/1e9)

	file, err := findVideo(ctx, client, dir)
	if err != nil {
		return err
	}
	fmt.Printf("影片: %s（%.2f GB，时长 %s）\n", file.Name, float64(file.Size)/1e9, file.Duration)

	link, err := client.Link(ctx, file.PickCode, playerUA)
	if err != nil {
		return err
	}
	u, err := url.Parse(link.URL)
	if err != nil {
		return errors.New("直链无效")
	}
	fmt.Printf("直链: 主机 %s，f=%q，有效期 %s\n", u.Host, u.Query().Get("f"), time.Until(link.Expires).Round(time.Second))

	fmt.Println("不带 Cookie 访问直链:")
	probe(ctx, "  相同 User-Agent     ", link.URL, playerUA, "bytes=0-1023")
	probe(ctx, "  相同，跳到文件中间  ", link.URL, playerUA, fmt.Sprintf("bytes=%d-%d", file.Size/2, file.Size/2+1023))
	probe(ctx, "  不同 User-Agent     ", link.URL, "AfuseKt/1.0", "bytes=0-1023")

	empty, err := client.Link(ctx, file.PickCode, "")
	if err != nil {
		return err
	}
	probe(ctx, "  换取和访问都没有 UA ", empty.URL, "", "bytes=0-1023")
	return nil
}

func signIn(ctx context.Context) (*p115.Client, error) {
	path := filepath.Join(stateDir, "credentials.json")
	if data, err := os.ReadFile(path); err == nil {
		var cred p115.Credentials
		if err := json.Unmarshal(data, &cred); err != nil {
			return nil, err
		}
		client := p115.New(nil, cred)
		ok, err := client.LoggedIn(ctx)
		if err != nil {
			return nil, err
		}
		if ok {
			fmt.Println("登录: 沿用上次的凭据")
			return client, nil
		}
		fmt.Println("登录: 上次的凭据已失效")
	}

	client := p115.New(nil, p115.Credentials{})
	qr, err := client.NewQRCode(ctx)
	if err != nil {
		return nil, err
	}
	image, err := client.QRImage(ctx, qr)
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(stateDir, 0o700); err != nil {
		return nil, err
	}
	imagePath := filepath.Join(stateDir, "qr.png")
	if err := os.WriteFile(imagePath, image, 0o600); err != nil {
		return nil, err
	}
	defer os.Remove(imagePath)
	fmt.Println("请用 115 App 扫码并确认:", imagePath)
	_ = exec.CommandContext(ctx, "open", imagePath).Run()

	last := p115.QRWaiting
	for {
		status, err := client.QRStatus(ctx, qr)
		if err != nil {
			return nil, err
		}
		switch status {
		case p115.QRAllowed:
			login, err := client.Login(ctx, qr, p115.Apps[0])
			if err != nil {
				return nil, err
			}
			data, err := json.Marshal(login.Credentials)
			if err != nil {
				return nil, err
			}
			fmt.Println("登录: 成功")
			return p115.New(nil, login.Credentials), os.WriteFile(path, data, 0o600)
		case p115.QRExpired, p115.QRCanceled:
			return nil, errors.New("二维码已过期或已取消，请重新运行")
		case p115.QRScanned:
			if last != status {
				fmt.Println("已扫码，请在手机上确认")
			}
		}
		last = status
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(time.Second):
		}
	}
}

// findVideo 从 dir 开始逐层找第一个视频。
func findVideo(ctx context.Context, client *p115.Client, dir string) (p115.File, error) {
	queue := []string{dir}
	for n := 0; n < maxFolders && len(queue) > 0; n++ {
		page, err := client.List(ctx, queue[0], 0, 200)
		if err != nil {
			return p115.File{}, err
		}
		if n == 0 {
			fmt.Printf("目录: 读到 %d 项，共 %d 项\n", len(page.Files), page.Total)
		}
		queue = queue[1:]
		for _, f := range page.Files {
			if f.Dir {
				queue = append(queue, f.ID)
			} else if f.Duration > 0 {
				return f, nil
			}
		}
		time.Sleep(time.Second)
	}
	return p115.File{}, fmt.Errorf("看了 %d 个目录都没有找到视频，请用 make p115 DIR=目录ID 指定", maxFolders)
}

func probe(ctx context.Context, label, link, userAgent, byteRange string) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, link, nil)
	if err != nil {
		fmt.Println(label, "地址无效")
		return
	}
	req.Header.Set("User-Agent", userAgent)
	req.Header.Set("Range", byteRange)
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		// 错误信息里有完整直链，只说明类型。
		fmt.Println(label, "连接失败")
		return
	}
	defer res.Body.Close()
	n, _ := io.Copy(io.Discard, io.LimitReader(res.Body, 4096))
	fmt.Printf("%s HTTP %d，读到 %d 字节\n", label, res.StatusCode, n)
}
