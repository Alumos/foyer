package library

import (
	"context"
	"slices"

	"github.com/jackc/pgx/v5"

	p115 "github.com/Alumos/foyer/p115client-go"
)

// 扫描发现文件变了以后，决定哪些步骤要重做：
//   - 名称或所在的文件夹改了，重新识别。内容没变的不会重新探测，结果按 SHA1 沿用。
//   - 内容换了，从头来。
//   - 手动匹配的作品始终保留，只有用户在新名称里写了别的 TMDb 编号，才按编号重新识别。
//   - 从媒体库移回待整理的，重新整理。

// fullPath 是识别用的完整路径，从第一层文件夹到文件名。散放的文件没有文件夹。
func fullPath(group string, dir bool, folders []string, name string) []string {
	var path []string
	if dir {
		path = append(path, group)
	}
	return append(append(path, folders...), name)
}

func pathTMDbID(path []string) int {
	last := len(path) - 1
	return Parse(path[:last], path[last]).TMDbID
}

// writtenID 返回新名称里新写上的 TMDb 编号，没有写或和原来一样时为 0。
func writtenID(old, path []string) int {
	if id := pathTMDbID(path); id != pathTMDbID(old) {
		return id
	}
	return 0
}

// forgetChanged 比较同一个文件夹里的文件和上次的记录，清掉要重做的步骤。SHA1 为空的不比较内容。
func forgetChanged(ctx context.Context, tx pgx.Tx, account, group int64, folders []string, files []p115.File) error {
	var groupName string
	var dir bool
	if err := tx.QueryRow(ctx, `SELECT name, dir FROM pending_groups WHERE id = $1`, group).Scan(&groupName, &dir); err != nil {
		return err
	}
	now := map[string]p115.File{}
	ids := make([]string, 0, len(files))
	for _, f := range files {
		now[f.ID] = f
		ids = append(ids, f.ID)
	}
	rows, err := tx.Query(ctx, `
		SELECT f.id, f.file_id, f.name, f.folders, f.sha1, coalesce(g.name, ''), coalesce(g.dir, false), coalesce(g.place, ''), coalesce(w.tmdb_id, 0)
		FROM drive_files f LEFT JOIN pending_groups g ON g.id = f.group_id
		LEFT JOIN file_steps s ON s.file_id = f.id AND s.step = 'identify' AND s.status = 'done'
		LEFT JOIN file_matches m ON m.file_id = s.file_id AND m.source = 'manual' LEFT JOIN works w ON w.id = m.work_id
		WHERE f.account_id = $1 AND f.file_id = ANY($2)`, account, ids)
	if err != nil {
		return err
	}
	type known struct {
		ID           int64
		DriveID      string
		Name         string
		Folders      []string
		SHA1         string
		Group        string
		Dir          bool
		Place        string
		ManualTMDbID int // 手动匹配的作品，不是手动匹配时为 0
	}
	before, err := pgx.CollectRows(rows, pgx.RowToStructByPos[known])
	if err != nil {
		return err
	}
	var again, probe, organize []int64
	for _, k := range before {
		f := now[k.DriveID]
		old, path := fullPath(k.Group, k.Dir, k.Folders, k.Name), fullPath(groupName, dir, folders, f.Name)
		replaced := f.SHA1 != "" && f.SHA1 != k.SHA1
		moved := k.Place != "" && !slices.Equal(old, path)
		if k.ManualTMDbID != 0 {
			id := writtenID(old, path)
			moved = moved && id != 0 && id != k.ManualTMDbID
		}
		switch {
		case moved, replaced && k.ManualTMDbID == 0:
			again = append(again, k.ID)
		case replaced:
			probe = append(probe, k.ID)
		case k.Place == "library":
			organize = append(organize, k.ID)
		}
	}
	return forgetSteps(ctx, tx, again, probe, organize)
}

// forgetSteps 清掉步骤：again 从头来，probe 保留识别结果，organize 只重新整理。
func forgetSteps(ctx context.Context, tx pgx.Tx, again, probe, organize []int64) error {
	_, err := tx.Exec(ctx, `
		DELETE FROM file_steps WHERE file_id = ANY($1::bigint[]) OR file_id = ANY($2::bigint[]) AND step NOT IN ('scan', 'identify')
			OR file_id = ANY($3::bigint[]) AND step NOT IN ('scan', 'identify', 'probe')`, again, probe, organize)
	return err
}

// forgetRenamedGroups 在第一层文件夹改名时，让里面的文件重新识别。要在更新组名之前调用。
func forgetRenamedGroups(ctx context.Context, tx pgx.Tx, account int64, ids, names []string) error {
	rows, err := tx.Query(ctx, `
		SELECT f.id, f.name, f.folders, g.name, n.name, coalesce(w.tmdb_id, 0)
		FROM unnest($2::text[], $3::text[]) AS n (drive_id, name) JOIN pending_groups g ON g.drive_id = n.drive_id AND g.account_id = $1
		JOIN drive_files f ON f.group_id = g.id
		LEFT JOIN file_steps s ON s.file_id = f.id AND s.step = 'identify' AND s.status = 'done'
		LEFT JOIN file_matches m ON m.file_id = s.file_id AND m.source = 'manual' LEFT JOIN works w ON w.id = m.work_id
		WHERE g.dir AND g.name <> n.name`, account, ids, names)
	if err != nil {
		return err
	}
	type member struct {
		ID           int64
		Name         string
		Folders      []string
		Old, New     string
		ManualTMDbID int
	}
	members, err := pgx.CollectRows(rows, pgx.RowToStructByPos[member])
	if err != nil {
		return err
	}
	var again []int64
	for _, m := range members {
		if m.ManualTMDbID != 0 {
			id := writtenID(fullPath(m.Old, true, m.Folders, m.Name), fullPath(m.New, true, m.Folders, m.Name))
			if id == 0 || id == m.ManualTMDbID {
				continue
			}
		}
		again = append(again, m.ID)
	}
	return forgetSteps(ctx, tx, again, nil, nil)
}
