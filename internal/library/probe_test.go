package library

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/Alumos/foyer/internal/ai"
	"github.com/Alumos/foyer/internal/drive"
	"github.com/Alumos/foyer/internal/probe"
	"github.com/Alumos/foyer/internal/tmdb"
	p115 "github.com/Alumos/foyer/p115client-go"
)

// cdn 模拟 115 的下载地址，键是文件编号。没有写内容的返回全 0。
type cdn struct {
	content map[string][]byte
	status  int
	asked   []string
}

func (c *cdn) RoundTrip(r *http.Request) (*http.Response, error) {
	id := strings.Trim(r.URL.Path, "/")
	c.asked = append(c.asked, id)
	if c.status != 0 {
		return &http.Response{StatusCode: c.status, Body: http.NoBody}, nil
	}
	from, to, _ := strings.Cut(strings.TrimPrefix(r.Header.Get("Range"), "bytes="), "-")
	a, _ := strconv.Atoi(from)
	b, _ := strconv.Atoi(to)
	data := make([]byte, b-a+1)
	if all := c.content[id]; a < len(all) {
		copy(data, all[a:])
	}
	return &http.Response{StatusCode: http.StatusPartialContent, Body: io.NopCloser(bytes.NewReader(data))}, nil
}

// fakeProber 先读一点内容，再返回固定的结果。
type fakeProber struct {
	err   error
	sizes []int64
}

func (p *fakeProber) Probe(_ context.Context, src probe.Source, _ map[int]string) (probe.Info, error) {
	if _, err := src.ReadAt(make([]byte, 10), 0); err != nil {
		return probe.Info{}, err
	}
	p.sizes = append(p.sizes, src.Size())
	return probe.Info{DurationMs: 1, Video: []probe.Video{{Width: 3840, Height: 2160}}, HDR: []string{"HDR10"}}, p.err
}

// playlist 造一个最简单的播放列表，每段是视频编号和秒数。
func playlist(items ...any) []byte {
	be := binary.BigEndian
	out := append([]byte("MPLS0200"), 0, 0, 0, 20, 0, 0, 0, 0, 0, 0, 0, 0)
	out = append(out, 0, 0, 0, 0, 0, 0)
	out = be.AppendUint16(out, uint16(len(items)/2))
	out = append(out, 0, 0)
	for i := 0; i < len(items); i += 2 {
		out = be.AppendUint16(out, 48)
		out = append(out, items[i].(string)+"M2TS\x00\x01\x00"...)
		out = append(out, 0, 0, 0, 0)
		out = be.AppendUint32(out, uint32(items[i+1].(int)*45000))
		out = append(out, make([]byte, 28)...)
	}
	return out
}

type probeFixture struct {
	*fixture
	*Inspector
	cdn    *cdn
	prober *fakeProber
}

func newProbeFixture(t *testing.T) *probeFixture {
	f := newFixture(t)
	f.must(f.Enable(t.Context(), f.account))
	p := &probeFixture{fixture: f, cdn: &cdn{content: map[string][]byte{}}, prober: &fakeProber{}}
	p.Inspector = NewInspector(f.pool, f.disk, p.prober, slog.New(slog.DiscardHandler))
	p.Inspector.client = &http.Client{Transport: p.cdn}
	return p
}

// settleAll 扫描到全部传完，再识别。
func (p *probeFixture) settleAll(works ...tmdb.Work) {
	p.Helper()
	p.must(p.Start(p.Context(), p.account))
	p.fixture.work()
	p.later(settleAfter)
	p.fixture.work()
	i := NewIdentifier(p.fixture.pool, p.disk, &fakeTMDb{works: works}, &fakeAI{err: ai.ErrNotConfigured}, slog.New(slog.DiscardHandler))
	p.must(i.Work(p.Context()))
}

func (p *probeFixture) inspectAll() {
	p.Helper()
	for range 20 {
		again, err := p.Inspector.Work(p.Context())
		p.must(err)
		if !again {
			return
		}
	}
	p.Fatal("一直没有做完")
}

