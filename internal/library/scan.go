package library

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Alumos/foyer/internal/drive"
	p115 "github.com/Alumos/foyer/p115client-go"
)

const (
	// 一组文件这么久没有变化才算传完。影片多是秒传或转存，要防的是文件夹里的文件陆续到齐。
	settleAfter = time.Minute
	// 一直没传完的，越等越久才看一次，到 stuckAfter 就不再等。
	maxRecheck = time.Hour
	stuckAfter = 24 * time.Hour
	// 一次后台任务最多连续看这么久，然后让出来，这样停止服务时不用久等。
	workFor = 10 * time.Second
	// 网络出错时重试这么多次，间隔逐次加倍。
	maxAttempts = 5
	retryAfter  = 15 * time.Second
	// 正在移动文件时，过这么久再看。
	moveWait = 10 * time.Second

	activeScan = `status IN ('queued', 'running', 'waiting')`
)

// 扫描停下来的原因。
const (
	reasonUser           = "user"
	reasonBlocked        = "blocked"
	reasonLoginRequired  = "login_required"
	reasonFolderMissing  = "folder_missing"
	reasonFolderConflict = "folder_conflict"
	reasonFailed         = "failed"
	// reasonIncomplete 用在文件上：115 上一直没有传完。
	reasonIncomplete = "incomplete"
)

var (
	ErrScanActive  = errors.New("这个账号正在扫描")
	ErrNotEnabled  = errors.New("这个账号还没有设置媒体目录")
	ErrCannotStart = errors.New("这次扫描不能继续")

	// errStale 表示扫描已经停止或重新开始，手上的结果作废。
	errStale = errors.New("扫描已停止")
)

var subtitleExts = map[string]bool{
	".srt": true, ".ass": true, ".ssa": true, ".sup": true, ".sub": true, ".idx": true, ".vtt": true, ".smi": true,
}

// fileKind 返回 video、subtitle，其他文件为空，不记录。
func fileKind(name string) string {
	switch {
	case IsVideo(name):
		return "video"
	case subtitleExts[strings.ToLower(filepath.Ext(name))]:
		return "subtitle"
	}
	return ""
}

// Scanner 管理媒体目录，扫描待整理。对网盘只读，唯一的例外是新建默认的三个目录。
type Scanner struct {
	pool  *pgxpool.Pool
	drive Drive
	log   *slog.Logger

	// Enqueue 在事务里安排一次后台任务，由 jobs 包设置。
	Enqueue func(ctx context.Context, tx pgx.Tx, scan int64, run int, at time.Time) error
}

func NewScanner(pool *pgxpool.Pool, drive Drive, log *slog.Logger) *Scanner {
	return &Scanner{pool: pool, drive: drive, log: log}
}

// lockAccount 让同一个账号的开始、继续和改目录一个一个来。
func lockAccount(ctx context.Context, tx pgx.Tx, account int64) error {
	err := tx.QueryRow(ctx, `SELECT id FROM drive_accounts WHERE id = $1 FOR UPDATE`, account).Scan(&account)
	if errors.Is(err, pgx.ErrNoRows) {
		return drive.ErrNoAccount
	}
	if err != nil {
		return fmt.Errorf("查询 115 账号: %w", err)
	}
	return nil
}

// ready 检查账号现在能不能跑后台任务。
func ready(ctx context.Context, tx pgx.Tx, account int64) error {
	if err := lockAccount(ctx, tx, account); err != nil {
		return err
	}
	var login, paused, enabled, moving bool
	err := tx.QueryRow(ctx, `
		SELECT status = 'login_required', coalesce(blocked_until > now(), false),
			EXISTS (SELECT FROM media_folders WHERE account_id = $1 AND role = 'pending'),
			EXISTS (SELECT FROM pending_groups WHERE account_id = $1 AND `+movingGroup+`)
		FROM drive_accounts WHERE id = $1`, account).Scan(&login, &paused, &enabled, &moving)
	switch {
	case err != nil:
		return fmt.Errorf("查询 115 账号: %w", err)
	case !enabled:
		return ErrNotEnabled
	case login:
		return p115.ErrLoginRequired
	case paused:
		return drive.ErrPaused
	case moving:
		return ErrMoving
	}
	return nil
}

