package library

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/Alumos/foyer/internal/drive"
	"github.com/Alumos/foyer/internal/tmdb"
	p115 "github.com/Alumos/foyer/p115client-go"
)

// 移动没有完成时，过这么久再试。
const moveRetry = 5 * time.Minute

// movingFiles 判断账号 a.id 是不是正在移动文件，这时扫描会把移到一半的文件当成不见了。
const movingFiles = `(EXISTS (SELECT FROM pending_groups WHERE account_id = a.id AND place IN ('moving', 'splitting'))
	OR EXISTS (SELECT FROM organize_runs WHERE account_id = a.id AND status = 'running'))`

// ErrMoving 表示正在移动文件，要等移完再扫描。
var ErrMoving = errors.New("正在移动文件")

type unmatchedGroup struct {
	ID, Account int64
	DriveID     string
	Name        string
	Dir         bool
	Place       string
}

// moveUnmatched 把识别失败的移到“未识别”。整组都失败时移动整个文件夹，只有一部分失败时只移失败的视频和它们的字幕。
//
// 先记下要移动，再请求 115，中断后能接着做。
func (i *Identifier) moveUnmatched(ctx context.Context) error {
	rows, err := i.pool.Query(ctx, `
		SELECT g.id, g.account_id, g.drive_id, g.name, g.dir, g.place FROM pending_groups g
		WHERE NOT EXISTS (SELECT FROM drive_accounts WHERE id = g.account_id AND stopped <> '')
			AND NOT EXISTS (SELECT FROM organize_runs WHERE account_id = g.account_id AND status = 'running')
			AND (g.move_at IS NULL OR g.move_at <= now()) AND (g.place IN ('moving', 'splitting') OR g.place = 'pending' AND g.settled_at IS NOT NULL
			AND EXISTS (SELECT FROM drive_files f JOIN file_steps s ON s.file_id = f.id
				WHERE f.group_id = g.id AND s.step = 'identify' AND s.status = 'failed')
			AND NOT EXISTS (SELECT FROM drive_files f LEFT JOIN file_steps s ON s.file_id = f.id AND s.step = 'identify'
				WHERE f.group_id = g.id AND f.kind = 'video' AND (s.status IS NULL OR s.status IN ('pending', 'running')))
			AND NOT EXISTS (SELECT FROM scans WHERE account_id = g.account_id AND status IN ('queued', 'running')))
		ORDER BY g.place = 'pending', g.id`)
	if err != nil {
		return fmt.Errorf("查询未识别的文件: %w", err)
	}
	groups, err := pgx.CollectRows(rows, pgx.RowToStructByPos[unmatchedGroup])
	if err != nil {
		return fmt.Errorf("查询未识别的文件: %w", err)
	}
	stopped := map[int64]bool{}
	for _, g := range groups {
		if stopped[g.Account] {
			continue
		}
		if err := i.moveGroup(ctx, g); err != nil {
			if ctx.Err() != nil {
				return nil
			}
			if reason := stopReason(err); reason != "" {
				i.log.Warn("移到未识别停止", "account", g.Account, "group", g.ID, "reason", reason, "error", err)
				stopped[g.Account] = true
				if err := stopAccount(ctx, i.pool, g.Account, reason); err != nil {
					return err
				}
				continue
			}
			i.log.Warn("移到未识别没有完成，稍后再试", "group", g.ID, "error", err)
			if _, err := i.pool.Exec(ctx, `UPDATE pending_groups SET move_at = now() + make_interval(secs => $2) WHERE id = $1`,
				g.ID, moveRetry.Seconds()); err != nil {
				return fmt.Errorf("推迟移动: %w", err)
			}
		}
	}
	return nil
}

