package library

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Alumos/foyer/internal/drive"
	"github.com/Alumos/foyer/internal/probe"
	p115 "github.com/Alumos/foyer/p115client-go"
)

// 探测没有完成的原因。blocked 和 login_required 与扫描共用：整个账号停下，等用户点继续。
const (
	reasonNetwork    = "network"    // 读取出错，会自动重试
	reasonMissing    = "missing"    // 文件不在了
	reasonUnreadable = "unreadable" // 认不出内容
	reasonPlaylists  = "playlists"  // 播放列表太多，没有逐个读
)

const (
	// ProbePause 是两个文件之间的间隔。
	ProbePause = 5 * time.Second
	// 一次换这么多个播放列表的直链。
	linkBatch = 50
	// 读播放列表时，两次请求之间的间隔。
	playlistPause = 200 * time.Millisecond
	// 换直链和读取必须用同一个 User-Agent。
	probeUserAgent = "Foyer"

	stoppedProbe = `('` + reasonBlocked + `', '` + reasonLoginRequired + `')`
)

var errTooManyPlaylists = errors.New("播放列表太多")

// MediaInfo 是 media_info 里保存的内容。
type MediaInfo struct {
	probe.Info
	Disc *DiscInfo `json:"disc,omitempty"`
}

// DiscInfo 是蓝光原盘的正片。
type DiscInfo struct {
	Playlist string   `json:"playlist"`
	Clips    []string `json:"clips"` // 依次播放的视频，例如 00001
	// Playable 表示正片只有一段，能用单个直链播放。ISO 里的正片不能单独取出，要看播放器支不支持 ISO。
	Playable bool `json:"playable"`
}

// Prober 读出影片的轨道，由 *probe.Prober 实现。
type Prober interface {
	Probe(ctx context.Context, src probe.Source, languages map[int]string) (probe.Info, error)
}

// Inspector 读出识别好的影片的真实信息，对网盘只读。
type Inspector struct {
	pool   *pgxpool.Pool
	drive  Drive
	prober Prober
	log    *slog.Logger
	client *http.Client // 为空时直连，测试时替换
}

func NewInspector(pool *pgxpool.Pool, drive Drive, prober Prober, log *slog.Logger) *Inspector {
	return &Inspector{pool: pool, drive: drive, prober: prober, log: log}
}

type probeFile struct {
	ID, Account    int64
	PickCode, Name string
	SHA1           string
	Size           int64
	Disc           bool
}

// Work 探测一个文件。内容相同、已经读过的不算。again 为 true 时，过 ProbePause 再来一次。
func (i *Inspector) Work(ctx context.Context) (again bool, err error) {
	if err := i.reuse(ctx); err != nil {
		return false, err
	}
	var f probeFile
	// 先试过的排在后面，出问题的文件不会挡住别的。
	err = i.pool.QueryRow(ctx, `
		SELECT f.id, f.account_id, f.pick_code, f.name, f.sha1, f.size, f.disc
		FROM file_steps s JOIN drive_files f ON f.id = s.file_id LEFT JOIN pending_groups g ON g.id = f.group_id
		WHERE s.step = 'probe' AND s.status = 'pending' AND (s.next_at IS NULL OR s.next_at <= now()) AND (g.id IS NULL OR g.settled_at IS NOT NULL)
			AND NOT EXISTS (SELECT FROM file_steps o JOIN drive_files n ON n.id = o.file_id
				WHERE n.account_id = f.account_id AND o.step = 'probe' AND o.status = 'pending' AND o.reason IN `+stoppedProbe+`)
		ORDER BY s.updated_at, f.id LIMIT 1`).Scan(&f.ID, &f.Account, &f.PickCode, &f.Name, &f.SHA1, &f.Size, &f.Disc)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("查询待探测的文件: %w", err)
	}
	info, err := i.inspect(ctx, f)
	if ctx.Err() != nil {
		return false, nil // 服务正在停止，下次接着做。
	}
	return true, i.finish(ctx, f, info, err)
}

// reuse 让内容已经读过的文件直接完成。
func (i *Inspector) reuse(ctx context.Context) error {
	if _, err := i.pool.Exec(ctx, `
		WITH known AS (
			UPDATE file_steps s SET status = 'done', reason = '', next_at = NULL, updated_at = now()
			FROM drive_files f JOIN media_info m ON m.sha1 = f.sha1 AND m.size = f.size
			WHERE f.id = s.file_id AND s.step = 'probe' AND s.status = 'pending' RETURNING s.file_id)
		INSERT INTO file_steps (file_id, step) SELECT file_id, 'organize' FROM known ON CONFLICT (file_id, step) DO NOTHING`); err != nil {
		return fmt.Errorf("沿用探测结果: %w", err)
	}
	return nil
}

