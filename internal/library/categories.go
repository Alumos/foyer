package library

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

var (
	ErrNameTaken = errors.New("已有同名的媒体库")
	ErrFallback  = errors.New("兜底的媒体库不能停用")
	ErrBadOrder  = errors.New("顺序要包含全部媒体库")
)

// Category 是一个分类，也就是一个媒体库。匹配规则由 Key 决定，改名和调整顺序都不影响匹配。
type Category struct {
	ID       int64  `json:"id"`
	Key      string `json:"key"`
	Kind     string `json:"kind"`
	Name     string `json:"name"`
	Enabled  bool   `json:"enabled"`
	Fallback bool   `json:"fallback"`
}

func (s *Service) Categories(ctx context.Context) ([]Category, error) {
	rows, err := s.pool.Query(ctx, `SELECT id, key, kind, name, enabled, fallback FROM libraries ORDER BY position, id`)
	if err != nil {
		return nil, fmt.Errorf("查询媒体库: %w", err)
	}
	categories, err := pgx.CollectRows(rows, pgx.RowToStructByPos[Category])
	if err != nil {
		return nil, fmt.Errorf("查询媒体库: %w", err)
	}
	return categories, nil
}

// UpdateCategory 改名或停用，为 nil 的不改。
func (s *Service) UpdateCategory(ctx context.Context, id int64, name *string, enabled *bool) error {
	tag, err := s.pool.Exec(ctx, `
		UPDATE libraries SET name = coalesce($2, name), enabled = coalesce($3, enabled) WHERE id = $1`, id, name, enabled)
	if pg, ok := errors.AsType[*pgconn.PgError](err); ok {
		switch pg.Code {
		case "23505":
			return ErrNameTaken
		case "23514":
			return ErrFallback
		}
	}
	if err != nil {
		return fmt.Errorf("修改媒体库: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	// 等确认的计划里写着旧的名称和分类，重新做。
	if _, err := s.pool.Exec(ctx, `DELETE FROM organize_runs WHERE kind = 'organize' AND status = 'planned'`); err != nil {
		return fmt.Errorf("清理整理计划: %w", err)
	}
	return nil
}

// SortCategories 按 ids 的先后调整显示顺序，必须正好是全部媒体库。
func (s *Service) SortCategories(ctx context.Context, ids []int64) error {
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		var total int64
		if err := tx.QueryRow(ctx, `SELECT count(*) FROM libraries`).Scan(&total); err != nil {
			return fmt.Errorf("调整媒体库顺序: %w", err)
		}
		tag, err := tx.Exec(ctx, `
			UPDATE libraries SET position = o.position
			FROM unnest($1::bigint[]) WITH ORDINALITY AS o (id, position) WHERE libraries.id = o.id`, ids)
		if err != nil {
			return fmt.Errorf("调整媒体库顺序: %w", err)
		}
		if tag.RowsAffected() != total || int64(len(ids)) != total {
			return ErrBadOrder
		}
		return nil
	})
}
