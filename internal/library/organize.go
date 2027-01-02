package library

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	p115 "github.com/Alumos/foyer/p115client-go"
)

// 一次请求最多改名或移动这么多个。
const changeBatch = 100

var (
	ErrReadOnly = errors.New("只读模式下不整理")
	ErrNoUndo   = errors.New("这次整理不能撤回")

	// errGone 表示要整理的文件都不在原处了，还没有动过任何文件。
	errGone = errors.New("要整理的文件不在了")
)

// Organizer 把识别、探测好的影片改名并移进媒体库，也负责撤回。
type Organizer struct {
	pool  *pgxpool.Pool
	drive Drive
	log   *slog.Logger
	// ReadOnly 为 true 时只做计划，不改名也不移动。
	ReadOnly bool
	// Auto 返回用户有没有打开自动整理，为空时不自动。
	Auto func(ctx context.Context) (bool, error)
}

func NewOrganizer(pool *pgxpool.Pool, drive Drive, log *slog.Logger) *Organizer {
	return &Organizer{pool: pool, drive: drive, log: log}
}

// Work 处理一小段时间，由后台任务定时叫醒。先做用户确认过的，再做新的计划。
func (o *Organizer) Work(ctx context.Context) error {
	for deadline := time.Now().Add(workFor); time.Now().Before(deadline) && ctx.Err() == nil; {
		if !o.ReadOnly {
			if did, err := o.runNext(ctx); err != nil {
				return err
			} else if did {
				continue
			}
		}
		if did, err := o.planNext(ctx); err != nil || !did {
			return err
		}
	}
	return nil
}

// Confirm 让用户选中的计划开始执行，返回数量。
func (o *Organizer) Confirm(ctx context.Context, ids []int64) (int64, error) {
	if o.ReadOnly {
		return 0, ErrReadOnly
	}
	if err := o.dropStale(ctx); err != nil {
		return 0, err
	}
	tag, err := o.pool.Exec(ctx, `
		UPDATE organize_runs r SET status = 'queued', batch = (SELECT min(id) FROM organize_runs
			WHERE id = ANY($1) AND status = 'planned' AND account_id = r.account_id AND work_id = r.work_id)
		WHERE id = ANY($1) AND status = 'planned'`, ids)
	if err != nil {
		return 0, fmt.Errorf("开始整理: %w", err)
	}
	return tag.RowsAffected(), nil
}

// Retry 让失败的换媒体库、修正匹配和撤回再做一次。
func (o *Organizer) Retry(ctx context.Context, ids []int64) error {
	if o.ReadOnly {
		return ErrReadOnly
	}
	if _, err := o.pool.Exec(ctx, `
		UPDATE organize_runs SET status = 'queued', reason = '', attempts = 0, next_at = NULL, finished_at = NULL
		WHERE id = ANY($1) AND status = 'failed' AND kind <> 'organize'`, ids); err != nil {
		return fmt.Errorf("重试整理: %w", err)
	}
	return nil
}

// Again 让整理失败或撤回过的视频重新整理。
func (o *Organizer) Again(ctx context.Context, files []int64) error {
	_, err := o.pool.Exec(ctx, `
		WITH step AS (UPDATE file_steps SET status = 'pending', reason = '', updated_at = now()
			WHERE file_id = ANY($1) AND step = 'organize' AND status = 'failed' RETURNING file_id)
		UPDATE pending_groups g SET plan_at = NULL FROM step JOIN drive_files f ON f.id = step.file_id WHERE g.id = f.group_id`, files)
	if err != nil {
		return fmt.Errorf("重新整理: %w", err)
	}
	return nil
}

type organizeRun struct {
	ID, Account int64
	Group       *int64
	Work        int64
	Kind        string
	Files       []int64
	Plan        Plan
	UndoOf      *int64
	Attempts    int
}

