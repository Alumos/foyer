package library

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"

	"github.com/jackc/pgx/v5"

	"github.com/Alumos/foyer/internal/tmdb"
	p115 "github.com/Alumos/foyer/p115client-go"
)

// 整理没有做成的原因，显示在待处理里。
const (
	reasonSubtitle = "subtitle" // 有字幕对不上视频
	reasonDrive    = "drive"    // 115 一直出错
	reasonUndone   = "undone"   // 用户撤回了，不再自动整理
)

// 原文件夹里没有用的文件：资料和图片由 Foyer 从 TMDb 取。太大的多半是改了扩展名的别的东西，不算。
const maxJunkSize = 20 << 20

const keptFolder = "其他"

var junkExts = map[string]bool{
	".nfo": true, ".txt": true, ".url": true, ".htm": true, ".html": true, ".mht": true,
	".jpg": true, ".jpeg": true, ".png": true, ".gif": true, ".bmp": true, ".webp": true, ".tbn": true,
}

func isJunk(f p115.File) bool {
	return !f.Dir && f.Size <= maxJunkSize && junkExts[strings.ToLower(filepath.Ext(f.Name))]
}

// Target 是一个要移进去的文件夹：从 Base 对应的媒体目录开始，逐层按名称找，没有就新建。
type Target struct {
	Base string   `json:"base"`
	Path []string `json:"path"`
	// 整理时是执行后得到的编号，撤回时是原来第一层文件夹的编号，还在就直接用。
	DirID string `json:"dirId,omitempty"`
}

// Move 是一个文件或文件夹从哪里到哪里。
type Move struct {
	FileID  int64  `json:"fileId,omitempty"` // drive_files 的编号，没有记录的为 0
	DriveID string `json:"driveId"`
	// video、disc、extra、subtitle、other；folder 是整个影片文件夹；inner 是原盘文件夹里的字幕，跟着文件夹走，只下载到本地。
	Kind     string   `json:"kind"`
	FromDir  string   `json:"fromDir"`
	From     []string `json:"from"` // 原来在媒体目录里经过的文件夹
	FromName string   `json:"fromName"`
	To       int      `json:"to"` // Plan.Targets 里的第几个
	ToName   string   `json:"toName"`
	Base     string   `json:"base"`              // 不带序号和扩展名的名称
	Stem     string   `json:"stem"`              // 带序号、不带扩展名的名称
	VideoID  int64    `json:"videoId,omitempty"` // 字幕属于哪个视频
	Tag      string   `json:"tag,omitempty"`
}

// Plan 是一次整理的完整计划。
type Plan struct {
	LibraryID int64    `json:"libraryId"`
	Targets   []Target `json:"targets"`
	Moves     []Move   `json:"moves"`
	// 原来的文件夹，移空后连同没用的文件移到回收站。散放的文件没有。
	Source     string `json:"source,omitempty"`
	SourceBase string `json:"sourceBase"` // 原来在哪个媒体目录
	Shared     bool   `json:"shared,omitempty"`
	Trashed    bool   `json:"trashed,omitempty"` // 原来的文件夹已经进了回收站

	OldLibrary int64     `json:"oldLibrary,omitempty"` // 换媒体库之前的
	OldManual  bool      `json:"oldManual,omitempty"`
	OldWork    int64     `json:"oldWork,omitempty"` // 修正匹配之前的
	Before     []matched `json:"before,omitempty"`
}

// target 返回 t 在计划里的位置，没有就加上。
func (p *Plan) target(t Target) int {
	if at := slices.IndexFunc(p.Targets, func(o Target) bool {
		return o.Base == t.Base && slices.Equal(o.Path, t.Path)
	}); at >= 0 {
		return at
	}
	p.Targets = append(p.Targets, t)
	return len(p.Targets) - 1
}

// noOwner 表示用户说这条字幕不属于任何视频。
const noOwner = -1

type planGroup struct {
	ID, Account   int64
	DriveID, Name string
	Dir           bool
	Place, Digest string
}

type planWork struct {
	ID        int64
	Kind      string
	TMDbID    int
	Title     string
	Year      int
	Genres    []int
	Type      string
	Language  string
	Countries []string
}

