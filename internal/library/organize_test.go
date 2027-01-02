package library

import (
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/Alumos/foyer/internal/tmdb"
	p115 "github.com/Alumos/foyer/p115client-go"
)

type organizeFixture struct {
	*probeFixture
	*Organizer
}

// newOrganizeFixture 准备好识别、探测完的待整理。put 放进要整理的文件。
func newOrganizeFixture(t *testing.T, put func(d *fakeDrive), works ...tmdb.Work) *organizeFixture {
	t.Helper()
	p := newProbeFixture(t)
	put(p.disk)
	o := &organizeFixture{p, NewOrganizer(p.fixture.pool, p.disk, slog.New(slog.DiscardHandler))}
	p.settleAll(works...)
	p.inspectAll()
	return o
}

func (o *organizeFixture) organize() {
	o.Helper()
	o.must(o.Organizer.Work(o.Context()))
}

// confirm 确认全部计划并执行。
func (o *organizeFixture) confirm() {
	o.Helper()
	var ids []int64
	o.must(o.fixture.pool.QueryRow(o.Context(), `SELECT coalesce(array_agg(id), '{}') FROM organize_runs WHERE status = 'planned'`).Scan(&ids))
	n, err := o.Confirm(o.Context(), ids)
	o.must(err)
	if n == 0 {
		o.Fatalf("没有计划可以执行：%q", o.steps())
	}
	o.organize()
}

// tree 返回网盘里一个目录下的全部文件路径，空文件夹以 / 结尾。
func (o *organizeFixture) tree(name string) []string {
	out := []string{}
	var visit func(id, path string) bool
	visit = func(id, path string) bool {
		any := false
		for _, f := range o.disk.files {
			if f.ParentID != id {
				continue
			}
			any = true
			if !f.Dir {
				out = append(out, path+f.Name)
			} else if !visit(f.ID, path+f.Name+"/") {
				out = append(out, path+f.Name+"/")
			}
		}
		return any
	}
	for _, f := range o.disk.files {
		if f.ParentID == "0" && f.Name == name {
			visit(f.ID, "")
		}
	}
	slices.Sort(out)
	return out
}

