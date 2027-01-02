package library

import (
	"slices"
	"testing"

	"github.com/jackc/pgx/v5"

	"github.com/Alumos/foyer/internal/tmdb"
	p115 "github.com/Alumos/foyer/p115client-go"
)

// change 改动网盘里的一个文件。
func (f *fixture) change(id string, do func(*p115.File)) {
	file := f.disk.files[id]
	do(&file)
	f.disk.files[id] = file
}

// match 返回一个文件识别成的作品编号、来源和季集。
func (f *fixture) match(driveID string) (out struct {
	TMDbID          int
	Source          string
	Season, Episode int
}) {
	f.Helper()
	f.must(f.pool.QueryRow(f.Context(), `
		SELECT coalesce(w.tmdb_id, 0), m.source, coalesce(m.season, -1), coalesce(m.episode, -1)
		FROM drive_files f JOIN file_matches m ON m.file_id = f.id LEFT JOIN works w ON w.id = m.work_id WHERE f.file_id = $1`, driveID).
		Scan(&out.TMDbID, &out.Source, &out.Season, &out.Episode))
	return out
}

// enter 把现有的文件都记为已进媒体库。
func (f *fixture) enter() {
	f.Helper()
	f.must(pgx.BeginFunc(f.Context(), f.pool, func(tx pgx.Tx) error {
		rows, err := tx.Query(f.Context(), `SELECT id FROM drive_files`)
		if err != nil {
			return err
		}
		files, err := pgx.CollectRows(rows, pgx.RowTo[int64])
		if err != nil {
			return err
		}
		return enterLibrary(f.Context(), tx, f.account, "1", "x", files)
	}))
}

func (f *fixture) fileID(driveID string) (id int64) {
	f.Helper()
	f.must(f.pool.QueryRow(f.Context(), `SELECT id FROM drive_files WHERE file_id = $1`, driveID).Scan(&id))
	return id
}

// 风控停下的是账号。停下时正在读的文件移走、换内容后，没点继续也不能接着探测。
func TestStopSurvivesFileChange(t *testing.T) {
	p := newProbeFixture(t)
	p.disk.put("10", "1", "甲 (2001).mkv")
	p.disk.put("11", "1", "乙 (2002).mkv")
	works := []tmdb.Work{movie(1, "甲", 2001), movie(2, "乙", 2002)}
	p.settleAll(works...)
	p.disk.err = p115.ErrBlocked
	p.inspectAll()
	p.disk.err = nil
	delete(p.disk.files, "10")
	p.change("11", func(f *p115.File) { f.SHA1 = "new" })
	p.settleAll(works...)
	p.disk.links = nil
	p.inspectAll()
	p.expect("乙 (2002).mkv probe pending")
	if len(p.disk.links) != 0 {
		t.Errorf("没点继续就请求了 %q", p.disk.links)
	}
	p.must(p.ResumeAccount(t.Context(), p.account))
	p.inspectAll()
	p.expect("乙 (2002).mkv organize pending")
}

// 文件名、中间的文件夹和第一层文件夹改名后都要重新识别，内容没变的不重新探测。
func TestRenamedIsIdentifiedAgain(t *testing.T) {
	p := newProbeFixture(t)
	p.disk.put("10", "1", "甲 (2001).mkv")
	p.disk.put("20", "1", "甲 (2001)")
	p.disk.put("21", "20", "1080p.mkv")
	p.disk.put("30", "1", "合集")
	p.disk.put("31", "30", "甲 (2001)")
	p.disk.put("32", "31", "1080p.mkv")
	works := []tmdb.Work{movie(1, "甲", 2001), movie(2, "乙", 2002)}
	p.settleAll(works...)
	p.inspectAll()
	for _, id := range []string{"10", "21", "32"} {
		if got := p.match(id); got.TMDbID != 1 {
			t.Fatalf("%s 开始时认成 %+v", id, got)
		}
	}
	p.disk.links = nil
	for id, name := range map[string]string{"10": "乙 (2002).mkv", "20": "乙 (2002)", "31": "乙 (2002)"} {
		p.change(id, func(f *p115.File) { f.Name = name })
	}
	p.settleAll(works...)
	p.inspectAll()
	for _, id := range []string{"10", "21", "32"} {
		if got := p.match(id); got.TMDbID != 2 {
			t.Errorf("%s 改名后仍是 %+v", id, got)
		}
	}
	p.expect("1080p.mkv organize pending", "1080p.mkv organize pending", "乙 (2002).mkv organize pending")
	if len(p.disk.links) != 0 {
		t.Errorf("内容没变却重新探测 %q", p.disk.links)
	}
}