// runNext 执行一次整理或撤回，没有要做的返回 false。
func (o *Organizer) runNext(ctx context.Context) (bool, error) {
	if err := o.dropStale(ctx); err != nil {
		return false, err
	}
	var r organizeRun
	err := pgx.BeginFunc(ctx, o.pool, func(tx pgx.Tx) error {
		// 移动时不能扫描，马上要开始的扫描也先让它做完。
		err := tx.QueryRow(ctx, `
			SELECT r.id, r.account_id FROM organize_runs r JOIN drive_accounts a ON a.id = r.account_id LEFT JOIN pending_groups g ON g.id = r.group_id
			WHERE r.status IN ('queued', 'running') AND (r.next_at IS NULL OR r.next_at <= now()) AND a.stopped = '' AND (r.status = 'running'
				OR (r.kind <> 'organize' OR g.settled_at IS NOT NULL)
				AND NOT EXISTS (SELECT FROM scans WHERE account_id = a.id AND (status IN ('queued', 'running') OR status = 'waiting' AND next_at < now() + interval '5 seconds'))
				AND NOT `+movingFiles+`)
			ORDER BY r.status = 'queued', r.id LIMIT 1 FOR UPDATE OF r, a`).Scan(&r.ID, &r.Account)
		if err != nil {
			return err
		}
		return tx.QueryRow(ctx, `
			UPDATE organize_runs SET status = 'running' WHERE id = $1 RETURNING group_id, work_id, kind, files, plan, undo_of, attempts`, r.ID).
			Scan(&r.Group, &r.Work, &r.Kind, &r.Files, &r.Plan, &r.UndoOf, &r.Attempts)
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("读取整理计划: %w", err)
	}

	arrived, err := o.execute(ctx, &r)
	switch reason := stopReason(err); {
	case err == nil:
		_, err := o.pool.Exec(ctx, `UPDATE organize_runs SET status = 'done', reason = '', next_at = NULL, group_id = NULL, finished_at = now() WHERE id = $1`, r.ID)
		if err == nil && r.UndoOf != nil {
			_, err = o.pool.Exec(ctx, `UPDATE organize_runs SET undone = true WHERE id = $1`, *r.UndoOf)
		}
		if err != nil {
			return false, fmt.Errorf("记录整理结果: %w", err)
		}
		return true, nil
	case ctx.Err() != nil:
		return true, nil // 服务正在停止，下次启动接着做。
	case reason != "":
		o.log.Warn("整理停止", "account", r.Account, "run", r.ID, "reason", reason, "error", err)
		return true, stopAccount(ctx, o.pool, r.Account, reason)
	case errors.Is(err, errGone):
		return true, o.fail(ctx, &r, nil, reasonMissing, err)
	case r.Attempts+1 >= maxAttempts:
		return true, o.fail(ctx, &r, arrived, reasonDrive, err)
	}
	o.log.Warn("整理出错，稍后重试", "run", r.ID, "error", err)
	if _, err := o.pool.Exec(ctx, `
		UPDATE organize_runs SET attempts = attempts + 1, next_at = now() + make_interval(secs => $2 * power(2, attempts)) WHERE id = $1`, r.ID, retryAfter.Seconds()); err != nil {
		return false, fmt.Errorf("推迟整理: %w", err)
	}
	return true, nil
}

// fail 放弃这一次。已经移好的照样记下，没移的留在原处等用户处理。
func (o *Organizer) fail(ctx context.Context, r *organizeRun, arrived *arrival, reason string, cause error) error {
	o.log.Warn("整理失败", "run", r.ID, "reason", reason, "error", cause)
	if arrived != nil {
		if err := o.settle(ctx, r, arrived); err != nil {
			return err
		}
	}
	return pgx.BeginFunc(ctx, o.pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `UPDATE organize_runs SET status = 'failed', reason = $2, finished_at = now(), next_at = NULL, group_id = NULL WHERE id = $1`, r.ID, reason); err != nil {
			return fmt.Errorf("记录整理失败: %w", err)
		}
		if r.Kind != "organize" {
			return nil // 已在媒体库里的，原来的步骤不变，重试的是这一次改动。
		}
		if _, err := tx.Exec(ctx, `
			UPDATE file_steps SET status = 'failed', reason = $2, updated_at = now() WHERE file_id = ANY($1) AND step = 'organize' AND status = 'pending'`, r.Files, reason); err != nil {
			return fmt.Errorf("记录整理失败: %w", err)
		}
		return nil
	})
}

