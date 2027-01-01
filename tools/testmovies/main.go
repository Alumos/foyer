// Command testmovies 把 115 某个目录里的视频直接写进本地开发数据库，用来实测播放器。
//
// 它跳过识别、整理和刮削，只连 make dev 的数据库，不进正式版。要先运行 make dev 并在网页里添加 115 账号。
package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"

	embeddedpostgres "github.com/fergusstrange/embedded-postgres/v2"

	"github.com/Alumos/foyer/internal/database"
	"github.com/Alumos/foyer/internal/drive"
	"github.com/Alumos/foyer/internal/library"
	p115 "github.com/Alumos/foyer/p115client-go"
)

const (
	postgresPort = 55432 // 和 tools/dev 一致
	maxMovies    = 20
)

func main() {
	if len(os.Args) != 2 {
		fmt.Fprintln(os.Stderr, "用法: make test-movies DIR=目录ID（115 网页版地址栏里 cid= 后面的数字）")
		os.Exit(2)
	}
	if err := run(context.Background(), os.Args[1]); err != nil {
		fmt.Fprintln(os.Stderr, "失败:", err)
		os.Exit(1)
	}
}

func run(ctx context.Context, dir string) error {
	pg := embeddedpostgres.NewDatabase(embeddedpostgres.DefaultConfig().Port(postgresPort).Database("foyer"))
	pool, err := database.Open(ctx, pg.ConnectionURL())
	if err != nil {
		return fmt.Errorf("连不上开发数据库，请先运行 make dev: %w", err)
	}
	defer pool.Close()
	key, err := drive.LoadKey(filepath.Join(".dev", "data"))
	if err != nil {
		return err
	}
	drives, err := drive.New(ctx, pool, slog.Default(), key, nil)
	if err != nil {
		return err
	}
	accounts, err := drives.Accounts(ctx)
	if err != nil {
		return err
	}
	if len(accounts) == 0 {
		return errors.New("还没有 115 账号，请先在网页里添加")
	}
	page, err := drives.List(ctx, accounts[0].ID, dir, 0, p115.MaxPageSize)
	if err != nil {
		return err
	}
	var files []p115.File
	for _, f := range page.Files {
		if !f.Dir && library.IsVideo(f.Name) && len(files) < maxMovies {
			files = append(files, f)
		}
	}
	if len(files) == 0 {
		return errors.New("这个目录里没有视频，子目录不会往下找")
	}
	added, err := library.New(pool).Add(ctx, accounts[0].ID, files)
	if err != nil {
		return err
	}
	fmt.Printf("找到 %d 个视频，新增 %d 部\n", len(files), added)
	return nil
}
