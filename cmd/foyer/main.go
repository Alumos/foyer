// Command foyer 是 Foyer 的唯一服务进程。
package main

import (
	"context"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/Alumos/foyer/internal/app"
	"github.com/Alumos/foyer/internal/config"
	"github.com/Alumos/foyer/web"
)

// version 在构建镜像时通过 -ldflags 写入。
var version = "dev"

func main() {
	var err error
	switch {
	case len(os.Args) == 1:
		err = serve()
	case len(os.Args) == 2 && os.Args[1] == "healthcheck":
		err = healthcheck()
	case len(os.Args) == 2 && os.Args[1] == "version":
		fmt.Println(version)
	default:
		err = fmt.Errorf("用法: foyer [healthcheck|version]")
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func serve() error {
	cfg, err := config.Load(os.Getenv)
	if err != nil {
		return err
	}
	log := slog.New(slog.NewTextHandler(os.Stdout, &slog.HandlerOptions{Level: cfg.LogLevel}))
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	return app.Run(ctx, cfg, log, version, web.Files())
}

// healthcheck 供容器使用：运行镜像里没有 shell 和 curl。
func healthcheck() error {
	_, port, err := net.SplitHostPort(config.ListenAddr(os.Getenv))
	if err != nil {
		return err
	}
	client := http.Client{Timeout: 4 * time.Second}
	res, err := client.Get("http://" + net.JoinHostPort("127.0.0.1", port) + "/healthz")
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return fmt.Errorf("healthz 返回 %d", res.StatusCode)
	}
	return nil
}