// arrival 是已经移到位的文件。
type arrival struct {
	dirs  [][]string          // 每个目标逐层的文件夹编号
	names map[string]string   // 文件编号 → 现在的名称
	at    map[string]struct{} // 已经在目标里的文件编号
}

// execute 按计划改名和移动。每次都先按文件编号核对网盘现状，只补没做完的，所以中断后可以从头再调用。
func (o *Organizer) execute(ctx context.Context, r *organizeRun) (*arrival, error) {
	for {
		a, err := o.move(ctx, r)
		if err != nil {
			return a, err
		}
		if err := o.settle(ctx, r, a); err != nil {
			return a, err
		}
		more, err := o.cleanup(ctx, r, a)
		if err != nil || !more {
			return a, err
		}
	}
}

func (o *Organizer) move(ctx context.Context, r *organizeRun) (*arrival, error) {
	p := &r.Plan
	a := &arrival{names: map[string]string{}, at: map[string]struct{}{}}
	ours := map[string]bool{}
	for _, m := range p.Moves {
		ours[m.DriveID] = m.Kind != "inner"
	}

	present := make([][]p115.File, len(p.Targets)) // 目标里现有的内容
	for i, t := range p.Targets {
		dirs, err := o.ensure(ctx, r, t)
		if err != nil {
			return nil, err
		}
		a.dirs = append(a.dirs, dirs)
		if t.Base == RoleLibrary {
			p.Targets[i].DirID = last(dirs)
		}
		if present[i], err = listAll(ctx, o.drive, r.Account, dirs[len(dirs)-1]); err != nil {
			return nil, o.forgetDir(ctx, r.Account, dirs, err)
		}
	}
	current := map[string]string{} // 现在的名称
	for _, m := range p.Moves {
		if at := slices.IndexFunc(present[m.To], func(f p115.File) bool { return f.ID == m.DriveID }); at >= 0 && m.Kind != "inner" {
			a.at[m.DriveID], current[m.DriveID] = struct{}{}, present[m.To][at].Name
			a.names[m.DriveID] = current[m.DriveID]
		}
	}
	looked := map[string]bool{}
	for _, m := range p.Moves {
		if _, ok := a.at[m.DriveID]; ok || m.Kind == "inner" || looked[m.FromDir] {
			continue
		}
		looked[m.FromDir] = true
		files, err := listAll(ctx, o.drive, r.Account, m.FromDir)
		if err != nil && !errors.Is(err, p115.ErrNotFound) {
			return a, err
		}
		for _, f := range files {
			if ours[f.ID] && current[f.ID] == "" {
				current[f.ID] = f.Name
			}
		}
	}
	if err := o.findOthers(ctx, r, current); err != nil {
		return a, err
	}
	// 一部分文件被用户移走了：还没动过就不做了，动过的把剩下的做完。
	gone := func(m Move) bool { return m.Kind != "inner" && current[m.DriveID] == "" }
	if slices.ContainsFunc(p.Moves, func(m Move) bool { return gone(m) && m.Kind != "other" }) {
		if len(a.at) == 0 {
			return nil, errGone
		}
		o.log.Warn("有文件在整理时不见了", "run", r.ID)
	}
	p.Moves = slices.DeleteFunc(p.Moves, gone)

	// 按网盘里实际的文件再核对一次重名，绝不覆盖。
	for i := range p.Targets {
		p.number(i, slices.DeleteFunc(slices.Clone(present[i]), func(f p115.File) bool { return ours[f.ID] }))
	}
	if err := o.savePlan(ctx, r); err != nil {
		return a, err
	}

	names, moves := map[string]string{}, make([][]string, len(p.Targets))
	for _, m := range p.Moves {
		if m.Kind == "inner" {
			continue
		}
		if current[m.DriveID] != m.ToName {
			names[m.DriveID] = m.ToName
		}
		if _, ok := a.at[m.DriveID]; !ok {
			moves[m.To] = append(moves[m.To], m.DriveID)
		}
	}
	for batch := range slices.Chunk(slices.Sorted(maps.Keys(names)), changeBatch) {
		part := map[string]string{}
		for _, id := range batch {
			part[id] = names[id]
		}
		if err := o.drive.BackgroundRename(ctx, r.Account, part); err != nil {
			return a, err
		}
	}
	for to, ids := range moves {
		for batch := range slices.Chunk(ids, changeBatch) {
			if err := o.drive.BackgroundMove(ctx, r.Account, batch, last(a.dirs[to])); err != nil {
				return a, err
			}
		}
	}

	// 重新列一遍，以实际结果为准。
	if len(names) > 0 || slices.ContainsFunc(moves, func(ids []string) bool { return len(ids) > 0 }) {
		for i := range p.Targets {
			files, err := listAll(ctx, o.drive, r.Account, last(a.dirs[i]))
			if err != nil {
				return a, err
			}
			for _, f := range files {
				if ours[f.ID] {
					a.at[f.ID], a.names[f.ID] = struct{}{}, f.Name
				}
			}
		}
	}
	for _, m := range p.Moves {
		if m.Kind != "inner" && a.names[m.DriveID] != m.ToName {
			return a, errors.New("改名或移动没有全部生效")
		}
	}
	return a, nil
}

