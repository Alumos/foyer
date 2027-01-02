package library

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Alumos/foyer/internal/database/dbtest"
	"github.com/Alumos/foyer/internal/drive"
	p115 "github.com/Alumos/foyer/p115client-go"
)

// fakeDrive 是内存里的网盘，键是编号。
type fakeDrive struct {
	files   map[string]p115.File
	lists   []string // 后台列过的目录
	mkdirs  []string
	moves   []string
	links   [][]string // 每次换直链的提取码
	err     error
	moveErr error

	renameErr error
	deleteErr error
	renames   int
	trash     []string // 移到回收站的名称
	onList    func(dir string)
}

func (d *fakeDrive) put(id, parent, name string) {
	d.files[id] = p115.File{ID: id, ParentID: parent, Name: name, Dir: !strings.Contains(name, "."),
		Size: 100, SHA1: "sha" + id, PickCode: "pc" + id, Complete: true}
}

func (d *fakeDrive) List(_ context.Context, _ int64, dir string, offset, limit int) (p115.Page, error) {
	if d.err != nil {
		return p115.Page{}, d.err
	}
	page := p115.Page{Path: []p115.Folder{{ID: p115.RootID}}}
	var path []p115.Folder
	for id := dir; id != p115.RootID; id = d.files[id].ParentID {
		f, ok := d.files[id]
		if !ok {
			return p115.Page{}, p115.ErrNotFound
		}
		path = append(path, p115.Folder{ID: id, Name: f.Name})
	}
	slices.Reverse(path)
	page.Path = append(page.Path, path...)
	all := slices.SortedFunc(maps.Values(d.files), func(a, b p115.File) int {
		if a.Dir != b.Dir {
			if a.Dir {
				return -1
			}
			return 1
		}
		return strings.Compare(a.Name, b.Name)
	})
	all = slices.DeleteFunc(all, func(f p115.File) bool { return f.ParentID != dir })
	page.Total = len(all)
	page.Files = all[min(offset, len(all)):min(offset+limit, len(all))]
	return page, nil
}

func (d *fakeDrive) BackgroundList(ctx context.Context, account int64, dir string, offset, limit int) (p115.Page, error) {
	d.lists = append(d.lists, dir)
	page, err := d.List(ctx, account, dir, offset, limit)
	if d.onList != nil {
		d.onList(dir)
	}
	return page, err
}

func (d *fakeDrive) Mkdir(_ context.Context, _ int64, parent, name string) (string, error) {
	d.mkdirs = append(d.mkdirs, name)
	id := fmt.Sprint(9000 + len(d.mkdirs))
	d.put(id, parent, name)
	return id, nil
}

func (d *fakeDrive) BackgroundMkdir(ctx context.Context, account int64, parent, name string) (string, error) {
	return d.Mkdir(ctx, account, parent, name)
}

func (d *fakeDrive) BackgroundMove(_ context.Context, _ int64, ids []string, parent string) error {
	if d.moveErr != nil {
		return d.moveErr
	}
	for _, id := range ids {
		f, ok := d.files[id]
		if !ok {
			return p115.ErrNotFound
		}
		f.ParentID = parent
		d.files[id] = f
		d.moves = append(d.moves, id+"→"+parent)
	}
	return nil
}

func (d *fakeDrive) BackgroundRename(_ context.Context, _ int64, names map[string]string) error {
	if d.renameErr != nil {
		return d.renameErr
	}
	for id, name := range names {
		f, ok := d.files[id]
		if !ok {
			return p115.ErrNotFound
		}
		f.Name = name
		d.files[id] = f
		d.renames++
	}
	return nil
}

func (d *fakeDrive) BackgroundDelete(_ context.Context, _ int64, ids []string) error {
	if d.deleteErr != nil {
		return d.deleteErr
	}
	for _, id := range ids {
		d.trash = append(d.trash, d.files[id].Name)
		d.remove(id)
	}
	return nil
}

// remove 连同里面的内容一起拿掉。
func (d *fakeDrive) remove(id string) {
	delete(d.files, id)
	for _, f := range d.files {
		if f.ParentID == id {
			d.remove(f.ID)
		}
	}
}