// Start 开始一次全量扫描。上一次只剩等待上传的，直接由这一次接手。
func (s *Scanner) Start(ctx context.Context, account int64) error {
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		if err := ready(ctx, tx, account); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `
			UPDATE scans SET status = 'done', run = run + 1, next_at = NULL, finished_at = now()
			WHERE account_id = $1 AND status = 'waiting'`, account); err != nil {
			return fmt.Errorf("开始扫描: %w", err)
		}
		if _, err := tx.Exec(ctx, `
			DELETE FROM scan_folders USING scans
			WHERE scans.id = scan_id AND account_id = $1 AND status IN ('stopped', 'done')`, account); err != nil {
			return fmt.Errorf("开始扫描: %w", err)
		}
		var id int64
		var run int
		err := tx.QueryRow(ctx, `
			INSERT INTO scans (account_id, status) VALUES ($1, 'queued')
			ON CONFLICT (account_id) WHERE `+activeScan+` DO NOTHING RETURNING id, run`, account).Scan(&id, &run)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrScanActive
		}
		if err != nil {
			return fmt.Errorf("开始扫描: %w", err)
		}
		return s.Enqueue(ctx, tx, id, run, time.Now())
	})
}

// Stop 立即停止。正在进行的那次请求返回后，结果会被丢弃。
func (s *Scanner) Stop(ctx context.Context, id int64) error {
	return s.stop(ctx, id, nil, reasonUser)
}

func (s *Scanner) stop(ctx context.Context, id int64, run *int, reason string) error {
	_, err := s.pool.Exec(ctx, `
		UPDATE scans SET status = 'stopped', reason = $3, run = run + 1, attempts = 0, next_at = NULL, finished_at = now()
		WHERE id = $1 AND ($2::integer IS NULL OR run = $2) AND `+activeScan, id, run, reason)
	if err != nil {
		return fmt.Errorf("停止扫描: %w", err)
	}
	return nil
}

// Resume 从停下的地方继续，只能继续这个账号最近的一次。
func (s *Scanner) Resume(ctx context.Context, id int64) error {
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		var account int64
		err := tx.QueryRow(ctx, `SELECT account_id FROM scans WHERE id = $1`, id).Scan(&account)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return fmt.Errorf("继续扫描: %w", err)
		}
		if err := ready(ctx, tx, account); err != nil {
			return err
		}
		var run int
		err = tx.QueryRow(ctx, `
			UPDATE scans SET status = 'queued', reason = '', run = run + 1, finished_at = NULL
			WHERE id = $1 AND status = 'stopped' AND id = (SELECT max(id) FROM scans WHERE account_id = $2)
			RETURNING run`, id, account).Scan(&run)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrCannotStart
		}
		if err != nil {
			return fmt.Errorf("继续扫描: %w", err)
		}
		return s.Enqueue(ctx, tx, id, run, time.Now())
	})
}

// Recover 在启动时重新安排没结束的扫描。上次如果是异常退出，旧的后台任务要很久才会被发现。
func (s *Scanner) Recover(ctx context.Context) error {
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `
			UPDATE scans SET run = run + 1 WHERE `+activeScan+` RETURNING id, run, coalesce(next_at, now())`)
		if err != nil {
			return fmt.Errorf("恢复扫描: %w", err)
		}
		type active struct {
			ID  int64
			Run int
			At  time.Time
		}
		scans, err := pgx.CollectRows(rows, pgx.RowToStructByPos[active])
		if err != nil {
			return fmt.Errorf("恢复扫描: %w", err)
		}
		for _, a := range scans {
			if err := s.Enqueue(ctx, tx, a.ID, a.Run, a.At); err != nil {
				return err
			}
		}
		return nil
	})
}

// scan 是正在进行的一次扫描。
type scan struct {
	id, account int64
	run, pass   int
}

// scanFolder 是要看的一个目录。group 为空时是待整理本身。
type scanFolder struct {
	id      int64
	group   *int64
	dir     string
	folders []string // 在这一组里经过的目录名
	disc    *string  // 所在原盘的编号，不在原盘里时为空
}

