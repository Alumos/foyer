package library

import (
	"context"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Alumos/foyer/internal/ai"
	"github.com/Alumos/foyer/internal/drive"
	"github.com/Alumos/foyer/internal/tmdb"
	p115 "github.com/Alumos/foyer/p115client-go"
)

// realDrive 通过账号模块访问真实的 115，限速和风控暂停都照常生效。测试数据库里的账号编号换成真实的那个。
type realDrive struct {
	*drive.Service
	account int64
}

func (d *realDrive) List(ctx context.Context, _ int64, dir string, offset, limit int) (p115.Page, error) {
	return d.Service.BackgroundList(ctx, d.account, dir, offset, limit)
}
func (d *realDrive) BackgroundList(ctx context.Context, _ int64, dir string, offset, limit int) (p115.Page, error) {
	return d.Service.BackgroundList(ctx, d.account, dir, offset, limit)
}
func (d *realDrive) Mkdir(ctx context.Context, _ int64, parent, name string) (string, error) {
	return d.Service.BackgroundMkdir(ctx, d.account, parent, name)
}
func (d *realDrive) BackgroundMkdir(ctx context.Context, _ int64, parent, name string) (string, error) {
	return d.Service.BackgroundMkdir(ctx, d.account, parent, name)
}
func (d *realDrive) BackgroundMove(ctx context.Context, _ int64, ids []string, parent string) error {
	return d.Service.BackgroundMove(ctx, d.account, ids, parent)
}
func (d *realDrive) BackgroundRename(ctx context.Context, _ int64, names map[string]string) error {
	return d.Service.BackgroundRename(ctx, d.account, names)
}
func (d *realDrive) BackgroundDelete(ctx context.Context, _ int64, ids []string) error {
	return d.Service.BackgroundDelete(ctx, d.account, ids)
}
func (d *realDrive) BackgroundLinks(ctx context.Context, _ int64, picks []string, userAgent string) (map[string]p115.Link, error) {
	return d.Service.BackgroundLinks(ctx, d.account, picks, userAgent)
}