func (d *fakeDrive) BackgroundLinks(_ context.Context, _ int64, picks []string, userAgent string) (map[string]p115.Link, error) {
	d.links = append(d.links, picks)
	if userAgent != probeUserAgent {
		return nil, errors.New("User-Agent 不一致")
	}
	if d.err != nil {
		return nil, d.err
	}
	out := map[string]p115.Link{}
	for _, f := range d.files {
		if slices.Contains(picks, f.PickCode) {
			out[f.PickCode] = p115.Link{URL: "https://cdn.example/" + f.ID}
		}
	}
	return out, nil
}

type fixture struct {
	*testing.T
	*Scanner
	pool    *pgxpool.Pool
	disk    *fakeDrive
	account int64
	scan    int64 // 最近一次安排的任务
	run     int
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	t.Parallel() // 每个测试各用一个数据库
	f := &fixture{T: t, pool: dbtest.Open(t), disk: &fakeDrive{files: map[string]p115.File{}}}
	f.Scanner = NewScanner(f.pool, f.disk, slog.New(slog.DiscardHandler))
	f.Enqueue = func(_ context.Context, _ pgx.Tx, scan int64, run int, _ time.Time) error {
		f.scan, f.run = scan, run
		return nil
	}
	if err := f.pool.QueryRow(t.Context(), `
		INSERT INTO drive_accounts (user_id, name, app, credentials, status) VALUES ('1', 'n', 'tv', '', 'ok') RETURNING id`).Scan(&f.account); err != nil {
		t.Fatal(err)
	}
	f.disk.put("1", "0", "Foyer 待整理")
	return f
}

func (f *fixture) must(err error) {
	f.Helper()
	if err != nil {
		f.Fatal(err)
	}
}

func (f *fixture) exec(sql string, args ...any) {
	f.Helper()
	_, err := f.pool.Exec(f.Context(), sql, args...)
	f.must(err)
}

// later 把记录往前拨，相当于过了 d。
func (f *fixture) later(d time.Duration) {
	f.exec(`UPDATE pending_groups SET changed_at = changed_at - make_interval(secs => $1)`, d.Seconds())
}

// work 走一段，返回这次扫描的状态。
func (f *fixture) work() (Scan, time.Duration) {
	f.Helper()
	after, _, err := f.Work(f.Context(), f.scan, f.run)
	f.must(err)
	return f.latest(), after
}

func (f *fixture) latest() Scan {
	f.Helper()
	scans, err := f.Scans(f.Context(), 1)
	f.must(err)
	return scans[0]
}

// steps 返回“文件名 步骤 状态 原因”，按文件名排序。
func (f *fixture) steps() []string {
	f.Helper()
	tasks, err := f.FileTasks(f.Context(), "", 0, 100)
	f.must(err)
	var out []string
	for _, t := range tasks.Files {
		out = append(out, strings.TrimSpace(strings.Join([]string{t.Name, t.Step, t.Status, t.Reason}, " ")))
	}
	slices.Sort(out)
	return out
}

func (f *fixture) expect(want ...string) {
	f.Helper()
	if got := f.steps(); !slices.Equal(got, want) {
		f.Errorf("步骤 %q，应为 %q", got, want)
	}
}

