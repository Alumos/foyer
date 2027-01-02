package library

import (
	"context"
	"errors"
	"fmt"
	"slices"

	"github.com/jackc/pgx/v5"

	"github.com/Alumos/foyer/internal/tmdb"
)

// ErrBadCategory 表示不能换到这个媒体库：种类不同，或者已停用。
var ErrBadCategory = errors.New("不能放进这个媒体库")

// busyWork 检查一部作品或一批文件是不是正在改名和移动。
func busyWork(ctx context.Context, tx pgx.Tx, work int64, files []int64) error {
	var busy bool
	if err := tx.QueryRow(ctx, `
		SELECT EXISTS (SELECT FROM organize_runs WHERE status IN ('queued', 'running') AND (work_id = $1 OR files && $2::bigint[]))`, work, files).Scan(&busy); err != nil {
		return fmt.Errorf("查询整理: %w", err)
	}
	if busy {
		return ErrMoving
	}
	return nil
}

// SetCategory 换媒体库，之后不再自动改。已在媒体库里的，整个影片文件夹移过去。
func (o *Organizer) SetCategory(ctx context.Context, work, library int64) error {
	return pgx.BeginFunc(ctx, o.pool, func(tx pgx.Tx) error {
		var old int64
		var manual, in bool
		err := tx.QueryRow(ctx, `SELECT library_id, library_manual, `+workInLibrary+` FROM works WHERE id = $1 FOR UPDATE`, work).Scan(&old, &manual, &in)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return fmt.Errorf("读取作品: %w", err)
		}
		if err := busyWork(ctx, tx, work, nil); err != nil {
			return err
		}
		var category string
		err = tx.QueryRow(ctx, `
			SELECT l.name FROM libraries l JOIN works w ON w.kind = l.kind WHERE w.id = $1 AND l.id = $2 AND (l.enabled OR l.id = w.library_id)`, work, library).Scan(&category)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrBadCategory
		}
		if err != nil {
			return fmt.Errorf("读取媒体库: %w", err)
		}
		if in && old != library {
			if o.ReadOnly {
				return ErrReadOnly
			}
			if err := moveCategory(ctx, tx, work, old, library, manual, cleanName(category, maxTitleBytes)); err != nil {
				return err
			}
		}
		if _, err := tx.Exec(ctx, `UPDATE works SET library_id = $2, library_manual = true WHERE id = $1`, work, library); err != nil {
			return fmt.Errorf("保存媒体库: %w", err)
		}
		if _, err := tx.Exec(ctx, `DELETE FROM organize_runs WHERE work_id = $1 AND status = 'planned'`, work); err != nil {
			return fmt.Errorf("清理整理计划: %w", err)
		}
		return nil
	})
}

// moveCategory 给每个账号安排一次移动，115 不能跨账号移动。
func moveCategory(ctx context.Context, tx pgx.Tx, work, from, to int64, manual bool, category string) error {
	rows, err := tx.Query(ctx, `
		SELECT d.account_id, d.dir_id, d.name, c.dir_id, c.name, array(
			SELECT f.id FROM drive_files f JOIN file_matches m ON m.file_id = f.id JOIN pending_groups g ON g.id = f.group_id
			WHERE m.work_id = d.work_id AND f.account_id = d.account_id AND g.place = 'library' ORDER BY f.id)
		FROM library_dirs d JOIN library_dirs c ON c.account_id = d.account_id AND c.library_id = d.library_id AND c.work_id IS NULL
		WHERE d.work_id = $1`, work)
	if err != nil {
		return fmt.Errorf("读取影片文件夹: %w", err)
	}
	type folder struct {
		Account                     int64
		ID, Name, Parent, ParentDir string
		Files                       []int64
	}
	folders, err := pgx.CollectRows(rows, pgx.RowToStructByPos[folder])
	if err != nil {
		return fmt.Errorf("读取影片文件夹: %w", err)
	}
	for _, f := range folders {
		p := Plan{LibraryID: to, SourceBase: RoleLibrary, OldLibrary: from, OldManual: manual,
			Targets: []Target{{Base: RoleLibrary, Path: []string{category}}},
			Moves: []Move{{DriveID: f.ID, Kind: "folder", FromDir: f.Parent, From: []string{f.ParentDir}, FromName: f.Name,
				ToName: f.Name, Base: f.Name, Stem: f.Name}}}
		if _, err := tx.Exec(ctx, `
			INSERT INTO organize_runs (account_id, work_id, kind, status, files, plan) VALUES ($1, $2, 'category', 'queued', $3, $4)`, f.Account, work, f.Files, p); err != nil {
			return fmt.Errorf("安排换媒体库: %w", err)
		}
	}
	return nil
}