func (w planWork) named() namedWork { return namedWork{w.Kind, w.Title, w.Year, w.TMDbID} }

type planFile struct {
	ID                       int64
	DriveID, Name, Kind      string
	Disc                     bool
	Folders                  []string
	Parent                   string
	Identify, Organize       string
	WorkID                   *int64
	Season, Episode, LastEpi int
	Version                  Version
	Info                     *MediaInfo
	Owner                    int64 // 用户给字幕指定的视频，noOwner 是不属于任何视频

	dir  string   // 所在文件夹的编号
	path []string // 所在文件夹，从媒体目录往下
}

// planNext 把一个可以整理的组做成计划。没有要做的返回 false。
func (o *Organizer) planNext(ctx context.Context) (bool, error) {
	if err := o.dropStale(ctx); err != nil {
		return false, err
	}
	var g planGroup
	err := o.pool.QueryRow(ctx, `
		SELECT g.id, g.account_id, g.drive_id, g.name, g.dir, g.place, g.digest FROM pending_groups g
		WHERE g.place IN ('pending', 'unmatched') AND g.settled_at IS NOT NULL AND (g.plan_at IS NULL OR g.plan_at <= now())
			AND NOT EXISTS (SELECT FROM drive_accounts WHERE id = g.account_id AND stopped <> '')
			AND NOT EXISTS (SELECT FROM scans WHERE account_id = g.account_id AND status IN ('queued', 'running'))
			AND EXISTS (SELECT FROM drive_files f JOIN file_steps s ON s.file_id = f.id
				WHERE f.group_id = g.id AND s.step = 'organize' AND s.status = 'pending'
				AND NOT EXISTS (SELECT FROM organize_runs r WHERE r.group_id = g.id AND r.status IN ('planned', 'queued', 'running') AND f.id = ANY(r.files)))
			-- 整组的视频都走到整理了才做，字幕和花絮才分得清归谁。
			AND NOT EXISTS (SELECT FROM drive_files f WHERE f.group_id = g.id AND f.kind = 'video'
				AND NOT EXISTS (SELECT FROM file_steps s WHERE s.file_id = f.id AND (s.step = 'organize' OR s.step = 'identify' AND s.status = 'skipped')))
		ORDER BY g.id LIMIT 1`).Scan(&g.ID, &g.Account, &g.DriveID, &g.Name, &g.Dir, &g.Place, &g.Digest)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("查询待整理的组: %w", err)
	}
	err = o.planGroup(ctx, g)
	if err == nil || ctx.Err() != nil {
		return err == nil, nil
	}
	if reason := stopReason(err); reason != "" {
		o.log.Warn("整理停止", "account", g.Account, "group", g.ID, "reason", reason, "error", err)
		return true, stopAccount(ctx, o.pool, g.Account, reason)
	}
	o.log.Warn("没能做好整理计划，稍后再试", "group", g.ID, "error", err)
	if _, err := o.pool.Exec(ctx, `UPDATE pending_groups SET plan_at = now() + make_interval(secs => $2) WHERE id = $1`, g.ID, moveRetry.Seconds()); err != nil {
		return false, fmt.Errorf("推迟整理计划: %w", err)
	}
	return true, nil
}

// dropStale 去掉已经对不上的计划：组里的文件变了，或者要重新识别。
func (o *Organizer) dropStale(ctx context.Context) error {
	if _, err := o.pool.Exec(ctx, `
		DELETE FROM organize_runs r WHERE kind = 'organize' AND status IN ('planned', 'queued') AND (
			NOT EXISTS (SELECT FROM pending_groups g WHERE g.id = r.group_id AND g.digest = r.digest)
			OR EXISTS (SELECT FROM unnest(r.files) AS n (id) WHERE NOT EXISTS (
				SELECT FROM file_steps s WHERE s.file_id = n.id AND s.step = 'organize' AND s.status = 'pending')))`); err != nil {
		return fmt.Errorf("清理整理计划: %w", err)
	}
	return nil
}

