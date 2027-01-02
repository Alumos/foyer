package probe

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os/exec"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

// 读得再慢也该在这段时间里结束。
const runTimeout = 2 * time.Minute

// ErrUnreadable 表示内容不是能认出来的影片，重试也没有用。
var ErrUnreadable = errors.New("认不出影片的内容")

// Info 是从影片内容里读到的信息。
type Info struct {
	Container  string     `json:"container"`
	DurationMs int64      `json:"durationMs"`
	BitRate    int64      `json:"bitRate,omitempty"`
	Video      []Video    `json:"video"`
	Audio      []Audio    `json:"audio"`
	Subtitles  []Subtitle `json:"subtitles"`
	// HDR 依次是 DV、HDR10+、HDR10、HLG 里有的，都没有就是 SDR。
	HDR []string `json:"hdr"`
	// DVProfile 是杜比视界的档次，例如 5、7、8。
	DVProfile int `json:"dvProfile,omitempty"`
}

type Video struct {
	Index     int     `json:"index"`
	Codec     string  `json:"codec"`
	Profile   string  `json:"profile,omitempty"`
	Width     int     `json:"width"`
	Height    int     `json:"height"`
	FrameRate float64 `json:"frameRate,omitempty"`
	BitDepth  int     `json:"bitDepth,omitempty"`
	BitRate   int64   `json:"bitRate,omitempty"`
}

type Audio struct {
	Index    int    `json:"index"`
	Codec    string `json:"codec"`
	Profile  string `json:"profile,omitempty"` // 含 Atmos、DTS:X
	Channels int    `json:"channels"`
	Layout   string `json:"layout,omitempty"`
	Language string `json:"language,omitempty"`
	Title    string `json:"title,omitempty"`
	BitRate  int64  `json:"bitRate,omitempty"`
	Default  bool   `json:"default,omitempty"`
}

type Subtitle struct {
	Index    int    `json:"index"`
	Codec    string `json:"codec"`
	Language string `json:"language,omitempty"`
	Title    string `json:"title,omitempty"`
	Default  bool   `json:"default,omitempty"`
	Forced   bool   `json:"forced,omitempty"`
}

// Source 是要探测的内容。
type Source interface {
	io.ReaderAt
	Size() int64
}

// Prober 运行 ffprobe。
type Prober struct{ path string }

// Find 找到 ffprobe，path 为空时依次看 PATH 里的。
func Find(path string) (*Prober, error) {
	if path == "" {
		path = "ffprobe"
	}
	full, err := exec.LookPath(path)
	if err != nil {
		return nil, fmt.Errorf("找不到 ffprobe: %w", err)
	}
	return &Prober{full}, nil
}

// Probe 读出影片信息。languages 补上文件里没写的语言，键是轨道编号，可以为空。
func (p *Prober) Probe(ctx context.Context, src Source, languages map[int]string) (Info, error) {
	ctx, cancel := context.WithTimeout(ctx, runTimeout)
	defer cancel()
	s, err := serve(src)
	if err != nil {
		return Info{}, err
	}
	defer s.Close()

	var out output
	if err := p.run(ctx, s, &out, "-show_format", "-show_streams"); err != nil {
		return Info{}, err
	}
	info := out.info(languages)
	if len(info.Video) == 0 {
		return Info{}, ErrUnreadable
	}
	// HDR10+ 只写在画面里，要看第一帧。多半已经读过，不会多请求。
	if slices.Contains(info.HDR, "HDR10") {
		var frames output
		err := p.run(ctx, s, &frames, "-select_streams", strconv.Itoa(info.Video[0].Index), "-read_intervals", "%+#1", "-show_frames")
		if err != nil && !errors.Is(err, ErrUnreadable) {
			return Info{}, err
		}
		for _, f := range frames.Frames {
			if hasSideData(f.SideData, "HDR10+") || hasSideData(f.SideData, "SMPTE2094-40") {
				info.HDR = slices.Insert(info.HDR, slices.Index(info.HDR, "HDR10"), "HDR10+")
				break
			}
		}
	}
	return info, nil
}

