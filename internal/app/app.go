// Package app 组装并运行整个 Foyer 服务。
package app

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"time"

	"github.com/Alumos/foyer/internal/config"
	"github.com/Alumos/foyer/internal/database"
	"github.com/Alumos/foyer/internal/drive"
	"github.com/Alumos/foyer/internal/jobs"
	"github.com/Alumos/foyer/internal/library"
	"github.com/Alumos/foyer/internal/probe"
	"github.com/Alumos/foyer/internal/server"
	"github.com/Alumos/foyer/internal/settings"
	"github.com/Alumos/foyer/internal/tmdb"
)

const (
	httpStopTimeout = 10 * time.Second
	jobStopTimeout  = 20 * time.Second
)

// Run 一直运行到 ctx 取消，然后依次停止 HTTP、任务队列和数据库连接。
func Run(ctx context.Context, cfg config.Config, log *slog.Logger, version string, web fs.FS) error {
	pool, err := database.Open(ctx, cfg.DatabaseURL)
	if err != nil {
		return err
	}
	defer pool.Close()
	if err := database.Migrate(ctx, pool, log); err != nil {
		return err
	}

	key, err := drive.LoadKey(cfg.DataDir)
	if err != nil {
		return err
	}
	drives, err := drive.New(ctx, pool, log, key, nil)
	if err != nil {
		return err
	}

	// 先占住端口再启动任务，端口冲突时不留下跑到一半的任务。
	listener, err := net.Listen("tcp", cfg.ListenAddr)
	if err != nil {
		return fmt.Errorf("监听端口: %w", err)
	}
	defer listener.Close()

	scans := library.NewScanner(pool, drives, log)
	options, err := settings.New(pool, key, log)
	if err != nil {
		return err
	}
	movies := tmdb.New(options.TMDbClient)
	identify := library.NewIdentifier(pool, drives, movies, options, log)
	identify.ReadOnly = cfg.DriveReadOnly
	prober, err := probe.Find(cfg.FFprobe)
	if err != nil {
		return err
	}
	inspect := library.NewInspector(pool, drives, prober, log)
	organize := library.NewOrganizer(pool, drives, log)
	organize.ReadOnly = cfg.DriveReadOnly
	organize.Auto = options.AutoOrganize
	mediaDir := filepath.Join(cfg.DataDir, "media")
	if err := os.MkdirAll(mediaDir, 0o755); err != nil {
		return fmt.Errorf("新建媒体数据目录: %w", err)
	}
	media, err := os.OpenRoot(mediaDir)
	if err != nil {
		return fmt.Errorf("打开媒体数据目录: %w", err)
	}
	defer media.Close()
	subtitles := library.NewSubtitles(pool, drives, media, log)
	if err := subtitles.Check(ctx); err != nil {
		return err
	}
	queue, err := jobs.NewClient(pool, drives, scans, identify, inspect, organize, subtitles, log)
	if err != nil {
		return err
	}
	if err := scans.Recover(ctx); err != nil {
		return err
	}
	// River 的 Start 在 ctx 取消时会立刻中断任务；这里改由下面的 Stop 控制退出。
	if err := queue.Start(context.WithoutCancel(ctx)); err != nil {
		return fmt.Errorf("启动任务队列: %w", err)
	}

	srv := &http.Server{
		Handler: server.New(server.Options{
			Pool: pool, Drive: drives, Scans: scans, Identify: identify, Organize: organize, Settings: options, TMDb: movies, Log: log, Version: version, ServerID: drive.ServerID(key), Web: web,
		}),
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       2 * time.Minute,
		ErrorLog:          slog.NewLogLogger(log.Handler(), slog.LevelWarn),
	}
	serveErr := make(chan error, 1)
	go func() { serveErr <- srv.Serve(listener) }()
	log.Info("Foyer 已启动", "addr", listener.Addr().String(), "version", version)

	var runErr error
	select {
	case <-ctx.Done():
		log.Info("正在停止")
	case err := <-serveErr:
		runErr = fmt.Errorf("HTTP 服务异常退出: %w", err)
	}

	httpCtx, cancelHTTP := context.WithTimeout(context.Background(), httpStopTimeout)
	defer cancelHTTP()
	if err := srv.Shutdown(httpCtx); err != nil {
		runErr = errors.Join(runErr, fmt.Errorf("停止 HTTP 服务: %w", err), srv.Close())
	}

	jobCtx, cancelJobs := context.WithTimeout(context.Background(), jobStopTimeout)
	defer cancelJobs()
	if err := queue.Stop(jobCtx); err != nil {
		log.Warn("任务未能按时结束，强制中断，下次启动后重试", "error", err)
		forceCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := queue.StopAndCancel(forceCtx); err != nil {
			runErr = errors.Join(runErr, fmt.Errorf("停止任务队列: %w", err))
		}
	}
	log.Info("已停止")
	return runErr
}