// 手动匹配始终优先：换内容、改名都保留，只有新写了别的 TMDb 编号才重新识别。
func TestManualMatchIsKept(t *testing.T) {
	p := newProbeFixture(t)
	p.disk.put("10", "1", "认不出")
	p.disk.put("11", "10", "x1 {tmdb-999}.mkv")
	works := []tmdb.Work{movie(1, "甲", 2001), movie(2, "乙", 2002),
		series(3, "某剧", 2010, tmdb.Season{Number: 1, Episodes: 3, Year: 2010})}
	p.settleAll(works...)
	i := NewIdentifier(p.fixture.pool, p.disk, &fakeTMDb{works: works}, nil, p.fixture.log)
	season, episode := 1, 2
	p.must(i.Match(t.Context(), KindSeries, 3, []PendingFile{{ID: p.fileID("11"), Season: &season, Episode: &episode}}))
	p.inspectAll()
	p.change("10", func(f *p115.File) { f.ParentID = "1" })
	kept := func(when string) {
		t.Helper()
		if got := p.match("11"); got.TMDbID != 3 || got.Source != "manual" || got.Season != 1 || got.Episode != 2 {
			t.Errorf("%s：%+v", when, got)
		}
	}

	p.change("11", func(f *p115.File) { f.SHA1 = "new" })
	p.disk.links = nil
	p.settleAll(works...)
	kept("换内容")
	p.expect("x1 {tmdb-999}.mkv probe pending")
	p.inspectAll()
	if len(p.disk.links) != 1 {
		t.Errorf("换了内容应重新探测一次，实际 %q", p.disk.links)
	}

	p.change("11", func(f *p115.File) { f.Name = "甲 (2001) {tmdb-999}.mkv" })
	p.settleAll(works...)
	kept("改文件名")
	p.change("10", func(f *p115.File) { f.Name = "甲 (2001)" })
	p.settleAll(works...)
	kept("改文件夹名")
	p.expect("甲 (2001) {tmdb-999}.mkv organize pending")

	p.change("11", func(f *p115.File) { f.Name = "x1 {tmdb-2}.mkv" })
	p.settleAll(works...)
	if got := p.match("11"); got.TMDbID != 2 || got.Source != "id" {
		t.Errorf("写了编号：%+v", got)
	}
}

// 手动匹配的原盘换了内容，只重新探测。
func TestManualDiscIsKept(t *testing.T) {
	p := newProbeFixture(t)
	streams := p.putDisc("100", "1", "x1y2")
	p.disk.put("m1", "10000", "00800.mpls")
	p.disk.put("s1", streams, "00001.m2ts")
	p.write("m1", playlist("00001", 7200))
	works := []tmdb.Work{movie(1, "甲", 2001)}
	p.settleAll(works...)
	i := NewIdentifier(p.fixture.pool, p.disk, &fakeTMDb{works: works}, nil, p.fixture.log)
	p.must(i.Match(t.Context(), KindMovie, 1, []PendingFile{{ID: p.fileID("100")}}))
	p.change("100", func(f *p115.File) { f.ParentID = "1" })
	p.disk.put("s2", streams, "00002.m2ts")
	p.settleAll(works...)
	if got := p.match("100"); got.TMDbID != 1 || got.Source != "manual" {
		t.Errorf("换内容后 %+v", got)
	}
	p.expect("x1y2 probe pending")
}

// 分类在进媒体库以前按当前设置重算，手动指定的和已进媒体库的不动。
func TestCategoryFollowsSettings(t *testing.T) {
	f := newFixture(t)
	meta := &fakeTMDb{works: []tmdb.Work{movie(1, "甲", 2001)}}
	f.disk.put("10", "1", "甲 (2001).mkv")
	i := f.identified(meta)
	category := func(want string) {
		t.Helper()
		var key string
		f.must(f.pool.QueryRow(t.Context(), `SELECT l.key FROM works w JOIN libraries l ON l.id = w.library_id`).Scan(&key))
		if key != want {
			t.Errorf("分类 %s，应为 %s", key, want)
		}
	}
	again := func() {
		t.Helper()
		f.exec(`DELETE FROM file_steps`)
		f.rescan()
		f.must(i.Work(t.Context()))
	}
	f.must(i.Work(t.Context()))
	category("movie_chinese")

	// 文件删掉后停用这个分类，再放进来。
	delete(f.disk.files, "10")
	f.rescan()
	f.exec(`UPDATE libraries SET enabled = false WHERE key = 'movie_chinese'`)
	f.disk.put("11", "1", "甲 (2001).mkv")
	f.rescan()
	f.must(i.Work(t.Context()))
	category("movie_other")

	f.exec(`UPDATE libraries SET enabled = true`)
	f.exec(`UPDATE works SET library_manual = true`)
	again()
	category("movie_other")

	f.exec(`UPDATE works SET library_manual = false`)
	f.enter()
	f.change("11", func(f *p115.File) { f.ParentID = "500" })
	f.disk.put("12", "1", "甲 (2001) 2160p.mkv")
	f.rescan()
	f.must(i.Work(t.Context()))
	category("movie_other")
}

