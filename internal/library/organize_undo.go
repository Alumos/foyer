package library

import (
	"context"
	"errors"
	"fmt"
	"slices"

	"github.com/jackc/pgx/v5"

	p115 "github.com/Alumos/foyer/p115client-go"
)

// Undo 撤回一次整理：影片、字幕和花絮回到原来的位置，名称也改回去。只能撤回这些文件最近的一次。
// 已经进回收站的原文件夹不恢复，按原名重建。
func (o *Organizer) Undo(ctx context.Context, id int64) error {
	if o.ReadOnly {
		return ErrReadOnly
	}
	return pgx.BeginFunc(ctx, o.pool, func(tx pgx.Tx) error {
		var account, work int64
		var files []int64
		var plan Plan
		err := tx.QueryRow(ctx, `
			SELECT account_id, work_id, files, plan FROM organize_runs r
			WHERE id = $1 AND kind = 'organize' AND status = 'done' AND NOT undone
				AND NOT EXISTS (SELECT FROM organize_runs n WHERE n.id > r.id AND n.status <> 'failed' AND n.files && r.files)
			FOR UPDATE`, id).Scan(&account, &work, &files, &plan)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNoUndo
		}
		if err != nil {
			return fmt.Errorf("读取整理记录: %w", err)
		}
		back, err := reverse(ctx, tx, plan)
		if err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `
			INSERT INTO organize_runs (account_id, work_id, kind, status, files, plan, undo_of) VALUES ($1, $2, 'undo', 'queued', $3, $4, $5)`,
			account, work, files, back, id); err != nil {
			return fmt.Errorf("保存撤回计划: %w", err)
		}
		return nil
	})
}

// reverse 把计划反过来。文件现在的位置以记录为准。
func reverse(ctx context.Context, tx pgx.Tx, p Plan) (Plan, error) {
	back := Plan{LibraryID: p.LibraryID, SourceBase: p.SourceBase}
	for _, m := range p.Moves {
		if m.Kind == "inner" {
			continue
		}
		b := Move{FileID: m.FileID, DriveID: m.DriveID, Kind: m.Kind, From: p.Targets[m.To].Path, FromName: m.ToName,
			ToName: m.FromName, VideoID: m.VideoID, Tag: m.Tag}
		b.Base = nameStem(m.FromName, m.Kind == "disc")
		b.Stem = b.Base
		if m.FileID != 0 {
			if err := tx.QueryRow(ctx, `SELECT parent_id FROM drive_files WHERE id = $1`, m.FileID).Scan(&b.FromDir); errors.Is(err, pgx.ErrNoRows) {
				return back, ErrNoUndo
			} else if err != nil {
				return back, fmt.Errorf("读取整理过的文件: %w", err)
			}
		} else {
			b.FromDir = p.Targets[m.To].DirID
		}
		b.To = back.target(Target{Base: p.SourceBase, Path: m.From, DirID: p.Source})
		back.Moves = append(back.Moves, b)
	}
	return back, nil
}

// settleUndo 把撤回的文件放回待整理，并记为已撤回，不再自动整理。
func settleUndo(ctx context.Context, tx pgx.Tx, r *organizeRun, a *arrival, ids []int64) error {
	// 原来是文件夹的，组就是那个文件夹；散放的和整个是一套原盘的，组是视频自己。
	first := r.Plan.Moves[slices.IndexFunc(r.Plan.Moves, func(m Move) bool { return m.Kind == "video" || m.Kind == "disc" })]
	drive, name, dir := first.DriveID, first.ToName, first.Kind == "disc"
	if path := r.Plan.Targets[first.To].Path; len(path) > 0 {
		drive, name, dir = a.dirs[first.To][1], path[0], true
	}
	var group int64
	if err := tx.QueryRow(ctx, `
		INSERT INTO pending_groups (account_id, drive_id, name, dir, complete, settled_at, place) VALUES ($1, $2, $3, $4, true, now(), $5)
		ON CONFLICT (account_id, drive_id) DO UPDATE SET place = EXCLUDED.place, settled_at = now() RETURNING id`,
		r.Account, drive, name, dir, r.Plan.SourceBase).Scan(&group); err != nil {
		return fmt.Errorf("记录撤回结果: %w", err)
	}
	for _, m := range r.Plan.Moves {
		if !slices.Contains(ids, m.FileID) {
			continue
		}
		folders := []string{}
		if path := r.Plan.Targets[m.To].Path; len(path) > 1 {
			folders = path[1:]
		}
		if _, err := tx.Exec(ctx, `
			UPDATE drive_files SET group_id = $2, folders = $3 WHERE id = $1`, m.FileID, group, folders); err != nil {
			return fmt.Errorf("记录撤回结果: %w", err)
		}
		if m.Kind != "disc" {
			continue
		}
		// 原盘里的字幕，第一层文件夹自己就是原盘时没有经过别的文件夹。
		inner := []string{}
		if len(r.Plan.Targets[m.To].Path) > 0 {
			inner = append(slices.Clone(folders), m.ToName)
		}
		if _, err := tx.Exec(ctx, `
			UPDATE drive_files SET group_id = $2, folders = $3 WHERE account_id = $4 AND parent_id = $1`,
			m.DriveID, group, inner, r.Account); err != nil {
			return fmt.Errorf("记录撤回结果: %w", err)
		}
	}
	if _, err := tx.Exec(ctx, `
		UPDATE file_steps SET status = 'failed', reason = $2, updated_at = now() WHERE file_id = ANY($1) AND step = 'organize'`, ids, reasonUndone); err != nil {
		return fmt.Errorf("记录撤回结果: %w", err)
	}
	if _, err := tx.Exec(ctx, `UPDATE subtitles SET path = '', attempts = 0, next_at = NULL WHERE video_id = ANY($1)`, ids); err != nil {
		return fmt.Errorf("记录撤回结果: %w", err)
	}
	return nil
}

// removeEmptyWork 在撤回后把空的影片文件夹移到回收站。里面还有任何文件都不动。
func (o *Organizer) removeEmptyWork(ctx context.Context, r *organizeRun) error {
	var dir string
	err := o.pool.QueryRow(ctx, `SELECT dir_id FROM library_dirs WHERE account_id = $1 AND work_id = $2`, r.Account, r.Work).Scan(&dir)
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
	if err == nil {
		if slices.ContainsFunc(tree, func(n node) bool { return !n.file.Dir }) {
			return nil
		}
		if err := o.drive.BackgroundDelete(ctx, r.Account, []string{dir}); err != nil {
			return err
		}
	}
	if _, err := o.pool.Exec(ctx, `DELETE FROM library_dirs WHERE account_id = $1 AND dir_id = $2`, r.Account, dir); err != nil {
		return fmt.Errorf("更新媒体库文件夹: %w", err)
	}
	return nil
}