// findOthers 在撤回时找“其他”里的文件。它们没有单独的记录，影片文件夹重建过时，要在现在的文件夹里找。
func (o *Organizer) findOthers(ctx context.Context, r *organizeRun, current map[string]string) error {
	lost := func(m Move) bool { return m.Kind == "other" && m.FileID == 0 && current[m.DriveID] == "" }
	if r.UndoOf == nil || !slices.ContainsFunc(r.Plan.Moves, lost) {
		return nil
	}
	work := r.Work
	if r.Kind == "match" {
		work = r.Plan.OldWork
	}
	var dir string
	err := o.pool.QueryRow(ctx, `SELECT dir_id FROM library_dirs WHERE account_id = $1 AND work_id = $2`, r.Account, work).Scan(&dir)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("查询媒体库文件夹: %w", err)
	}
	tree, err := walk(ctx, o.drive, r.Account, dir, nil, nil)
	if err != nil && !errors.Is(err, p115.ErrNotFound) {
		return err
	}
	for _, m := range r.Plan.Moves {
		if !lost(m) {
			continue
		}
		if at := slices.IndexFunc(tree, func(n node) bool { return n.file.ID == m.DriveID }); at >= 0 {
			current[m.DriveID] = tree[at].file.Name
		}
	}
	return nil
}

func last(dirs []string) string { return dirs[len(dirs)-1] }

// number 给第 target 个目标里和现有文件重名的加序号。视频的序号变了，它的字幕跟着变。
func (p *Plan) number(target int, existing []p115.File) {
	stems, names := map[string]bool{}, map[string]bool{}
	for _, f := range existing {
		names[strings.ToLower(f.Name)] = true
		if f.Dir || IsVideo(f.Name) {
			stems[strings.ToLower(nameStem(f.Name, f.Dir))] = true
		}
	}
	renamed := map[int64][2]string{}
	pick := func(m *Move, used map[string]bool, suffix string) {
		old := m.Stem
		for n := 1; ; n++ {
			if m.Stem = numbered(m.Base, n); !used[strings.ToLower(m.Stem+suffix)] {
				break
			}
		}
		used[strings.ToLower(m.Stem+suffix)] = true
		if m.Kind != "disc" || m.ToName == old {
			m.ToName = m.Stem + strings.TrimPrefix(m.ToName, old)
		}
		if m.Stem != old {
			renamed[m.FileID] = [2]string{old, m.Stem}
		}
	}
	for i := range p.Moves {
		if m := &p.Moves[i]; m.To == target && (m.Kind == "video" || m.Kind == "disc" || m.Kind == "extra") {
			pick(m, stems, "")
			names[strings.ToLower(m.ToName)] = true
		}
	}
	for i := range p.Moves {
		m := &p.Moves[i]
		if m.To != target || m.Kind != "subtitle" && m.Kind != "other" && m.Kind != "inner" && m.Kind != "folder" {
			continue
		}
		if change, ok := renamed[m.VideoID]; ok && m.VideoID != 0 {
			if rest, ok := strings.CutPrefix(m.ToName, change[0]); ok {
				m.ToName = change[1] + rest
				m.Stem = strings.TrimSuffix(m.ToName, filepath.Ext(m.ToName))
				m.Base = m.Stem
			}
		}
		pick(m, names, strings.TrimPrefix(m.ToName, m.Stem))
	}
}

