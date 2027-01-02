package library

import (
	"context"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
)

// 列表都按作品合并：一部剧的各集散放着，会分成很多次整理，页面上只占一行。

// WorkInfo 是页面上显示的作品。
type WorkInfo struct {
	ID     int64  `json:"id"`
	Kind   string `json:"kind"`
	TMDbID int    `json:"tmdbId"`
	Title  string `json:"title"`
	Year   int    `json:"year"`
	Poster string `json:"poster"`
}

// Change 是一个文件的新旧名称。
type Change struct {
	FileID int64  `json:"fileId"`
	Kind   string `json:"kind"`
	From   string `json:"from"`
	To     string `json:"to"`
	Folder string `json:"folder"` // 影片文件夹里的子文件夹，直接放在里面时为空
}

// Planned 是一部作品的整理计划。
type Planned struct {
	AccountID int64    `json:"accountId"`
	Work      WorkInfo `json:"work"`
	LibraryID int64    `json:"libraryId"`
	Folder    string   `json:"folder"` // 影片文件夹的名称
	Runs      []int64  `json:"runs"`
	Status    string   `json:"status"` // planned、queued、running
	Videos    int      `json:"videos"`
	Subtitles int      `json:"subtitles"`
	Extras    int      `json:"extras"`
	Others    int      `json:"others"`
	Trash     bool     `json:"trash"`   // 原文件夹会移到回收站
	Changes   []Change `json:"changes"` // 前几个视频和字幕
}

type PlanPage struct {
	Total int       `json:"total"` // 有几部作品
	Ready [][]int64 `json:"ready"` // 全部可以确认的计划，一部作品一组，供全选
	Items []Planned `json:"items"`
}

const workColumns = `jsonb_build_object('id', w.id, 'kind', w.kind, 'tmdbId', w.tmdb_id, 'title', w.title, 'year', coalesce(w.year, 0), 'poster', w.poster)`

// changeList 是一批整理 r 里的全部改动，视频在前，同一个视频的字幕跟在后面。
const changeList = `
	SELECT r.account_id, r.work_id, coalesce((m->>'fileId')::bigint, 0) AS file_id, m->>'kind' AS kind, m->>'fromName' AS from_name, m->>'toName' AS to_name,
		array_to_string(array(SELECT jsonb_array_elements_text(r.plan->'targets'->(m->>'to')::int->'path') OFFSET 2), '/') AS folder,
		array_position(ARRAY['folder', 'disc', 'video', 'subtitle', 'inner', 'extra', 'other'], m->>'kind') AS rank,
		-- 字幕跟着它的视频排。
		(SELECT ARRAY[season, episode] FROM file_matches WHERE file_id = coalesce((m->>'videoId')::bigint, (m->>'fileId')::bigint)) AS episode
	FROM organize_runs r CROSS JOIN LATERAL jsonb_array_elements(r.plan->'moves') m`

const changeObject = `jsonb_build_object('fileId', c.file_id, 'kind', c.kind, 'from', c.from_name, 'to', c.to_name, 'folder', c.folder)`

// 先列视频和花絮以外的，按季和集排，再按新名称排。
const changeOrder = `c.rank > 5, c.episode NULLS FIRST, c.folder, c.rank > 3, c.to_name, c.file_id`

// openPlans 是等确认和正在做的整理。
const openPlans = `r.kind = 'organize' AND r.status IN ('planned', 'queued', 'running')`