// Work 看一小段时间。again 为 true 时，过 after 再来一次。
func (s *Scanner) Work(ctx context.Context, id int64, run int) (after time.Duration, again bool, err error) {
	sc := scan{id: id, run: run}
	err = s.pool.QueryRow(ctx, `
		UPDATE scans SET status = 'running', next_at = NULL WHERE id = $1 AND run = $2 AND `+activeScan+`
			AND NOT EXISTS (SELECT FROM pending_groups g WHERE g.account_id = scans.account_id AND `+movingGroup+`)
		RETURNING account_id, pass`, id, run).Scan(&sc.account, &sc.pass)
	if errors.Is(err, pgx.ErrNoRows) {
		// 不是已经停止，就是正在移动文件，等移完再看。
		var active bool
		if err := s.pool.QueryRow(ctx, `SELECT EXISTS (SELECT FROM scans WHERE id = $1 AND run = $2 AND `+activeScan+`)`, id, run).Scan(&active); err != nil {
			return 0, false, fmt.Errorf("读取扫描: %w", err)
		}
		if !active {
			return 0, false, nil
		}
		return moveWait, true, nil
	}
	if err != nil {
		return 0, false, fmt.Errorf("读取扫描: %w", err)
	}

	after, again, err = s.advance(ctx, &sc)
	reason := ""
	switch {
	case err == nil:
		return after, again, nil
	case errors.Is(err, errStale), errors.Is(err, drive.ErrNoAccount):
		return 0, false, nil
	case ctx.Err() != nil:
		return 0, true, nil // 服务正在停止，下次启动接着看。
	case errors.Is(err, p115.ErrBlocked), errors.Is(err, drive.ErrPaused):
		reason = reasonBlocked
	case errors.Is(err, p115.ErrLoginRequired):
		reason = reasonLoginRequired
	case errors.Is(err, ErrFolderMissing):
		reason = reasonFolderMissing
	case errors.Is(err, ErrFolderConflict):
		reason = reasonFolderConflict
	default:
		var attempts int
		if err := s.pool.QueryRow(ctx, `UPDATE scans SET attempts = attempts + 1 WHERE id = $1 AND run = $2 RETURNING attempts`,
			id, run).Scan(&attempts); errors.Is(err, pgx.ErrNoRows) {
			return 0, false, nil
		} else if err != nil {
			return 0, false, fmt.Errorf("记录扫描失败: %w", err)
		}
		if attempts < maxAttempts {
			s.log.Warn("扫描出错，稍后重试", "scan", id, "attempt", attempts, "error", err)
			return retryAfter << (attempts - 1), true, nil
		}
		reason = reasonFailed
	}
	s.log.Warn("扫描停止", "scan", id, "account", sc.account, "reason", reason, "error", err)
	return 0, false, s.stop(ctx, id, &run, reason)
}

func (s *Scanner) advance(ctx context.Context, sc *scan) (after time.Duration, again bool, err error) {
	deadline := time.Now().Add(workFor)
	f, err := s.nextFolder(ctx, sc)
	if err != nil {
		return 0, false, err
	}
	if f == nil {
		if err := s.beginPass(ctx, sc); err != nil {
			return 0, false, err
		}
	}
	for {
		if f, err = s.nextFolder(ctx, sc); err != nil {
			return 0, false, err
		}
		if f == nil {
			if sc.pass == 1 {
				if err := s.cleanUnmatched(ctx, sc); err != nil {
					return 0, false, err
				}
			}
			return s.endPass(ctx, sc)
		}
		if time.Now().After(deadline) {
			return 0, true, nil
		}
		files, err := listAll(ctx, s.drive, sc.account, f.dir)
		if errors.Is(err, p115.ErrNotFound) {
			if f.group == nil {
				// 待整理刚刚被删，从头核对目录。
				if _, err := s.pool.Exec(ctx, `UPDATE scans SET pass = 0 WHERE id = $1 AND run = $2`, sc.id, sc.run); err != nil {
					return 0, false, fmt.Errorf("重置扫描: %w", err)
				}
				if _, err := s.pool.Exec(ctx, `DELETE FROM scan_folders WHERE scan_id = $1`, sc.id); err != nil {
					return 0, false, fmt.Errorf("重置扫描: %w", err)
				}
				return 0, true, nil
			}
			files, err = nil, nil // 看到之后又被删或移走，当作空目录。
		}
		if err != nil {
			return 0, false, err
		}
		if err := s.record(ctx, sc, f, files); err != nil {
			return 0, false, err
		}
	}
}

