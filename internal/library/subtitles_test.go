package library

import (
	"bytes"
	"cmp"
	"errors"
	"io"
	"io/fs"
	"log/slog"
	"net/http"
	"os"
	"testing"
)

// 整理后字幕存到本地，丢了重新下载，改名时跟着改，撤回后删掉。
func TestLocalSubtitles(t *testing.T) {
	o := newOrganizeFixture(t, func(d *fakeDrive) {
		d.put("10", "1", "甲片 (2001)")
		d.put("11", "10", "1080p.mkv")
		d.put("12", "10", "1080p.chs.srt")
	}, movie(1, "甲片", 2001))
	root, err := os.OpenRoot(t.TempDir())
	o.must(err)
	defer root.Close()
	s := NewSubtitles(o.fixture.pool, o.disk, root, slog.New(slog.DiscardHandler))
	content := &subtitleCDN{body: make([]byte, 100)}
	s.client = &http.Client{Transport: content}
	sync := func() {
		t.Helper()
		for range 5 {
			if again, err := s.Work(t.Context()); err != nil {
				t.Fatal(err)
			} else if !again {
				return
			}
		}
		t.Fatal("一直没有做完")
	}
	sync()
	o.organize()
	o.confirm()
	const path = filmDir + "甲片 (2001) {tmdb-1} - 2160p.HDR10.zh-CN.srt"
	have := func(path string, want bool) {
		t.Helper()
		info, err := root.Stat(path)
		if want && (err != nil || info.Size() != 100) || !want && !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("%s：%v，应有：%t", path, err, want)
		}
	}

	// 没下载完整的不算，也不留下半个文件。
	content.body = make([]byte, 40)
	sync()
	have(path, false)
	have(path+".part", false)
	content.body = make([]byte, 100)
	o.exec(`UPDATE subtitles SET next_at = NULL`)
	sync()
	have(path, true)

	o.must(root.Remove(path))
	o.must(s.Check(t.Context()))
	sync()
	have(path, true)

	asked := content.asked
	o.exec(`UPDATE subtitles SET path = '别处/新名.srt'`)
	sync()
	have(path, false)
	have("别处/新名.srt", true)
	if content.asked != asked {
		t.Error("改名时重新下载了")
	}

	// 下载地址拒绝时当作限流，停下账号。
	o.exec(`UPDATE subtitles SET stored = ''`)
	content.status = http.StatusForbidden
	sync()
	if stopped, err := o.Stopped(t.Context()); err != nil || len(stopped) != 1 {
		t.Errorf("停下 %+v，%v", stopped, err)
	}
	content.status = 0
	o.must(o.ResumeAccount(t.Context(), o.account))
	sync()

	o.must(o.Undo(t.Context(), o.runs("done")[0]))
	o.organize()
	sync()
	have("别处/新名.srt", false)
}

type subtitleCDN struct {
	body   []byte
	status int
	asked  int
}

func (c *subtitleCDN) RoundTrip(*http.Request) (*http.Response, error) {
	c.asked++
	return &http.Response{StatusCode: cmp.Or(c.status, http.StatusOK), Body: io.NopCloser(bytes.NewReader(c.body))}, nil
}