// Plans 列出等确认和正在做的整理，一部作品一条。preview 是每条带上几个改动。
func (o *Organizer) Plans(ctx context.Context, offset, limit, preview int) (PlanPage, error) {
	page := PlanPage{Items: []Planned{}}
	if err := o.dropStale(ctx); err != nil {
		return page, err
	}
	if err := o.pool.QueryRow(ctx, `
		SELECT count(*), coalesce(jsonb_agg(w.runs ORDER BY w.runs[1]) FILTER (WHERE w.runs IS NOT NULL), '[]')
		FROM (SELECT array_agg(r.id ORDER BY r.id) FILTER (WHERE r.status = 'planned') AS runs
			FROM organize_runs r WHERE `+openPlans+` GROUP BY r.account_id, r.work_id) w`).Scan(&page.Total, &page.Ready); err != nil {
		return page, fmt.Errorf("查询整理计划: %w", err)
	}
	rows, err := o.pool.Query(ctx, `
		WITH page AS (
			SELECT r.account_id, r.work_id, array_agg(r.id ORDER BY r.id) AS runs,
				CASE WHEN bool_or(r.status = 'running') THEN 'running' WHEN bool_or(r.status = 'queued') THEN 'queued' ELSE 'planned' END AS status,
				bool_or(r.plan ? 'source') AS trash, min((r.plan->>'libraryId')::bigint) AS library_id, min(r.plan->'targets'->0->'path'->>1) AS folder
			FROM organize_runs r WHERE `+openPlans+` GROUP BY r.account_id, r.work_id ORDER BY min(r.id) OFFSET $1 LIMIT $2)
		SELECT p.account_id, `+workColumns+`, p.library_id, p.folder, p.runs, p.status, n.videos, n.subtitles, n.extras, n.others, p.trash,
			coalesce((SELECT jsonb_agg(x.change) FROM (SELECT `+changeObject+` AS change FROM (`+changeList+` WHERE r.id = ANY(p.runs)) c
				WHERE c.kind IN ('disc', 'video', 'subtitle', 'inner') ORDER BY `+changeOrder+` LIMIT $3) x), '[]')
		FROM page p JOIN works w ON w.id = p.work_id CROSS JOIN LATERAL (
			SELECT count(*) FILTER (WHERE m->>'kind' IN ('video', 'disc')) AS videos, count(*) FILTER (WHERE m->>'kind' IN ('subtitle', 'inner')) AS subtitles,
				count(*) FILTER (WHERE m->>'kind' = 'extra') AS extras, count(*) FILTER (WHERE m->>'kind' = 'other') AS others
			FROM organize_runs r CROSS JOIN LATERAL jsonb_array_elements(r.plan->'moves') m WHERE r.id = ANY(p.runs)) n
		ORDER BY p.runs[1]`, offset, limit, preview)
	if err != nil {
		return page, fmt.Errorf("查询整理计划: %w", err)
	}
	if page.Items, err = pgx.CollectRows(rows, pgx.RowToStructByPos[Planned]); err != nil {
		return page, fmt.Errorf("查询整理计划: %w", err)
	}
	return page, nil
}

type ChangePage struct {
	Total   int      `json:"total"`
	Changes []Change `json:"changes"`
}

// Changes 分页列出几次整理里的全部改动。
func (o *Organizer) Changes(ctx context.Context, runs []int64, offset, limit int) (ChangePage, error) {
	var page ChangePage
	if err := o.pool.QueryRow(ctx, `
		WITH c AS (`+changeList+` WHERE r.id = ANY($1))
		SELECT (SELECT count(*) FROM c), coalesce((SELECT jsonb_agg(x.change) FROM (SELECT `+changeObject+` AS change FROM c ORDER BY `+changeOrder+` OFFSET $2 LIMIT $3) x), '[]')`,
		runs, offset, limit).Scan(&page.Total, &page.Changes); err != nil {
		return page, fmt.Errorf("查询整理的文件: %w", err)
	}
	return page, nil
}

// Record 是做过的一次整理、换媒体库、修正匹配或撤回。同时确认的同一部作品合成一条。
type Record struct {
	Runs      []int64   `json:"runs"`
	AccountID int64     `json:"accountId"`
	Work      WorkInfo  `json:"work"`
	LibraryID int64     `json:"libraryId"` // 现在所在的媒体库
	Kind      string    `json:"kind"`
	Undo      bool      `json:"undo"`   // 这一条本身是撤回
	Status    string    `json:"status"` // queued、running、done、failed
	Reason    string    `json:"reason"`
	Undone    bool      `json:"undone"`
	Undoable  bool      `json:"undoable"`
	Again     bool      `json:"again"` // 撤回后还在原处，可以重新整理
	From      string    `json:"from"`  // 换媒体库和修正匹配之前的媒体库或作品
	To        string    `json:"to"`    // 移到的媒体库
	Videos    int       `json:"videos"`
	Files     []int64   `json:"files"`
	At        time.Time `json:"at"`
}

type RecordPage struct {
	Total int      `json:"total"`
	Items []Record `json:"items"`
}