func (o *Organizer) planGroup(ctx context.Context, g planGroup) error {
	files, err := o.planFiles(ctx, g.ID)
	if err != nil {
		return err
	}
	base, err := o.baseDir(ctx, g.Account, g.Place)
	if err != nil {
		return err
	}
	var others []Move
	for _, f := range files {
		if f.DriveID == g.DriveID || !g.Dir {
			f.dir = base
		}
	}
	// 第一层文件夹自己不是原盘时，看一遍里面有什么。
	source := g.Dir && !slices.ContainsFunc(files, func(f *planFile) bool { return f.DriveID == g.DriveID })
	if source {
		discs := map[string]bool{}
		for _, f := range files {
			discs[f.DriveID] = f.Disc
		}
		tree, err := walk(ctx, o.drive, g.Account, g.DriveID, []string{g.Name}, discs)
		if err != nil {
			return err
		}
		for _, n := range tree {
			at := slices.IndexFunc(files, func(f *planFile) bool { return f.DriveID == n.file.ID })
			switch {
			case at >= 0:
				files[at].dir, files[at].path = n.dir, n.path
			case n.file.Dir || isJunk(n.file):
			case fileKind(n.file.Name) != "":
				return errors.New("文件夹里有还没扫描到的文件")
			default:
				others = append(others, Move{DriveID: n.file.ID, Kind: "other", FromDir: n.dir, From: n.path, FromName: n.file.Name})
			}
		}
	}

	byID, mains := map[int64]*planFile{}, []*planFile{}
	discs := map[string]*planFile{}
	for _, f := range files {
		byID[f.ID] = f
		if f.Disc {
			discs[f.DriveID] = f
		}
		if f.Kind == "video" && f.Organize == "pending" && f.WorkID != nil {
			mains = append(mains, f)
		}
	}
	for _, f := range files {
		if f.dir == "" && discs[f.Parent] == nil {
			return errors.New("有文件已经不在原处，要重新扫描")
		}
	}
	if len(mains) == 0 {
		return errors.New("没有要整理的视频")
	}

	// 花絮和字幕各归谁。
	works := map[int64]int64{} // 视频归哪部作品
	for _, f := range mains {
		works[f.ID] = *f.WorkID
	}
	for _, f := range files {
		if f.Kind == "video" && f.Identify == "skipped" {
			// 分不清归谁的先留下，别的都移走后再和文件夹一起移到“未识别”。
			if work := extraOwner(f, mains); work != 0 {
				works[f.ID] = work
			}
		}
	}
	owners := map[int64][]*planFile{}
	for _, f := range files {
		if f.Kind != "subtitle" {
			continue
		}
		if f.Owner == noOwner {
			others = append(others, Move{FileID: f.ID, DriveID: f.DriveID, Kind: "other", FromDir: f.dir, From: f.path, FromName: f.Name})
			continue
		}
		video := byID[f.Owner]
		if video == nil {
			video = discs[f.Parent]
		}
		if video == nil {
			video = ownerOf(f, files, mains)
		}
		if video != nil && video.Identify == "skipped" && works[video.ID] == 0 {
			continue // 跟着花絮留下。
		}
		if video == nil || works[video.ID] == 0 {
			return o.failGroup(ctx, g.ID, reasonSubtitle)
		}
		owners[video.ID] = append(owners[video.ID], f)
	}

	var ids []int64
	for _, f := range mains {
		if !slices.Contains(ids, *f.WorkID) {
			ids = append(ids, *f.WorkID)
		}
	}
	auto := false
	if o.Auto != nil && !o.ReadOnly {
		if auto, err = o.Auto(ctx); err != nil {
			return err
		}
	}
	return pgx.BeginFunc(ctx, o.pool, func(tx pgx.Tx) error {
		var digest string
		err := tx.QueryRow(ctx, `SELECT digest FROM pending_groups WHERE id = $1 AND settled_at IS NOT NULL FOR UPDATE`, g.ID).Scan(&digest)
		if errors.Is(err, pgx.ErrNoRows) || err == nil && digest != g.Digest {
			return nil // 做计划时又变了，下次重新做。
		}
		if err != nil {
			return fmt.Errorf("读取待整理的组: %w", err)
		}
		for _, id := range ids {
			p := Plan{SourceBase: g.Place, Shared: len(ids) > 1}
			if source {
				p.Source = g.DriveID
			}
			var videos []*planFile
			for _, f := range files {
				if f.Kind == "video" && works[f.ID] == id {
					videos = append(videos, f)
				}
			}
			main, err := buildPlan(ctx, tx, &p, id, videos, owners)
			if err != nil {
				return err
			}
			if !p.Shared && len(others) > 0 {
				p.keep(others)
			}
			status := "planned"
			if auto {
				status = "queued"
			}
			if _, err := tx.Exec(ctx, `
				INSERT INTO organize_runs (account_id, group_id, work_id, kind, status, digest, files, plan, batch)
				SELECT $1, $2, $3, 'organize', $4, $5, $6, $7, CASE WHEN $4 = 'queued' THEN (SELECT max(coalesce(batch, id)) FROM organize_runs
					WHERE account_id = $1 AND work_id = $3 AND kind = 'organize' AND status IN ('queued', 'running')) END`,
				g.Account, g.ID, id, status, g.Digest, main, p); err != nil {
				return fmt.Errorf("保存整理计划: %w", err)
			}
		}
		return nil
	})
}

