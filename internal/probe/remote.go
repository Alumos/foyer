// Package probe 读出影片的时长、分辨率、HDR、音轨和字幕，包括蓝光原盘。
//
// 它只认 io.ReaderAt，不知道内容来自 115。ffprobe 也只看到本机地址，拿不到直链。
package probe

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"sync"
	"time"
)

const (
	// 一次请求读这么多。影片的信息多在开头和结尾，这样一部大约请求 7 次。
	blockSize = 1 << 20
	// 一个文件最多读这么多，防止损坏的文件让 ffprobe 一直读下去。
	maxRead = 64 << 20
)

// ErrTooMuch 表示读了很多仍然没有得到需要的内容。
var ErrTooMuch = fmt.Errorf("%w: 读取的内容过多", ErrUnreadable)

// StatusError 是下载地址返回的异常状态。
type StatusError int

func (e StatusError) Error() string { return fmt.Sprintf("读取文件失败: HTTP %d", int(e)) }

// Remote 按需读取一个网络文件。读过的部分留在内存里，不重复请求。
type Remote struct {
	ctx       context.Context
	client    *http.Client
	url       string
	userAgent string
	size      int64

	mu       sync.Mutex
	blocks   map[int64][]byte
	read     int64
	requests int
}

var _ io.ReaderAt = (*Remote)(nil)

// direct 始终直连，不读环境变量里的代理。
var direct = func() *http.Client {
	t := http.DefaultTransport.(*http.Transport).Clone()
	t.Proxy = nil
	return &http.Client{Transport: t, Timeout: 60 * time.Second}
}()

// NewRemote 的 userAgent 必须和换取直链时相同。client 为 nil 时直连。
func NewRemote(ctx context.Context, client *http.Client, link, userAgent string, size int64) *Remote {
	if client == nil {
		client = direct
	}
	return &Remote{ctx: ctx, client: client, url: link, userAgent: userAgent, size: size, blocks: map[int64][]byte{}}
}

func (r *Remote) Size() int64 { return r.size }

// Usage 返回请求次数和读取的字节数。
func (r *Remote) Usage() (requests int, bytes int64) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.requests, r.read
}

func (r *Remote) ReadAt(p []byte, off int64) (n int, err error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for n < len(p) {
		if off >= r.size {
			return n, io.EOF
		}
		i := off / blockSize
		block := r.blocks[i]
		if block == nil {
			if block, err = r.fetch(i*blockSize, min((i+1)*blockSize, r.size)); err != nil {
				return n, err
			}
			r.blocks[i] = block
		}
		k := copy(p[n:], block[off-i*blockSize:])
		n, off = n+k, off+int64(k)
	}
	return n, nil
}

func (r *Remote) fetch(from, to int64) ([]byte, error) {
	if r.read+to-from > maxRead {
		return nil, ErrTooMuch
	}
	req, err := http.NewRequestWithContext(r.ctx, http.MethodGet, r.url, nil)
	if err != nil {
		return nil, errors.New("下载地址无效") // 原来的错误里有完整地址
	}
	req.Header.Set("User-Agent", r.userAgent)
	req.Header.Set("Range", fmt.Sprintf("bytes=%d-%d", from, to-1))
	r.requests++
	res, err := r.client.Do(req)
	if err != nil {
		var ue *url.Error
		if errors.As(err, &ue) {
			err = ue.Err // url.Error 带完整的直链
		}
		return nil, fmt.Errorf("读取文件: %w", err)
	}
	defer res.Body.Close()
	// 整个文件只有一块时，有的服务器会直接返回 200。
	if res.StatusCode != http.StatusPartialContent && !(res.StatusCode == http.StatusOK && from == 0 && to == r.size) {
		return nil, StatusError(res.StatusCode)
	}
	block := make([]byte, to-from)
	n, err := io.ReadFull(res.Body, block)
	r.read += int64(n)
	if err != nil {
		return nil, fmt.Errorf("读取文件: %w", err)
	}
	return block, nil
}