func (i *Identifier) moveGroup(ctx context.Context, g unmatchedGroup) error {
	var target string
	err := i.pool.QueryRow(ctx, `SELECT dir_id FROM media_folders WHERE account_id = $1 AND role = 'unmatched'`, g.Account).Scan(&target)
	if err != nil {
		return fmt.Errorf("查询未识别目录: %w", err)
	}
	if g.Place == "pending" {
		if err := i.claim(ctx, &g, target); err != nil || g.Place == "pending" {
			return err
		}
	}

	// 原盘文件夹里的字幕跟着文件夹走，不单独移出来。
	rows, err := i.pool.Query(ctx, `
		SELECT file_id FROM drive_files f WHERE group_id = $1
			AND NOT EXISTS (SELECT FROM drive_files d WHERE d.account_id = f.account_id AND d.disc AND d.file_id = f.parent_id) ORDER BY id`, g.ID)
	if err != nil {
		return fmt.Errorf("查询要移动的文件: %w", err)
	}
	ids, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return fmt.Errorf("查询要移动的文件: %w", err)
	}
	if g.Place == "splitting" {
		target = g.DriveID
	} else if g.Dir {
		ids = []string{g.DriveID}
	}
	// 上次可能已经移好，只是没来得及记下。
	present, err := listAll(ctx, i.drive, g.Account, target)
	if err == nil {
		ids = slices.DeleteFunc(ids, func(id string) bool {
			return slices.ContainsFunc(present, func(f p115.File) bool { return f.ID == id })
		})
		if len(ids) > 0 {
			err = i.drive.BackgroundMove(ctx, g.Account, ids, target)
		}
	}
	place := "unmatched"
	if errors.Is(err, p115.ErrNotFound) {
		// 文件或目录被用户动过，交给下一次扫描重新核对。
		if g.Place == "moving" {
			place = "pending"
		}
		i.log.Warn("要移到未识别的文件不见了", "group", g.ID)
	} else if err != nil {
		return err
	}
	if _, err := i.pool.Exec(ctx, `
		UPDATE pending_groups SET place = $2, move_at = CASE WHEN $2 = 'pending' THEN now() + make_interval(secs => $3) END WHERE id = $1`,
		g.ID, place, moveRetry.Seconds()); err != nil {
		return fmt.Errorf("记录移动结果: %w", err)
	}
	return nil
}