func (s *Scanner) nextFolder(ctx context.Context, sc *scan) (*scanFolder, error) {
	var f scanFolder
	err := s.pool.QueryRow(ctx, `
		SELECT id, group_id, dir_id, folders, disc FROM scan_folders WHERE scan_id = $1 AND digest IS NULL ORDER BY id LIMIT 1`, sc.id).
		Scan(&f.id, &f.group, &f.dir, &f.folders, &f.disc)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("读取待看目录: %w", err)
	}
	return &f, nil
}

// listAll 读出一个目录的全部内容。翻页时目录有变化就重新读，漏看的文件会被当成已经移走。
func listAll(ctx context.Context, d Drive, account int64, dir string) ([]p115.File, error) {
	var files []p115.File
	total, restarts := -1, 0
	for {
		page, err := d.BackgroundList(ctx, account, dir, len(files), p115.MaxPageSize)
		if err != nil {
			return nil, err
		}
		if total < 0 {
			total = page.Total
			if len(page.Files) < p115.MaxPageSize {
				return page.Files, nil // 只有一页
			}
		}
		files = append(files, page.Files...)
		if page.Total == total && len(files) == total {
			return files, nil
		}
		if page.Total != total || len(page.Files) == 0 || len(files) > total {
			if restarts++; restarts == 3 {
				return nil, errors.New("目录内容一直在变，没能读完整")
			}
			files, total = nil, -1
		}
	}
}

// locked 在事务里确认扫描没有被停止。
func locked(ctx context.Context, tx pgx.Tx, sc *scan) error {
	err := tx.QueryRow(ctx, `SELECT pass FROM scans WHERE id = $1 AND run = $2 AND status = 'running' FOR UPDATE`, sc.id, sc.run).Scan(&sc.pass)
	if errors.Is(err, pgx.ErrNoRows) {
		return errStale
	}
	if err != nil {
		return fmt.Errorf("读取扫描: %w", err)
	}
	return nil
}

// beginPass 从待整理开始新的一轮。
func (s *Scanner) beginPass(ctx context.Context, sc *scan) error {
	var pending string
	var err error
	if sc.pass == 0 {
		pending, err = s.checkFolders(ctx, sc.account)
	} else {
		err = s.pool.QueryRow(ctx, `SELECT dir_id FROM media_folders WHERE account_id = $1 AND role = 'pending'`, sc.account).Scan(&pending)
	}
	if err != nil {
		return err
	}
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		if err := locked(ctx, tx, sc); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `DELETE FROM scan_folders WHERE scan_id = $1`, sc.id); err != nil {
			return fmt.Errorf("开始一轮扫描: %w", err)
		}
		if _, err := tx.Exec(ctx, `INSERT INTO scan_folders (scan_id, dir_id) VALUES ($1, $2)`, sc.id, pending); err != nil {
			return fmt.Errorf("开始一轮扫描: %w", err)
		}
		if err := tx.QueryRow(ctx, `UPDATE scans SET pass = pass + 1, folders = 0 WHERE id = $1 RETURNING pass`, sc.id).Scan(&sc.pass); err != nil {
			return fmt.Errorf("开始一轮扫描: %w", err)
		}
		return nil
	})
}

// record 记下一个目录的内容。一个目录一个事务，中断后最多重看一个目录。
func (s *Scanner) record(ctx context.Context, sc *scan, f *scanFolder, files []p115.File) error {
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		if err := locked(ctx, tx, sc); err != nil {
			return err
		}
		var err error
		if f.group == nil {
			err = recordRoot(ctx, tx, sc, f, files)
		} else {
			err = recordFolder(ctx, tx, sc, f, files)
		}
		if err != nil {
			return fmt.Errorf("记录扫描结果: %w", err)
		}
		if _, err := tx.Exec(ctx, `
			UPDATE scans SET folders = folders + 1, attempts = 0, videos = n.videos, subtitles = n.subtitles
			FROM (SELECT count(*) FILTER (WHERE kind = 'video') AS videos, count(*) FILTER (WHERE kind = 'subtitle') AS subtitles
				FROM drive_files f JOIN pending_groups g ON g.id = f.group_id WHERE g.account_id = $2 AND g.place = 'pending') n
			WHERE id = $1`, sc.id, sc.account); err != nil {
			return fmt.Errorf("记录扫描进度: %w", err)
		}
		return nil
	})
}

// waitingGroup 是还要再看的组：没传完，也没有久到放弃。
var waitingGroup = fmt.Sprintf(`(settled_at IS NULL AND (complete OR changed_at > now() - interval '%d seconds'))`, int(stuckAfter.Seconds()))