// keep 把有用的其他文件放进影片文件夹。
func (p *Plan) keep(others []Move) {
	to := p.target(Target{Base: RoleLibrary, Path: append(slices.Clone(p.Targets[0].Path[:2]), keptFolder)})
	for _, m := range others {
		ext := filepath.Ext(m.FromName)
		m.To, m.ToName = to, m.FromName
		m.Base = strings.TrimSuffix(m.FromName, ext)
		m.Stem = m.Base
		p.Moves = append(p.Moves, m)
	}
}

// buildPlan 给一部作品的视频和字幕起名，返回正片的编号。
func buildPlan(ctx context.Context, tx pgx.Tx, p *Plan, work int64, videos []*planFile, owners map[int64][]*planFile) ([]int64, error) {
	w, category, err := placeWork(ctx, tx, work, &p.LibraryID)
	if err != nil {
		return nil, err
	}
	named := w.named()
	root := []string{category, named.folder()}
	p.target(Target{Base: RoleLibrary, Path: root})

	// 已经在媒体库里的版本，名称不能重复。执行时还会按网盘里实际的文件再核对一次。
	taken := map[string]bool{}
	rows, err := tx.Query(ctx, `
		SELECT f.name, f.disc FROM drive_files f JOIN file_matches m ON m.file_id = f.id JOIN pending_groups g ON g.id = f.group_id
		WHERE m.work_id = $1 AND g.place = 'library'`, work)
	if err != nil {
		return nil, fmt.Errorf("查询已有的版本: %w", err)
	}
	var name string
	var disc bool
	if _, err := pgx.ForEachRow(rows, []any{&name, &disc}, func() error { taken[strings.ToLower(nameStem(name, disc))] = true; return nil }); err != nil {
		return nil, fmt.Errorf("查询已有的版本: %w", err)
	}

	var mains []int64
	for _, f := range videos {
		m := Move{FileID: f.ID, DriveID: f.DriveID, Kind: "video", FromDir: f.dir, From: f.path, FromName: f.Name}
		path := slices.Clone(root)
		if f.Identify == "skipped" {
			m.Kind, m.Base, m.Stem, m.ToName = "extra", nameStem(f.Name, f.Disc), nameStem(f.Name, f.Disc), f.Name
			path = append(path, extrasFolder)
		} else {
			mains = append(mains, f.ID)
			m.Base = named.stem(f.Season, f.Episode, f.LastEpi, versionLabel(f.Version, f.Info))
			for n := 1; ; n++ {
				if m.Stem = numbered(m.Base, n); !taken[strings.ToLower(m.Stem)] {
					break
				}
			}
			taken[strings.ToLower(m.Stem)] = true
			m.ToName = m.Stem + videoExt(f.Name, f.Disc)
			if w.Kind == KindSeries {
				path = append(path, seasonFolder(f.Season))
			}
			if f.Disc {
				m.Kind = "disc"
				if strings.EqualFold(f.Name, discRoot) {
					// 用户直接放进来的 BDMV 不能改名，外面套一层文件夹。
					path, m.ToName = append(path, m.Stem), f.Name
				}
			}
		}
		m.To = p.target(Target{Base: RoleLibrary, Path: path})
		p.Moves = append(p.Moves, m)

		subs := owners[f.ID]
		slices.SortFunc(subs, func(a, b *planFile) int { return strings.Compare(a.Name, b.Name) })
		var names []string
		for _, s := range subs {
			names = append(names, s.Name)
		}
		renamed := subtitleNames(m.Stem, f.Name, names)
		for i, s := range subs {
			sm := Move{FileID: s.ID, DriveID: s.DriveID, Kind: "subtitle", FromDir: s.dir, From: s.path, FromName: s.Name,
				To: m.To, ToName: renamed[i], VideoID: f.ID, Tag: subtitleTag(s.Name, f.Name)}
			if m.Kind == "extra" {
				sm.ToName = s.Name
			}
			if f.Disc && s.Parent == f.DriveID {
				sm.Kind, sm.FromDir, sm.From = "inner", f.DriveID, append(slices.Clone(f.path), f.Name)
			}
			sm.Stem = strings.TrimSuffix(sm.ToName, filepath.Ext(sm.ToName))
			sm.Base = sm.Stem
			p.Moves = append(p.Moves, sm)
		}
	}
	return mains, nil
}

