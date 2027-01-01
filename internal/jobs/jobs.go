// Package jobs 定义后台任务并创建 River 客户端。
package jobs

import (
	"context"
	"fmt"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/riverdriver/riverpgxv5"

	"github.com/Alumos/foyer/internal/drive"
)

const heartbeatInterval = time.Minute

// heartbeatArgs 每分钟走一遍“入队、取出、写库”，用来判断任务队列是否真的在工作。
type heartbeatArgs struct{}

func (heartbeatArgs) Kind() string { return "system.heartbeat" }

// InsertOpts 只尝试一次：下一分钟还会有新的心跳。
func (heartbeatArgs) InsertOpts() river.InsertOpts { return river.InsertOpts{MaxAttempts: 1} }

type heartbeatWorker struct {
	river.WorkerDefaults[heartbeatArgs]
	pool *pgxpool.Pool
}

func (w *heartbeatWorker) Work(ctx context.Context, _ *river.Job[heartbeatArgs]) error {
	_, err := w.pool.Exec(ctx, `
		INSERT INTO system_check (name, checked_at) VALUES ('queue', now())
		ON CONFLICT (name) DO UPDATE SET checked_at = EXCLUDED.checked_at`)
	return err
}

// driveCheckArgs 定期核对 115 账号的登录状态和空间。
type driveCheckArgs struct{}

func (driveCheckArgs) Kind() string { return "drive.check" }

// InsertOpts 只尝试一次：下个周期会再检查，失败后立即重试反而容易触发风控。
func (driveCheckArgs) InsertOpts() river.InsertOpts { return river.InsertOpts{MaxAttempts: 1} }

type driveCheckWorker struct {
	river.WorkerDefaults[driveCheckArgs]
	drives *drive.Service
}

func (w *driveCheckWorker) Timeout(*river.Job[driveCheckArgs]) time.Duration { return 10 * time.Minute }

func (w *driveCheckWorker) Work(ctx context.Context, _ *river.Job[driveCheckArgs]) error {
	return w.drives.CheckAll(ctx)
}

// QueueHealthy 报告最近三个心跳周期内是否有任务跑完。
func QueueHealthy(ctx context.Context, pool *pgxpool.Pool) (bool, error) {
	var ok bool
	err := pool.QueryRow(ctx, `
		SELECT EXISTS (SELECT 1 FROM system_check
		WHERE name = 'queue' AND checked_at > now() - make_interval(secs => $1))`,
		(3 * heartbeatInterval).Seconds()).Scan(&ok)
	return ok, err
}

func NewClient(pool *pgxpool.Pool, drives *drive.Service, log *slog.Logger) (*river.Client[pgx.Tx], error) {
	workers := river.NewWorkers()
	if err := river.AddWorkerSafely(workers, &heartbeatWorker{pool: pool}); err != nil {
		return nil, fmt.Errorf("注册任务: %w", err)
	}
	if err := river.AddWorkerSafely(workers, &driveCheckWorker{drives: drives}); err != nil {
		return nil, fmt.Errorf("注册任务: %w", err)
	}
	return river.NewClient(riverpgxv5.New(pool), &river.Config{
		Logger:  log,
		Queues:  map[string]river.QueueConfig{river.QueueDefault: {MaxWorkers: 4}},
		Workers: workers,
		PeriodicJobs: []*river.PeriodicJob{
			river.NewPeriodicJob(
				river.PeriodicInterval(heartbeatInterval),
				func() (river.JobArgs, *river.InsertOpts) { return heartbeatArgs{}, nil },
				&river.PeriodicJobOpts{ID: "system.heartbeat", RunOnStart: true},
			),
			river.NewPeriodicJob(
				river.PeriodicInterval(drive.CheckInterval),
				func() (river.JobArgs, *river.InsertOpts) { return driveCheckArgs{}, nil },
				&river.PeriodicJobOpts{ID: "drive.check", RunOnStart: true},
			),
		},
	})
}