// recordRoot 把待整理的第一层分组。
func recordRoot(ctx context.Context, tx pgx.Tx, sc *scan, f *scanFolder, files []p115.File) error {
	// ids 不能是 nil：待整理空了的时候，NULL 会让下面的清理什么都不删。
	ids, names, dirs := []string{}, []string{}, []bool{}
	members := groupLoose(files)
	for _, file := range files {
		if file.Dir || len(members[file.ID]) > 0 {
			ids, names, dirs = append(ids, file.ID), append(names, file.Name), append(dirs, file.Dir)
		}
	}
	// 已经不在待整理里的，清掉记录。
	if _, err := tx.Exec(ctx, `
		DELETE FROM drive_files f USING pending_groups g
		WHERE g.id = f.group_id AND g.account_id = $1 AND g.place = 'pending' AND NOT g.drive_id = ANY($2::text[])
			AND NOT EXISTS (SELECT FROM item_files WHERE file_id = f.id)`, sc.account, ids); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `DELETE FROM pending_groups WHERE account_id = $1 AND place = 'pending' AND NOT drive_id = ANY($2::text[])`, sc.account, ids); err != nil {
		return err
	}
	// 用户从“未识别”移回来的整组，从头等它传完，再重新识别。
	if _, err := tx.Exec(ctx, `
		DELETE FROM file_steps s USING drive_files f, pending_groups g
		WHERE s.file_id = f.id AND s.step = 'identify' AND s.status = 'failed' AND g.id = f.group_id
			AND g.account_id = $1 AND g.place = 'unmatched' AND g.drive_id = ANY($2::text[])`, sc.account, ids); err != nil {
		return err
	}
	// 第一层文件夹改了名，里面的文件重新识别。
	if err := forgetRenamedGroups(ctx, tx, sc.account, ids, names); err != nil {
		return err
	}
	rows, err := tx.Query(ctx, `
		INSERT INTO pending_groups AS g (account_id, drive_id, name, dir)
		SELECT $1, * FROM unnest($2::text[], $3::text[], $4::boolean[])
		ON CONFLICT (account_id, drive_id) DO UPDATE SET name = EXCLUDED.name, dir = EXCLUDED.dir, place = 'pending',
			digest = CASE WHEN g.place = 'pending' AND g.name = EXCLUDED.name THEN g.digest ELSE '' END,
			settled_at = CASE WHEN g.place = 'pending' AND g.name = EXCLUDED.name THEN g.settled_at END
		RETURNING drive_id, id`, sc.account, ids, names, dirs)
	if err != nil {
		return err
	}
	groups := map[string]int64{}
	var driveID string
	var id int64
	if _, err := pgx.ForEachRow(rows, []any{&driveID, &id}, func() error { groups[driveID] = id; return nil }); err != nil {
		return err
	}
	// 第一轮看所有文件夹，之后只看还没传完的。散放的文件在这一层已经看到，每轮都核对。
	if _, err := tx.Exec(ctx, `
		UPDATE pending_groups SET checking_at = now() WHERE account_id = $1 AND place = 'pending' AND (NOT dir OR $2 OR `+waitingGroup+`)`, sc.account, sc.pass == 1); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `
		INSERT INTO scan_folders (scan_id, group_id, dir_id)
		SELECT $1, id, drive_id FROM pending_groups WHERE account_id = $2 AND place = 'pending' AND dir AND checking_at = now() ORDER BY name, id`, sc.id, sc.account); err != nil {
		return err
	}
	for _, file := range files {
		if loose := members[file.ID]; len(loose) > 0 {
			if err := saveFiles(ctx, tx, sc.account, groups[file.ID], []string{}, loose); err != nil {
				return err
			}
			digest, complete := summarize(loose)
			if err := settle(ctx, tx, groups[file.ID], digest, complete); err != nil {
				return err
			}
		}
	}
	_, err = tx.Exec(ctx, `UPDATE scan_folders SET digest = '', complete = true WHERE id = $1`, f.id)
	return err
}

