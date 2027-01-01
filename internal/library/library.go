// Package library 管理媒体条目、对应的网盘文件和播放记录，不涉及 HTTP 和 Emby 协议。
package library

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	p115 "github.com/Alumos/foyer/p115client-go"
)

const TypeMovie = "movie"

const (
	// 停在片头以前不算看过，停在片尾以后算看完。
	resumeFrom = 0.05
	playedFrom = 0.9
)

var ErrNotFound = errors.New("没有这个条目")

var videoExts = map[string]bool{
	".mkv": true, ".mp4": true, ".m4v": true, ".ts": true, ".m2ts": true, ".mov": true, ".avi": true,
	".wmv": true, ".flv": true, ".webm": true, ".mpg": true, ".mpeg": true, ".rmvb": true, ".iso": true,
}

// IsVideo 按扩展名判断。115 的时长不能用来判断，刚上传的文件还没有。
func IsVideo(name string) bool { return videoExts[strings.ToLower(filepath.Ext(name))] }

type File struct {
	ID        int64
	AccountID int64
	PickCode  string
	Name      string
	Size      int64
	Duration  time.Duration // 0 表示未知
}

type PlayState struct {
	Position     time.Duration
	PlayCount    int
	Played       bool
	LastPlayedAt *time.Time
}

type Item struct {
	ID        int64
	Type      string
	Title     string
	Year      int // 0 表示未知
	CreatedAt time.Time
	File      File
	State     PlayState
}

type Service struct{ pool *pgxpool.Pool }

func New(pool *pgxpool.Pool) *Service { return &Service{pool} }

// Add 把网盘文件添加为影片。已经添加过的只更新文件信息，返回新增的数量。
func (s *Service) Add(ctx context.Context, account int64, files []p115.File) (added int, err error) {
	err = pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		added = 0
		for _, f := range files {
			var fileID int64
			var known bool
			err := tx.QueryRow(ctx, `
				INSERT INTO drive_files (account_id, file_id, pick_code, name, size, sha1, duration_ms)
				VALUES ($1, $2, $3, $4, $5, $6, $7)
				ON CONFLICT (account_id, file_id) DO UPDATE SET pick_code = EXCLUDED.pick_code, name = EXCLUDED.name,
					size = EXCLUDED.size, sha1 = EXCLUDED.sha1, duration_ms = EXCLUDED.duration_ms
				RETURNING id, EXISTS (SELECT FROM item_files WHERE file_id = drive_files.id)`,
				account, f.ID, f.PickCode, f.Name, f.Size, f.SHA1, f.Duration.Milliseconds()).Scan(&fileID, &known)
			if err != nil {
				return err
			}
			if known {
				continue
			}
			title, year := parseName(f.Name)
			if _, err := tx.Exec(ctx, `
				WITH item AS (INSERT INTO items (type, title, year) VALUES ($1, $2, nullif($3, 0)) RETURNING id)
				INSERT INTO item_files (item_id, file_id) SELECT id, $4 FROM item`,
				TypeMovie, title, year, fileID); err != nil {
				return err
			}
			added++
		}
		return nil
	})
	if err != nil {
		return 0, fmt.Errorf("添加影片: %w", err)
	}
	return added, nil
}