// claim 记下这一组要移动。扫描正在进行时不动，g.Place 保持 pending。
func (i *Identifier) claim(ctx context.Context, g *unmatchedGroup, unmatchedDir string) error {
	rows, err := i.pool.Query(ctx, `
		SELECT f.id, f.file_id, f.name, f.parent_id, f.kind, f.disc, coalesce(s.status, '') FROM drive_files f
		LEFT JOIN file_steps s ON s.file_id = f.id AND s.step = 'identify' WHERE f.group_id = $1 ORDER BY f.id`, g.ID)
	if err != nil {
		return fmt.Errorf("查询要移动的文件: %w", err)
	}
	type member struct {
		ID                          int64
		DriveID, Name, Parent, Kind string
		Disc                        bool
		Status                      string
	}
	members, err := pgx.CollectRows(rows, pgx.RowToStructByPos[member])
	if err != nil {
		return fmt.Errorf("查询要移动的文件: %w", err)
	}
	var failed []int64
	partial := false
	for _, m := range members {
		if m.Status == "failed" {
			failed = append(failed, m.ID)
		}
		partial = partial || m.Status == "done"
	}
	if len(failed) == 0 {
		return nil
	}
	folder := ""
	if partial {
		// 字幕按同一个目录里的视频对应，对不上的留在原处。
		for _, sub := range members {
			if sub.Kind != "subtitle" {
				continue
			}
			if at := slices.IndexFunc(members, func(m member) bool { return m.Disc && m.DriveID == sub.Parent }); at >= 0 {
				if members[at].Status == "failed" {
					failed = append(failed, sub.ID)
				}
				continue
			}
			var names []string
			var owners []member
			for _, v := range members {
				if v.Kind == "video" && v.Parent == sub.Parent {
					names, owners = append(names, v.Name), append(owners, v)
				}
			}
			if at := subtitleOwner(sub.Name, names); at >= 0 && owners[at].Status == "failed" {
				failed = append(failed, sub.ID)
			}
		}
		if folder, err = folderIn(ctx, i.drive, g.Account, unmatchedDir, g.Name); err != nil {
			return err
		}
	}
	return pgx.BeginFunc(ctx, i.pool, func(tx pgx.Tx) error {
		if err := lockAccount(ctx, tx, g.Account); err != nil {
			return err
		}
		var busy bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT FROM scans WHERE account_id = $1 AND status IN ('queued', 'running'))`, g.Account).Scan(&busy); err != nil {
			return fmt.Errorf("查询扫描: %w", err)
		}
		if busy {
			return nil
		}
		if !partial {
			tag, err := tx.Exec(ctx, `UPDATE pending_groups SET place = 'moving' WHERE id = $1 AND place = 'pending'`, g.ID)
			if err != nil {
				return fmt.Errorf("记录移动: %w", err)
			}
			if tag.RowsAffected() > 0 {
				g.Place = "moving"
			}
			return nil
		}
		split := unmatchedGroup{Account: g.Account, DriveID: folder, Name: g.Name, Dir: true, Place: "splitting"}
		if err := tx.QueryRow(ctx, `
			INSERT INTO pending_groups (account_id, drive_id, name, dir, complete, settled_at, place) VALUES ($1, $2, $3, true, true, now(), 'splitting')
			ON CONFLICT (account_id, drive_id) DO UPDATE SET place = 'splitting', move_at = NULL RETURNING id`, g.Account, folder, g.Name).Scan(&split.ID); err != nil {
			return fmt.Errorf("记录移动: %w", err)
		}
		if _, err := tx.Exec(ctx, `UPDATE drive_files SET group_id = $2 WHERE id = ANY($1)`, failed, split.ID); err != nil {
			return fmt.Errorf("记录移动: %w", err)
		}
		*g = split
		return nil
	})
}

// folderIn 在 parent 里找同名的文件夹，没有就新建。
func folderIn(ctx context.Context, d Drive, account int64, parent, name string) (string, error) {
	find := func() (string, error) {
		files, err := listAll(ctx, d, account, parent)
		if at := slices.IndexFunc(files, func(f p115.File) bool { return f.Dir && f.Name == name }); at >= 0 {
			return files[at].ID, nil
		}
		return "", err
	}
	id, err := find()
	if err != nil || id != "" {
		return id, err
	}
	id, err = d.BackgroundMkdir(ctx, account, parent, name)
	if errors.Is(err, p115.ErrExists) || err == nil && id == "" {
		if id, err = find(); err == nil && id == "" {
			err = fmt.Errorf("新建文件夹后没有找到它")
		}
	}
	return id, err
}

// PendingFile 是待处理里的一个视频。季集为空时要用户填。
type PendingFile struct {
	ID         int64  `json:"id"`
	Name       string `json:"name"`
	Season     *int   `json:"season"`
	Episode    *int   `json:"episode"`
	EpisodeEnd *int   `json:"episodeEnd"`
}

// Pending 是待处理里的一行：同一组里片名相同的视频。
type Pending struct {
	AccountID  int64         `json:"accountId"`
	Name       string        `json:"name"`
	Label      string        `json:"label"`
	Reason     string        `json:"reason"`
	Score      int           `json:"score"`
	Candidates []Candidate   `json:"candidates"`
	Files      []PendingFile `json:"files"`
}

// Pending 列出等用户处理的视频，最近失败的在前。
func (i *Identifier) Pending(ctx context.Context) ([]Pending, error) {
	rows, err := i.pool.Query(ctx, `
		SELECT g.id, g.account_id, g.name, m.label, s.reason, m.score, m.candidates, f.id, f.name, m.season, m.episode, m.episode_end
		FROM file_steps s JOIN drive_files f ON f.id = s.file_id JOIN pending_groups g ON g.id = f.group_id JOIN file_matches m ON m.file_id = f.id
		WHERE s.step = 'identify' AND s.status = 'failed'
		ORDER BY max(s.updated_at) OVER (PARTITION BY g.id) DESC, g.id, m.label, f.folders, f.name, f.id`)
	if err != nil {
		return nil, fmt.Errorf("查询待处理: %w", err)
	}
	type key struct {
		group int64
		label string
	}
	out, index := []Pending{}, map[key]int{}
	var group int64
	var p Pending
	var f PendingFile
	_, err = pgx.ForEachRow(rows, []any{&group, &p.AccountID, &p.Name, &p.Label, &p.Reason, &p.Score, &p.Candidates, &f.ID, &f.Name, &f.Season, &f.Episode, &f.EpisodeEnd}, func() error {
		k := key{group, p.Label}
		at, ok := index[k]
		if !ok {
			at = len(out)
			index[k] = at
			out = append(out, p)
			out[at].Files = nil
			out[at].Candidates = slices.Clone(p.Candidates)
		}
		out[at].Files = append(out[at].Files, f)
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("查询待处理: %w", err)
	}
	return out, nil
}

// SearchWorks 供人工匹配搜索。
func (i *Identifier) SearchWorks(ctx context.Context, kind, query string) ([]Candidate, error) {
	works, err := i.meta.Search(ctx, kind, strings.TrimSpace(query), 0)
	if err != nil {
		return nil, err
	}
	out := make([]Candidate, len(works))
	for n, w := range works {
		out[n] = candidate(w)
	}
	return out, nil
}

var (
	// ErrHandled 表示这些视频已经匹配好，或者不在了。
	ErrHandled     = errors.New("待处理的视频已经有变化")
	ErrNeedEpisode = errors.New("剧集要填季和集")
)

// Lookup 取一部作品的完整资料。
func (i *Identifier) Lookup(ctx context.Context, kind string, tmdbID int) (tmdb.Work, error) {
	return i.meta.Work(ctx, kind, tmdbID)
}

// Match 采用用户选定的作品，视频继续往下走。
func (i *Identifier) Match(ctx context.Context, kind string, tmdbID int, files []PendingFile) error {
	if kind == KindSeries && slices.ContainsFunc(files, func(f PendingFile) bool { return f.Season == nil || f.Episode == nil }) {
		return ErrNeedEpisode
	}
	work, err := i.meta.Work(ctx, kind, tmdbID)
	if err != nil {
		return err
	}
	return pgx.BeginFunc(ctx, i.pool, func(tx pgx.Tx) error {
		id, err := saveWork(ctx, tx, work)
		if err != nil {
			return fmt.Errorf("保存匹配: %w", err)
		}
		for _, f := range files {
			if kind == KindMovie {
				f.Season, f.Episode, f.EpisodeEnd = nil, nil, nil
			}
			tag, err := tx.Exec(ctx, `
				WITH step AS (UPDATE file_steps SET status = 'done', reason = '', updated_at = now()
					WHERE file_id = $1 AND step = 'identify' AND status = 'failed' RETURNING file_id),
				next AS (INSERT INTO file_steps (file_id, step) SELECT file_id, 'probe' FROM step ON CONFLICT (file_id, step) DO NOTHING)
				UPDATE file_matches SET work_id = $2, season = $3, episode = $4, episode_end = $5, source = 'manual', score = 100, candidates = '[]'
				FROM step WHERE file_matches.file_id = step.file_id`, f.ID, id, f.Season, f.Episode, f.EpisodeEnd)
			if err != nil {
				return fmt.Errorf("保存匹配: %w", err)
			}
			if tag.RowsAffected() == 0 {
				return ErrHandled
			}
		}
		return nil
	})
}

// 编译时确认接口对得上。
var (
	_ Metadata = (*tmdb.Client)(nil)
	_ Drive    = (*drive.Service)(nil)
)