func (i *Inspector) finish(ctx context.Context, f probeFile, info MediaInfo, result error) error {
	if result == nil {
		if _, err := i.pool.Exec(ctx, `
			INSERT INTO media_info (sha1, size, info) VALUES ($1, $2, $3)
			ON CONFLICT (sha1, size) DO UPDATE SET info = EXCLUDED.info, probed_at = now()`, f.SHA1, f.Size, info); err != nil {
			return fmt.Errorf("保存探测结果: %w", err)
		}
		return i.reuse(ctx)
	}
	var status probe.StatusError
	errors.As(result, &status)
	switch {
	case errors.Is(result, drive.ErrNoAccount):
		return nil
	case errors.Is(result, p115.ErrBlocked), errors.Is(result, drive.ErrPaused),
		// 直链是刚换的，User-Agent 也一致，这时被拒绝就当作限流。
		status == http.StatusForbidden, status == http.StatusMethodNotAllowed, status == http.StatusTooManyRequests:
		return i.stop(ctx, f, reasonBlocked, result)
	case errors.Is(result, p115.ErrLoginRequired):
		return i.stop(ctx, f, reasonLoginRequired, result)
	case errors.Is(result, p115.ErrNotFound), status == http.StatusNotFound, status == http.StatusGone:
		return i.fail(ctx, f, reasonMissing, result)
	case errors.Is(result, errTooManyPlaylists):
		return i.fail(ctx, f, reasonPlaylists, result)
	case errors.Is(result, probe.ErrUnreadable):
		return i.fail(ctx, f, reasonUnreadable, result)
	}
	i.log.Warn("探测出错，稍后重试", "file", f.ID, "error", result)
	// 一直读不到也不挡住后面的步骤，同时继续重试，越来越慢，最慢一天一次。
	if _, err := i.pool.Exec(ctx, `
		WITH step AS (
			UPDATE file_steps SET attempts = attempts + 1, reason = $2, updated_at = now(),
				next_at = now() + least(interval '1 minute' * power(2, least(attempts, 11)), interval '1 day')
			WHERE file_id = $1 AND step = 'probe' AND status = 'pending' RETURNING file_id, attempts)
		INSERT INTO file_steps (file_id, step) SELECT file_id, 'organize' FROM step WHERE attempts >= $3
		ON CONFLICT (file_id, step) DO NOTHING`, f.ID, reasonNetwork, maxAttempts); err != nil {
		return fmt.Errorf("推迟探测: %w", err)
	}
	return nil
}

// stop 停下这个账号的探测。原因记在这个文件上，等用户点继续。
func (i *Inspector) stop(ctx context.Context, f probeFile, reason string, result error) error {
	i.log.Warn("探测停止", "account", f.Account, "file", f.ID, "reason", reason, "error", result)
	if _, err := i.pool.Exec(ctx, `
		UPDATE file_steps SET reason = $2, next_at = NULL, updated_at = now() WHERE file_id = $1 AND step = 'probe' AND status = 'pending'`, f.ID, reason); err != nil {
		return fmt.Errorf("停止探测: %w", err)
	}
	return nil
}

// fail 记下探测失败，影片照常往下走。
func (i *Inspector) fail(ctx context.Context, f probeFile, reason string, result error) error {
	i.log.Warn("探测失败", "file", f.ID, "reason", reason, "error", result)
	if _, err := i.pool.Exec(ctx, `
		WITH step AS (
			UPDATE file_steps SET status = 'failed', reason = $2, next_at = NULL, updated_at = now()
			WHERE file_id = $1 AND step = 'probe' AND status = 'pending' RETURNING file_id)
		INSERT INTO file_steps (file_id, step) SELECT file_id, 'organize' FROM step ON CONFLICT (file_id, step) DO NOTHING`, f.ID, reason); err != nil {
		return fmt.Errorf("记录探测失败: %w", err)
	}
	return nil
}

// StoppedProbe 是停下的探测。
type StoppedProbe struct {
	AccountID int64  `json:"accountId"`
	Reason    string `json:"reason"`
}

func (i *Inspector) Stopped(ctx context.Context) ([]StoppedProbe, error) {
	rows, err := i.pool.Query(ctx, `
		SELECT DISTINCT ON (f.account_id) f.account_id, s.reason FROM file_steps s JOIN drive_files f ON f.id = s.file_id
		WHERE s.step = 'probe' AND s.status = 'pending' AND s.reason IN `+stoppedProbe+` ORDER BY f.account_id, s.updated_at DESC`)
	if err != nil {
		return nil, fmt.Errorf("查询停下的探测: %w", err)
	}
	out, err := pgx.CollectRows(rows, pgx.RowToStructByPos[StoppedProbe])
	if err != nil {
		return nil, fmt.Errorf("查询停下的探测: %w", err)
	}
	return out, nil
}

// Resume 从停下的地方继续。账号还在风控暂停期或登录失效时不能继续。
func (i *Inspector) Resume(ctx context.Context, account int64) error {
	return pgx.BeginFunc(ctx, i.pool, func(tx pgx.Tx) error {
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
		if _, err := tx.Exec(ctx, `
			UPDATE file_steps s SET reason = '', updated_at = now() FROM drive_files f
			WHERE f.id = s.file_id AND f.account_id = $1 AND s.step = 'probe' AND s.status = 'pending' AND s.reason IN `+stoppedProbe, account); err != nil {
			return fmt.Errorf("继续探测: %w", err)
		}
		return nil
	})
}