func TestScan(t *testing.T) {
	f := newFixture(t)
	d := f.disk
	if err := f.Start(t.Context(), f.account); !errors.Is(err, ErrNotEnabled) {
		t.Fatalf("没有设置目录: %v", err)
	}
	f.must(f.Enable(t.Context(), f.account))
	if want := []string{"Foyer 媒体库", "Foyer 未识别"}; !slices.Equal(d.mkdirs, want) {
		t.Fatalf("新建了 %q，应为 %q", d.mkdirs, want)
	}
	f.must(f.Enable(t.Context(), f.account))
	if len(d.mkdirs) != 2 {
		t.Fatal("重复启用又新建了目录")
	}

	d.put("10", "1", "影片甲")
	d.put("11", "10", "a.mkv")
	d.put("12", "10", "a.chs.srt")
	d.put("13", "10", "海报.jpg")
	d.put("14", "10", "花絮")
	d.put("15", "14", "b.mkv")
	d.put("20", "1", "c.mkv")
	d.put("21", "1", "c.chs.srt")
	d.put("99", "0", "别处.mkv")

	f.must(f.Start(t.Context(), f.account))
	if err := f.Start(t.Context(), f.account); !errors.Is(err, ErrScanActive) {
		t.Errorf("重复开始: %v", err)
	}
	sc, after := f.work()
	if sc.Status != "waiting" || sc.Folders != 3 || sc.Videos != 3 || sc.Subtitles != 2 || after < settleAfter-time.Second || after > settleAfter+2*time.Second {
		t.Fatalf("第一轮 %+v，%s 后再看", sc, after)
	}
	f.expect("a.mkv scan pending", "b.mkv scan pending", "c.mkv scan pending")

	// 没有变化的传完了；又有新文件的整组继续等。
	f.later(settleAfter)
	d.put("16", "10", "a.eng.srt")
	d.lists = nil
	if sc, _ = f.work(); sc.Status != "waiting" {
		t.Fatalf("第二轮 %+v", sc)
	}
	f.expect("a.mkv scan pending", "b.mkv scan pending", "c.mkv identify pending")
	for status, want := range map[string]int{"open": 3, "done": 0, "failed": 0} {
		if tasks, err := f.FileTasks(t.Context(), status, 0, 10); err != nil || len(tasks.Files) != want || tasks.Counts["pending"] != 3 {
			t.Errorf("筛选 %s: %+v，%v", status, tasks, err)
		}
	}

	f.later(settleAfter)
	if sc, _ = f.work(); sc.Status != "done" || sc.FinishedAt == nil {
		t.Fatalf("第三轮 %+v", sc)
	}
	f.expect("a.mkv identify pending", "b.mkv identify pending", "c.mkv identify pending")
	if slices.Contains(d.lists, p115.RootID) {
		t.Error("扫描看了根目录")
	}

	// 后面步骤的失败原因不受重新扫描影响；换了内容的从头来，移走的清掉。
	f.exec(`UPDATE file_steps s SET status = 'failed', reason = 'x' FROM drive_files f WHERE f.id = s.file_id AND f.name = 'b.mkv' AND step = 'identify'`)
	changed := d.files["20"]
	changed.SHA1 = "new"
	d.files["20"] = changed
	delete(d.files, "11")
	f.must(f.Start(t.Context(), f.account))
	f.work()
	f.expect("b.mkv scan pending", "c.mkv scan pending")
	f.later(settleAfter)
	f.work()
	f.expect("b.mkv identify failed x", "c.mkv identify pending")

	// 待整理空了，记录也空。
	delete(d.files, "10")
	delete(d.files, "20")
	delete(d.files, "21")
	f.must(f.Start(t.Context(), f.account))
	if sc, _ = f.work(); sc.Status != "done" || sc.Videos != 0 || sc.Subtitles != 0 {
		t.Errorf("清空后 %+v", sc)
	}
	f.expect()
	if len(d.mkdirs) != 2 {
		t.Errorf("扫描新建了目录 %q", d.mkdirs)
	}
}

func TestScanIncomplete(t *testing.T) {
	f := newFixture(t)
	f.must(f.Enable(t.Context(), f.account))
	f.disk.put("20", "1", "c.mkv")
	file := f.disk.files["20"]
	file.Complete = false
	f.disk.files["20"] = file
	f.must(f.Start(t.Context(), f.account))
	f.work()

	// 一直没传完：等得越久看得越少，最多等一天。
	f.later(time.Hour)
	if sc, after := f.work(); sc.Status != "waiting" || after < 29*time.Minute || after > 31*time.Minute {
		t.Errorf("等了一小时 %+v，%s", sc, after)
	}
	f.later(stuckAfter)
	if sc, _ := f.work(); sc.Status != "done" {
		t.Errorf("等了一天 %+v", sc)
	}
	f.expect("c.mkv scan failed incomplete")

	// 之后传完了，重新扫描能接上。
	file.Complete = true
	f.disk.files["20"] = file
	f.must(f.Start(t.Context(), f.account))
	f.work()
	f.expect("c.mkv scan pending")
	f.later(settleAfter)
	f.work()
	f.expect("c.mkv identify pending")
}