func (o *Organizer) savePlan(ctx context.Context, r *organizeRun) error {
	if _, err := o.pool.Exec(ctx, `UPDATE organize_runs SET plan = $2 WHERE id = $1`, r.ID, r.Plan); err != nil {
		return fmt.Errorf("保存整理计划: %w", err)
	}
	return nil
}

// ensure 找到或新建目标文件夹，返回从媒体目录开始逐层的编号，第一个是媒体目录自己。
func (o *Organizer) ensure(ctx context.Context, r *organizeRun, t Target) ([]string, error) {
	base, err := o.baseDir(ctx, r.Account, t.Base)
	if err != nil {
		return nil, err
	}
	dirs := []string{base}
	for depth, name := range t.Path {
		var dir string
		switch {
		case t.Base == RoleLibrary && depth == 0:
			dir, err = o.knownDir(ctx, r, nil, func() (string, string, error) {
				id, err := folderIn(ctx, o.drive, r.Account, base, name)
				return id, name, err
			})
		case t.Base == RoleLibrary && depth == 1:
			dir, err = o.knownDir(ctx, r, &r.Work, func() (string, string, error) { return o.workFolder(ctx, r, last(dirs), name) })
		case depth == 0 && t.DirID != "":
			dir, err = o.originalFolder(ctx, r.Account, base, name, t.DirID)
		default:
			dir, err = folderIn(ctx, o.drive, r.Account, last(dirs), name)
		}
		if err != nil {
			return nil, o.forgetDir(ctx, r.Account, dirs, err)
		}
		dirs = append(dirs, dir)
	}
	return dirs, nil
}

// originalFolder 返回撤回时用的第一层文件夹：原来的还在就用它，不在了按原名找或重建。
func (o *Organizer) originalFolder(ctx context.Context, account int64, base, name, id string) (string, error) {
	files, err := listAll(ctx, o.drive, account, base)
	if err != nil {
		return "", err
	}
	if slices.ContainsFunc(files, func(f p115.File) bool { return f.Dir && f.ID == id }) {
		return id, nil
	}
	return folderIn(ctx, o.drive, account, base, name)
}

// knownDir 返回记住的分类文件夹或影片文件夹，没有时用 find 去找，找到后记下。
func (o *Organizer) knownDir(ctx context.Context, r *organizeRun, work *int64, find func() (id, name string, err error)) (dir string, err error) {
	where, args := `work_id IS NULL AND library_id = $2`, []any{r.Account, r.Plan.LibraryID}
	if work != nil {
		where, args = `work_id = $2`, []any{r.Account, *work}
	}
	err = o.pool.QueryRow(ctx, `SELECT dir_id FROM library_dirs WHERE account_id = $1 AND `+where, args...).Scan(&dir)
	if err == nil {
		return dir, nil
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return "", fmt.Errorf("查询媒体库文件夹: %w", err)
	}
	var name string
	if dir, name, err = find(); err != nil {
		return "", err
	}
	if _, err := o.pool.Exec(ctx, `
		INSERT INTO library_dirs (account_id, library_id, work_id, dir_id, name) VALUES ($1, $2, $3, $4, $5) ON CONFLICT DO NOTHING`, r.Account, r.Plan.LibraryID, work, dir, name); err != nil {
		return "", fmt.Errorf("保存媒体库文件夹: %w", err)
	}
	return dir, nil
}