// Remove 只从 Foyer 移除条目和播放记录，不动网盘里的文件。
func (s *Service) Remove(ctx context.Context, id int64) error {
	tag, err := s.pool.Exec(ctx, `
		WITH files AS (DELETE FROM drive_files WHERE id IN (SELECT file_id FROM item_files WHERE item_id = $1))
		DELETE FROM items WHERE id = $1`, id)
	if err != nil {
		return fmt.Errorf("移除影片: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

type Sort string

const (
	SortTitle    Sort = "title"
	SortAdded    Sort = "added"
	SortYear     Sort = "year"
	SortPlayed   Sort = "played"
	SortDuration Sort = "duration"
	SortRandom   Sort = "random"
)

var sortColumns = map[Sort]string{
	SortTitle: "lower(i.title)", SortAdded: "i.created_at", SortYear: "i.year",
	SortPlayed: "p.last_played_at", SortDuration: "f.duration_ms", SortRandom: "random()",
}

// Query 的零值表示全部条目，按片名排序。
type Query struct {
	IDs       []int64
	Search    string
	Played    *bool
	Resumable bool
	Sort      Sort
	Desc      bool
	Offset    int
	Limit     int // 0 表示不限
}

const itemFrom = `
	FROM items i
	JOIN item_files l ON l.item_id = i.id
	JOIN drive_files f ON f.id = l.file_id
	LEFT JOIN play_states p ON p.item_id = i.id AND p.user_id = $1
	WHERE ($2::bigint[] IS NULL OR i.id = ANY($2))
	  AND ($3 = '' OR strpos(lower(i.title), lower($3)) > 0)
	  AND ($4::boolean IS NULL OR coalesce(p.played, false) = $4)
	  AND (NOT $5 OR p.position_ms > 0)`

// Items 返回一页条目和符合条件的总数。播放记录属于 userID。
func (s *Service) Items(ctx context.Context, userID int64, q Query) ([]Item, int, error) {
	args := []any{userID, q.IDs, q.Search, q.Played, q.Resumable}
	var total int
	if err := s.pool.QueryRow(ctx, `SELECT count(*) `+itemFrom, args...).Scan(&total); err != nil {
		return nil, 0, fmt.Errorf("查询条目: %w", err)
	}
	column, ok := sortColumns[q.Sort]
	if !ok {
		column = sortColumns[SortTitle]
	}
	direction := " ASC NULLS LAST"
	if q.Desc {
		direction = " DESC NULLS LAST"
	}
	rows, err := s.pool.Query(ctx, `
		SELECT i.id, i.type, i.title, coalesce(i.year, 0), i.created_at,
			f.id, f.account_id, f.pick_code, f.name, f.size, f.duration_ms,
			coalesce(p.position_ms, 0), coalesce(p.play_count, 0), coalesce(p.played, false), p.last_played_at`+
		itemFrom+` ORDER BY `+column+direction+`, i.id OFFSET $6 LIMIT nullif($7, 0)`,
		append(args, max(q.Offset, 0), max(q.Limit, 0))...)
	if err != nil {
		return nil, 0, fmt.Errorf("查询条目: %w", err)
	}
	items, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (it Item, err error) {
		var duration, position int64
		err = row.Scan(&it.ID, &it.Type, &it.Title, &it.Year, &it.CreatedAt,
			&it.File.ID, &it.File.AccountID, &it.File.PickCode, &it.File.Name, &it.File.Size, &duration,
			&position, &it.State.PlayCount, &it.State.Played, &it.State.LastPlayedAt)
		it.File.Duration = time.Duration(duration) * time.Millisecond
		it.State.Position = time.Duration(position) * time.Millisecond
		return it, err
	})
	if err != nil {
		return nil, 0, fmt.Errorf("查询条目: %w", err)
	}
	return items, total, nil
}

func (s *Service) Item(ctx context.Context, userID, id int64) (Item, error) {
	items, _, err := s.Items(ctx, userID, Query{IDs: []int64{id}})
	if err != nil {
		return Item{}, err
	}
	if len(items) == 0 {
		return Item{}, ErrNotFound
	}
	return items[0], nil
}

// Progress 记录播放位置。
func (s *Service) Progress(ctx context.Context, userID, id int64, position time.Duration) error {
	return s.state(ctx, `
		INSERT INTO play_states (user_id, item_id, position_ms, last_played_at)
		SELECT $1, id, $3, now() FROM items WHERE id = $2
		ON CONFLICT (user_id, item_id) DO UPDATE SET
			position_ms = EXCLUDED.position_ms, last_played_at = EXCLUDED.last_played_at`,
		userID, id, max(position, 0).Milliseconds())
}

// Stop 记录停止的位置，并判断是否看完。时长未知时只记位置。
func (s *Service) Stop(ctx context.Context, userID, id int64, position time.Duration) error {
	item, err := s.Item(ctx, userID, id)
	if err != nil {
		return err
	}
	if total := item.File.Duration; total > 0 {
		switch at := float64(position) / float64(total); {
		case at >= playedFrom:
			return s.SetPlayed(ctx, userID, id, true)
		case at < resumeFrom:
			position = 0
		}
	}
	return s.Progress(ctx, userID, id, position)
}

// SetPlayed 标记已看或未看，同时清掉播放位置。
func (s *Service) SetPlayed(ctx context.Context, userID, id int64, played bool) error {
	return s.state(ctx, `
		INSERT INTO play_states (user_id, item_id, played, play_count, last_played_at)
		SELECT $1, id, $3::boolean, $3::boolean::int, CASE WHEN $3::boolean THEN now() END FROM items WHERE id = $2
		ON CONFLICT (user_id, item_id) DO UPDATE SET position_ms = 0, played = EXCLUDED.played,
			play_count = CASE WHEN $3::boolean THEN play_states.play_count + 1 ELSE 0 END,
			last_played_at = EXCLUDED.last_played_at`,
		userID, id, played)
}

func (s *Service) state(ctx context.Context, query string, args ...any) error {
	tag, err := s.pool.Exec(ctx, query, args...)
	if err != nil {
		return fmt.Errorf("保存播放记录: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}