// 和 BDMV 并排的字幕要记下来；整套原盘移走时，字幕跟着文件夹走。
func TestDiscSubtitles(t *testing.T) {
	p := newProbeFixture(t)
	streams := p.putDisc("100", "1", "认不出的盘")
	p.disk.put("s1", streams, "00001.m2ts")
	p.disk.put("t1", "100", "认不出的盘.chs.srt")
	p.disk.put("t2", "1000", "里面的.srt")
	p.disk.put("200", "1", "合集")
	streams = p.putDisc("201", "200", "另一套认不出的盘")
	p.disk.put("s2", streams, "00001.m2ts")
	p.disk.put("t3", "201", "随便.srt")
	p.disk.put("202", "200", "甲 (2001).mkv")
	p.settleAll(movie(1, "甲", 2001))

	var names []string
	p.must(p.fixture.pool.QueryRow(t.Context(), `SELECT array_agg(name ORDER BY name) FROM drive_files WHERE kind = 'subtitle'`).Scan(&names))
	slices.Sort(names)
	if want := []string{"认不出的盘.chs.srt", "随便.srt"}; !slices.Equal(names, want) {
		t.Errorf("记下的字幕 %q", names)
	}
	for id, parent := range map[string]string{"t1": "100", "t3": "201", "202": "200"} {
		if got := p.disk.files[id].ParentID; got != parent {
			t.Errorf("%s 被移到 %s", p.disk.files[id].Name, got)
		}
	}
	if p.disk.files["100"].ParentID != "9002" || p.disk.files["201"].ParentID == "200" {
		t.Errorf("原盘没有移走：%q", p.disk.moves)
	}
}

// 已进媒体库的，重新扫描后识别、探测的记录都还在；移回待整理的重新整理。
func TestLibraryRecordsSurviveScan(t *testing.T) {
	p := newProbeFixture(t)
	p.disk.put("10", "1", "甲 (2001)")
	p.disk.put("11", "10", "甲 (2001).mkv")
	p.disk.put("12", "10", "甲 (2001).chs.srt")
	p.disk.put("20", "1", "乙 (2002).mkv")
	works := []tmdb.Work{movie(1, "甲", 2001), movie(2, "乙", 2002)}
	p.settleAll(works...)
	p.inspectAll()

	// 整理到一半时不能扫描。
	p.exec(`INSERT INTO organize_runs (account_id, work_id, kind, status, files, plan) SELECT $1, min(id), 'organize', 'running', '{}', '{}' FROM works`, p.account)
	if err := p.Start(t.Context(), p.account); err != ErrMoving {
		t.Errorf("整理时扫描：%v", err)
	}
	p.exec(`DELETE FROM organize_runs`)
	p.enter()
	p.exec(`UPDATE file_steps SET status = 'done' WHERE step = 'organize'`)
	for _, id := range []string{"11", "12", "20"} {
		p.change(id, func(f *p115.File) { f.ParentID = "500" })
	}
	// 原来的文件夹又出现，也不能影响已进媒体库的。
	p.settleAll(works...)
	p.expect("乙 (2002).mkv organize done", "甲 (2001).mkv organize done")
	var files, matches int
	p.must(p.fixture.pool.QueryRow(t.Context(), `SELECT (SELECT count(*) FROM drive_files), (SELECT count(*) FROM file_matches)`).Scan(&files, &matches))
	if files != 3 || matches != 2 {
		t.Errorf("剩下 %d 个文件、%d 条识别", files, matches)
	}

	p.change("20", func(f *p115.File) { f.ParentID = "1" })
	p.disk.links = nil
	p.settleAll(works...)
	p.inspectAll()
	p.expect("乙 (2002).mkv organize pending", "甲 (2001).mkv organize done")
	if len(p.disk.links) != 0 {
		t.Errorf("移回后重新探测了 %q", p.disk.links)
	}
}