// groupLoose 给散放在待整理第一层的文件分组：字幕跟着同名的视频，没有同名视频的自成一组。键是组里主文件的编号。
func groupLoose(files []p115.File) map[string][]p115.File {
	groups, videos := map[string][]p115.File{}, map[string]string{}
	for _, f := range files {
		if stem := strings.ToLower(strings.TrimSuffix(f.Name, filepath.Ext(f.Name))); !f.Dir && fileKind(f.Name) == "video" {
			groups[f.ID] = []p115.File{f}
			if videos[stem] == "" {
				videos[stem] = f.ID
			}
		}
	}
	for _, f := range files {
		if f.Dir || fileKind(f.Name) != "subtitle" {
			continue
		}
		owner := f.ID
		// “片名.chs.srt”依次找“片名.chs”“片名”。
		for stem := strings.ToLower(f.Name); ; {
			ext := filepath.Ext(stem)
			if ext == "" {
				break
			}
			stem = strings.TrimSuffix(stem, ext)
			if id := videos[stem]; id != "" {
				owner = id
				break
			}
		}
		groups[owner] = append(groups[owner], f)
	}
	return groups
}

func recordFolder(ctx context.Context, tx pgx.Tx, sc *scan, f *scanFolder, files []p115.File) error {
	if f.disc == nil {
		if err := saveDisc(ctx, tx, sc.account, f, files); err != nil {
			return err
		}
	}
	var dirs, names []string
	var media []p115.File
	for _, file := range files {
		switch {
		case f.disc != nil:
			// 原盘里只看播放列表、视频和与 BDMV 并排的字幕，证书、菜单程序和备份都用不到。
			if file.Dir && discFolder.MatchString(file.Name) {
				dirs, names = append(dirs, file.ID), append(names, file.Name)
			} else if !file.Dir && (discFile.MatchString(file.Name) || f.dir == *f.disc && fileKind(file.Name) == "subtitle") {
				media = append(media, file)
			}
		case file.Dir:
			dirs, names = append(dirs, file.ID), append(names, file.Name)
		case fileKind(file.Name) != "":
			media = append(media, file)
		}
	}
	if _, err := tx.Exec(ctx, `
		INSERT INTO scan_folders (scan_id, group_id, dir_id, folders, disc)
		SELECT $1, $2, d.id, $5::text[] || d.name, $6 FROM unnest($3::text[], $4::text[]) AS d (id, name)
		ON CONFLICT (scan_id, dir_id) DO NOTHING`, sc.id, *f.group, dirs, names, f.folders, f.disc); err != nil {
		return err
	}
	save := saveFiles
	if f.disc != nil {
		save = f.saveDiscFiles
	}
	if err := save(ctx, tx, sc.account, *f.group, f.folders, media); err != nil {
		return err
	}
	digest, complete := summarize(files)
	if _, err := tx.Exec(ctx, `UPDATE scan_folders SET digest = $2, complete = $3 WHERE id = $1`, f.id, digest, complete); err != nil {
		return err
	}
	// 整组都看完才判断有没有传完。
	var left int
	var all string
	if err := tx.QueryRow(ctx, `
		SELECT count(*) FILTER (WHERE digest IS NULL), bool_and(complete),
			coalesce(string_agg(dir_id || ':' || digest, ',' ORDER BY dir_id), '')
		FROM scan_folders WHERE scan_id = $1 AND group_id = $2`, sc.id, *f.group).Scan(&left, &complete, &all); err != nil {
		return err
	}
	if left > 0 {
		return nil
	}
	sum := sha256.Sum256([]byte(all))
	return settle(ctx, tx, *f.group, hex.EncodeToString(sum[:]), complete)
}

// summarize 算出一批文件的摘要，用来发现变化。只有视频、字幕和原盘的播放列表没传完才需要等。
func summarize(files []p115.File) (digest string, complete bool) {
	files = slices.SortedFunc(slices.Values(files), func(a, b p115.File) int { return cmp.Compare(a.ID, b.ID) })
	h, complete := sha256.New(), true
	for _, f := range files {
		fmt.Fprintf(h, "%s %q %d %s %t\n", f.ID, f.Name, f.Size, f.SHA1, f.Complete)
		complete = complete && (f.Dir || f.Complete || fileKind(f.Name) == "" && !discFile.MatchString(f.Name))
	}
	return hex.EncodeToString(h.Sum(nil)), complete
}