func (d *realDrive) tree(t *testing.T, dir string) []string {
	t.Helper()
	nodes, err := walk(t.Context(), d, 0, dir, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, n := range nodes {
		if !n.file.Dir {
			out = append(out, strings.Join(append(slices.Clone(n.path), n.file.Name), "/"))
		}
	}
	slices.Sort(out)
	return out
}

// TestRealDrive 在真实网盘上走一遍扫描、整理和撤回。文件夹和文件都由测试新建，结束后移到回收站。
//
// 平时跳过。要先用 make dev 启动开发环境，FOYER_REAL_115 是它的数据库地址，FOYER_DATA_DIR 是它的数据目录。
func TestRealDrive(t *testing.T) {
	url := os.Getenv("FOYER_REAL_115")
	if url == "" {
		t.Skip("没有指定真实账号")
	}
	dev, err := pgxpool.New(t.Context(), url)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(dev.Close) // 要比清理测试文件夹晚
	key, err := os.ReadFile(filepath.Join(os.Getenv("FOYER_DATA_DIR"), "secret.key"))
	if err != nil {
		t.Fatal(err)
	}
	f := newFixture(t)
	d := &realDrive{}
	if d.Service, err = drive.New(t.Context(), dev, slog.New(slog.DiscardHandler), key, nil); err != nil {
		t.Fatal(err)
	}
	if err := dev.QueryRow(t.Context(), `
		SELECT a.id FROM drive_accounts a JOIN media_folders m ON m.account_id = a.id AND m.role = 'pending' WHERE a.status = 'ok' ORDER BY a.id LIMIT 1`).Scan(&d.account); err != nil {
		t.Fatalf("没有可用的账号：%v", err)
	}
	mkdir := func(parent, name string) string {
		t.Helper()
		id, err := d.Mkdir(t.Context(), 0, parent, name)
		if err != nil || id == "" {
			t.Fatalf("新建 %s：%q %v", name, id, err)
		}
		return id
	}
	upload := func(parent, name, content string) p115.File {
		t.Helper()
		file, err := d.BackgroundUpload(t.Context(), d.account, parent, name, strings.NewReader(content))
		if err != nil {
			t.Fatalf("上传 %s：%v", name, err)
		}
		return file
	}

	root := mkdir(p115.RootID, "Foyer 测试 "+time.Now().Format("20060102-150405"))
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
		defer cancel()
		if err := d.BackgroundDelete(ctx, 0, []string{root}); err != nil {
			t.Errorf("测试文件夹没能移到回收站：%v", err)
		}
	})
	dirs := map[string]string{}
	for role, name := range map[string]string{RolePending: "待整理", RoleLibrary: "媒体库", RoleUnmatched: "未识别"} {
		dirs[role] = mkdir(root, name)
		f.exec(`INSERT INTO media_folders (account_id, role, dir_id, path, custom) VALUES ($1, $2, $3, $4, true)`, f.account, role, dirs[role], name)
	}
	stamp := time.Now().String() // 内容每次不同，免得 115 当成重复文件。
	film := mkdir(dirs[RolePending], "甲片 2001 压制")
	upload(film, "甲片.2001.1080p.BluRay-ABC.mkv", "一"+stamp)
	upload(film, "甲片.2001.1080p.BluRay-ABC.chs.srt", "字幕"+stamp)
	upload(film, "说明.txt", "文本"+stamp)
	upload(film, "原声.flac", "音乐"+stamp)
	upload(dirs[RolePending], "甲片 (2001) 1080p BluRay-ABC.iso", "二"+stamp)
	before := d.tree(t, dirs[RolePending])
	t.Logf("上传后：%q", before)

	scanner := NewScanner(f.pool, d, slog.New(slog.DiscardHandler))
	scanner.Enqueue = f.Enqueue
	f.Scanner = scanner
	f.must(f.Start(t.Context(), f.account))
	f.work()
	f.later(settleAfter)
	if sc, _ := f.work(); sc.Status != "done" {
		t.Fatalf("扫描 %+v", sc)
	}
	i := NewIdentifier(f.pool, d, &fakeTMDb{works: []tmdb.Work{movie(1, "甲片", 2001)}}, &fakeAI{err: ai.ErrNotConfigured}, slog.New(slog.DiscardHandler))
	f.must(i.Work(t.Context()))
	// 测试文件不是真的影片，跳过探测。
	f.exec(`UPDATE file_steps SET status = 'done' WHERE step = 'probe'`)
	f.exec(`INSERT INTO file_steps (file_id, step) SELECT file_id, 'organize' FROM file_steps WHERE step = 'probe'`)

	o := NewOrganizer(f.pool, d, slog.New(slog.NewTextHandler(t.Output(), &slog.HandlerOptions{Level: slog.LevelWarn})))
	plan := func() []int64 {
		t.Helper()
		for range 10 {
			if did, err := o.planNext(t.Context()); err != nil {
				t.Fatal(err)
			} else if !did {
				break
			}
		}
		var ids []int64
		f.must(f.pool.QueryRow(t.Context(), `SELECT coalesce(array_agg(id ORDER BY id), '{}') FROM organize_runs WHERE status = 'planned'`).Scan(&ids))
		return ids
	}
	run := func() {
		t.Helper()
		for range 10 {
			if did, err := o.runNext(t.Context()); err != nil {
				t.Fatal(err)
			} else if !did {
				break
			}
		}
		var left int
		f.must(f.pool.QueryRow(t.Context(), `SELECT count(*) FROM organize_runs WHERE status <> 'done'`).Scan(&left))
		if left > 0 {
			t.Errorf("还有 %d 次没有做完", left)
		}
	}
	ids := plan()
	if len(ids) != 2 {
		t.Fatalf("计划 %v，步骤 %q", ids, f.steps())
	}
	if _, err := o.Confirm(t.Context(), ids); err != nil {
		t.Fatal(err)
	}
	run()
	const dir, name = "华语电影/甲片 (2001) {tmdb-1}/", "甲片 (2001) {tmdb-1} - 1080p.BluRay-ABC"
	got := d.tree(t, dirs[RoleLibrary])
	t.Logf("整理后：%q", got)
	// 两个版本信息相同，后整理的加序号。
	videos := 0
	for _, p := range got {
		if strings.HasSuffix(p, ".mkv") || strings.HasSuffix(p, ".bluray.iso") {
			videos++
		}
		if !strings.HasPrefix(p, dir) {
			t.Errorf("位置不对：%s", p)
		}
	}
	if videos != 2 || len(got) != 4 || !slices.ContainsFunc(got, func(p string) bool { return strings.HasPrefix(p, dir+name+" (2)") }) {
		t.Errorf("媒体库里是 %q", got)
	}
	if left := d.tree(t, dirs[RolePending]); len(left) != 0 {
		t.Errorf("待整理还剩 %q", left)
	}
	if _, err := listAll(t.Context(), d, 0, film); !errors.Is(err, p115.ErrNotFound) {
		t.Errorf("进了回收站的文件夹，列目录返回 %v", err)
	}

	// 字幕能从真实的下载地址取到本地。
	local, err := os.OpenRoot(t.TempDir())
	f.must(err)
	defer local.Close()
	subtitles := NewSubtitles(f.pool, d, local, slog.New(slog.NewTextHandler(t.Output(), nil)))
	if _, err := subtitles.Work(t.Context()); err != nil {
		t.Fatal(err)
	}
	var stored string
	f.must(f.pool.QueryRow(t.Context(), `SELECT stored FROM subtitles`).Scan(&stored))
	if content, err := local.ReadFile(stored); err != nil || string(content) != "字幕"+stamp {
		t.Errorf("本地字幕 %q，%v", stored, err)
	}

	// 换媒体库、修正匹配，再逐个撤回。
	var work int64
	f.must(f.pool.QueryRow(t.Context(), `SELECT id FROM works`).Scan(&work))
	f.must(o.SetCategory(t.Context(), work, 104))
	run()
	if moved := d.tree(t, dirs[RoleLibrary]); len(moved) != 4 || !strings.HasPrefix(moved[0], "欧美电影/甲片 (2001) {tmdb-1}/") {
		t.Errorf("换媒体库后是 %q", moved)
	}
	var files []PendingFile
	f.must(f.pool.QueryRow(t.Context(), `SELECT jsonb_agg(jsonb_build_object('id', file_id)) FROM file_matches`).Scan(&files))
	f.must(o.Correct(t.Context(), movie(2, "乙片", 2002), files))
	run()
	corrected := d.tree(t, dirs[RoleLibrary])
	t.Logf("修正匹配后：%q", corrected)
	if len(corrected) != 4 || slices.ContainsFunc(corrected, func(p string) bool { return !strings.HasPrefix(p, "华语电影/乙片 (2002) {tmdb-2}/") }) {
		t.Errorf("修正匹配后是 %q", corrected)
	}

	var done []int64
	f.must(f.pool.QueryRow(t.Context(), `SELECT array_agg(id ORDER BY id DESC) FROM organize_runs`).Scan(&done))
	for _, id := range done {
		f.must(o.Undo(t.Context(), id))
		run()
	}
	back := d.tree(t, dirs[RolePending])
	t.Logf("撤回后：%q", back)
	if want := slices.DeleteFunc(slices.Clone(before), func(p string) bool { return strings.HasSuffix(p, ".txt") }); !slices.Equal(back, want) {
		t.Errorf("撤回后是 %q，应为 %q", back, want)
	}
	if left := d.tree(t, dirs[RoleLibrary]); len(left) != 0 {
		t.Errorf("撤回后媒体库还有 %q", left)
	}
}
