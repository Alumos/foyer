package library

import (
	"context"
	"errors"
	"log/slog"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/Alumos/foyer/internal/ai"
	"github.com/Alumos/foyer/internal/tmdb"
	p115 "github.com/Alumos/foyer/p115client-go"
)

// fakeTMDb 按名称包含关系搜索，和 TMDb 一样，搜索结果里没有别名和各季。
type fakeTMDb struct {
	works    []tmdb.Work
	episodes map[int][]tmdb.Episode // 键是季
	err      error
	searches []string
}

func (m *fakeTMDb) Search(_ context.Context, kind, query string, year int) (out []tmdb.Work, err error) {
	m.searches = append(m.searches, query)
	for _, w := range m.works {
		if w.Kind == kind && (year == 0 || w.Year == year) && slices.ContainsFunc(append([]string{w.Title, w.OriginalTitle}, w.Names...), func(n string) bool {
			return strings.Contains(plain(n), plain(query))
		}) {
			w.Names, w.Seasons = nil, nil
			out = append(out, w)
		}
	}
	return out, m.err
}

func (m *fakeTMDb) Work(_ context.Context, kind string, id int) (tmdb.Work, error) {
	if m.err != nil {
		return tmdb.Work{}, m.err
	}
	for _, w := range m.works {
		if w.Kind == kind && w.ID == id {
			return w, nil
		}
	}
	return tmdb.Work{}, tmdb.ErrNotFound
}

func (m *fakeTMDb) Episodes(_ context.Context, _, season int) ([]tmdb.Episode, error) {
	return m.episodes[season], m.err
}

type fakeAI struct {
	answer ai.Answer
	err    error
	asked  [][]string
}

func (a *fakeAI) Identify(_ context.Context, paths []string) (ai.Answer, error) {
	a.asked = append(a.asked, paths)
	return a.answer, a.err
}

func movie(id int, title string, year int, names ...string) tmdb.Work {
	return tmdb.Work{Kind: KindMovie, ID: id, Title: title, OriginalTitle: title, Year: year, Names: names, Language: "zh", Genres: []int{28}}
}

func votes(w tmdb.Work, n int) tmdb.Work {
	w.Votes = n
	return w
}

func series(id int, title string, year int, seasons ...tmdb.Season) tmdb.Work {
	return tmdb.Work{Kind: KindSeries, ID: id, Title: title, OriginalTitle: title, Year: year, Seasons: seasons, Language: "ja", Genres: []int{genreAnimation}}
}

func TestSimilarity(t *testing.T) {
	for _, c := range []struct {
		a, b string
		same bool
	}{
		{"The Wandering Earth II", "The Wandering Earth 2", true}, {"Spider-Man: No Way Home", "spider man no way home", true},
		{"流浪地球", "流浪地球2", false}, {"无间道", "无间道Ⅱ", false}, {"X战警", "X战警", true}, {"86", "86", true},
	} {
		if got := similarity(c.a, c.b); (got == 1) != c.same || !c.same && got != 0 {
			t.Errorf("%s / %s：%.2f", c.a, c.b, got)
		}
	}
	if got := similarity("Kingdom of Heavn", "Kingdom of Heaven"); got < 0.9 || got == 1 {
		t.Errorf("错一个字母：%.2f", got)
	}
}