// saveFiles 记下视频和字幕。
func saveFiles(ctx context.Context, tx pgx.Tx, account, group int64, folders []string, files []p115.File) error {
	if len(files) == 0 {
		return nil
	}
	var ids, parents, picks, names, sha1s, kinds []string
	var sizes, durations []int64
	var complete []bool
	for _, f := range files {
		ids, parents, picks = append(ids, f.ID), append(parents, f.ParentID), append(picks, f.PickCode)
		names, sha1s, kinds = append(names, f.Name), append(sha1s, f.SHA1), append(kinds, fileKind(f.Name))
		sizes, durations = append(sizes, f.Size), append(durations, f.Duration.Milliseconds())
		complete = append(complete, f.Complete)
	}
	if err := forgetChanged(ctx, tx, account, group, folders, files); err != nil {
		return err
	}
	if err := retryMovedBack(ctx, tx, account, group, ids); err != nil {
		return err
	}
	_, err := tx.Exec(ctx, `
		WITH saved AS (
			INSERT INTO drive_files (account_id, group_id, folders, seen_at, file_id, parent_id, pick_code, name, sha1, kind, size, duration_ms, complete)
			SELECT $1, $2, $12::text[], now(), * FROM unnest($3::text[], $4::text[], $5::text[], $6::text[], $7::text[], $8::text[], $9::bigint[], $10::bigint[], $11::boolean[])
			ON CONFLICT (account_id, file_id) DO UPDATE SET group_id = EXCLUDED.group_id, folders = EXCLUDED.folders, seen_at = EXCLUDED.seen_at,
				parent_id = EXCLUDED.parent_id, pick_code = EXCLUDED.pick_code, name = EXCLUDED.name, sha1 = EXCLUDED.sha1,
				kind = EXCLUDED.kind, size = EXCLUDED.size, duration_ms = EXCLUDED.duration_ms, complete = EXCLUDED.complete
			RETURNING id, kind)
		INSERT INTO file_steps (file_id, step) SELECT id, 'scan' FROM saved WHERE kind = 'video'
		ON CONFLICT (file_id, step) DO NOTHING`,
		account, group, ids, parents, picks, names, sha1s, kinds, sizes, durations, complete, folders)
	return err
}

// retryMovedBack 让用户从“未识别”移回来的重新识别。
func retryMovedBack(ctx context.Context, tx pgx.Tx, account, group int64, ids []string) error {
	_, err := tx.Exec(ctx, `
		DELETE FROM file_steps s USING drive_files f, pending_groups g
		WHERE s.file_id = f.id AND s.step = 'identify' AND s.status = 'failed' AND f.account_id = $1 AND f.file_id = ANY($2::text[])
			AND g.id = f.group_id AND g.id <> $3 AND g.place = 'unmatched'`, account, ids, group)
	return err
}

// settle 在看完一组之后判断它有没有传完，传完的进入识别。
func settle(ctx context.Context, tx pgx.Tx, group int64, digest string, complete bool) error {
	// 这一轮没看到的文件已经不在这一组里了。
	if _, err := tx.Exec(ctx, `
		DELETE FROM drive_files f USING pending_groups g
		WHERE g.id = $1 AND f.group_id = g.id AND f.seen_at < g.checking_at
			AND NOT EXISTS (SELECT FROM item_files WHERE file_id = f.id)`, group); err != nil {
		return err
	}
	if err := sumDiscs(ctx, tx, group); err != nil {
		return err
	}
	var settled, waiting bool
	if err := tx.QueryRow(ctx, `
		UPDATE pending_groups SET digest = $2, complete = $3,
			changed_at = CASE WHEN digest = $2 THEN changed_at ELSE now() END,
			settled_at = CASE WHEN digest = $2 AND $3 AND changed_at <= now() - make_interval(secs => $4) THEN coalesce(settled_at, now()) END
		WHERE id = $1 RETURNING settled_at IS NOT NULL, `+waitingGroup, group, digest, complete, settleAfter.Seconds()).
		Scan(&settled, &waiting); err != nil {
		return err
	}
	status, reason := "done", ""
	if waiting {
		status = "pending"
	} else if !settled {
		status, reason = "failed", reasonIncomplete
	}
	// 已经走过扫描这一步的不退回去；这一组重新传完之前，后面的步骤看 settled_at 就会跳过它。
	if _, err := tx.Exec(ctx, `
		UPDATE file_steps s SET status = $2, reason = $3, updated_at = now() FROM drive_files f
		WHERE f.id = s.file_id AND f.group_id = $1 AND s.step = 'scan' AND s.status <> 'done' AND s.status <> $2`, group, status, reason); err != nil {
		return err
	}
	if !settled {
		return nil
	}
	// 步骤被清掉一部分的，从缺的那一步接着做。
	for _, next := range []string{
		`SELECT id, 'identify' FROM drive_files WHERE group_id = $1 AND kind = 'video'`,
		`SELECT f.id, 'probe' FROM drive_files f JOIN file_steps s ON s.file_id = f.id WHERE f.group_id = $1 AND s.step = 'identify' AND s.status = 'done'`,
		`SELECT f.id, 'organize' FROM drive_files f JOIN file_steps s ON s.file_id = f.id WHERE f.group_id = $1 AND s.step = 'probe' AND s.status IN ('done', 'failed')`,
	} {
		if _, err := tx.Exec(ctx, `INSERT INTO file_steps (file_id, step) `+next+` ON CONFLICT (file_id, step) DO NOTHING`, group); err != nil {
			return err
		}
	}
	return nil
}