// forgetDir 在文件夹不见时忘掉记住的编号，下次重试会重新找或新建。
func (o *Organizer) forgetDir(ctx context.Context, account int64, dirs []string, cause error) error {
	if errors.Is(cause, p115.ErrNotFound) {
		if _, err := o.pool.Exec(ctx, `DELETE FROM library_dirs WHERE account_id = $1 AND dir_id = ANY($2)`, account, dirs); err != nil {
			return fmt.Errorf("更新媒体库文件夹: %w", err)
		}
	}
	return cause
}

// workFolder 在分类里按编号找影片文件夹，片名变了也认得出；没有就新建。返回编号和实际的名称。
func (o *Organizer) workFolder(ctx context.Context, r *organizeRun, category, name string) (string, string, error) {
	files, err := listAll(ctx, o.drive, r.Account, category)
	if err != nil {
		return "", "", err
	}
	want := tmdbTag.FindStringSubmatch(name)
	for _, f := range files {
		if got := tmdbTag.FindStringSubmatch(f.Name); f.Dir && got != nil && want != nil && got[1] == want[1] {
			return f.ID, f.Name, nil
		}
	}
	id, err := folderIn(ctx, o.drive, r.Account, category, name)
	return id, name, err
}

// enterLibrary 把文件记为已进媒体库。
//
// 它们自成一组，和原来的文件夹脱钩：用户以后从回收站恢复那个文件夹，或者把影片移回待整理，
// 扫描会当成新的一组，不会把媒体库里的文件当作不见了。
func enterLibrary(ctx context.Context, tx pgx.Tx, account int64, key, name string, files []int64) error {
	var group int64
	if err := tx.QueryRow(ctx, `
		INSERT INTO pending_groups (account_id, drive_id, name, dir, complete, settled_at, place) VALUES ($1, 'library-' || $2::text, $3, false, true, now(), 'library')
		ON CONFLICT (account_id, drive_id) DO UPDATE SET name = EXCLUDED.name RETURNING id`, account, key, name).Scan(&group); err != nil {
		return fmt.Errorf("记录已进媒体库: %w", err)
	}
	// 原盘文件夹里的字幕跟着文件夹走。
	if _, err := tx.Exec(ctx, `
		UPDATE drive_files f SET group_id = $2, folders = '{}' WHERE f.id = ANY($1)
			OR f.account_id = $3 AND f.parent_id IN (SELECT file_id FROM drive_files WHERE id = ANY($1) AND disc)`, files, group, account); err != nil {
		return fmt.Errorf("记录已进媒体库: %w", err)
	}
	return nil
}