func TestResolve(t *testing.T) {
	meta := &fakeTMDb{
		works: []tmdb.Work{
			movie(1, "无间道", 2002, "Infernal Affairs"), movie(2, "无间道2", 2003), movie(3, "翻拍片", 1990), movie(4, "翻拍片", 2015),
			votes(movie(30, "有重复", 2010), 900), votes(movie(31, "有重复", 2010), 2), votes(movie(32, "分不开", 2010), 90), votes(movie(33, "分不开", 2010), 20),
			votes(movie(34, "冷门片", 2012), 0), votes(movie(35, "冷门片名", 2012), 9000),
			movie(5, "速度与激情 10", 2023), movie(7, "独一无二", 2011),
			series(1, "同号剧集", 2011, tmdb.Season{Number: 1, Episodes: 10, Year: 2011}),
			series(20, "长篇动画", 1999, tmdb.Season{Number: 0, Episodes: 5}, tmdb.Season{Number: 1, Episodes: 12, Year: 1999}, tmdb.Season{Number: 2, Episodes: 12, Year: 2001}),
			series(21, "某综艺", 2020, tmdb.Season{Number: 1, Episodes: 3, Year: 2020}, tmdb.Season{Number: 2, Episodes: 3, Year: 2024}),
		},
		episodes: map[int][]tmdb.Episode{2: {{Number: 1, Date: "2024-01-05"}, {Number: 2, Date: "2024-01-12"}}},
	}
	one, four, five := 1, 4, 5
	for _, c := range []struct {
		name   string
		path   string
		answer *ai.Answer
		want   string // 状态 来源 编号 季 集，或者 状态 原因
	}{
		{"片名年份都对", "无间道.2002.1080p.mkv", nil, "done rule 1"},
		{"用别名", "Infernal.Affairs.2002.mkv", nil, "done rule 1"},
		{"差一年", "无间道 (2003).mkv", nil, "done rule 1"},
		{"差两年", "无间道 (2005).mkv", nil, "failed not_found"},
		{"没写年份不够 90 分", "独一无二.mkv", nil, "failed low_score"},
		{"查不到", "没有这部片.2002.mkv", nil, "failed not_found"},
		{"同名没写年份", "翻拍片.mkv", nil, "failed ambiguous"},
		{"同名有年份", "翻拍片.2015.mkv", nil, "done rule 4"},
		{"重复的条目看评分人数", "有重复.2010.mkv", nil, "done rule 30"},
		{"评分人数差不多", "分不开.2010.mkv", nil, "failed ambiguous"},
		{"名气大的不顶替更像的", "冷门片.2012.mkv", nil, "done rule 34"},
		{"编号", "随便什么 {tmdb-2}.mkv", nil, "done id 2"},
		{"编号和剧集重号时看片名", "同号剧集 {tmdb-1}.mkv", nil, "failed episode"},
		{"剧集编号", "同号剧集 {tmdb-1}/S01E04.mkv", nil, "done id 1 1 4"},
		{"编号查不到就按片名", "无间道 (2002) {tmdb-999}.mkv", nil, "done rule 1"},
		{"剧集", "长篇动画 (1999)/S02E03.mkv", nil, "done rule 20 2 3"},
		{"年份是某一季的", "长篇动画.2001.S02E03.mkv", nil, "done rule 20 2 3"},
		{"没有这一集", "长篇动画 (1999)/S02E30.mkv", nil, "failed episode"},
		{"季数不明", "长篇动画 (1999)/最终季/05.mkv", nil, "failed episode"},
		{"特别篇不猜", "长篇动画 (1999)/长篇动画 SP1.mkv", nil, "failed episode"},
		{"花絮", "长篇动画 (1999)/[组] 长篇动画 [NCOP].mkv", nil, "skipped"},
		{"综艺按日期", "某综艺 (2020)/某综艺.20240112.mkv", nil, "done rule 21 2 2"},
		{"数字是续集", "速度与激情 (2023)/速度与激情10.mkv", nil, "done rule 5"},

		{"AI 补年份", "独一无二.mkv", &ai.Answer{Certain: true, Kind: KindMovie, Title: "独一无二", Year: 2011}, "done ai 7"},
		{"AI 补的年份不能区分同名", "翻拍片.mkv", &ai.Answer{Certain: true, Kind: KindMovie, Title: "翻拍片", Year: 2015}, "failed ambiguous"},
		{"AI 不确定", "a1b2.mkv", &ai.Answer{Kind: KindMovie, Title: "无间道", Year: 2002}, "failed not_found"},
		{"AI 编的查不到", "a1b2.mkv", &ai.Answer{Certain: true, Kind: KindMovie, Title: "不存在", Year: 2002}, "failed not_found"},
	} {
		assistant := &fakeAI{err: ai.ErrNotConfigured}
		if c.answer != nil {
			assistant = &fakeAI{answer: *c.answer}
		}
		i := NewIdentifier(nil, nil, meta, assistant, slog.New(slog.DiscardHandler))
		folders := strings.Split(c.path, "/")
		name := folders[len(folders)-1]
		p := Parse(folders[:len(folders)-1], name)
		v := &video{name: name, path: c.path, parsed: p}
		if err := i.resolve(t.Context(), []*video{v}); err != nil {
			t.Fatal(c.name, err)
		}
		if got := describe(v); got != c.want {
			t.Errorf("%s：%s，应为 %s（%d 分）", c.name, got, c.want, v.score)
		}
	}

	// 总集数换算到季：第 2 季第 2 集；AI 补季和集。
	meta.episodes[2] = []tmdb.Episode{{Number: 1}, {Number: 2}}
	i := NewIdentifier(nil, nil, meta, &fakeAI{answer: ai.Answer{Certain: true, Kind: KindSeries, Title: "长篇动画", Year: 1999, Files: []struct {
		Index   int  `json:"index"`
		Season  *int `json:"season"`
		Episode *int `json:"episode"`
	}{{0, &one, &five}, {1, &one, &four}}}}, slog.New(slog.DiscardHandler))
	total := &video{parsed: Parse([]string{"长篇动画 (1999)"}, "14.mkv")}
	final := &video{parsed: Parse([]string{"长篇动画 (1999)", "最终季"}, "04.mkv")}
	special := &video{parsed: Parse([]string{"长篇动画 (1999)"}, "长篇动画 SP.mkv")}
	if err := i.resolve(t.Context(), []*video{total, special, final}); err != nil {
		t.Fatal(err)
	}
	if got := []string{describe(total), describe(special), describe(final)}; !slices.Equal(got, []string{"done rule 20 2 2", "done ai 20 1 5", "done ai 20 1 4"}) {
		t.Errorf("换算和补全：%q", got)
	}
}