// cleanUnmatched 清掉已经不在“未识别”里的记录，用户在 115 上删掉或移走后，待处理里就不再出现。
func (s *Scanner) cleanUnmatched(ctx context.Context, sc *scan) error {
	var dir string
	err := s.pool.QueryRow(ctx, `
		SELECT dir_id FROM media_folders WHERE account_id = $1 AND role = 'unmatched'
			AND EXISTS (SELECT FROM pending_groups WHERE account_id = $1 AND place = 'unmatched')`, sc.account).Scan(&dir)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("查询未识别目录: %w", err)
	}
	files, err := listAll(ctx, s.drive, sc.account, dir)
	if err != nil {
		return err
	}
	ids := []string{}
	for _, f := range files {
		ids = append(ids, f.ID)
	}
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		if err := locked(ctx, tx, sc); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `
			DELETE FROM drive_files f USING pending_groups g
			WHERE g.id = f.group_id AND g.account_id = $1 AND g.place = 'unmatched' AND NOT g.drive_id = ANY($2::text[])
				AND NOT EXISTS (SELECT FROM item_files WHERE file_id = f.id)`, sc.account, ids); err != nil {
			return fmt.Errorf("清理未识别的记录: %w", err)
		}
		if _, err := tx.Exec(ctx, `
			DELETE FROM pending_groups WHERE account_id = $1 AND place = 'unmatched' AND NOT drive_id = ANY($2::text[])`, sc.account, ids); err != nil {
			return fmt.Errorf("清理未识别的记录: %w", err)
		}
		return nil
	})
}

// endPass 在一轮看完后决定是结束，还是过一会再看没传完的。
func (s *Scanner) endPass(ctx context.Context, sc *scan) (after time.Duration, again bool, err error) {
	err = pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		if err := locked(ctx, tx, sc); err != nil {
			return err
		}
		// 传完的到 settleAfter 就能确认；没传完的按已经等的时间放慢。
		var seconds *float64
		if err := tx.QueryRow(ctx, `
			SELECT min(CASE WHEN complete THEN greatest($2 - age, 0) ELSE least(greatest(age / 2, $2), $3) END)::float8
			FROM (SELECT complete, extract(epoch FROM now() - changed_at)::float8 AS age FROM pending_groups
				WHERE account_id = $1 AND place = 'pending' AND `+waitingGroup+`) g`,
			sc.account, settleAfter.Seconds(), maxRecheck.Seconds()).Scan(&seconds); err != nil {
			return fmt.Errorf("结束一轮扫描: %w", err)
		}
		if again = seconds != nil; again {
			// 多留一秒，免得差一点没到。
			after = time.Duration(*seconds*float64(time.Second)) + time.Second
		}
		if _, err := tx.Exec(ctx, `
			UPDATE scans SET status = CASE WHEN $2 THEN 'waiting' ELSE 'done' END,
				next_at = CASE WHEN $2 THEN now() + make_interval(secs => $3) END,
				finished_at = CASE WHEN NOT $2 THEN now() END
			WHERE id = $1`, sc.id, again, after.Seconds()); err != nil {
			return fmt.Errorf("结束一轮扫描: %w", err)
		}
		return nil
	})
	if err != nil {
		return 0, false, err
	}
	return after, again, nil
}