func (p *Prober) run(ctx context.Context, s *server, out *output, args ...string) error {
	cmd := exec.CommandContext(ctx, p.path, append(append([]string{"-v", "error", "-of", "json"}, args...), s.url)...)
	cmd.Env = []string{} // 不继承代理之类的变量
	cmd.WaitDelay = 5 * time.Second
	var stdout bytes.Buffer
	cmd.Stdout = &stdout
	err := cmd.Run()
	// 读取出错时 ffprobe 可能照样给出残缺的结果，以读取的错误为准。
	if failed := s.failed(); failed != nil {
		return failed
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	var exit *exec.ExitError
	if errors.As(err, &exit) {
		return ErrUnreadable
	}
	if err != nil {
		return fmt.Errorf("运行 ffprobe: %w", err)
	}
	if err := json.Unmarshal(stdout.Bytes(), out); err != nil {
		return fmt.Errorf("解析 ffprobe 的结果: %w", err)
	}
	return nil
}

// server 把内容放在本机的一个临时地址上，只给这一次的 ffprobe 读。
type server struct {
	http.Server
	src Source
	url string

	mu  sync.Mutex
	err error
}

func serve(src Source) (*server, error) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, fmt.Errorf("监听本机端口: %w", err)
	}
	s := &server{src: src, url: "http://" + listener.Addr().String() + "/"}
	s.Handler = s
	go s.Serve(listener)
	return s, nil
}

func (s *server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/octet-stream")
	http.ServeContent(w, r, "", time.Time{}, io.NewSectionReader(s, 0, s.src.Size()))
}

// ReadAt 记下第一个读取错误，HTTP 响应已经开始，没有别的办法告诉 ffprobe。
func (s *server) ReadAt(p []byte, off int64) (int, error) {
	if err := s.failed(); err != nil {
		return 0, err
	}
	n, err := s.src.ReadAt(p, off)
	if err != nil && err != io.EOF {
		s.mu.Lock()
		s.err = err
		s.mu.Unlock()
	}
	return n, err
}

func (s *server) failed() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.err
}

type sideData struct {
	Type          string `json:"side_data_type"`
	Profile       int    `json:"dv_profile"`
	Compatibility int    `json:"dv_bl_signal_compatibility_id"`
}

func hasSideData(list []sideData, name string) bool {
	return slices.ContainsFunc(list, func(d sideData) bool { return strings.Contains(d.Type, name) })
}

type output struct {
	Format struct {
		Name     string `json:"format_name"`
		Duration string `json:"duration"`
		BitRate  string `json:"bit_rate"`
	} `json:"format"`
	Streams []struct {
		Index     int            `json:"index"`
		ID        string         `json:"id"`
		Type      string         `json:"codec_type"`
		Codec     string         `json:"codec_name"`
		Profile   string         `json:"profile"`
		Width     int            `json:"width"`
		Height    int            `json:"height"`
		PixFmt    string         `json:"pix_fmt"`
		Transfer  string         `json:"color_transfer"`
		FrameRate string         `json:"avg_frame_rate"`
		BaseRate  string         `json:"r_frame_rate"`
		BitRate   string         `json:"bit_rate"`
		Channels  int            `json:"channels"`
		Layout    string         `json:"channel_layout"`
		Flags     map[string]int `json:"disposition"`
		Tags      map[string]string
		SideData  []sideData `json:"side_data_list"`
	} `json:"streams"`
	Frames []struct {
		SideData []sideData `json:"side_data_list"`
	} `json:"frames"`
}

