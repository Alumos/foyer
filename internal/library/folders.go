package library

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/jackc/pgx/v5"

	p115 "github.com/Alumos/foyer/p115client-go"
)

// 网盘里的三个目录，规则见 docs/architecture.md 第 10 节。
const (
	RolePending   = "pending"
	RoleLibrary   = "library"
	RoleUnmatched = "unmatched"
)

var defaultFolders = []struct{ role, name string }{
	{RolePending, "Foyer 待整理"}, {RoleLibrary, "Foyer 媒体库"}, {RoleUnmatched, "Foyer 未识别"},
}

var (
	ErrFolderConflict = errors.New("三个目录不能相同、互相包含，也不能是根目录")
	ErrFolderMissing  = errors.New("选定的目录不在了")
)

// Folder 是一个账号的媒体目录。
type Folder struct {
	AccountID int64  `json:"accountId"`
	Role      string `json:"role"`
	DirID     string `json:"dirId"`
	Path      string `json:"path"`
	Custom    bool   `json:"custom"`
}

// Drive 是扫描、识别和探测用到的网盘操作，由 *drive.Service 实现。
type Drive interface {
	List(ctx context.Context, account int64, dir string, offset, limit int) (p115.Page, error)
	BackgroundList(ctx context.Context, account int64, dir string, offset, limit int) (p115.Page, error)
	Mkdir(ctx context.Context, account int64, parent, name string) (string, error)
	BackgroundMkdir(ctx context.Context, account int64, parent, name string) (string, error)
	BackgroundMove(ctx context.Context, account int64, fileIDs []string, parent string) error
	BackgroundRename(ctx context.Context, account int64, names map[string]string) error
	BackgroundDelete(ctx context.Context, account int64, fileIDs []string) error
	BackgroundLinks(ctx context.Context, account int64, pickCodes []string, userAgent string) (map[string]p115.Link, error)
}

type listFunc func(ctx context.Context, account int64, dir string, offset, limit int) (p115.Page, error)

// Folders 返回所有已启用账号的目录。
func (s *Scanner) Folders(ctx context.Context) ([]Folder, error) {
	return s.folders(ctx, `true`)
}