// inspect 读一个文件的信息。
func (i *Inspector) inspect(ctx context.Context, f probeFile) (MediaInfo, error) {
	if f.Disc {
		return i.inspectDisc(ctx, f)
	}
	remotes, err := i.open(ctx, f.Account, []remoteFile{{PickCode: f.PickCode, Size: f.Size}})
	if err != nil {
		return MediaInfo{}, err
	}
	src := remotes[0]
	defer i.report(f, src)
	if !strings.HasSuffix(strings.ToLower(f.Name), ".iso") {
		info, err := i.prober.Probe(ctx, src, nil)
		return MediaInfo{Info: info}, err
	}
	disc, err := probe.OpenISO(src)
	if err != nil {
		return MediaInfo{}, err
	}
	return i.probeMain(ctx, disc.Video, disc.Main)
}

func (i *Inspector) report(f probeFile, src *probe.Remote) {
	requests, bytes := src.Usage()
	i.log.Debug("探测读取", "file", f.ID, "requests", requests, "bytes", bytes)
}

// probeMain 读正片的轨道。分成几段时读最长的一段，时长以播放列表为准。
func (i *Inspector) probeMain(ctx context.Context, src probe.Source, main probe.Playlist) (MediaInfo, error) {
	info, err := i.prober.Probe(ctx, src, main.Languages)
	if err != nil {
		return MediaInfo{}, err
	}
	info.DurationMs = main.Duration().Milliseconds()
	clips := main.Clips()
	return MediaInfo{info, &DiscInfo{Playlist: main.Name, Clips: clips, Playable: len(clips) == 1}}, nil
}

type remoteFile struct {
	Name, PickCode string
	Size           int64
}

// open 一次换好几个文件的直链。有一个换不到就算都不在了。
func (i *Inspector) open(ctx context.Context, account int64, files []remoteFile) ([]*probe.Remote, error) {
	picks := make([]string, len(files))
	for n, f := range files {
		picks[n] = f.PickCode
	}
	links, err := i.drive.BackgroundLinks(ctx, account, picks, probeUserAgent)
	if err != nil {
		return nil, err
	}
	out := make([]*probe.Remote, len(files))
	for n, f := range files {
		link, ok := links[f.PickCode]
		if !ok {
			return nil, p115.ErrNotFound
		}
		out[n] = probe.NewRemote(ctx, i.client, link.URL, probeUserAgent, f.Size)
	}
	return out, nil
}

// inspectDisc 先读原盘的播放列表，找出正片，再读正片。
func (i *Inspector) inspectDisc(ctx context.Context, f probeFile) (MediaInfo, error) {
	none := MediaInfo{}
	// 内容相同的播放列表只读一个。
	rows, err := i.pool.Query(ctx, `
		SELECT DISTINCT ON (sha1) name, pick_code, size FROM disc_files WHERE disc_id = $1 AND name LIKE '%.mpls' ORDER BY sha1, name`, f.ID)
	if err != nil {
		return none, fmt.Errorf("查询播放列表: %w", err)
	}
	files, err := pgx.CollectRows(rows, pgx.RowToStructByPos[remoteFile])
	if err != nil {
		return none, fmt.Errorf("查询播放列表: %w", err)
	}
	if len(files) > probe.MaxPlaylists {
		return none, errTooManyPlaylists
	}
	var lists []probe.Playlist
	for batch := range slices.Chunk(files, linkBatch) {
		remotes, err := i.open(ctx, f.Account, batch)
		if err != nil {
			return none, err
		}
		for n, src := range remotes {
			data, err := io.ReadAll(io.NewSectionReader(src, 0, src.Size()))
			if err != nil {
				return none, err
			}
			if p, err := probe.ParsePlaylist(strings.TrimSuffix(batch[n].Name, ".mpls"), data); err == nil {
				lists = append(lists, p)
			}
			select {
			case <-time.After(playlistPause):
			case <-ctx.Done():
				return none, ctx.Err()
			}
		}
	}
	main, ok := probe.MainPlaylist(lists)
	if !ok {
		return none, fmt.Errorf("%w: 没有播放列表", probe.ErrUnreadable)
	}
	clip := remoteFile{Name: main.Longest() + ".m2ts"}
	err = i.pool.QueryRow(ctx, `SELECT pick_code, size FROM disc_files WHERE disc_id = $1 AND name = $2`, f.ID, clip.Name).Scan(&clip.PickCode, &clip.Size)
	if errors.Is(err, pgx.ErrNoRows) {
		return none, fmt.Errorf("%w: 原盘不完整，缺少正片", probe.ErrUnreadable)
	}
	if err != nil {
		return none, fmt.Errorf("查询正片: %w", err)
	}
	remotes, err := i.open(ctx, f.Account, []remoteFile{clip})
	if err != nil {
		return none, err
	}
	defer i.report(f, remotes[0])
	return i.probeMain(ctx, remotes[0], main)
}
