package library

import (
	"context"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
)

// Scan 是一次扫描的情况。
type Scan struct {
	ID         int64      `json:"id"`
	AccountID  int64      `json:"accountId"`
	Status     string     `json:"status"`
	Reason     string     `json:"reason"`
	Folders    int        `json:"folders"`
	Left       int        `json:"left"` // 还没看的目录
	Videos     int        `json:"videos"`
	Subtitles  int        `json:"subtitles"`
	Resumable  bool       `json:"resumable"`
	CreatedAt  time.Time  `json:"createdAt"`
	FinishedAt *time.Time `json:"finishedAt,omitempty"`
	NextAt     *time.Time `json:"nextAt,omitempty"`
}

// Scans 返回最近的扫描，新的在前。
func (s *Scanner) Scans(ctx context.Context, limit int) ([]Scan, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT id, account_id, status, reason, folders,
			(SELECT count(*) FROM scan_folders WHERE scan_id = s.id AND digest IS NULL), videos, subtitles,
			status = 'stopped' AND NOT EXISTS (SELECT FROM scans n WHERE n.account_id = s.account_id AND n.id > s.id),
			created_at, finished_at, next_at
		FROM scans s ORDER BY id DESC LIMIT $1`, limit)
	if err != nil {
		return nil, fmt.Errorf("查询扫描: %w", err)
	}
	scans, err := pgx.CollectRows(rows, pgx.RowToStructByPos[Scan])
	if err != nil {
		return nil, fmt.Errorf("查询扫描: %w", err)
	}
	return scans, nil
}

// FileTask 是一个视频走到哪一步。
type FileTask struct {
	ID        int64     `json:"id"`
	AccountID int64     `json:"accountId"`
	Name      string    `json:"name"`
	Group     string    `json:"group"` // 所在的第一层文件夹，散放的为空
	Size      int64     `json:"size"`
	Step      string    `json:"step"`
	Status    string    `json:"status"`
	Reason    string    `json:"reason"`
	UpdatedAt time.Time `json:"updatedAt"`
}

type FileTasks struct {
	Files  []FileTask     `json:"files"`
	Counts map[string]int `json:"counts"` // 按状态计数，不受筛选影响
}

// 当前步骤是第一个没完成的；全部完成时是最后一步。所在的组又有新文件在传时，算作还在扫描。
const currentStep = `
	SELECT f.id, f.account_id, f.name, CASE WHEN g.dir THEN g.name ELSE '' END AS grp, f.size,
		CASE WHEN w.waiting THEN 'scan' ELSE c.step END AS step,
		CASE WHEN w.waiting THEN 'pending' ELSE c.status END AS status,
		CASE WHEN w.waiting THEN '' ELSE c.reason END AS reason, c.updated_at
	FROM drive_files f
	LEFT JOIN pending_groups g ON g.id = f.group_id
	CROSS JOIN LATERAL (
		SELECT step, status, reason, updated_at,
			array_position(ARRAY['scan', 'identify', 'probe', 'organize', 'scrape', 'translate', 'ingest'], step) AS n
		FROM file_steps WHERE file_id = f.id
		ORDER BY status = 'done', CASE WHEN status = 'done' THEN -1 ELSE 1 END *
			array_position(ARRAY['scan', 'identify', 'probe', 'organize', 'scrape', 'translate', 'ingest'], step) LIMIT 1
	) c
	CROSS JOIN LATERAL (SELECT g.id IS NOT NULL AND g.settled_at IS NULL AND c.step <> 'scan' AS waiting) w`

// FileTasks 列出视频的处理情况，最近有进展的在前。status 为空时不筛选。
func (s *Scanner) FileTasks(ctx context.Context, status string, offset, limit int) (FileTasks, error) {
	out := FileTasks{Counts: map[string]int{}}
	rows, err := s.pool.Query(ctx, `SELECT status, count(*) FROM (`+currentStep+`) t GROUP BY status`)
	if err != nil {
		return out, fmt.Errorf("查询文件步骤: %w", err)
	}
	var key string
	var n int
	if _, err := pgx.ForEachRow(rows, []any{&key, &n}, func() error { out.Counts[key] = n; return nil }); err != nil {
		return out, fmt.Errorf("查询文件步骤: %w", err)
	}
	rows, err = s.pool.Query(ctx, `
		SELECT * FROM (`+currentStep+`) t WHERE $1 = '' OR status = $1
		ORDER BY updated_at DESC, id DESC OFFSET $2 LIMIT $3`, status, offset, limit)
	if err != nil {
		return out, fmt.Errorf("查询文件步骤: %w", err)
	}
	if out.Files, err = pgx.CollectRows(rows, pgx.RowToStructByPos[FileTask]); err != nil {
		return out, fmt.Errorf("查询文件步骤: %w", err)
	}
	return out, nil
}