// settle 把已经移到位的文件记进数据库。重复调用结果相同。
func (o *Organizer) settle(ctx context.Context, r *organizeRun, a *arrival) error {
	if r.Kind == "category" {
		if len(a.at) == 0 {
			return nil
		}
		return o.settleCategory(ctx, r)
	}
	var ids []int64
	var names, parents []string
	for _, m := range r.Plan.Moves {
		if _, ok := a.at[m.DriveID]; ok && m.FileID != 0 {
			ids, names, parents = append(ids, m.FileID), append(names, a.names[m.DriveID]), append(parents, last(a.dirs[m.To]))
		}
	}
	if len(ids) == 0 {
		return nil
	}
	return pgx.BeginFunc(ctx, o.pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `
			UPDATE drive_files f SET name = n.name, parent_id = n.parent FROM unnest($1::bigint[], $2::text[], $3::text[]) AS n (id, name, parent) WHERE f.id = n.id`,
			ids, names, parents); err != nil {
			return fmt.Errorf("记录整理结果: %w", err)
		}
		if r.Kind == "undo" {
			return settleUndo(ctx, tx, r, a, ids)
		}
		if err := enterLibrary(ctx, tx, r.Account, fmt.Sprint(r.ID), r.Plan.Targets[0].Path[1], ids); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `
			UPDATE file_steps SET status = 'done', reason = '', updated_at = now() WHERE file_id = ANY($1) AND step = 'organize' AND status <> 'done'`, ids); err != nil {
			return fmt.Errorf("记录整理结果: %w", err)
		}
		for _, m := range r.Plan.Moves {
			_, there := a.at[m.DriveID]
			if m.Kind != "inner" && (m.Kind != "subtitle" || !there) || !slices.Contains(ids, m.VideoID) {
				continue
			}
			path := strings.Join(append(slices.Clone(r.Plan.Targets[m.To].Path), m.ToName), "/")
			if _, err := tx.Exec(ctx, `
				INSERT INTO subtitles (file_id, video_id, tag, original_name, path) VALUES ($1, $2, $3, $4, $5)
				ON CONFLICT (file_id) DO UPDATE SET video_id = EXCLUDED.video_id, tag = EXCLUDED.tag, path = EXCLUDED.path, attempts = 0, next_at = NULL`,
				m.FileID, m.VideoID, m.Tag, m.FromName, path); err != nil {
				return fmt.Errorf("记录字幕: %w", err)
			}
		}
		return nil
	})
}

// cleanup 处理移空的文件夹。返回 true 表示发现还有要留下的文件，已经加进计划。
func (o *Organizer) cleanup(ctx context.Context, r *organizeRun, a *arrival) (bool, error) {
	p := &r.Plan
	switch r.Kind {
	case "category":
		return false, nil
	case "undo":
		return false, o.removeEmptyWork(ctx, r.Account, r.Work)
	case "match":
		if more, err := o.followOthers(ctx, r); err != nil || more {
			return more, err
		}
		return false, o.removeEmptyWork(ctx, r.Account, p.OldWork)
	}
	if p.Source == "" {
		return false, o.trashLoose(ctx, r)
	}
	base, err := o.baseDir(ctx, r.Account, p.SourceBase)
	if err != nil {
		return false, err
	}
	// 只处理还在原来媒体目录第一层的文件夹。
	files, err := listAll(ctx, o.drive, r.Account, base)
	if err != nil {
		return false, err
	}
	at := slices.IndexFunc(files, func(f p115.File) bool { return f.ID == p.Source && f.Dir })
	if at >= 0 {
		tree, err := walk(ctx, o.drive, r.Account, p.Source, []string{files[at].Name}, nil)
		if err != nil {
			return false, err
		}
		var others []Move
		for _, n := range tree {
			switch {
			case !n.file.Dir && !n.file.Complete, fileKind(n.file.Name) != "" && !n.file.Dir:
				// 还有别的影片，或者刚放进来新文件，留给下一次扫描。只剩分不清归谁的花絮时，当作没有正片。
				return false, o.strandExtras(ctx, r)
			case n.file.Dir || isJunk(n.file):
			default:
				others = append(others, Move{DriveID: n.file.ID, Kind: "other", FromDir: n.dir, From: n.path, FromName: n.file.Name})
			}
		}
		if len(others) > 0 && !p.Shared {
			p.keep(others)
			return true, o.savePlan(ctx, r)
		}
		if len(others) > 0 {
			// 几部作品共用的文件夹，分不清剩下的归谁。
			unmatched, err := o.baseDir(ctx, r.Account, RoleUnmatched)
			if err == nil && p.SourceBase != RoleUnmatched {
				err = o.drive.BackgroundMove(ctx, r.Account, []string{p.Source}, unmatched)
			}
			if err != nil {
				return false, err
			}
		} else if err := o.drive.BackgroundDelete(ctx, r.Account, []string{p.Source}); err != nil {
			return false, err
		}
		p.Trashed = true
		if err := o.savePlan(ctx, r); err != nil {
			return false, err
		}
	}
	return false, o.dropGroup(ctx, r)
}