func TestScanStopAndResume(t *testing.T) {
	f := newFixture(t)
	d := f.disk
	f.must(f.Enable(t.Context(), f.account))
	for _, id := range []string{"10", "20", "30"} {
		d.put(id, "1", "影片"+id)
		d.put(id+"1", id, id+".mkv")
	}

	// 看到第二个目录时点停止，这个目录的结果要丢弃。
	f.must(f.Start(t.Context(), f.account))
	first := f.scan
	d.onList = func(dir string) {
		if dir == "20" {
			f.must(f.Stop(t.Context(), first))
		}
	}
	if sc, _ := f.work(); sc.Status != "stopped" || sc.Reason != reasonUser || sc.Left != 2 || !sc.Resumable {
		t.Fatalf("停止后 %+v", sc)
	}
	f.expect("10.mkv scan pending")
	old := f.run
	d.onList, d.lists = nil, nil
	f.must(f.Resume(t.Context(), first))
	if after, again, err := f.Work(t.Context(), first, old); after != 0 || again || err != nil || len(d.lists) != 0 {
		t.Error("旧任务还在跑")
	}
	f.work()
	if want := []string{"20", "30"}; !slices.Equal(d.lists, want) {
		t.Errorf("继续时看了 %q，应为 %q", d.lists, want)
	}

	// 重启后重新安排，旧任务作废。
	old = f.run
	f.must(f.Recover(t.Context()))
	if f.run != old+1 {
		t.Error("重启后没有重新安排")
	}

	// 风控立即停止；暂停期内不能继续。
	d.err = p115.ErrBlocked
	if sc, _ := f.work(); sc.Status != "stopped" || sc.Reason != reasonBlocked {
		t.Errorf("风控 %+v", sc)
	}
	f.exec(`UPDATE drive_accounts SET status = 'blocked', blocked_until = now() + interval '1 minute'`)
	if err := f.Resume(t.Context(), first); !errors.Is(err, drive.ErrPaused) {
		t.Errorf("暂停期内继续: %v", err)
	}
	f.exec(`UPDATE drive_accounts SET status = 'ok', blocked_until = NULL`)

	// 网络出错先重试，多次后停止。
	f.must(f.Resume(t.Context(), first))
	d.err = errors.New("网络错误")
	for i := range maxAttempts - 1 {
		if sc, after := f.work(); sc.Status != "running" || after != retryAfter<<i {
			t.Fatalf("第 %d 次失败 %+v，%s", i+1, sc, after)
		}
	}
	if sc, _ := f.work(); sc.Status != "stopped" || sc.Reason != reasonFailed {
		t.Errorf("多次失败 %+v", sc)
	}

	// 开始新的一次后，旧的不能再继续。
	d.err = nil
	f.must(f.Start(t.Context(), f.account))
	if err := f.Resume(t.Context(), first); !errors.Is(err, ErrCannotStart) {
		t.Errorf("继续旧的扫描: %v", err)
	}
}