func (p *probeFixture) info(name string) (m MediaInfo) {
	p.Helper()
	p.must(p.fixture.pool.QueryRow(p.Context(), `
		SELECT info FROM media_info m JOIN drive_files f ON f.sha1 = m.sha1 AND f.size = m.size WHERE f.name = $1 LIMIT 1`, name).Scan(&m))
	return m
}

func TestInspect(t *testing.T) {
	p := newProbeFixture(t)
	p.disk.put("10", "1", "甲 (2001).mkv")
	p.disk.put("11", "1", "乙 (2002).mkv")
	same := p.disk.files["11"]
	same.SHA1 = p.disk.files["10"].SHA1
	p.disk.files["11"] = same
	p.settleAll(movie(1, "甲", 2001), movie(2, "乙", 2002))

	// 内容相同的只读一次。
	p.inspectAll()
	p.expect("乙 (2002).mkv organize pending", "甲 (2001).mkv organize pending")
	if len(p.prober.sizes) != 1 || len(p.disk.links) != 1 {
		t.Errorf("探测 %d 次，换直链 %d 次", len(p.prober.sizes), len(p.disk.links))
	}
	if got := p.info("甲 (2001).mkv"); got.Video[0].Width != 3840 || got.Disc != nil {
		t.Errorf("得到 %+v", got)
	}
}

func TestInspectErrors(t *testing.T) {
	p := newProbeFixture(t)
	p.disk.put("10", "1", "甲 (2001).mkv")
	p.disk.put("11", "1", "乙 (2002).mkv")
	p.settleAll(movie(1, "甲", 2001), movie(2, "乙", 2002))
	reset := func() {
		p.cdn.status, p.disk.err, p.prober.err, p.disk.links = 0, nil, nil, nil
		p.exec(`UPDATE drive_accounts SET stopped = ''`)
		p.exec(`DELETE FROM file_steps WHERE step = 'organize'`)
		p.exec(`UPDATE file_steps SET status = 'pending', reason = '', attempts = 0, next_at = NULL WHERE step = 'probe'`)
	}

	for _, c := range []struct {
		name   string
		breaks func()
		reason string
	}{
		{"换直链时风控", func() { p.disk.err = p115.ErrBlocked }, reasonBlocked},
		{"账号暂停", func() { p.disk.err = drive.ErrPaused }, reasonBlocked},
		{"下载地址限流", func() { p.cdn.status = http.StatusTooManyRequests }, reasonBlocked},
		{"下载地址拒绝", func() { p.cdn.status = http.StatusForbidden }, reasonBlocked},
		{"登录失效", func() { p.disk.err = p115.ErrLoginRequired }, reasonLoginRequired},
	} {
		reset()
		c.breaks()
		p.inspectAll()
		// 第一个文件出错就停，不再试第二个。
		if len(p.disk.links) != 1 {
			t.Errorf("%s：请求了 %d 次", c.name, len(p.disk.links))
		}
		stopped, err := p.Stopped(t.Context())
		if err != nil || len(stopped) != 1 || stopped[0] != (Stopped{p.account, c.reason}) {
			t.Errorf("%s：%+v，%v", c.name, stopped, err)
		}
	}

	// 恢复正常后也要等用户点继续。
	p.cdn.status, p.disk.err = 0, nil
	p.inspectAll()
	p.expect("乙 (2002).mkv probe pending", "甲 (2001).mkv probe pending")
	p.exec(`UPDATE drive_accounts SET blocked_until = now() + interval '1 hour'`)
	if err := p.ResumeAccount(t.Context(), p.account); !errors.Is(err, drive.ErrPaused) {
		t.Errorf("还在暂停期：%v", err)
	}
	p.exec(`UPDATE drive_accounts SET blocked_until = NULL, status = 'login_required'`)
	if err := p.ResumeAccount(t.Context(), p.account); !errors.Is(err, p115.ErrLoginRequired) {
		t.Errorf("登录失效：%v", err)
	}
	p.exec(`UPDATE drive_accounts SET status = 'ok'`)
	p.must(p.ResumeAccount(t.Context(), p.account))
	p.inspectAll()
	p.expect("乙 (2002).mkv organize pending", "甲 (2001).mkv organize pending")
	p.exec(`DELETE FROM media_info`)

	// 认不出内容、文件不在了，都不挡住后面的步骤，也不再重试。
	reset()
	p.prober.err = probe.ErrUnreadable
	p.inspectAll()
	p.expect("乙 (2002).mkv probe failed unreadable", "甲 (2001).mkv probe failed unreadable")
	reset()
	p.cdn.status = http.StatusNotFound
	p.inspectAll()
	p.expect("乙 (2002).mkv probe failed missing", "甲 (2001).mkv probe failed missing")
	var organize int
	p.must(p.fixture.pool.QueryRow(t.Context(), `SELECT count(*) FROM file_steps WHERE step = 'organize'`).Scan(&organize))
	if organize != 2 {
		t.Errorf("探测失败后有 %d 个进入整理，应为 2", organize)
	}

	// 网络出错会重试，多次以后先往下走，仍然继续重试。
	reset()
	p.cdn.status = http.StatusBadGateway
	p.inspectAll()
	p.expect("乙 (2002).mkv probe pending network", "甲 (2001).mkv probe pending network")
	for range maxAttempts {
		p.exec(`UPDATE file_steps SET next_at = now() WHERE step = 'probe'`)
		p.inspectAll()
	}
	p.must(p.fixture.pool.QueryRow(t.Context(), `SELECT count(*) FROM file_steps WHERE step = 'organize'`).Scan(&organize))
	if organize != 2 {
		t.Errorf("多次出错后有 %d 个进入整理，应为 2", organize)
	}
	p.exec(`UPDATE file_steps SET next_at = now() WHERE step = 'probe'`)
	p.cdn.status = 0
	p.inspectAll()
	p.expect("乙 (2002).mkv organize pending", "甲 (2001).mkv organize pending")
}