// followOthers 在修正匹配后，如果原来的影片文件夹里没有视频了，把剩下的其他文件也带到新的文件夹。
func (o *Organizer) followOthers(ctx context.Context, r *organizeRun) (bool, error) {
	p := &r.Plan
	if p.OldWork == r.Work || r.UndoOf != nil {
		return false, nil
	}
	var dir string
	err := o.pool.QueryRow(ctx, `SELECT dir_id FROM library_dirs WHERE account_id = $1 AND work_id = $2`, r.Account, p.OldWork).Scan(&dir)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("查询媒体库文件夹: %w", err)
	}
	tree, err := walk(ctx, o.drive, r.Account, dir, slices.Clone(p.Moves[0].From[:2]), nil)
	if errors.Is(err, p115.ErrNotFound) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	var others []Move
	for _, n := range tree {
		if n.file.Dir {
			continue
		}
		if IsVideo(n.file.Name) {
			return false, nil
		}
		others = append(others, Move{DriveID: n.file.ID, Kind: "other", FromDir: n.dir, From: n.path, FromName: n.file.Name})
	}
	if len(others) == 0 {
		return false, nil
	}
	p.keep(others)
	return true, o.savePlan(ctx, r)
}

// strandExtras 在一组里只剩花絮时把它们记为失败，之后会和文件夹一起移到“未识别”。
func (o *Organizer) strandExtras(ctx context.Context, r *organizeRun) error {
	if r.Group == nil {
		return nil
	}
	if _, err := o.pool.Exec(ctx, `
		WITH extras AS (UPDATE file_steps s SET status = 'failed', reason = $2, updated_at = now() FROM drive_files f
			WHERE f.id = s.file_id AND f.group_id = $1 AND s.step = 'identify' AND s.status = 'skipped'
				AND NOT EXISTS (SELECT FROM drive_files o JOIN file_steps t ON t.file_id = o.id WHERE o.group_id = $1 AND t.step = 'identify' AND t.status <> 'skipped')
			RETURNING s.file_id, f.name)
		INSERT INTO file_matches (file_id, label) SELECT file_id, name FROM extras ON CONFLICT (file_id) DO NOTHING`, *r.Group, reasonExtra); err != nil {
		return fmt.Errorf("记录剩下的花絮: %w", err)
	}
	return nil
}

// dropGroup 去掉已经没有文件的组。
func (o *Organizer) dropGroup(ctx context.Context, r *organizeRun) error {
	if r.Group == nil {
		return nil
	}
	if _, err := o.pool.Exec(ctx, `DELETE FROM pending_groups g WHERE id = $1 AND NOT EXISTS (SELECT FROM drive_files WHERE group_id = g.id)`, *r.Group); err != nil {
		return fmt.Errorf("清理待整理的组: %w", err)
	}
	return nil
}

// trashLoose 把和散放的视频同名的 NFO、图片移到回收站。
func (o *Organizer) trashLoose(ctx context.Context, r *organizeRun) error {
	p := &r.Plan
	at := slices.IndexFunc(p.Moves, func(m Move) bool { return m.Kind == "video" })
	if at < 0 || p.SourceBase != RolePending || len(p.Moves[at].From) > 0 {
		return o.dropGroup(ctx, r)
	}
	stem := strings.ToLower(nameStem(p.Moves[at].FromName, false))
	files, err := listAll(ctx, o.drive, r.Account, p.Moves[at].FromDir)
	if err != nil {
		return err
	}
	var ids []string
	for _, f := range files {
		rest, ok := strings.CutPrefix(strings.ToLower(f.Name), stem)
		if ok && isJunk(f) && (strings.HasPrefix(rest, ".") || strings.HasPrefix(rest, "-")) {
			ids = append(ids, f.ID)
		}
	}
	if len(ids) > 0 {
		if err := o.drive.BackgroundDelete(ctx, r.Account, ids); err != nil {
			return err
		}
	}
	return o.dropGroup(ctx, r)
}
