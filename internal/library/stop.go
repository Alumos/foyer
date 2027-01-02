package library

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Alumos/foyer/internal/drive"
	p115 "github.com/Alumos/foyer/p115client-go"
)

// 探测、整理和移到“未识别”遇到风控或登录失效时，停下整个账号，等用户点继续。
// 记在账号上，不跟着某个文件：文件移走或换了内容，账号仍然是停下的。

// stopReason 判断出错后要不要停下整个账号，不用停时为空。
func stopReason(err error) string {
	switch {
	case errors.Is(err, p115.ErrBlocked), errors.Is(err, drive.ErrPaused):
		return reasonBlocked
	case errors.Is(err, p115.ErrLoginRequired):
		return reasonLoginRequired
	}
	return ""
}

func stopAccount(ctx context.Context, pool *pgxpool.Pool, account int64, reason string) error {
	if _, err := pool.Exec(ctx, `UPDATE drive_accounts SET stopped = $2 WHERE id = $1`, account, reason); err != nil {
		return fmt.Errorf("停下账号: %w", err)
	}
	return nil
}

// Stopped 是停下的账号。
type Stopped struct {
	AccountID int64  `json:"accountId"`
	Reason    string `json:"reason"`
}

func (s *Scanner) Stopped(ctx context.Context) ([]Stopped, error) {
	rows, err := s.pool.Query(ctx, `SELECT id, stopped FROM drive_accounts WHERE stopped <> '' ORDER BY id`)
	if err != nil {
		return nil, fmt.Errorf("查询停下的账号: %w", err)
	}
	out, err := pgx.CollectRows(rows, pgx.RowToStructByPos[Stopped])
	if err != nil {
		return nil, fmt.Errorf("查询停下的账号: %w", err)
	}
	return out, nil
}

// ResumeAccount 让停下的账号继续。还在风控暂停期或登录失效时不能继续。
func (s *Scanner) ResumeAccount(ctx context.Context, account int64) error {
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		if err := lockAccount(ctx, tx, account); err != nil {
			return err
		}
		var login, paused bool
		if err := tx.QueryRow(ctx, `SELECT status = 'login_required', coalesce(blocked_until > now(), false) FROM drive_accounts WHERE id = $1`, account).
			Scan(&login, &paused); err != nil {
			return fmt.Errorf("查询 115 账号: %w", err)
		}
		if login {
			return p115.ErrLoginRequired
		}
		if paused {
			return drive.ErrPaused
		}
		if _, err := tx.Exec(ctx, `UPDATE drive_accounts SET stopped = '' WHERE id = $1`, account); err != nil {
			return fmt.Errorf("继续: %w", err)
		}
		return nil
	})
}