// settleCategory 记下影片文件夹已经在新的分类里，本地字幕跟着换位置。
func (o *Organizer) settleCategory(ctx context.Context, r *organizeRun) error {
	return pgx.BeginFunc(ctx, o.pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `UPDATE library_dirs SET library_id = $3 WHERE account_id = $1 AND work_id = $2`, r.Account, r.Work, r.Plan.LibraryID); err != nil {
			return fmt.Errorf("记录换媒体库: %w", err)
		}
		if _, err := tx.Exec(ctx, `
			UPDATE subtitles t SET path = $3 || substr(t.path, strpos(t.path, '/')), attempts = 0, next_at = NULL
			FROM drive_files f, pending_groups g
			WHERE f.id = t.file_id AND g.id = f.group_id AND f.account_id = $1 AND g.place = 'library' AND t.path <> ''
				AND EXISTS (SELECT FROM drive_files v JOIN file_matches m ON m.file_id = v.id WHERE v.group_id = f.group_id AND m.work_id = $2)`,
			r.Account, r.Work, r.Plan.Targets[0].Path[0]); err != nil {
			return fmt.Errorf("记录换媒体库: %w", err)
		}
		return nil
	})
}

// matched 是修正匹配之前的识别结果，撤回时还原。
type matched struct {
	FileID     int64  `json:"fileId"`
	Season     *int   `json:"season"`
	Episode    *int   `json:"episode"`
	EpisodeEnd *int   `json:"episodeEnd"`
	Source     string `json:"source"`
	Score      int    `json:"score"`
}

func restoreMatches(ctx context.Context, tx pgx.Tx, work int64, before []matched) error {
	for _, m := range before {
		if _, err := tx.Exec(ctx, `
			UPDATE file_matches SET work_id = $2, season = $3, episode = $4, episode_end = $5, source = $6, score = $7 WHERE file_id = $1`,
			m.FileID, work, m.Season, m.Episode, m.EpisodeEnd, m.Source, m.Score); err != nil {
			return fmt.Errorf("还原匹配: %w", err)
		}
	}
	return nil
}

