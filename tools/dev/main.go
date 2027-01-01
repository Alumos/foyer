// Command dev 一次启动开发用的 PostgreSQL、Go 服务和 Vite。
//
// 数据都在当前工作树的 .dev/ 里，PostgreSQL 程序由各工作树共用；所有端口只监听 127.0.0.1。
package main

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	embeddedpostgres "github.com/fergusstrange/embedded-postgres/v2"
)

const (
	postgresPort = 55432
	serverAddr   = "127.0.0.1:8080"
)

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, "开发环境退出:", err)
		os.Exit(1)
	}
}

func run() (err error) {
	root, err := os.Getwd()
	if err != nil {
		return err
	}
	if _, err := os.Stat(filepath.Join(root, "go.mod")); err != nil {
		return errors.New("请在仓库根目录运行 make dev")
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	state := filepath.Join(root, ".dev", "postgres")
	pg := embeddedpostgres.NewDatabase(embeddedpostgres.DefaultConfig().
		Port(postgresPort).
		Database("foyer").
		CachePath(cmp.Or(os.Getenv("FOYER_POSTGRES_CACHE"), filepath.Join(state, "cache"))).
		RuntimePath(filepath.Join(state, "run")).
		DataPath(filepath.Join(state, "data")).
		// 首次运行要下载 PostgreSQL。
		StartTimeout(10 * time.Minute))
	fmt.Println("正在启动 PostgreSQL …")
	// 不把 ctx 交给它：数据库要等 Foyer 退出之后再停。
	if err := pg.Start(); err != nil {
		return err
	}
	defer func() { err = errors.Join(err, pg.Close()) }()

	bin := filepath.Join(root, ".dev", "bin", "foyer")
	build := exec.CommandContext(ctx, "go", "build", "-o", bin, "./cmd/foyer")
	build.Stdout, build.Stderr = os.Stdout, os.Stderr
	if err := build.Run(); err != nil {
		return fmt.Errorf("构建 Go 服务: %w", err)
	}

	foyer := exec.Command(bin)
	foyer.Env = append(os.Environ(), "FOYER_DATABASE_URL="+pg.ConnectionURL(),
		"FOYER_LISTEN_ADDR="+cmp.Or(os.Getenv("FOYER_LISTEN_ADDR"), serverAddr),
		"FOYER_DATA_DIR="+filepath.Join(root, ".dev", "data"))
	vite := exec.Command("npm", "--prefix", "web", "run", "dev")
	vite.Env = append(os.Environ(), "FOYER_DEV_API=http://"+serverAddr)
	return supervise(ctx, foyer, vite)
}

// supervise 运行所有进程；任何一个退出或 ctx 取消时，停掉其余进程并等待它们结束。
func supervise(ctx context.Context, cmds ...*exec.Cmd) error {
	exited := make(chan error, len(cmds))
	running := 0
	var result error
	for _, cmd := range cmds {
		cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
		// 独立进程组：npm 的子进程能一起停掉，终端的 Ctrl-C 也只由这里转发。
		cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
		if err := cmd.Start(); err != nil {
			result = err
			break
		}
		running++
		go func() {
			err := cmd.Wait()
			exited <- fmt.Errorf("%s 已退出: %w", filepath.Base(cmd.Path), errors.Join(err, errStopped))
		}()
	}
	if result == nil {
		select {
		case <-ctx.Done():
		case result = <-exited:
			running--
		}
	}

	signalAll := func(sig syscall.Signal) {
		for _, cmd := range cmds {
			if cmd.Process != nil {
				_ = syscall.Kill(-cmd.Process.Pid, sig)
			}
		}
	}
	signalAll(syscall.SIGTERM)
	timeout := time.After(40 * time.Second)
	for running > 0 {
		select {
		case <-exited:
			running--
		case <-timeout:
			signalAll(syscall.SIGKILL)
			timeout = nil
		}
	}
	return result
}

var errStopped = errors.New("开发进程不应自行退出")