func (o *organizeFixture) wantTree(name string, want ...string) {
	o.Helper()
	slices.Sort(want)
	if got := o.tree(name); !slices.Equal(got, want) {
		o.Errorf("%s 里是\n%s\n应为\n%s", name, strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

func (o *organizeFixture) runs(status string) (ids []int64) {
	o.Helper()
	o.must(o.fixture.pool.QueryRow(o.Context(), `SELECT coalesce(array_agg(id ORDER BY id), '{}') FROM organize_runs WHERE status = $1`, status).Scan(&ids))
	return ids
}

func putFilm(d *fakeDrive) {
	d.put("10", "1", "甲片 2001 压制")
	d.put("11", "10", "甲片.2001.2160p.DV.BluRay-ABC.mkv")
	d.put("12", "10", "甲片.2001.chs.srt")
	d.put("13", "10", "别的名字.cht.srt")
	d.put("14", "10", "说明.txt")
	d.put("15", "10", "poster.jpg")
	d.put("16", "10", "Extras")
	d.put("17", "16", "预告.mkv")
	d.put("18", "10", "原声.flac")
}

const (
	filmDir  = "华语电影/甲片 (2001) {tmdb-1}/"
	filmName = "甲片 (2001) {tmdb-1} - 2160p.BluRay.HDR10-ABC"
)

var filmTree = []string{filmDir + filmName + ".mkv", filmDir + filmName + ".zh-CN.srt", filmDir + filmName + ".zh-TW.srt",
	filmDir + "extras/预告.mkv", filmDir + "其他/原声.flac"}

func TestOrganizeAndUndo(t *testing.T) {
	o := newOrganizeFixture(t, putFilm, movie(1, "甲片", 2001))
	before := o.tree("Foyer 待整理")

	// 只做计划时不动网盘，没确认也不执行。
	o.ReadOnly = true
	o.organize()
	if _, err := o.Confirm(t.Context(), o.runs("planned")); !errors.Is(err, ErrReadOnly) {
		t.Errorf("只读时确认：%v", err)
	}
	o.ReadOnly = false
	o.organize()
	o.organize()
	if len(o.runs("planned")) != 1 {
		t.Fatalf("计划 %v，步骤 %q", o.runs("planned"), o.steps())
	}
	if o.wantTree("Foyer 待整理", before...); len(o.disk.moves)+o.disk.renames+len(o.disk.trash) != 0 {
		t.Fatalf("没确认就动了文件：%q", o.disk.moves)
	}

	o.confirm()
	o.wantTree("Foyer 待整理")
	o.wantTree("Foyer 媒体库", filmTree...)
	if !slices.Equal(o.disk.trash, []string{"甲片 2001 压制"}) {
		t.Errorf("回收站 %q", o.disk.trash)
	}
	o.expect(filmName+".mkv organize done", "预告.mkv identify skipped")
	var paths []string
	o.must(o.fixture.pool.QueryRow(t.Context(), `SELECT array_agg(path || ' ' || original_name ORDER BY path) FROM subtitles`).Scan(&paths))
	if want := []string{filmDir + filmName + ".zh-CN.srt 甲片.2001.chs.srt", filmDir + filmName + ".zh-TW.srt 别的名字.cht.srt"}; !slices.Equal(paths, want) {
		t.Errorf("字幕 %q", paths)
	}

	// 整理完再扫描，记录都在，也不会再动。
	moves := len(o.disk.moves)
	o.settleAll()
	o.organize()
	o.expect(filmName+".mkv organize done", "预告.mkv identify skipped")
	if len(o.disk.moves) != moves {
		t.Errorf("又移动了 %q", o.disk.moves[moves:])
	}

	// 撤回后名称和位置都还原，没用的文件留在回收站，也不会自动再整理。
	id := o.runs("done")[0]
	o.must(o.Undo(t.Context(), id))
	if err := o.Undo(t.Context(), id); !errors.Is(err, ErrNoUndo) {
		t.Errorf("重复撤回：%v", err)
	}
	o.organize()
	back := slices.DeleteFunc(slices.Clone(before), func(s string) bool { return strings.HasSuffix(s, ".txt") || strings.HasSuffix(s, ".jpg") })
	o.wantTree("Foyer 待整理", back...)
	o.wantTree("Foyer 媒体库", "华语电影/")
	undone := []string{"甲片.2001.2160p.DV.BluRay-ABC.mkv organize failed undone", "预告.mkv identify skipped"}
	o.expect(undone...)
	o.settleAll()
	o.organize()
	o.expect(undone...)

	// 用户要求重新整理。
	o.must(o.Again(t.Context(), []int64{o.fileID("11")}))
	o.organize()
	o.confirm()
	o.wantTree("Foyer 待整理")
	o.wantTree("Foyer 媒体库", filmTree...)
}

// 在每一步之后中断，再接着做，结果都一样，而且不会重复动文件。
func TestOrganizeResumes(t *testing.T) {
	fail := errors.New("断线")
	for name, breaks := range map[string]func(d *fakeDrive){
		"改名时出错": func(d *fakeDrive) { d.renameErr = fail },
		"移动时出错": func(d *fakeDrive) { d.moveErr = fail },
		"清理时出错": func(d *fakeDrive) { d.deleteErr = fail },
	} {
		t.Run(name, func(t *testing.T) {
			o := newOrganizeFixture(t, putFilm, movie(1, "甲片", 2001))
			o.organize()
			breaks(o.disk)
			o.confirm()
			if err := o.Start(t.Context(), o.account); !errors.Is(err, ErrMoving) {
				t.Errorf("没做完时扫描：%v", err)
			}
			o.disk.renameErr, o.disk.moveErr, o.disk.deleteErr = nil, nil, nil
			o.exec(`UPDATE organize_runs SET next_at = NULL`)
			o.organize()
			o.wantTree("Foyer 待整理")
			o.wantTree("Foyer 媒体库", filmTree...)
			moved := map[string]int{}
			for _, m := range o.disk.moves {
				moved[m]++
			}
			for m, n := range moved {
				if n > 1 {
					t.Errorf("%s 移动了 %d 次", m, n)
				}
			}
		})
	}
}

// 撤回到一半，影片被用户在 115 里删掉了：把剩下的做完，不能一直占着账号。
func TestUndoWithoutVideo(t *testing.T) {
	o := newOrganizeFixture(t, putFilm, movie(1, "甲片", 2001))
	o.organize()
	o.confirm()
	o.disk.moveErr = errors.New("断线")
	o.must(o.Undo(t.Context(), o.runs("done")...))
	o.organize()
	o.disk.moveErr = nil
	for _, f := range o.disk.files {
		if f.Dir && f.Name == "甲片 2001 压制" {
			sub := o.disk.files["12"]
			sub.ParentID = f.ID
			o.disk.files["12"] = sub
		}
	}
	o.disk.remove("11")
	o.exec(`UPDATE organize_runs SET next_at = NULL`)
	o.organize()
	if got := o.runs("running"); len(got) > 0 {
		t.Errorf("还在执行 %v", got)
	}
	o.wantTree("Foyer 待整理", "甲片 2001 压制/Extras/预告.mkv", "甲片 2001 压制/别的名字.cht.srt", "甲片 2001 压制/原声.flac", "甲片 2001 压制/甲片.2001.chs.srt")
	o.must(o.Start(t.Context(), o.account))
}

// 风控时停下账号，点继续后接着做；一直出错的算失败，留在待整理。
func TestOrganizeStops(t *testing.T) {
	o := newOrganizeFixture(t, putFilm, movie(1, "甲片", 2001))
	before := o.tree("Foyer 待整理")
	o.organize()
	o.disk.renameErr = p115.ErrBlocked
	o.confirm()
	o.disk.renameErr = nil
	o.organize()
	o.wantTree("Foyer 待整理", before...)
	o.must(o.ResumeAccount(t.Context(), o.account))
	o.disk.moveErr = errors.New("一直出错")
	for range maxAttempts {
		o.exec(`UPDATE organize_runs SET next_at = NULL`)
		o.organize()
	}
	o.disk.moveErr = nil
	if got := o.steps(); !strings.Contains(strings.Join(got, "\n"), "organize failed drive") {
		t.Errorf("一直出错后 %q", got)
	}
	o.wantTree("Foyer 媒体库", filmDir+"extras/", filmDir+"其他/")
}

// 已有同一部影片时放在一起，重名加序号，原有文件不动。文件夹按编号认。
func TestOrganizeVersions(t *testing.T) {
	o := newOrganizeFixture(t, func(d *fakeDrive) {
		d.put("10", "1", "甲片.2001.1080p.mkv")
		d.put("11", "1", "甲片.2001.1080p.chs.srt")
		d.put("12", "1", "甲片.2001.1080p-poster.jpg")
		d.put("13", "1", "别的.jpg")
		d.put("20", "1", "甲片 (2001)")
		d.put("21", "20", "1080p.mkv")
	}, movie(1, "甲片", 2001))
	o.disk.put("500", "9001", "华语电影")
	o.disk.put("501", "500", "旧片名 (2001) {tmdb-1}")
	o.disk.put("502", "501", "甲片 (2001) {tmdb-1} - 2160p.HDR10.mkv")
	o.organize()
	o.confirm()
	dir := "华语电影/旧片名 (2001) {tmdb-1}/甲片 (2001) {tmdb-1} - 2160p.HDR10"
	o.wantTree("Foyer 媒体库", dir+".mkv", dir+" (2).mkv", dir+" (3).mkv", dir+" (3).zh-CN.srt")
	o.wantTree("Foyer 待整理", "别的.jpg")
	if f := o.disk.files["502"]; f.Name != "甲片 (2001) {tmdb-1} - 2160p.HDR10.mkv" {
		t.Errorf("原有文件被改成 %s", f.Name)
	}
}

func TestOrganizeSeries(t *testing.T) {
	o := newOrganizeFixture(t, func(d *fakeDrive) {
		d.put("10", "1", "某剧 (2010)")
		d.put("11", "10", "Season 1")
		d.put("12", "11", "某剧.S01E01.mkv")
		d.put("13", "11", "某剧.S01E02-E03.mkv")
		d.put("14", "10", "Subs")
		d.put("15", "14", "S01E01.chs.ass")
		d.put("16", "14", "S01E02.eng.srt")
		d.put("17", "10", "NCOP.mkv")
		d.put("18", "10", "某剧.S00E01.mkv")
	}, series(3, "某剧", 2010, tmdb.Season{Number: 0, Episodes: 1}, tmdb.Season{Number: 1, Episodes: 3, Year: 2010}))
	o.organize()
	o.confirm()
	dir := "日番/某剧 (2010) {tmdb-3}/"
	o.wantTree("Foyer 媒体库", dir+"Season 00/某剧 (2010) - S00E01 - 2160p.HDR10.mkv", dir+"Season 01/某剧 (2010) - S01E01 - 2160p.HDR10.mkv",
		dir+"Season 01/某剧 (2010) - S01E01 - 2160p.HDR10.zh-CN.ass", dir+"Season 01/某剧 (2010) - S01E02-E03 - 2160p.HDR10.mkv",
		dir+"Season 01/某剧 (2010) - S01E02-E03 - 2160p.HDR10.en.srt", dir+"extras/NCOP.mkv")
	o.wantTree("Foyer 待整理")
}

// 一个文件夹里有几部作品时各归各的，全部移走后才清理文件夹。
func TestOrganizePack(t *testing.T) {
	o := newOrganizeFixture(t, func(d *fakeDrive) {
		d.put("10", "1", "合集")
		d.put("11", "10", "甲片.2001.mkv")
		d.put("12", "10", "乙片.2002.mkv")
		d.put("13", "10", "说明.txt")
	}, movie(1, "甲片", 2001), movie(2, "乙片", 2002))
	o.organize()
	plans := o.runs("planned")
	if len(plans) != 2 {
		t.Fatalf("计划 %v", plans)
	}
	if _, err := o.Confirm(t.Context(), plans[:1]); err != nil {
		t.Fatal(err)
	}
	o.organize()
	if got := o.tree("Foyer 待整理"); len(got) != 2 || len(o.disk.trash) != 0 {
		t.Errorf("做完一部后剩下 %q，回收站 %q", got, o.disk.trash)
	}
	o.confirm()
	o.wantTree("Foyer 待整理")
	if !slices.Equal(o.disk.trash, []string{"合集"}) {
		t.Errorf("回收站 %q", o.disk.trash)
	}
	// 先后撤回，都回到同一个文件夹。
	for _, id := range o.runs("done") {
		o.must(o.Undo(t.Context(), id))
		o.organize()
	}
	o.wantTree("Foyer 待整理", "合集/乙片.2002.mkv", "合集/甲片.2001.mkv")
}

// 整套原盘一起移动，里面的文件名不变，旁边的字幕只记下来。
func TestOrganizeDisc(t *testing.T) {
	p := newProbeFixture(t)
	streams := p.putDisc("100", "1", "甲 (2001) BluRay")
	p.disk.put("m1", "10000", "00800.mpls")
	p.disk.put("s1", streams, "00001.m2ts")
	p.disk.put("t1", "100", "随便.chs.srt")
	p.write("m1", playlist("00001", 7200))
	p.settleAll(movie(1, "甲", 2001))
	p.inspectAll()
	inside := func() map[string]string {
		out := map[string]string{}
		for id, f := range p.disk.files {
			if f.ParentID != "1" && f.ParentID != "0" && id != "100" && !strings.HasPrefix(id, "9") {
				out[id] = f.ParentID + "/" + f.Name
			}
		}
		return out
	}
	before := inside()
	o := &organizeFixture{p, NewOrganizer(p.fixture.pool, p.disk, slog.New(slog.DiscardHandler))}
	o.organize()
	o.confirm()
	name := "甲 (2001) {tmdb-1} - 2160p.BluRay.HDR10"
	if f := p.disk.files["100"]; f.Name != name || p.disk.files[f.ParentID].Name != "甲 (2001) {tmdb-1}" {
		t.Errorf("原盘现在是 %+v", f)
	}
	if !maps.Equal(before, inside()) {
		t.Error("原盘里面的文件被动了")
	}
	var path, place string
	o.must(p.fixture.pool.QueryRow(t.Context(), `
		SELECT s.path, g.place FROM subtitles s JOIN drive_files f ON f.id = s.file_id JOIN pending_groups g ON g.id = f.group_id`).Scan(&path, &place))
	if path != "华语电影/甲 (2001) {tmdb-1}/"+name+".zh-CN.srt" || place != "library" {
		t.Errorf("字幕 %s %s", path, place)
	}
	o.must(o.Undo(t.Context(), o.runs("done")[0]))
	o.organize()
	if f := p.disk.files["100"]; f.Name != "甲 (2001) BluRay" || f.ParentID != "1" {
		t.Errorf("撤回后 %+v", f)
	}
	o.settleAll()
	o.expect("甲 (2001) BluRay organize failed undone")
}

// 字幕对不上时整组都不动，等用户处理。
func TestOrganizeUnclear(t *testing.T) {
	o := newOrganizeFixture(t, func(d *fakeDrive) {
		d.put("10", "1", "合集")
		d.put("11", "10", "甲片.2001.mkv")
		d.put("12", "10", "乙片.2002.mkv")
		d.put("13", "10", "不知道是谁的.srt")
	}, movie(1, "甲片", 2001), movie(2, "乙片", 2002))
	o.organize()
	o.expect("乙片.2002.mkv organize failed subtitle", "甲片.2001.mkv organize failed subtitle")
	if len(o.disk.moves) != 0 {
		t.Errorf("移动了 %q", o.disk.moves)
	}
}

// 做好计划以后文件变了，旧计划作废，不会照旧执行。
func TestOrganizeStalePlan(t *testing.T) {
	o := newOrganizeFixture(t, putFilm, movie(1, "甲片", 2001), movie(2, "乙片", 2002))
	o.organize()
	old := o.runs("planned")
	o.change("11", func(f *p115.File) { f.Name = "乙片.2002.mkv" })
	o.settleAll(movie(1, "甲片", 2001), movie(2, "乙片", 2002))
	if n, err := o.Confirm(t.Context(), old); err != nil || n != 0 {
		t.Errorf("旧计划还能执行：%d %v", n, err)
	}
	// 执行前文件不见了，什么都不动。
	o.inspectAll()
	o.organize()
	delete(o.disk.files, "11")
	o.confirm()
	if len(o.disk.moves) != 0 || o.disk.renames != 0 {
		t.Errorf("文件不见了还移动 %q", o.disk.moves)
	}
}

// workID 返回作品的编号。
func (o *organizeFixture) workID(tmdbID int) (id int64) {
	o.Helper()
	o.must(o.fixture.pool.QueryRow(o.Context(), `SELECT id FROM works WHERE tmdb_id = $1`, tmdbID).Scan(&id))
	return id
}

func (o *organizeFixture) lastRecord() Record {
	o.Helper()
	page, err := o.Records(o.Context(), 0, 1)
	o.must(err)
	return page.Items[0]
}

// 换媒体库：没整理的只改计划，已经整理的整个文件夹移过去，都能撤回。
func TestSetCategory(t *testing.T) {
	o := newOrganizeFixture(t, putFilm, movie(1, "甲片", 2001))
	o.organize()
	work := o.workID(1)
	for library, want := range map[int64]error{201: ErrBadCategory, 999: ErrBadCategory, 105: nil} {
		if err := o.SetCategory(t.Context(), work, library); !errors.Is(err, want) {
			t.Errorf("换到 %d：%v，应为 %v", library, err, want)
		}
	}
	o.organize()
	o.confirm()
	in := func(category string) []string {
		out := slices.Clone(filmTree)
		for i := range out {
			out[i] = category + strings.TrimPrefix(out[i], "华语电影")
		}
		return out
	}
	o.wantTree("Foyer 媒体库", in("其他电影")...)

	o.ReadOnly = true
	if err := o.SetCategory(t.Context(), work, 104); !errors.Is(err, ErrReadOnly) {
		t.Errorf("只读时换媒体库：%v", err)
	}
	o.ReadOnly = false
	o.must(o.SetCategory(t.Context(), work, 104))
	if err := o.SetCategory(t.Context(), work, 105); !errors.Is(err, ErrMoving) {
		t.Errorf("正在移动时又换：%v", err)
	}
	o.organize()
	o.wantTree("Foyer 媒体库", append(in("欧美电影"), "其他电影/")...)
	var path string
	o.must(o.fixture.pool.QueryRow(t.Context(), `SELECT min(path) FROM subtitles`).Scan(&path))
	if !strings.HasPrefix(path, "欧美电影/甲片") {
		t.Errorf("字幕 %s", path)
	}

	// 先撤回换媒体库，才能撤回整理。
	r := o.lastRecord()
	if r.Kind != "category" || r.From != "其他电影" || r.To != "欧美电影" || !r.Undoable {
		t.Errorf("记录 %+v", r)
	}
	all := o.runs("done")
	if err := o.Undo(t.Context(), all[0]); !errors.Is(err, ErrNoUndo) {
		t.Errorf("越过后面的改动撤回：%v", err)
	}
	o.must(o.Undo(t.Context(), r.Runs...))
	o.organize()
	o.wantTree("Foyer 媒体库", append(in("其他电影"), "欧美电影/")...)
	var library int64
	o.must(o.fixture.pool.QueryRow(t.Context(), `SELECT library_id FROM works WHERE id = $1`, work).Scan(&library))
	if library != 105 {
		t.Errorf("撤回后在 %d", library)
	}
	o.must(o.Undo(t.Context(), all[0]))
	o.organize()
	o.wantTree("Foyer 媒体库", "其他电影/", "欧美电影/")
}

// 修正匹配：没整理的重新起名；整理过的连同字幕、花絮移到正确的文件夹，可以撤回。
func TestCorrect(t *testing.T) {
	o := newOrganizeFixture(t, putFilm, movie(1, "甲片", 2001))
	o.organize()
	id := o.fileID("11")
	o.must(o.Correct(t.Context(), movie(2, "乙片", 2002), []PendingFile{{ID: id}}))
	o.organize()
	page, err := o.Plans(t.Context(), 0, 20, 3)
	o.must(err)
	if page.Total != 1 || len(page.Ready) != 1 || page.Items[0].Work.TMDbID != 2 || page.Items[0].Videos != 1 || page.Items[0].Subtitles != 2 ||
		!page.Items[0].Trash || !strings.HasPrefix(page.Items[0].Changes[0].To, "乙片 (2002) {tmdb-2}") {
		t.Fatalf("改后的计划 %+v", page)
	}
	o.confirm()
	in := func(title string) (out []string) {
		for _, p := range filmTree {
			out = append(out, strings.ReplaceAll(p, "甲片 (2001) {tmdb-1}", title))
		}
		return out
	}
	o.wantTree("Foyer 媒体库", in("乙片 (2002) {tmdb-2}")...)

	o.must(o.Correct(t.Context(), movie(3, "丙片", 2003), []PendingFile{{ID: id}}))
	o.organize()
	o.wantTree("Foyer 媒体库", in("丙片 (2003) {tmdb-3}")...)
	r := o.lastRecord()
	if r.Kind != "match" || r.From != "乙片" || r.Work.Title != "丙片" || !r.Undoable {
		t.Errorf("记录 %+v", r)
	}
	o.must(o.Undo(t.Context(), r.Runs...))
	o.organize()
	o.wantTree("Foyer 媒体库", in("乙片 (2002) {tmdb-2}")...)
	if got := o.match("11"); got.TMDbID != 2 || got.Source != "manual" {
		t.Errorf("撤回后 %+v", got)
	}
	if err := o.Correct(t.Context(), movie(3, "丙片", 2003), []PendingFile{{ID: 99999}}); !errors.Is(err, ErrHandled) {
		t.Errorf("不存在的文件：%v", err)
	}
}

// 各集散放的剧，计划和记录都只占一条，可以一次撤回。
func TestSeriesIsOneCard(t *testing.T) {
	o := newOrganizeFixture(t, func(d *fakeDrive) {
		for i := range 30 {
			d.put(strconv.Itoa(100+i), "1", fmt.Sprintf("某剧.2010.S01E%02d.mkv", i+1))
		}
		d.put("200", "1", "某剧.2010.S01E100.mkv")
		d.put("201", "1", "某剧.2010.S01E100.chs.srt")
	}, series(3, "某剧", 2010, tmdb.Season{Number: 1, Episodes: 100, Year: 2010}))
	before := o.tree("Foyer 待整理")
	o.organize()
	page, err := o.Plans(t.Context(), 0, 20, 3)
	o.must(err)
	if page.Total != 1 || len(page.Items) != 1 || len(page.Items[0].Runs) != 31 || page.Items[0].Videos != 31 || len(page.Items[0].Changes) != 3 {
		t.Fatalf("计划 %d 部，%+v", page.Total, page.Items)
	}
	changes, err := o.Changes(t.Context(), page.Items[0].Runs, 25, 10)
	if err != nil || changes.Total != 32 || len(changes.Changes) != 7 || changes.Changes[0].From != "某剧.2010.S01E26.mkv" || changes.Changes[0].Folder != "Season 01" ||
		changes.Changes[5].From != "某剧.2010.S01E100.mkv" || changes.Changes[6].From != "某剧.2010.S01E100.chs.srt" {
		t.Errorf("第 26 集起 %+v，%v", changes, err)
	}
	o.confirm()
	for len(o.runs("queued")) > 0 {
		o.organize()
	}
	records, err := o.Records(t.Context(), 0, 20)
	o.must(err)
	if records.Total != 1 || records.Items[0].Videos != 31 || !records.Items[0].Undoable {
		t.Fatalf("记录 %+v", records)
	}
	o.must(o.Undo(t.Context(), records.Items[0].Runs...))
	for len(o.runs("queued")) > 0 {
		o.organize()
	}
	o.wantTree("Foyer 待整理", before...)
	records, err = o.Records(t.Context(), 0, 20)
	o.must(err)
	if records.Total != 2 || !records.Items[0].Undo || !records.Items[1].Undone || !records.Items[1].Again {
		t.Errorf("撤回后的记录 %+v", records)
	}
}

// 字幕对不上时由用户指定，不属于任何视频的留在“其他”里。分不清归谁的花絮移到“未识别”。
func TestAssignSubtitles(t *testing.T) {
	o := newOrganizeFixture(t, func(d *fakeDrive) {
		d.put("10", "1", "合集")
		d.put("11", "10", "甲片.2001.mkv")
		d.put("12", "10", "甲片.2001.导演剪辑版.mkv")
		d.put("13", "10", "不知道是谁的.srt")
		d.put("14", "10", "没有用的.srt")
		d.put("20", "1", "两部")
		d.put("21", "20", "甲片.2001.mkv")
		d.put("22", "20", "乙片.2002.mkv")
		d.put("23", "20", "花絮.mkv")
	}, movie(1, "甲片", 2001), movie(2, "乙片", 2002))
	o.organize()
	problems, err := o.Problems(t.Context())
	o.must(err)
	if len(problems) != 1 || problems[0].Reason != reasonSubtitle || len(problems[0].Files) != 2 || len(problems[0].Subtitles) != 2 {
		t.Fatalf("待处理 %+v", problems)
	}
	if err := o.AssignSubtitles(t.Context(), map[int64]int64{o.fileID("13"): o.fileID("22")}); !errors.Is(err, ErrHandled) {
		t.Errorf("指定到别的组：%v", err)
	}
	o.must(o.AssignSubtitles(t.Context(), map[int64]int64{o.fileID("13"): o.fileID("12"), o.fileID("14"): 0}))
	o.organize()
	o.confirm()
	for len(o.runs("queued")) > 0 {
		o.organize()
	}
	dir, other := "华语电影/甲片 (2001) {tmdb-1}/", "华语电影/乙片 (2002) {tmdb-2}/"
	o.wantTree("Foyer 媒体库", dir+"甲片 (2001) {tmdb-1} - 2160p.HDR10.mkv", dir+"甲片 (2001) {tmdb-1} - 2160p.HDR10 (2).mkv",
		dir+"甲片 (2001) {tmdb-1} - 导演剪辑版.2160p.HDR10.mkv", dir+"甲片 (2001) {tmdb-1} - 导演剪辑版.2160p.HDR10.srt", dir+"其他/没有用的.srt",
		other+"乙片 (2002) {tmdb-2} - 2160p.HDR10.mkv")
	o.must(NewIdentifier(o.fixture.pool, o.disk, &fakeTMDb{}, nil, o.fixture.log).Work(t.Context()))
	o.wantTree("Foyer 待整理")
	o.wantTree("Foyer 未识别", "两部/花絮.mkv")
}

// 更换媒体库目录后，新的影片放进新目录；正在整理时不能更换。
func TestLibraryFolderChanged(t *testing.T) {
	o := newOrganizeFixture(t, func(d *fakeDrive) { d.put("10", "1", "甲片 (2001).mkv") }, movie(1, "甲片", 2001))
	o.organize()
	o.confirm()
	o.exec(`UPDATE organize_runs SET status = 'running'`)
	o.disk.put("600", "0", "新媒体库")
	if err := o.SetFolder(t.Context(), o.account, RoleLibrary, "600"); !errors.Is(err, ErrMoving) {
		t.Errorf("正在整理时更换目录：%v", err)
	}
	o.exec(`UPDATE organize_runs SET status = 'done'`)
	o.must(o.SetFolder(t.Context(), o.account, RoleLibrary, "600"))
	o.disk.put("11", "1", "甲片 (2001) 1080p.mkv")
	o.settleAll(movie(1, "甲片", 2001))
	o.inspectAll()
	o.organize()
	o.confirm()
	if got := o.tree("新媒体库"); len(got) != 1 || !strings.HasPrefix(got[0], "华语电影/甲片 (2001) {tmdb-1}/") {
		t.Errorf("新目录里是 %q", got)
	}
}

// 换媒体库后又修正匹配，影片文件夹中途会重建，逐个撤回仍要回到最初的样子。
func TestUndoChain(t *testing.T) {
	o := newOrganizeFixture(t, putFilm, movie(1, "甲片", 2001))
	before := slices.DeleteFunc(o.tree("Foyer 待整理"), func(s string) bool { return strings.HasSuffix(s, ".txt") || strings.HasSuffix(s, ".jpg") })
	o.organize()
	o.confirm()
	o.must(o.SetCategory(t.Context(), o.workID(1), 104))
	o.organize()
	o.must(o.Correct(t.Context(), movie(2, "乙片", 2002), []PendingFile{{ID: o.fileID("11")}}))
	o.organize()
	runs := o.runs("done")
	slices.Reverse(runs)
	for _, id := range runs {
		o.must(o.Undo(t.Context(), id))
		o.organize()
	}
	if failed := o.runs("failed"); len(failed) > 0 {
		t.Errorf("没有撤回成功：%v", failed)
	}
	o.wantTree("Foyer 待整理", before...)
	o.wantTree("Foyer 媒体库", "华语电影/", "欧美电影/")
}