// nameStem 去掉视频的扩展名。文件夹没有扩展名。
func nameStem(name string, dir bool) string {
	if dir {
		return name
	}
	ext := filepath.Ext(name)
	stem := strings.TrimSuffix(name, ext)
	if strings.EqualFold(ext, ".iso") {
		stem = strings.TrimSuffix(stem, ".bluray")
	}
	return stem
}

// placeWork 返回作品和它的分类。还没有文件进媒体库、也没有手动指定分类的，按当前设置重新分类。
func placeWork(ctx context.Context, tx pgx.Tx, id int64, library *int64) (w planWork, category string, err error) {
	err = tx.QueryRow(ctx, `
		SELECT id, kind, tmdb_id, title, coalesce(year, 0), genres, type, language, countries FROM works WHERE id = $1 FOR UPDATE`, id).
		Scan(&w.ID, &w.Kind, &w.TMDbID, &w.Title, &w.Year, &w.Genres, &w.Type, &w.Language, &w.Countries)
	if err != nil {
		return w, "", fmt.Errorf("读取作品: %w", err)
	}
	disabled, err := disabledCategories(ctx, tx)
	if err != nil {
		return w, "", fmt.Errorf("读取媒体库: %w", err)
	}
	key := Classify(traits(tmdb.Work{Kind: w.Kind, Genres: w.Genres, Type: w.Type, Language: w.Language, Countries: w.Countries}), disabled)
	err = tx.QueryRow(ctx, `
		UPDATE works SET library_id = CASE WHEN library_manual OR `+workInLibrary+` THEN library_id ELSE (SELECT id FROM libraries WHERE key = $2) END
		WHERE id = $1 RETURNING library_id`, id, key).Scan(library)
	if err == nil {
		err = tx.QueryRow(ctx, `SELECT name FROM libraries WHERE id = $1`, *library).Scan(&category)
	}
	if err != nil {
		return w, "", fmt.Errorf("更新分类: %w", err)
	}
	return w, cleanName(category, maxTitleBytes), nil
}

// extraOwner 返回花絮归哪部作品：离它最近的正片都是同一部时归它，分不清时为 0。
func extraOwner(f *planFile, mains []*planFile) int64 {
	best, work := -1, int64(0)
	for _, m := range mains {
		n := 0
		for n < len(f.path) && n < len(m.path) && f.path[n] == m.path[n] {
			n++
		}
		switch {
		case n > best:
			best, work = n, *m.WorkID
		case n == best && work != *m.WorkID:
			work = 0
		}
	}
	return work
}