// write 写好一个文件的内容。
func (p *probeFixture) write(id string, content []byte) {
	f := p.disk.files[id]
	f.Size = int64(len(content))
	p.disk.files[id], p.cdn.content[id] = f, content
}

// putDisc 放一套原盘，返回 STREAM 的编号。
func (p *probeFixture) putDisc(id, parent, name string) (streams string) {
	d := p.disk
	d.put(id, parent, "x")
	folder := d.files[id]
	folder.Name = name
	d.files[id] = folder
	for n, dir := range []string{"BDMV", "CERTIFICATE"} {
		d.put(id+strconv.Itoa(n), id, dir)
	}
	root := id + "0"
	for n, dir := range []string{"PLAYLIST", "STREAM", "BACKUP", "CLIPINF"} {
		d.put(root+strconv.Itoa(n), root, dir)
	}
	return root + "1"
}

func TestDisc(t *testing.T) {
	p := newProbeFixture(t)
	d := p.disk
	streams := p.putDisc("100", "1", "甲 (2001) 2160p.UHD.BluRay")
	d.put("m1", "10000", "00800.mpls")
	d.put("m2", "10000", "00001.mpls")
	d.put("s1", streams, "00001.m2ts")
	d.put("s2", streams, "00002.M2TS")
	d.put("b1", "10002", "00800.mpls")
	big := d.files["s1"]
	big.Size = 5000
	d.files["s1"] = big
	p.write("m1", playlist("00001", 7200))
	p.write("m2", playlist("00002", 30, "00002", 30))

	// 正片分成两段的，放在子文件夹里。
	d.put("200", "1", "合集")
	streams = p.putDisc("201", "200", "乙 (2002)")
	d.put("m3", "20100", "00001.mpls")
	d.put("s3", streams, "00001.m2ts")
	d.put("s4", streams, "00002.m2ts")
	p.write("m3", playlist("00001", 600, "00002", 6000))

	// 剧集原盘认不出集。
	p.putDisc("300", "1", "丙 (2003) S01 Disc 1")

	p.settleAll(movie(1, "甲", 2001), movie(2, "乙", 2002), series(3, "丙", 2003, tmdb.Season{Number: 1, Episodes: 10, Year: 2003}))
	p.expect("丙 (2003) S01 Disc 1 identify failed episode", "乙 (2002) probe pending", "甲 (2001) 2160p.UHD.BluRay probe pending")
	// 用不到的目录不看；认不出的整个文件夹一起移走。
	for _, dir := range []string{"1001", "10002", "10003"} {
		if slices.Contains(d.lists, dir) {
			t.Errorf("看了用不到的目录 %s", dir)
		}
	}
	if !slices.Equal(d.moves, []string{"300→9002"}) {
		t.Errorf("移动了 %q", d.moves)
	}
	var size int64
	p.must(p.fixture.pool.QueryRow(t.Context(), `SELECT size FROM drive_files WHERE file_id = '100'`).Scan(&size))
	if size != 5100 {
		t.Errorf("原盘大小 %d", size)
	}

	p.inspectAll()
	p.expect("丙 (2003) S01 Disc 1 identify failed episode", "乙 (2002) organize pending", "甲 (2001) 2160p.UHD.BluRay organize pending")
	got := p.info("甲 (2001) 2160p.UHD.BluRay")
	if got.Disc == nil || got.Disc.Playlist != "00800" || !got.Disc.Playable || !slices.Equal(got.Disc.Clips, []string{"00001"}) || got.DurationMs != (2*time.Hour).Milliseconds() {
		t.Errorf("单段正片：%+v %+v", got, got.Disc)
	}
	got = p.info("乙 (2002)")
	if got.Disc == nil || got.Disc.Playable || !slices.Equal(got.Disc.Clips, []string{"00001", "00002"}) {
		t.Errorf("两段正片：%+v %+v", got, got.Disc)
	}
	// 播放列表合并成一次换直链，再换一次正片的。
	if want := [][]string{{"pcm3"}, {"pcs4"}, {"pcm1", "pcm2"}, {"pcs1"}}; !slices.EqualFunc(d.links, want, func(a, b []string) bool {
		return slices.Equal(slices.Sorted(slices.Values(a)), b)
	}) {
		t.Errorf("换直链 %q，应为 %q", d.links, want)
	}

	// 再扫一遍没有变化，结果还在；换了内容就重新来。
	p.must(p.Start(t.Context(), p.account))
	p.fixture.work()
	p.expect("丙 (2003) S01 Disc 1 identify failed episode", "乙 (2002) organize pending", "甲 (2001) 2160p.UHD.BluRay organize pending")
	d.put("s5", "10001", "00003.m2ts")
	p.must(p.Start(t.Context(), p.account))
	p.fixture.work()
	p.later(settleAfter)
	p.fixture.work()
	p.expect("丙 (2003) S01 Disc 1 identify failed episode", "乙 (2002) organize pending", "甲 (2001) 2160p.UHD.BluRay identify pending")
}

func TestDiscProblems(t *testing.T) {
	p := newProbeFixture(t)
	p.putDisc("100", "1", "甲 (2001)")
	for n := range probe.MaxPlaylists + 1 {
		p.disk.put("m"+strconv.Itoa(n), "10000", strconv.Itoa(10000+n)+".mpls")
	}
	streams := p.putDisc("200", "1", "乙 (2002)")
	p.disk.put("x1", "20000", "00001.mpls")
	p.disk.put("x2", streams, "00009.m2ts")
	p.write("x1", playlist("00001", 600))
	p.settleAll(movie(1, "甲", 2001), movie(2, "乙", 2002))
	p.inspectAll()
	p.expect("乙 (2002) probe failed unreadable", "甲 (2001) probe failed playlists")
	if len(p.disk.links) != 1 {
		t.Errorf("播放列表太多时不该读，换了 %d 次直链", len(p.disk.links))
	}
}