func TestFolders(t *testing.T) {
	f := newFixture(t)
	d := f.disk
	f.must(f.Enable(t.Context(), f.account))
	d.put("50", "0", "影视")
	d.put("51", "50", "新片")
	d.put("52", "1", "里面")

	for _, c := range []struct {
		name, role, dir string
		want            error
	}{
		{"根目录", RolePending, "0", ErrFolderConflict},
		{"和待整理相同", RoleLibrary, "1", ErrFolderConflict},
		{"在待整理里面", RoleLibrary, "52", ErrFolderConflict},
		{"不存在", RoleLibrary, "777", p115.ErrNotFound},
		{"可以", RoleLibrary, "50", nil},
		{"媒体库包着待整理", RolePending, "51", ErrFolderConflict},
		{"改回默认", RoleLibrary, "", nil},
		{"自选待整理", RolePending, "51", nil},
	} {
		if err := f.SetFolder(t.Context(), f.account, c.role, c.dir); !errors.Is(err, c.want) {
			t.Errorf("%s: %v，应为 %v", c.name, err, c.want)
		}
	}
	folders, err := f.Folders(t.Context())
	f.must(err)
	if got := folders[0]; got.Path != "影视/新片" || !got.Custom || folders[1].Path != "Foyer 媒体库" || folders[1].Custom {
		t.Errorf("目录 %+v", folders)
	}

	// 自选的不见了要报错，不重建。
	delete(d.files, "51")
	made := len(d.mkdirs)
	f.must(f.Start(t.Context(), f.account))
	if sc, _ := f.work(); sc.Reason != reasonFolderMissing || len(d.mkdirs) != made {
		t.Errorf("自选目录不在了 %+v", sc)
	}
	// 默认位置的不见了会重建。
	f.must(f.SetFolder(t.Context(), f.account, RolePending, ""))
	delete(d.files, "1")
	f.must(f.Resume(t.Context(), f.scan))
	if sc, _ := f.work(); sc.Status != "done" || len(d.mkdirs) != made+1 || d.mkdirs[made] != "Foyer 待整理" {
		t.Errorf("默认目录不在了 %+v，新建 %q", sc, d.mkdirs)
	}
	// 在 115 上把媒体库移进待整理，不能再扫。
	folders, err = f.Folders(t.Context())
	f.must(err)
	moved := d.files[folders[1].DirID]
	moved.ParentID = folders[0].DirID
	d.files[moved.ID] = moved
	f.must(f.Start(t.Context(), f.account))
	if sc, _ := f.work(); sc.Reason != reasonFolderConflict {
		t.Errorf("媒体库在待整理里 %+v", sc)
	}
}

func TestListAll(t *testing.T) {
	f := newFixture(t)
	for i := range p115.MaxPageSize + 5 {
		f.disk.put(fmt.Sprint(10000+i), "1", fmt.Sprintf("%05d.mkv", i))
	}
	// 翻页时少了一个文件，要重新读。
	calls := 0
	f.disk.onList = func(string) {
		if calls++; calls == 1 {
			delete(f.disk.files, "10000")
		}
	}
	files, err := listAll(t.Context(), f.disk, f.account, "1")
	if err != nil || len(files) != p115.MaxPageSize+4 || calls != 4 {
		t.Errorf("读到 %d 个，请求 %d 次，%v", len(files), calls, err)
	}
}

func TestGroupLoose(t *testing.T) {
	var files []p115.File
	for i, name := range []string{"A.2020.mkv", "A.2020.chs.srt", "a.2020.SRT", "B.mkv", "B2.srt", "说明.txt"} {
		files = append(files, p115.File{ID: fmt.Sprint(i), Name: name})
	}
	got := map[string]int{}
	for id, members := range groupLoose(files) {
		got[id] = len(members)
	}
	if want := map[string]int{"0": 3, "3": 1, "4": 1}; !maps.Equal(got, want) {
		t.Errorf("分组 %v，应为 %v", got, want)
	}
}

func TestCategories(t *testing.T) {
	s := New(dbtest.Open(t))
	all, err := s.Categories(t.Context())
	if err != nil || len(all) != 13 || all[0].Name != "动画电影" || all[12].Name != "其他剧集" {
		t.Fatalf("预设 %+v，%v", all, err)
	}
	name, taken, off := "动画", "综艺", false
	for _, c := range []struct {
		id      int64
		name    *string
		enabled *bool
		want    error
	}{
		{101, &name, &off, nil},
		{101, &taken, nil, ErrNameTaken},
		{208, nil, &off, ErrFallback},
		{999, &name, nil, ErrNotFound},
	} {
		if err := s.UpdateCategory(t.Context(), c.id, c.name, c.enabled); !errors.Is(err, c.want) {
			t.Errorf("修改 %d: %v，应为 %v", c.id, err, c.want)
		}
	}
	var ids []int64
	for _, c := range all {
		ids = append(ids, c.ID)
	}
	slices.Reverse(ids)
	if err := s.SortCategories(t.Context(), ids[1:]); !errors.Is(err, ErrBadOrder) {
		t.Errorf("缺一个: %v", err)
	}
	if err := s.SortCategories(t.Context(), ids); err != nil {
		t.Fatal(err)
	}
	if all, err = s.Categories(t.Context()); err != nil || all[0].ID != 208 || all[12].Name != "动画" || all[12].Enabled {
		t.Errorf("调整后 %+v，%v", all, err)
	}
}
