package library

import (
	"context"
	"fmt"

	"github.com/jackc/pgx/v5"
)

// enterLibrary 记下一组已进媒体库。
//
// 这一组和原来的文件夹脱钩：用户以后从回收站恢复那个文件夹，或者把影片移回待整理，
// 扫描会当成新的一组，不会把媒体库里的文件当作不见了。
func enterLibrary(ctx context.Context, tx pgx.Tx, group int64) error {
	if _, err := tx.Exec(ctx, `
		UPDATE pending_groups SET place = 'library', drive_id = 'library-' || id, move_at = NULL WHERE id = $1`, group); err != nil {
		return fmt.Errorf("记录已进媒体库: %w", err)
	}
	return nil
}
