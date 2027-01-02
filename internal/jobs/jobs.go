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
	"github.com/riverqueue/river/rivertype"

	"github.com/Alumos/foyer/internal/drive"
	"github.com/Alumos/foyer/internal/library"
)

const (
	heartbeatInterval = time.Minute
	scanQueue         = "scan"
	identifyInterval  = 15 * time.Second
	identifyQueue     = "identify"
	probeQueue        = "probe"
	organizeQueue     = "organize"
	subtitleQueue     = "subtitle"
)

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

// scanArgs 推进一次扫描。扫描的进度和重试都记在 scans 表，这里只负责按时叫醒。
type scanArgs struct {
	ID  int64 `json:"id"`
	Run int   `json:"run"`
}

func (scanArgs) Kind() string { return "library.scan" }

// InsertOpts 使用单独的队列，扫描再多也不会挤掉心跳和账号检查。
func (scanArgs) InsertOpts() river.InsertOpts { return river.InsertOpts{Queue: scanQueue} }

type scanWorker struct {
	river.WorkerDefaults[scanArgs]
	scans *library.Scanner
}

// Timeout 比一段工作的时间宽裕：单个目录很大或 115 很慢时也能读完。
func (w *scanWorker) Timeout(*river.Job[scanArgs]) time.Duration { return 10 * time.Minute }

func (w *scanWorker) Work(ctx context.Context, job *river.Job[scanArgs]) error {
	after, again, err := w.scans.Work(ctx, job.Args.ID, job.Args.Run)
	if err == nil && again {
		return river.JobSnooze(after)
	}
	return err
}

// identifyArgs 定时识别传完的文件。进度和重试都记在 file_steps，没有要做的就立即结束。
type identifyArgs struct{}

func (identifyArgs) Kind() string { return "library.identify" }

// InsertOpts 同一时间只排一个，上一次还没做完时不再堆积。
func (identifyArgs) InsertOpts() river.InsertOpts { return onlyOne(identifyQueue) }

func onlyOne(queue string) river.InsertOpts {
	return river.InsertOpts{Queue: queue, MaxAttempts: 1, UniqueOpts: river.UniqueOpts{ByArgs: true, ByState: []rivertype.JobState{
		rivertype.JobStateAvailable, rivertype.JobStatePending, rivertype.JobStateRunning, rivertype.JobStateRetryable, rivertype.JobStateScheduled,
	}}}
}

type identifyWorker struct {
	river.WorkerDefaults[identifyArgs]
	identify *library.Identifier
}

func (w *identifyWorker) Timeout(*river.Job[identifyArgs]) time.Duration { return 10 * time.Minute }

func (w *identifyWorker) Work(ctx context.Context, _ *river.Job[identifyArgs]) error {
	return w.identify.Work(ctx)
}

// probeArgs 一次探测一个文件，还有没做的就隔几秒再来。
type probeArgs struct{}

func (probeArgs) Kind() string { return "library.probe" }

func (probeArgs) InsertOpts() river.InsertOpts { return onlyOne(probeQueue) }

type probeWorker struct {
	river.WorkerDefaults[probeArgs]
	inspect *library.Inspector
}

func (w *probeWorker) Timeout(*river.Job[probeArgs]) time.Duration { return 10 * time.Minute }

func (w *probeWorker) Work(ctx context.Context, _ *river.Job[probeArgs]) error {
	again, err := w.inspect.Work(ctx)
	if err == nil && again {
		return river.JobSnooze(library.ProbePause)
	}
	return err
}

// organizeArgs 定时做整理计划，并执行用户确认过的。
type organizeArgs struct{}

func (organizeArgs) Kind() string { return "library.organize" }

func (organizeArgs) InsertOpts() river.InsertOpts { return onlyOne(organizeQueue) }

type organizeWorker struct {
	river.WorkerDefaults[organizeArgs]
	organize *library.Organizer
}

// Timeout 留得宽裕：一部几百集的剧要列很多目录。到时间也只是下次接着做。
func (w *organizeWorker) Timeout(*river.Job[organizeArgs]) time.Duration { return 30 * time.Minute }

func (w *organizeWorker) Work(ctx context.Context, _ *river.Job[organizeArgs]) error {
	return w.organize.Work(ctx)
}

// subtitleArgs 把媒体库里的外挂字幕存到本地，一次一条。
type subtitleArgs struct{}

