package library

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"net/http"
	"os"
	"path"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	p115 "github.com/Alumos/foyer/p115client-go"
)

const (
	// 图形字幕可能有几十 MB，再大的多半不是字幕。
	maxSubtitleSize = 200 << 20
	// SubtitlePause 是两条字幕之间的间隔。
	SubtitlePause = 2 * time.Second
)

// Subtitles 把媒体库里的外挂字幕存一份到本地，播放只用本地这份。库里只存相对路径。
type Subtitles struct {
	pool  *pgxpool.Pool
	drive Drive
	root  *os.Root
	log   *slog.Logger
	// 115 始终直连，不读环境变量里的代理。
	client *http.Client
}

func NewSubtitles(pool *pgxpool.Pool, drive Drive, root *os.Root, log *slog.Logger) *Subtitles {
	return &Subtitles{pool: pool, drive: drive, root: root, log: log, client: &http.Client{Timeout: 5 * time.Minute, Transport: &http.Transport{}}}
}

// Check 在启动时核对本地文件，不见了的重新下载。
func (s *Subtitles) Check(ctx context.Context) error {
	rows, err := s.pool.Query(ctx, `SELECT file_id, stored FROM subtitles WHERE stored <> ''`)
	if err != nil {
		return fmt.Errorf("查询本地字幕: %w", err)
	}
	type local struct {
		ID     int64
		Stored string
	}
	files, err := pgx.CollectRows(rows, pgx.RowToStructByPos[local])
	if err != nil {
		return fmt.Errorf("查询本地字幕: %w", err)
	}
	var lost []int64
	for _, f := range files {
		if _, err := s.root.Stat(f.Stored); errors.Is(err, fs.ErrNotExist) {
			lost = append(lost, f.ID)
		}
	}
	if _, err := s.pool.Exec(ctx, `UPDATE subtitles SET stored = '', attempts = 0, next_at = NULL WHERE file_id = ANY($1)`, lost); err != nil {
		return fmt.Errorf("更新本地字幕: %w", err)
	}
	return nil
}

// Work 处理一条：下载、跟着影片改名，或者在撤回后删掉本地的那份。again 为 true 时，过 SubtitlePause 再来一次。
func (s *Subtitles) Work(ctx context.Context) (again bool, err error) {
	var id, account, size int64
	var pick, want, stored string
	err = s.pool.QueryRow(ctx, `
		SELECT t.file_id, f.account_id, f.size, f.pick_code, t.path, t.stored FROM subtitles t JOIN drive_files f ON f.id = t.file_id
		WHERE t.path <> t.stored AND (t.next_at IS NULL OR t.next_at <= now())
			AND (t.stored <> '' OR NOT EXISTS (SELECT FROM drive_accounts WHERE id = f.account_id AND stopped <> ''))
		ORDER BY t.attempts, t.file_id LIMIT 1`).Scan(&id, &account, &size, &pick, &want, &stored)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("查询本地字幕: %w", err)
	}
	switch {
	case want == "":
		if err = s.root.Remove(stored); errors.Is(err, fs.ErrNotExist) {
			err = nil
		}
	case stored != "":
		if err = s.root.MkdirAll(path.Dir(want), 0o755); err == nil {
			err = s.root.Rename(stored, want)
		}
		if errors.Is(err, fs.ErrNotExist) {
			_, err := s.pool.Exec(ctx, `UPDATE subtitles SET stored = '' WHERE file_id = $1`, id) // 本地的丢了，下次重新下载。
			return true, err
		}
	default:
		err = s.download(ctx, account, pick, size, want)
	}
	if ctx.Err() != nil {
		return false, nil
	}
	if reason := stopReason(err); reason != "" {
		s.log.Warn("下载字幕停止", "account", account, "file", id, "reason", reason, "error", err)
		return true, stopAccount(ctx, s.pool, account, reason)
	}
	if err != nil {
		s.log.Warn("本地字幕没有处理好，稍后重试", "file", id, "error", err)
		if _, err := s.pool.Exec(ctx, `
			UPDATE subtitles SET attempts = attempts + 1, next_at = now() + least(interval '1 minute' * power(2, least(attempts, 11)), interval '1 day') WHERE file_id = $1`, id); err != nil {
			return false, fmt.Errorf("推迟字幕下载: %w", err)
		}
		return true, nil
	}
	if _, err := s.pool.Exec(ctx, `UPDATE subtitles SET stored = $2, attempts = 0, next_at = NULL WHERE file_id = $1`, id, want); err != nil {
		return false, fmt.Errorf("记录本地字幕: %w", err)
	}
	return true, nil
}

// download 先写进临时文件，完整了才改成正式的名称。错误里不带直链。
func (s *Subtitles) download(ctx context.Context, account int64, pick string, size int64, want string) (err error) {
	if size > maxSubtitleSize {
		return errors.New("字幕文件太大")
	}
	links, err := s.drive.BackgroundLinks(ctx, account, []string{pick}, probeUserAgent)
	if err != nil {
		return err
	}
	link, ok := links[pick]
	if !ok {
		return p115.ErrNotFound
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, link.URL, nil)
	if err != nil {
		return errors.New("下载地址无效")
	}
	req.Header.Set("User-Agent", probeUserAgent)
	resp, err := s.client.Do(req)
	if err != nil {
		return errors.New("连不上下载地址")
	}
	defer resp.Body.Close()
	switch resp.StatusCode {
	case http.StatusOK:
	case http.StatusForbidden, http.StatusMethodNotAllowed, http.StatusTooManyRequests:
		return fmt.Errorf("下载字幕返回 %d: %w", resp.StatusCode, p115.ErrBlocked)
	default:
		return fmt.Errorf("下载字幕返回 %d", resp.StatusCode)
	}
	if err := s.root.MkdirAll(path.Dir(want), 0o755); err != nil {
		return fmt.Errorf("新建本地文件夹: %w", err)
	}
	temp := want + ".part"
	file, err := s.root.Create(temp)
	if err != nil {
		return fmt.Errorf("写入本地字幕: %w", err)
	}
	n, err := io.Copy(file, io.LimitReader(resp.Body, size+1))
	if closeErr := file.Close(); err == nil {
		err = closeErr
	}
	if err == nil && n == size {
		err = s.root.Rename(temp, want)
	} else {
		err = errors.New("字幕没有下载完整")
	}
	if err != nil {
		_ = s.root.Remove(temp)
	}
	return err
}
