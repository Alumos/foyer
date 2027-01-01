// Command testmovies 从 115 网盘找几个视频，直接写进本地开发数据库，用来实测播放器。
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
	"time"

	embeddedpostgres "github.com/fergusstrange/embedded-postgres/v2"

	"github.com/Alumos/foyer/internal/database"
	"github.com/Alumos/foyer/internal/drive"
	"github.com/Alumos/foyer/internal/library"
	p115 "github.com/Alumos/foyer/p115client-go"
)

const (
	postgresPort = 55432 // 和 tools/dev 一致
	maxMovies    = 20
	// 找到这么多就停，最多看这么多个目录，每次间隔一秒，避免触发风控。
	enough     = 5
	maxFolders = 15
)

func main() {
	dir := p115.RootID
	if len(os.Args) > 1 {
		dir = os.Args[1]
	}
	if err := run(context.Background(), dir); err != nil {
		fmt.Fprintln(os.Stderr, "失败:", err)
		os.Exit(1)
	}
}

func run(ctx context.Context, dir string) error {
	url := embeddedpostgres.DefaultConfig().Port(postgresPort).Database("foyer").GetConnectionURL()
	pool, err := database.Open(ctx, url)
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
	files, err := findVideos(ctx, drives, accounts[0].ID, dir)
	if err != nil {
		return err
	}
	added, err := library.New(pool).Add(ctx, accounts[0].ID, files)
	if err != nil {
		return err
	}
	fmt.Printf("找到 %d 个视频，新增 %d 部\n", len(files), added)
	return nil
}

// findVideos 从 dir 开始逐层往下找。
func findVideos(ctx context.Context, drives *drive.Service, account int64, dir string) ([]p115.File, error) {
	var files []p115.File
	queue := []string{dir}
	for n := 0; n < maxFolders && len(queue) > 0 && len(files) < enough; n++ {
		if n > 0 {
			time.Sleep(time.Second)
		}
		page, err := drives.List(ctx, account, queue[0], 0, p115.MaxPageSize)
		if err != nil {
			return nil, err
		}
		queue = queue[1:]
		for _, f := range page.Files {
			if f.Dir {
				queue = append(queue, f.ID)
			} else if library.IsVideo(f.Name) && len(files) < maxMovies {
				files = append(files, f)
			}
		}
	}
	if len(files) == 0 {
		return nil, fmt.Errorf("看了最多 %d 个目录都没有视频，请用 make test-movies DIR=目录ID 指定", maxFolders)
	}
	return files, nil
}