func (o output) info(languages map[int]string) Info {
	info := Info{Container: o.Format.Name, BitRate: integer(o.Format.BitRate), Video: []Video{}, Audio: []Audio{}, Subtitles: []Subtitle{}, HDR: []string{}}
	if seconds, err := strconv.ParseFloat(o.Format.Duration, 64); err == nil {
		info.DurationMs = int64(seconds * 1000)
	}
	var pq, hlg, dv bool
	compatible, truehd := 0, ""
	for _, s := range o.Streams {
		tags := map[string]string{}
		for k, v := range s.Tags {
			tags[strings.ToLower(k)] = v
		}
		lang := tags["language"]
		if id, err := strconv.ParseInt(s.ID, 0, 32); err == nil && (lang == "" || lang == "und") {
			lang = languages[int(id)]
		}
		if lang == "und" {
			lang = ""
		}
		rate := integer(s.BitRate)
		if rate == 0 {
			rate = integer(tags["bps"]) // MKV 的统计信息
		}
		switch s.Type {
		case "video":
			if s.Flags["attached_pic"] == 1 { // 封面
				continue
			}
			pq, hlg = pq || s.Transfer == "smpte2084", hlg || s.Transfer == "arib-std-b67"
			for _, d := range s.SideData {
				if strings.HasPrefix(d.Type, "DOVI") {
					dv, info.DVProfile, compatible = true, d.Profile, d.Compatibility
				}
			}
			fps := ratio(s.FrameRate)
			if fps == 0 {
				fps = ratio(s.BaseRate)
			}
			info.Video = append(info.Video, Video{Index: s.Index, Codec: s.Codec, Profile: s.Profile, Width: s.Width, Height: s.Height,
				FrameRate: fps, BitDepth: depth(s.PixFmt), BitRate: rate})
		case "audio":
			// 原盘的 TrueHD 里附带一份 AC3，给不支持的设备用，编号相同，不是另一条音轨。
			if s.Codec == "ac3" && s.ID != "" && s.ID == truehd {
				continue
			}
			if s.Codec == "truehd" {
				truehd = s.ID
			}
			info.Audio = append(info.Audio, Audio{Index: s.Index, Codec: s.Codec, Profile: s.Profile, Channels: s.Channels, Layout: s.Layout,
				Language: lang, Title: tags["title"], BitRate: rate, Default: s.Flags["default"] == 1})
		case "subtitle":
			info.Subtitles = append(info.Subtitles, Subtitle{Index: s.Index, Codec: s.Codec, Language: lang, Title: tags["title"],
				Default: s.Flags["default"] == 1, Forced: s.Flags["forced"] == 1})
		}
	}
	// 杜比视界的增强层是单独一条较小的视频，主视频排在最前。
	slices.SortStableFunc(info.Video, func(a, b Video) int { return b.Width*b.Height - a.Width*a.Height })
	if dv {
		info.HDR = append(info.HDR, "DV")
	}
	// 没有兼容底层的杜比视界（P5），只能当杜比视界放。
	if fallback := !dv || compatible != 0; fallback && pq {
		info.HDR = append(info.HDR, "HDR10")
	} else if fallback && hlg {
		info.HDR = append(info.HDR, "HLG")
	}
	return info
}

func integer(s string) int64 {
	n, _ := strconv.ParseInt(s, 10, 64)
	return n
}

func ratio(s string) float64 {
	a, b, _ := strings.Cut(s, "/")
	x, _ := strconv.ParseFloat(a, 64)
	y, _ := strconv.ParseFloat(b, 64)
	if y == 0 {
		return 0
	}
	// 保留三位小数，例如 23.976。
	rate, _ := strconv.ParseFloat(strconv.FormatFloat(x/y, 'f', 3, 64), 64)
	return rate
}

// depth 从像素格式看位深，例如 yuv420p10le 是 10。
func depth(format string) int {
	for _, n := range []int{10, 12, 14, 16} {
		if strings.Contains(format, "p"+strconv.Itoa(n)) {
			return n
		}
	}
	if format == "" {
		return 0
	}
	return 8
}