func describe(v *video) string {
	if v.status != "done" {
		return strings.TrimSpace(v.status + " " + v.reason)
	}
	out := []string{v.status, v.source, strconv.Itoa(v.work.ID)}
	if v.work.Kind == KindSeries {
		out = append(out, strconv.Itoa(v.season), strconv.Itoa(v.episode))
	}
	return strings.Join(out, " ")
}

// identified 准备好扫描完的待整理，返回识别器。
func (f *fixture) identified(meta *fakeTMDb) *Identifier {
	f.Helper()
	f.must(f.Enable(f.Context(), f.account))
	f.rescan()
	return NewIdentifier(f.pool, f.disk, meta, &fakeAI{err: ai.ErrNotConfigured}, slog.New(slog.DiscardHandler))
}

func (f *fixture) rescan() {
	f.Helper()
	f.must(f.Start(f.Context(), f.account))
	f.work()
	f.later(settleAfter)
	if sc, _ := f.work(); sc.Status != "done" {
		f.Fatalf("扫描没有结束 %+v", sc)
	}
}

func TestIdentify(t *testing.T) {
	f := newFixture(t)
	d := f.disk
	meta := &fakeTMDb{works: []tmdb.Work{movie(1, "甲片", 2001), movie(2, "乙片", 2002),
		series(3, "某剧", 2010, tmdb.Season{Number: 1, Episodes: 3, Year: 2010})}}
	d.put("10", "1", "整组失败")
	d.put("11", "10", "x1y2.mkv")
	d.put("20", "1", "合集")
	d.put("21", "20", "甲片.2001.mkv")
	d.put("22", "20", "甲片.2001.chs.srt")
	d.put("23", "20", "认不出.1999.mkv")
	d.put("24", "20", "认不出.1999.chs.srt")
	d.put("30", "1", "乙片.2002.mkv")
	d.put("40", "1", "某剧 (2010)")
	d.put("41", "40", "Season 1")
	d.put("42", "41", "02.mkv")
	d.put("43", "40", "预告.mkv")
	d.put("50", "1", "散放的.mkv")
	d.put("60", "1", "只有花絮")
	d.put("61", "60", "花絮.mkv")
	d.put("51", "1", "散放的.chs.srt")
	i := f.identified(meta)

	// TMDb 连不上不算失败，也不移动。只有花絮的不用查，直接移走。
	meta.err = tmdb.ErrUnavailable
	f.must(i.Work(t.Context()))
	f.expect("02.mkv identify pending tmdb_down", "x1y2.mkv identify pending tmdb_down", "乙片.2002.mkv identify pending tmdb_down",
		"散放的.mkv identify pending tmdb_down", "甲片.2001.mkv identify pending tmdb_down", "花絮.mkv identify failed extra",
		"认不出.1999.mkv identify pending tmdb_down", "预告.mkv identify pending tmdb_down")
	meta.err = nil
	searches := len(meta.searches)
	f.must(i.Work(t.Context()))
	if len(meta.searches) != searches {
		t.Error("没到时间就重试了")
	}

	if !slices.Equal(d.moves, []string{"60→9002"}) {
		t.Fatalf("移动了 %q", d.moves)
	}

	// 只读时识别但不移动。
	f.must(i.Retry(t.Context()))
	i.ReadOnly = true
	f.must(i.Work(t.Context()))
	want := []string{"02.mkv probe pending", "x1y2.mkv identify failed not_found", "乙片.2002.mkv probe pending", "散放的.mkv identify failed not_found",
		"甲片.2001.mkv probe pending", "花絮.mkv identify failed extra", "认不出.1999.mkv identify failed not_found", "预告.mkv identify skipped"}
	f.expect(want...)
	if len(d.moves) != 1 {
		t.Fatalf("只读时移动了 %q", d.moves)
	}

	// 风控时停下账号，不丢记录，期间不能扫描；用户点继续后接着移。
	i.ReadOnly = false
	d.moveErr = p115.ErrBlocked
	f.must(i.Work(t.Context()))
	if err := f.Start(t.Context(), f.account); !errors.Is(err, ErrMoving) {
		t.Errorf("移到一半时扫描：%v", err)
	}
	d.moveErr = nil
	f.must(i.Work(t.Context()))
	if stopped, err := f.Stopped(t.Context()); err != nil || len(stopped) != 1 || len(d.moves) != 1 {
		t.Errorf("没点继续：停下 %+v，移动 %q，%v", stopped, d.moves, err)
	}
	f.must(f.ResumeAccount(t.Context(), f.account))
	f.must(i.Work(t.Context()))
	unmatched := "9002"
	if f.disk.files[unmatched].Name != "Foyer 未识别" {
		t.Fatal("未识别目录不对")
	}
	var split string
	for id, file := range d.files {
		if file.ParentID == unmatched && file.Name == "合集" {
			split = id
		}
	}
	for id, parent := range map[string]string{"10": unmatched, "11": "10", "20": "1", "21": "20", "22": "20", "23": split, "24": split,
		"30": "1", "40": "1", "43": "40", "50": unmatched, "51": unmatched, "60": unmatched} {
		if got := d.files[id].ParentID; got != parent {
			t.Errorf("%s 在 %s，应在 %s", d.files[id].Name, got, parent)
		}
	}
	moves := len(d.moves)
	f.must(i.Work(t.Context()))
	if len(d.moves) != moves {
		t.Errorf("重复移动 %q", d.moves[moves:])
	}

	// 移走之后再扫描，待处理里还在。
	f.rescan()
	f.expect(want...)
	pending, err := i.Pending(t.Context())
	f.must(err)
	if len(pending) != 4 {
		t.Fatalf("待处理 %+v", pending)
	}

	// 人工匹配后继续往下走，重复提交要报错。
	var id int64
	f.must(f.pool.QueryRow(t.Context(), `SELECT id FROM drive_files WHERE file_id = '11'`).Scan(&id))
	if err := i.Match(t.Context(), KindSeries, 3, []PendingFile{{ID: id}}); !errors.Is(err, ErrNeedEpisode) {
		t.Errorf("没填季集：%v", err)
	}
	season, episode := 1, 1
	f.must(i.Match(t.Context(), KindSeries, 3, []PendingFile{{ID: id, Season: &season, Episode: &episode}}))
	if err := i.Match(t.Context(), KindMovie, 1, []PendingFile{{ID: id}}); !errors.Is(err, ErrHandled) {
		t.Errorf("重复匹配：%v", err)
	}
	var source, library string
	f.must(f.pool.QueryRow(t.Context(), `
		SELECT m.source, l.key FROM file_matches m JOIN works w ON w.id = m.work_id JOIN libraries l ON l.id = w.library_id WHERE m.file_id = $1`, id).Scan(&source, &library))
	if source != "manual" || library != "series_anime" {
		t.Errorf("匹配结果 %s %s", source, library)
	}

	// 用户把失败的移回待整理，重新识别。
	meta.works = append(meta.works, movie(9, "散放的", 2000, "认不出"))
	file := d.files["50"]
	file.ParentID = "1"
	d.files["50"] = file
	file = d.files["23"]
	file.ParentID, file.Name = "20", "甲片.2001.v2.mkv"
	d.files["23"] = file
	f.rescan()
	f.must(i.Work(t.Context()))
	f.expect("02.mkv probe pending", "x1y2.mkv probe pending", "乙片.2002.mkv probe pending", "散放的.mkv identify failed low_score",
		"甲片.2001.mkv probe pending", "甲片.2001.v2.mkv probe pending", "花絮.mkv identify failed extra", "预告.mkv identify skipped")
}

// 用户在 115 上删掉“未识别”里的东西后，待处理里也不再有。
func TestUnmatchedRemoved(t *testing.T) {
	f := newFixture(t)
	f.disk.put("10", "1", "认不出")
	f.disk.put("11", "10", "x1y2.mkv")
	f.disk.put("20", "1", "z9.mkv")
	i := f.identified(&fakeTMDb{})
	f.must(i.Work(t.Context()))
	delete(f.disk.files, "10")
	delete(f.disk.files, "11")
	f.rescan()
	f.expect("z9.mkv identify failed not_found")
}

func TestSubtitleOwner(t *testing.T) {
	videos := []string{"某剧.S01E01.1080p.mkv", "某剧.S01E02.1080p.mkv"}
	for name, want := range map[string]int{"某剧.S01E02.1080p.chs.srt": 1, "某剧 S01E01 中文字幕.ass": 0, "说明.srt": -1} {
		if got := subtitleOwner(name, videos); got != want {
			t.Errorf("%s → %d，应为 %d", name, got, want)
		}
	}
	if subtitleOwner("随便.srt", videos[:1]) != 0 {
		t.Error("只有一个视频时应归它")
	}
}
