// Command classify 用 TMDb 的真实资料核对匹配和分类规则。
//
// 走的是正式识别的代码，只查询 TMDb，不写数据库，也不访问网盘。要先运行 make dev 并在网页里填好 TMDb 密钥。
package main

import (
	"context"
	_ "embed"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"

	embeddedpostgres "github.com/fergusstrange/embedded-postgres/v2"

	"github.com/Alumos/foyer/internal/ai"
	"github.com/Alumos/foyer/internal/database"
	"github.com/Alumos/foyer/internal/drive"
	"github.com/Alumos/foyer/internal/library"
	"github.com/Alumos/foyer/internal/settings"
	"github.com/Alumos/foyer/internal/tmdb"
)

const (
	postgresPort = 55432 // 和 tools/dev 一致
	parallel     = 6
)

//go:embed works.txt
var works string

//go:embed works-ai.txt
var worksAI string

func main() {
	if err := run(context.Background()); err != nil {
		fmt.Fprintln(os.Stderr, "失败:", err)
		os.Exit(1)
	}
}

// noAI 只核对规则，不花 AI 的钱。
type noAI struct{}

func (noAI) Identify(context.Context, []string) (ai.Answer, error) {
	return ai.Answer{}, ai.ErrNotConfigured
}

func run(ctx context.Context) error {
	pool, err := database.Open(ctx, embeddedpostgres.DefaultConfig().Port(postgresPort).Database("foyer").GetConnectionURL())
	if err != nil {
		return fmt.Errorf("连不上开发数据库，请先运行 make dev: %w", err)
	}
	defer pool.Close()
	key, err := drive.LoadKey(filepath.Join(".dev", "data"))
	if err != nil {
		return err
	}
	options, err := settings.New(pool, key, slog.Default())
	if err != nil {
		return err
	}
	movies := tmdb.New(options.TMDbClient)
	if err := movies.Check(ctx); err != nil {
		return err
	}
	var assistant library.Assistant = noAI{}
	if os.Getenv("AI") != "" {
		// 会用网页里配置的 AI 服务商，只跑规则认不准的那几条。
		assistant, works = options, worksAI
	}
	identify := library.NewIdentifier(pool, nil, movies, assistant, slog.Default())

	var lines []string
	for line := range strings.Lines(works) {
		if line = strings.TrimSpace(line); line != "" && line[0] != '#' {
			lines = append(lines, line)
		}
	}
	out := make([]string, len(lines))
	matched, right := 0, 0
	var mu sync.Mutex
	var wg sync.WaitGroup
	slots := make(chan struct{}, parallel)
	for n, line := range lines {
		wg.Go(func() {
			slots <- struct{}{}
			defer func() { <-slots }()
			want, path, _ := strings.Cut(line, " | ")
			folders := strings.Split(path, "/")
			p, err := identify.Preview(ctx, folders[:len(folders)-1], folders[len(folders)-1])
			mu.Lock()
			defer mu.Unlock()
			switch {
			case err != nil:
				out[n] = fmt.Sprintf("出错    %s：%v", path, err)
			case p.Status != "done" && want == "none":
				right++
			case p.Status != "done":
				out[n] = fmt.Sprintf("没匹配  %s：%s，%d 分%s", path, p.Reason, p.Score, describe(p.Candidates...))
			case p.Category != want:
				matched++
				out[n] = fmt.Sprintf("不一致  %s：%s，期望 %s%s", path, p.Category, want, describe(*p.Best))
			default:
				matched, right = matched+1, right+1
				if assistant == library.Assistant(options) {
					out[n] = fmt.Sprintf("正确    %s%s", path, describe(*p.Best))
				}
			}
		})
	}
	wg.Wait()
	for _, line := range out {
		if line != "" {
			fmt.Println(line)
		}
	}
	fmt.Printf("共 %d 部，自动匹配 %d 部，符合期望 %d 部\n", len(lines), matched, right)
	return nil
}

func describe(works ...tmdb.Work) (out string) {
	for _, w := range works {
		out += fmt.Sprintf("\n        %s %d %s / %s %d  语言 %s 国家 %v 题材 %v %s 季 %v 评分 %d 人",
			w.Kind, w.ID, w.Title, w.OriginalTitle, w.Year, w.Language, w.Countries, w.Genres, w.Type, w.Seasons, w.Votes)
	}
	return out
}