// Correct 把认错的视频改成用户选定的作品，之后不再自动改。还没整理的重新做计划，已在媒体库里的移到正确的影片文件夹。
func (o *Organizer) Correct(ctx context.Context, w tmdb.Work, files []PendingFile) error {
	if w.Kind == KindSeries && slices.ContainsFunc(files, func(f PendingFile) bool { return f.Season == nil || f.Episode == nil }) {
		return ErrNeedEpisode
	}
	var ids []int64
	for i := range files {
		if w.Kind == KindMovie {
			files[i].Season, files[i].Episode, files[i].EpisodeEnd = nil, nil, nil
		}
		ids = append(ids, files[i].ID)
	}
	return pgx.BeginFunc(ctx, o.pool, func(tx pgx.Tx) error {
		if err := busyWork(ctx, tx, 0, ids); err != nil {
			return err
		}
		rows, err := tx.Query(ctx, `
			SELECT f.account_id, m.work_id, g.place = 'library', array_agg(f.id ORDER BY f.id),
				jsonb_agg(jsonb_build_object('fileId', f.id, 'season', m.season, 'episode', m.episode, 'episodeEnd', m.episode_end, 'source', m.source, 'score', m.score))
			FROM drive_files f JOIN file_matches m ON m.file_id = f.id JOIN file_steps s ON s.file_id = f.id AND s.step = 'identify' AND s.status = 'done'
			JOIN pending_groups g ON g.id = f.group_id
			WHERE f.id = ANY($1) AND m.work_id IS NOT NULL GROUP BY 1, 2, 3 ORDER BY 3, 1, 2`, ids)
		if err != nil {
			return fmt.Errorf("读取要修正的视频: %w", err)
		}
		type batch struct {
			Account, Work int64
			In            bool
			Files         []int64
			Before        []matched
		}
		batches, err := pgx.CollectRows(rows, pgx.RowToStructByPos[batch])
		if err != nil {
			return fmt.Errorf("读取要修正的视频: %w", err)
		}
		found := 0
		for _, b := range batches {
			found += len(b.Files)
			if b.In && o.ReadOnly {
				return ErrReadOnly
			}
		}
		if found == 0 || found != len(ids) {
			return ErrHandled
		}
		work, err := saveWork(ctx, tx, w)
		if err != nil {
			return fmt.Errorf("保存匹配: %w", err)
		}
		for _, f := range files {
			if _, err := tx.Exec(ctx, `
				UPDATE file_matches SET work_id = $2, season = $3, episode = $4, episode_end = $5, source = 'manual', score = 100, candidates = '[]' WHERE file_id = $1`,
				f.ID, work, f.Season, f.Episode, f.EpisodeEnd); err != nil {
				return fmt.Errorf("保存匹配: %w", err)
			}
		}
		if _, err := tx.Exec(ctx, `DELETE FROM organize_runs WHERE status = 'planned' AND files && $1::bigint[]`, ids); err != nil {
			return fmt.Errorf("清理整理计划: %w", err)
		}
		for _, b := range batches {
			if b.In {
				err = moveMatch(ctx, tx, b.Account, b.Work, work, b.Files, b.Before)
			} else {
				_, err = tx.Exec(ctx, `
					UPDATE file_steps SET status = 'pending', reason = '', updated_at = now() WHERE file_id = ANY($1) AND step = 'organize' AND status = 'failed'`, b.Files)
			}
			if err != nil {
				return fmt.Errorf("安排修正匹配: %w", err)
			}
		}
		return nil
	})
}

// moveMatch 安排把媒体库里的视频移到另一部作品的文件夹，它们的字幕跟着走。同一次整理的正片全都移走时，花絮也跟着走。
func moveMatch(ctx context.Context, tx pgx.Tx, account, from, to int64, ids []int64, before []matched) error {
	var library int64
	var category, folder, root string
	if err := tx.QueryRow(ctx, `
		SELECT d.library_id, c.name, d.name, d.dir_id FROM library_dirs d JOIN library_dirs c ON c.account_id = d.account_id AND c.library_id = d.library_id AND c.work_id IS NULL
		WHERE d.account_id = $1 AND d.work_id = $2`, account, from).Scan(&library, &category, &folder, &root); err != nil {
		return err
	}
	files, err := planFiles(ctx, tx, `f.id = ANY($1) OR f.group_id IN (SELECT group_id FROM drive_files WHERE id = ANY($1)) AND (
		EXISTS (SELECT FROM subtitles WHERE file_id = f.id AND video_id = ANY($1)) OR NOT EXISTS (
			SELECT FROM drive_files o JOIN file_matches m ON m.file_id = o.id WHERE o.group_id = f.group_id AND m.work_id IS NOT NULL AND NOT o.id = ANY($1)))`, ids)
	if err != nil {
		return err
	}
	old := map[int64]matched{}
	for _, m := range before {
		old[m.FileID] = m
	}
	var videos []*planFile
	owners := map[int64][]*planFile{}
	for _, f := range files {
		f.dir, f.path = f.Parent, []string{category, folder}
		switch {
		case f.Kind == "subtitle":
			if f.Owner > 0 {
				owners[f.Owner] = append(owners[f.Owner], f)
			}
			continue
		case f.Parent == root:
		case f.Identify == "skipped":
			f.path = append(f.path, extrasFolder)
		case old[f.ID].Season != nil:
			f.path = append(f.path, seasonFolder(*old[f.ID].Season))
		}
		videos = append(videos, f)
	}
	for _, v := range videos {
		for _, s := range owners[v.ID] {
			s.path = v.path
		}
	}
	p := Plan{SourceBase: RoleLibrary, OldLibrary: library, OldWork: from, Before: before}
	mains, err := buildPlan(ctx, tx, &p, to, videos, owners)
	if err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `
		INSERT INTO organize_runs (account_id, work_id, kind, status, files, plan) VALUES ($1, $2, 'match', 'queued', $3, $4)`, account, to, mains, p)
	return err
}