// Records 列出整理记录，新的在前。
func (o *Organizer) Records(ctx context.Context, offset, limit int) (RecordPage, error) {
	page := RecordPage{Items: []Record{}}
	// 等确认和正在整理的在另一个列表里；正在撤回、换媒体库的也显示在这里。
	const listed = `(r.status IN ('done', 'failed') OR r.kind <> 'organize')`
	if err := o.pool.QueryRow(ctx, `SELECT count(DISTINCT coalesce(r.batch, r.id)) FROM organize_runs r WHERE `+listed).Scan(&page.Total); err != nil {
		return page, fmt.Errorf("查询整理记录: %w", err)
	}
	rows, err := o.pool.Query(ctx, `
		WITH page AS (
			SELECT array_agg(r.id ORDER BY r.id) AS runs, min(r.account_id) AS account_id, min(r.work_id) AS work_id, min(r.kind) AS kind, bool_or(r.undo_of IS NOT NULL) AS undo,
				CASE WHEN bool_or(r.status = 'running') THEN 'running' WHEN bool_or(r.status = 'queued') THEN 'queued'
					WHEN bool_or(r.status = 'failed') THEN 'failed' ELSE 'done' END AS status,
				max(r.reason) AS reason, bool_and(r.undone) AS undone, bool_and(`+undoable+`) AS undoable, max(coalesce(r.finished_at, r.created_at)) AS at,
				min((r.plan->>'libraryId')::bigint) AS library_id, min((r.plan->>'oldLibrary')::bigint) AS old_library, min((r.plan->>'oldWork')::bigint) AS old_work
			FROM organize_runs r WHERE `+listed+` GROUP BY coalesce(r.batch, r.id)
			ORDER BY max(coalesce(r.finished_at, r.created_at)) DESC, max(r.id) DESC OFFSET $1 LIMIT $2)
		SELECT p.runs, p.account_id, `+workColumns+`, w.library_id, p.kind, p.undo, p.status, p.reason, p.undone, p.undoable,
			EXISTS (SELECT FROM file_steps s WHERE s.file_id = ANY(f.files) AND s.step = 'organize' AND s.status = 'failed' AND s.reason = '`+reasonUndone+`') AND (p.undone OR p.undo),
			CASE p.kind WHEN 'category' THEN (SELECT name FROM libraries WHERE id = p.old_library) WHEN 'match' THEN (SELECT title FROM works WHERE id = p.old_work) ELSE '' END,
			coalesce((SELECT name FROM libraries WHERE id = p.library_id), ''), cardinality(f.files), f.files, p.at
		FROM page p JOIN works w ON w.id = p.work_id CROSS JOIN LATERAL (
			SELECT coalesce(array_agg(DISTINCT n.id), '{}') AS files FROM organize_runs r CROSS JOIN LATERAL unnest(r.files) AS n (id) WHERE r.id = ANY(p.runs)) f
		ORDER BY p.at DESC, p.runs DESC`, offset, limit)
	if err != nil {
		return page, fmt.Errorf("查询整理记录: %w", err)
	}
	if page.Items, err = pgx.CollectRows(rows, pgx.RowToStructByPos[Record]); err != nil {
		return page, fmt.Errorf("查询整理记录: %w", err)
	}
	return page, nil
}

// VideosOf 返回几次整理里的正片，供修正匹配时填季集。
func (o *Organizer) VideosOf(ctx context.Context, runs []int64) ([]PendingFile, error) {
	rows, err := o.pool.Query(ctx, `
		SELECT DISTINCT ON (m.season, m.episode, f.name, f.id) f.id, f.name, m.season, m.episode, m.episode_end
		FROM organize_runs r CROSS JOIN LATERAL unnest(r.files) AS n (id) JOIN drive_files f ON f.id = n.id JOIN file_matches m ON m.file_id = f.id
		WHERE r.id = ANY($1) ORDER BY m.season, m.episode, f.name, f.id`, runs)
	if err != nil {
		return nil, fmt.Errorf("查询整理的视频: %w", err)
	}
	files, err := pgx.CollectRows(rows, pgx.RowToStructByPos[PendingFile])
	if err != nil {
		return nil, fmt.Errorf("查询整理的视频: %w", err)
	}
	return files, nil
}