func (s *Scanner) folders(ctx context.Context, where string, args ...any) ([]Folder, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT account_id, role, dir_id, path, custom FROM media_folders WHERE `+where+`
		ORDER BY account_id, array_position(ARRAY['pending', 'library', 'unmatched'], role)`, args...)
	if err != nil {
		return nil, fmt.Errorf("查询媒体目录: %w", err)
	}
	folders, err := pgx.CollectRows(rows, pgx.RowToStructByPos[Folder])
	if err != nil {
		return nil, fmt.Errorf("查询媒体目录: %w", err)
	}
	return folders, nil
}

// Enable 让账号用作存储：在网盘根目录找默认名的三个目录，没有就新建。已经设过的不动。
func (s *Scanner) Enable(ctx context.Context, account int64) error {
	have, err := s.folders(ctx, `account_id = $1`, account)
	if err != nil {
		return err
	}
	for _, d := range defaultFolders {
		if slices.ContainsFunc(have, func(f Folder) bool { return f.Role == d.role }) {
			continue
		}
		dir, err := s.findOrCreate(ctx, s.drive.List, account, d.name)
		if err != nil {
			return err
		}
		if _, err := s.pool.Exec(ctx, `
			INSERT INTO media_folders (account_id, role, dir_id, path) VALUES ($1, $2, $3, $4)
			ON CONFLICT (account_id, role) DO NOTHING`, account, d.role, dir, d.name); err != nil {
			return fmt.Errorf("保存媒体目录: %w", err)
		}
	}
	return nil
}

func (s *Scanner) findOrCreate(ctx context.Context, list listFunc, account int64, name string) (string, error) {
	find := func() (string, error) {
		for offset := 0; ; {
			page, err := list(ctx, account, p115.RootID, offset, p115.MaxPageSize)
			if err != nil {
				return "", err
			}
			for _, f := range page.Files {
				if f.Dir && f.Name == name {
					return f.ID, nil
				}
			}
			offset += len(page.Files)
			// 目录排在前面，看到文件就不用再往后翻。
			if n := len(page.Files); n == 0 || offset >= page.Total || !page.Files[n-1].Dir {
				return "", nil
			}
		}
	}
	dir, err := find()
	if err != nil || dir != "" {
		return dir, err
	}
	dir, err = s.drive.Mkdir(ctx, account, p115.RootID, name)
	if errors.Is(err, p115.ErrExists) || err == nil && dir == "" {
		// 刚好被别处建好，或者 115 没有返回编号，再找一次。
		if dir, err = find(); err == nil && dir == "" {
			err = fmt.Errorf("新建“%s”后没有找到它", name)
		}
	}
	return dir, err
}

// SetFolder 更换一个目录。dir 为空时改回默认位置。
func (s *Scanner) SetFolder(ctx context.Context, account int64, role, dir string) error {
	folders, err := s.folders(ctx, `account_id = $1`, account)
	if err != nil {
		return err
	}
	i := slices.IndexFunc(folders, func(f Folder) bool { return f.Role == role })
	if i < 0 {
		return ErrNotFound
	}
	folder := &folders[i]
	folder.Custom = dir != ""
	if dir == "" {
		name := defaultFolders[slices.IndexFunc(defaultFolders, func(d struct{ role, name string }) bool { return d.role == role })].name
		if dir, err = s.findOrCreate(ctx, s.drive.List, account, name); err != nil {
			return err
		}
	}
	folder.DirID = dir
	paths := make([][]p115.Folder, len(folders))
	for j, f := range folders {
		page, err := s.drive.List(ctx, account, f.DirID, 0, 1)
		if j != i && errors.Is(err, p115.ErrNotFound) {
			continue // 另一个目录不在了，不妨碍改这一个。
		}
		if err != nil {
			return err
		}
		paths[j] = page.Path
	}
	if conflicts(folders, paths) {
		return ErrFolderConflict
	}
	folder.Path = pathText(paths[i])

	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		if err := lockAccount(ctx, tx, account); err != nil {
			return err
		}
		var active, moving bool
		if err := tx.QueryRow(ctx, `
			SELECT EXISTS (SELECT FROM scans WHERE account_id = $1 AND `+activeScan+`), `+movingFiles+` FROM drive_accounts a WHERE id = $1`, account).Scan(&active, &moving); err != nil {
			return fmt.Errorf("查询扫描: %w", err)
		}
		if moving {
			return ErrMoving
		}
		if active {
			return ErrScanActive
		}
		if _, err := tx.Exec(ctx, `UPDATE media_folders SET dir_id = $3, path = $4, custom = $5 WHERE account_id = $1 AND role = $2`,
			account, role, folder.DirID, folder.Path, folder.Custom); err != nil {
			return fmt.Errorf("保存媒体目录: %w", err)
		}
		// 分类和影片文件夹还记着旧的媒体库，以后在新的里面重新找或新建。
		if role == RoleLibrary {
			if _, err := tx.Exec(ctx, `DELETE FROM library_dirs WHERE account_id = $1`, account); err != nil {
				return fmt.Errorf("更新媒体库文件夹: %w", err)
			}
		}
		// 停在一半的扫描还记着旧目录，继续时要从头看。
		if _, err := tx.Exec(ctx, `UPDATE scans SET pass = 0 WHERE account_id = $1 AND status = 'stopped'`, account); err != nil {
			return fmt.Errorf("重置扫描: %w", err)
		}
		if _, err := tx.Exec(ctx, `DELETE FROM scan_folders USING scans WHERE scans.id = scan_id AND account_id = $1`, account); err != nil {
			return fmt.Errorf("重置扫描: %w", err)
		}
		return nil
	})
}

// checkFolders 在全量扫描前核对三个目录：默认位置的不见了就重建，用户自己选的报错。返回待整理的目录编号。
func (s *Scanner) checkFolders(ctx context.Context, account int64) (pending string, err error) {
	folders, err := s.folders(ctx, `account_id = $1`, account)
	if err != nil {
		return "", err
	}
	paths := make([][]p115.Folder, len(folders))
	for i := range folders {
		f := &folders[i]
		page, err := s.drive.BackgroundList(ctx, account, f.DirID, 0, 1)
		if errors.Is(err, p115.ErrNotFound) {
			if f.Custom {
				return "", ErrFolderMissing
			}
			for _, d := range defaultFolders {
				if d.role == f.Role {
					if f.DirID, err = s.findOrCreate(ctx, s.drive.BackgroundList, account, d.name); err != nil {
						return "", err
					}
				}
			}
			page, err = s.drive.BackgroundList(ctx, account, f.DirID, 0, 1)
		}
		if err != nil {
			return "", err
		}
		paths[i], f.Path = page.Path, pathText(page.Path)
		if f.Role == RolePending {
			pending = f.DirID
		}
	}
	if pending == "" {
		return "", ErrFolderMissing
	}
	// 目录可能在 115 上被移动过。待整理里如果包着媒体库，会把整理好的影片又扫一遍。
	if conflicts(folders, paths) {
		return "", ErrFolderConflict
	}
	for _, f := range folders {
		if _, err := s.pool.Exec(ctx, `UPDATE media_folders SET dir_id = $3, path = $4 WHERE account_id = $1 AND role = $2`,
			account, f.Role, f.DirID, f.Path); err != nil {
			return "", fmt.Errorf("保存媒体目录: %w", err)
		}
	}
	return pending, nil
}

// conflicts 检查有没有根目录、相同的目录或互相包含的目录。paths 从根目录到目录自己。
func conflicts(folders []Folder, paths [][]p115.Folder) bool {
	for i, f := range folders {
		if f.DirID == p115.RootID {
			return true
		}
		for j := range folders {
			if i != j && (f.DirID == folders[j].DirID ||
				slices.ContainsFunc(paths[j], func(p p115.Folder) bool { return p.ID == f.DirID })) {
				return true
			}
		}
	}
	return false
}

func pathText(path []p115.Folder) string {
	var names []string
	for _, p := range path {
		if p.ID != p115.RootID {
			names = append(names, p.Name)
		}
	}
	return strings.Join(names, "/")
}
