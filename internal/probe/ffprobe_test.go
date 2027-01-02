package probe

import (
	"bytes"
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"testing"
	"time"
)

//go:embed testdata/sample.mkv
var sample []byte

type memory struct{ *bytes.Reader }

func (m memory) Size() int64 { return m.Reader.Size() }

// make test 会编译好 ffprobe 并设置这个变量。
func prober(t *testing.T) *Prober {
	t.Helper()
	path := os.Getenv("FOYER_FFPROBE")
	if path == "" {
		t.Skip("没有设置 FOYER_FFPROBE")
	}
	p, err := Find(path)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func TestProbe(t *testing.T) {
	// 代理变量不能影响 ffprobe。
	t.Setenv("http_proxy", "http://127.0.0.1:1")
	p := prober(t)
	got, err := p.Probe(t.Context(), memory{bytes.NewReader(sample)}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Video) != 1 || len(got.Audio) != 1 || len(got.Subtitles) != 1 {
		t.Fatalf("轨道不对：%+v", got)
	}
	v, a, s := got.Video[0], got.Audio[0], got.Subtitles[0]
	if v.Codec != "mpeg4" || v.Width != 64 || v.Height != 36 || v.FrameRate != 24 || v.BitDepth != 8 || len(got.HDR) != 0 ||
		a.Codec != "aac" || a.Language != "jpn" || a.Channels != 1 || s.Codec != "subrip" || s.Language != "chi" || s.Title != "简体" || !s.Forced ||
		got.DurationMs < 900 || got.DurationMs > 1100 {
		t.Errorf("得到 %+v", got)
	}

	if _, err := p.Probe(t.Context(), memory{bytes.NewReader(bytes.Repeat([]byte("不是影片"), 1000))}, nil); !errors.Is(err, ErrUnreadable) {
		t.Errorf("不是影片：%v", err)
	}
	// 读取中断时要报读取的错误，不能当作影片损坏。
	if _, err := p.Probe(t.Context(), broken{memory{bytes.NewReader(sample)}}, nil); !errors.Is(err, StatusError(429)) {
		t.Errorf("读取中断：%v", err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := p.Probe(ctx, memory{bytes.NewReader(sample)}, nil); !errors.Is(err, context.Canceled) {
		t.Errorf("取消：%v", err)
	}
}

type broken struct{ memory }

func (b broken) ReadAt(p []byte, off int64) (int, error) {
	if off > 4000 {
		return 0, StatusError(429)
	}
	return b.memory.ReadAt(p[:min(len(p), 1000)], off)
}

func TestInfo(t *testing.T) {
	const hevc = `"codec_type":"video","codec_name":"hevc","profile":"Main 10","pix_fmt":"yuv420p10le","avg_frame_rate":"24000/1001"`
	dovi := func(profile, compatible string) string {
		return `,"side_data_list":[{"side_data_type":"DOVI configuration record","dv_profile":` + profile + `,"dv_bl_signal_compatibility_id":` + compatible + `}]`
	}
	for _, c := range []struct {
		name, streams string
		hdr           []string
		dv            int
		width         int
	}{
		{"普通", `{` + hevc + `,"width":1920,"height":1080,"color_transfer":"bt709"}`, []string{}, 0, 1920},
		{"HDR10", `{` + hevc + `,"width":3840,"height":2160,"color_transfer":"smpte2084"}`, []string{"HDR10"}, 0, 3840},
		{"HLG", `{` + hevc + `,"width":3840,"height":2160,"color_transfer":"arib-std-b67"}`, []string{"HLG"}, 0, 3840},
		{"DV P5 没有兼容层", `{` + hevc + `,"width":3840,"height":2160,"color_transfer":"smpte2084"` + dovi("5", "0") + `}`, []string{"DV"}, 5, 3840},
		{"DV P8.1", `{` + hevc + `,"width":3840,"height":2160,"color_transfer":"smpte2084"` + dovi("8", "1") + `}`, []string{"DV", "HDR10"}, 8, 3840},
		{"DV P8.4", `{` + hevc + `,"width":3840,"height":2160,"color_transfer":"arib-std-b67"` + dovi("8", "4") + `}`, []string{"DV", "HLG"}, 8, 3840},
		{"原盘双层 DV，封面不算", `{"codec_type":"video","codec_name":"mjpeg","width":9000,"height":9000,"disposition":{"attached_pic":1}},
			{` + hevc + `,"width":1920,"height":1080` + dovi("7", "6") + `},{` + hevc + `,"width":3840,"height":2160,"color_transfer":"smpte2084"}`, []string{"DV", "HDR10"}, 7, 3840},
	} {
		var out output
		if err := json.Unmarshal([]byte(`{"streams":[`+c.streams+`]}`), &out); err != nil {
			t.Fatal(c.name, err)
		}
		got := out.info(nil)
		if !slices.Equal(got.HDR, c.hdr) || got.DVProfile != c.dv || got.Video[0].Width != c.width || got.Video[0].FrameRate != 23.976 || got.Video[0].BitDepth != 10 {
			t.Errorf("%s：%+v", c.name, got)
		}
	}

	var out output
	if err := json.Unmarshal([]byte(`{"streams":[{"codec_type":"audio","codec_name":"truehd","id":"0x1100"},{"codec_type":"audio","codec_name":"ac3","id":"0x1100"},
		{"codec_type":"subtitle","codec_name":"hdmv_pgs_subtitle","id":"0x1200","tags":{"language":"und"}},
		{"codec_type":"audio","codec_name":"ac3","id":"0x1101","tags":{"LANGUAGE":"jpn","BPS":"640000"}}]}`), &out); err != nil {
		t.Fatal(err)
	}
	got := out.info(map[int]string{0x1100: "eng", 0x1200: "zho", 0x1101: "fra"})
	if len(got.Audio) != 2 || got.Audio[0].Language != "eng" || got.Subtitles[0].Language != "zho" || got.Audio[1].Language != "jpn" || got.Audio[1].BitRate != 640000 {
		t.Errorf("语言：%+v", got)
	}
}

func TestRemote(t *testing.T) {
	data := bytes.Repeat([]byte("0123456789"), 250_000) // 两块多一点
	status := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.UserAgent() != "Foyer" {
			w.WriteHeader(http.StatusForbidden)
		} else if status != 0 {
			w.WriteHeader(status)
		} else {
			http.ServeContent(w, r, "", time.Time{}, bytes.NewReader(data))
		}
	}))
	defer srv.Close()
	const secret = "/file?t=1&sign=secret"
	r := NewRemote(t.Context(), nil, srv.URL+secret, "Foyer", int64(len(data)))
	p := make([]byte, 100)
	for _, off := range []int64{0, 50, blockSize - 50, int64(len(data)) - 100} {
		if n, err := r.ReadAt(p, off); n != 100 || err != nil || !bytes.Equal(p, data[off:off+100]) {
			t.Errorf("从 %d 读到 %d 字节，%v", off, n, err)
		}
	}
	if n, err := r.ReadAt(p, int64(len(data))-10); n != 10 || err != io.EOF {
		t.Errorf("读过结尾：%d，%v", n, err)
	}
	// 三块各请求一次，重复读的不再请求。
	if requests, size := r.Usage(); requests != 3 || size != int64(len(data)) {
		t.Errorf("请求 %d 次，%d 字节", requests, size)
	}

	status = http.StatusTooManyRequests
	if _, err := NewRemote(t.Context(), nil, srv.URL+secret, "Foyer", 10).ReadAt(p, 0); !errors.Is(err, StatusError(429)) {
		t.Errorf("限流：%v", err)
	}
	if _, err := NewRemote(t.Context(), nil, srv.URL+secret, "别的", 10).ReadAt(p, 0); !errors.Is(err, StatusError(403)) {
		t.Errorf("User-Agent 不一致：%v", err)
	}
	// 连不上时的错误里不能有直链。
	srv.Close()
	if _, err := NewRemote(t.Context(), nil, srv.URL+secret, "Foyer", 10).ReadAt(p, 0); err == nil || strings.Contains(err.Error(), "secret") {
		t.Errorf("连不上：%v", err)
	}
	status = 0
	if _, err := NewRemote(t.Context(), nil, srv.URL, "Foyer", maxRead*2).ReadAt(make([]byte, 1), 0); errors.Is(err, ErrTooMuch) {
		t.Error("刚开始读就报读取过多")
	}
	full := NewRemote(t.Context(), nil, srv.URL, "Foyer", maxRead*2)
	full.read = maxRead
	if _, err := full.ReadAt(p, 0); !errors.Is(err, ErrTooMuch) || !errors.Is(err, ErrUnreadable) {
		t.Errorf("读取过多：%v", err)
	}
}