func (subtitleArgs) Kind() string { return "library.subtitle" }

func (subtitleArgs) InsertOpts() river.InsertOpts { return onlyOne(subtitleQueue) }

type subtitleWorker struct {
	river.WorkerDefaults[subtitleArgs]
	subtitles *library.Subtitles
}

func (w *subtitleWorker) Timeout(*river.Job[subtitleArgs]) time.Duration { return 10 * time.Minute }

func (w *subtitleWorker) Work(ctx context.Context, _ *river.Job[subtitleArgs]) error {
	again, err := w.subtitles.Work(ctx)
	if err == nil && again {
		return river.JobSnooze(library.SubtitlePause)
	}
	return err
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

// NewClient 创建任务客户端，并让 scans 能安排自己的任务。
func NewClient(pool *pgxpool.Pool, drives *drive.Service, scans *library.Scanner, identify *library.Identifier, inspect *library.Inspector,
	organize *library.Organizer, subtitles *library.Subtitles, log *slog.Logger) (*river.Client[pgx.Tx], error) {
	workers := river.NewWorkers()
	if err := river.AddWorkerSafely(workers, &heartbeatWorker{pool: pool}); err != nil {
		return nil, fmt.Errorf("注册任务: %w", err)
	}
	if err := river.AddWorkerSafely(workers, &driveCheckWorker{drives: drives}); err != nil {
		return nil, fmt.Errorf("注册任务: %w", err)
	}
	if err := river.AddWorkerSafely(workers, &scanWorker{scans: scans}); err != nil {
		return nil, fmt.Errorf("注册任务: %w", err)
	}
	if err := river.AddWorkerSafely(workers, &identifyWorker{identify: identify}); err != nil {
		return nil, fmt.Errorf("注册任务: %w", err)
	}
	if err := river.AddWorkerSafely(workers, &probeWorker{inspect: inspect}); err != nil {
		return nil, fmt.Errorf("注册任务: %w", err)
	}
	if err := river.AddWorkerSafely(workers, &organizeWorker{organize: organize}); err != nil {
		return nil, fmt.Errorf("注册任务: %w", err)
	}
	if err := river.AddWorkerSafely(workers, &subtitleWorker{subtitles: subtitles}); err != nil {
		return nil, fmt.Errorf("注册任务: %w", err)
	}
	client, err := river.NewClient(riverpgxv5.New(pool), &river.Config{
		Logger: log,
		Queues: map[string]river.QueueConfig{river.QueueDefault: {MaxWorkers: 4}, scanQueue: {MaxWorkers: 4},
			identifyQueue: {MaxWorkers: 1}, probeQueue: {MaxWorkers: 1}, organizeQueue: {MaxWorkers: 1}, subtitleQueue: {MaxWorkers: 1}},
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
			river.NewPeriodicJob(
				river.PeriodicInterval(identifyInterval),
				func() (river.JobArgs, *river.InsertOpts) { return identifyArgs{}, nil },
				&river.PeriodicJobOpts{ID: "library.identify", RunOnStart: true},
			),
			river.NewPeriodicJob(
				river.PeriodicInterval(identifyInterval),
				func() (river.JobArgs, *river.InsertOpts) { return probeArgs{}, nil },
				&river.PeriodicJobOpts{ID: "library.probe", RunOnStart: true},
			),
			river.NewPeriodicJob(
				river.PeriodicInterval(identifyInterval),
				func() (river.JobArgs, *river.InsertOpts) { return organizeArgs{}, nil },
				&river.PeriodicJobOpts{ID: "library.organize", RunOnStart: true},
			),
			river.NewPeriodicJob(
				river.PeriodicInterval(identifyInterval),
				func() (river.JobArgs, *river.InsertOpts) { return subtitleArgs{}, nil },
				&river.PeriodicJobOpts{ID: "library.subtitle", RunOnStart: true},
			),
		},
	})
	if err != nil {
		return nil, fmt.Errorf("创建任务队列: %w", err)
	}
	scans.Enqueue = func(ctx context.Context, tx pgx.Tx, scan int64, run int, at time.Time) error {
		if _, err := client.InsertTx(ctx, tx, scanArgs{ID: scan, Run: run}, &river.InsertOpts{ScheduledAt: at}); err != nil {
			return fmt.Errorf("安排扫描: %w", err)
		}
		return nil
	}
	return client, nil
}