// Problem 是没能整理、等用户处理的一组。
type Problem struct {
	AccountID int64       `json:"accountId"`
	Group     int64       `json:"group"`
	Name      string      `json:"name"`
	Reason    string      `json:"reason"`
	Files     []GroupFile `json:"files"`
	Subtitles []GroupFile `json:"subtitles"` // 对不上视频的
}

type GroupFile struct {
	ID   int64  `json:"id"`
	Name string `json:"name"`
}

// Problems 列出整理失败的组，撤回的不算。
func (o *Organizer) Problems(ctx context.Context) ([]Problem, error) {
	rows, err := o.pool.Query(ctx, `
		SELECT g.account_id, g.id, g.name, min(s.reason), jsonb_agg(jsonb_build_object('id', f.id, 'name', f.name) ORDER BY f.folders, f.name, f.id), '[]'::jsonb
		FROM file_steps s JOIN drive_files f ON f.id = s.file_id JOIN pending_groups g ON g.id = f.group_id
		WHERE s.step = 'organize' AND s.status = 'failed' AND s.reason <> $1 GROUP BY g.id ORDER BY max(s.updated_at) DESC, g.id`, reasonUndone)
	if err != nil {
		return nil, fmt.Errorf("查询整理失败的: %w", err)
	}
	out, err := pgx.CollectRows(rows, pgx.RowToStructByPos[Problem])
	if err != nil {
		return nil, fmt.Errorf("查询整理失败的: %w", err)
	}
	for i := range out {
		if out[i].Reason != reasonSubtitle {
			continue
		}
		files, err := o.planFiles(ctx, out[i].Group)
		if err != nil {
			return nil, err
		}
		var mains []*planFile
		discs := map[string]bool{}
		for _, f := range files {
			f.dir = f.Parent
			discs[f.DriveID] = f.Disc
			if f.Kind == "video" && f.Organize != "" {
				mains = append(mains, f)
			}
		}
		for _, f := range files {
			if f.Kind == "subtitle" && f.Owner == 0 && !discs[f.Parent] && ownerOf(f, files, mains) == nil {
				out[i].Subtitles = append(out[i].Subtitles, GroupFile{f.ID, f.Name})
			}
		}
	}
	return out, nil
}

// AssignSubtitles 记下用户给字幕指定的视频，值为 0 表示不属于任何视频。之后重新整理这一组。
func (o *Organizer) AssignSubtitles(ctx context.Context, owners map[int64]int64) error {
	return pgx.BeginFunc(ctx, o.pool, func(tx pgx.Tx) error {
		for subtitle, video := range owners {
			tag, err := tx.Exec(ctx, `
				INSERT INTO subtitles (file_id, video_id, original_name)
				SELECT f.id, nullif($2, 0), f.name FROM drive_files f JOIN pending_groups g ON g.id = f.group_id
				WHERE f.id = $1 AND f.kind = 'subtitle' AND g.place <> 'library'
					AND ($2 = 0 OR EXISTS (SELECT FROM drive_files v WHERE v.id = $2 AND v.kind = 'video' AND v.group_id = f.group_id))
				ON CONFLICT (file_id) DO UPDATE SET video_id = EXCLUDED.video_id`, subtitle, video)
			if err != nil {
				return fmt.Errorf("保存字幕的视频: %w", err)
			}
			if tag.RowsAffected() == 0 {
				return ErrHandled
			}
			if _, err := tx.Exec(ctx, `
				UPDATE file_steps s SET status = 'pending', reason = '', updated_at = now() FROM drive_files f
				WHERE f.id = s.file_id AND s.step = 'organize' AND s.status = 'failed' AND s.reason = $2
					AND f.group_id = (SELECT group_id FROM drive_files WHERE id = $1)`, subtitle, reasonSubtitle); err != nil {
				return fmt.Errorf("重新整理: %w", err)
			}
		}
		return nil
	})
}