// ownerOf 找字幕属于哪个视频：先看同一个文件夹，再看整组的正片。对不上时为空。
func ownerOf(sub *planFile, files, mains []*planFile) *planFile {
	var same []*planFile
	for _, f := range files {
		if f.Kind == "video" && f.dir == sub.dir {
			same = append(same, f)
		}
	}
	for _, videos := range [][]*planFile{same, mains} {
		var names []string
		for _, v := range videos {
			name := v.Name
			if v.Disc {
				name += ".iso" // 文件夹名里的点不是扩展名。
			}
			names = append(names, name)
		}
		if at := subtitleOwner(sub.Name, names); at >= 0 {
			return videos[at]
		}
	}
	return nil
}

// failGroup 记下这一组没法整理，等用户处理。
func (o *Organizer) failGroup(ctx context.Context, group int64, reason string) error {
	if _, err := o.pool.Exec(ctx, `
		UPDATE file_steps s SET status = 'failed', reason = $2, updated_at = now() FROM drive_files f
		WHERE f.id = s.file_id AND f.group_id = $1 AND s.step = 'organize' AND s.status = 'pending'`, group, reason); err != nil {
		return fmt.Errorf("记录整理失败: %w", err)
	}
	return nil
}

func (o *Organizer) planFiles(ctx context.Context, group int64) ([]*planFile, error) {
	return planFiles(ctx, o.pool, `f.group_id = $1`, group)
}

type querier interface {
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
}

func planFiles(ctx context.Context, db querier, where string, args ...any) ([]*planFile, error) {
	rows, err := db.Query(ctx, `
		SELECT f.id, f.file_id, f.name, f.kind, f.disc, f.folders, f.parent_id,
			coalesce((SELECT status FROM file_steps WHERE file_id = f.id AND step = 'identify'), ''),
			coalesce((SELECT status FROM file_steps WHERE file_id = f.id AND step = 'organize'), ''),
			m.work_id, coalesce(m.season, 0), coalesce(m.episode, 0), coalesce(m.episode_end, 0), coalesce(m.version, '{}'), i.info,
			CASE WHEN t.file_id IS NULL THEN 0 ELSE coalesce(t.video_id, -1) END
		FROM drive_files f LEFT JOIN file_matches m ON m.file_id = f.id LEFT JOIN media_info i ON i.sha1 = f.sha1 AND i.size = f.size
		LEFT JOIN subtitles t ON t.file_id = f.id
		WHERE `+where+` ORDER BY f.folders, f.name, f.id`, args...)
	if err != nil {
		return nil, fmt.Errorf("读取要整理的文件: %w", err)
	}
	files, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (*planFile, error) {
		f := &planFile{path: []string{}}
		return f, row.Scan(&f.ID, &f.DriveID, &f.Name, &f.Kind, &f.Disc, &f.Folders, &f.Parent, &f.Identify, &f.Organize,
			&f.WorkID, &f.Season, &f.Episode, &f.LastEpi, &f.Version, &f.Info, &f.Owner)
	})
	if err != nil {
		return nil, fmt.Errorf("读取要整理的文件: %w", err)
	}
	return files, nil
}

// node 是文件夹里的一项，path 是从媒体目录到它所在文件夹的名称。
type node struct {
	file p115.File
	dir  string
	path []string
}

// walk 列出一个文件夹里的全部内容，包括子文件夹自己。skip 里的文件夹不往下看。
func walk(ctx context.Context, d Drive, account int64, dir string, path []string, skip map[string]bool) ([]node, error) {
	type folder struct {
		id   string
		path []string
	}
	var out []node
	for queue := []folder{{dir, path}}; len(queue) > 0; queue = queue[1:] {
		at := queue[0]
		files, err := listAll(ctx, d, account, at.id)
		if err != nil {
			return nil, err
		}
		for _, f := range files {
			out = append(out, node{f, at.id, at.path})
			if f.Dir && !skip[f.ID] {
				queue = append(queue, folder{f.ID, append(slices.Clone(at.path), f.Name)})
			}
		}
	}
	return out, nil
}

func (o *Organizer) baseDir(ctx context.Context, account int64, role string) (dir string, err error) {
	if err = o.pool.QueryRow(ctx, `SELECT dir_id FROM media_folders WHERE account_id = $1 AND role = $2`, account, role).Scan(&dir); err != nil {
		return "", fmt.Errorf("查询媒体目录: %w", err)
	}
	return dir, nil
}
