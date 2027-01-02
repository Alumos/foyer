package library

import (
	"context"
	"regexp"
	"slices"
	"strings"

	"github.com/jackc/pgx/v5"

	p115 "github.com/Alumos/foyer/p115client-go"
)

// 含 BDMV 的文件夹是一套原盘，整体算一个版本，在 drive_files 里只占一行。里面的文件记在 disc_files，只用来找正片。

const discRoot = "BDMV"

var (
	discFolder = regexp.MustCompile(`(?i)^(?:BDMV|PLAYLIST|STREAM)$`)
	discFile   = regexp.MustCompile(`(?i)^\d{5}\.(?:mpls|m2ts)$`)
)

// saveDisc 判断 f 是不是一套原盘，是就记下来，并让后面只看原盘里用得到的目录。
func saveDisc(ctx context.Context, tx pgx.Tx, account int64, f *scanFolder, files []p115.File) error {
	var name string
	if err := tx.QueryRow(ctx, `SELECT name FROM pending_groups WHERE id = $1`, *f.group).Scan(&name); err != nil {
		return err
	}
	parents := []string{}
	if n := len(f.folders); n > 0 {
		name, parents = f.folders[n-1], f.folders[:n-1]
	}
	// 用户直接把 BDMV 放进来时，它自己就是原盘。
	if !strings.EqualFold(name, discRoot) && !slices.ContainsFunc(files, func(f p115.File) bool { return f.Dir && strings.EqualFold(f.Name, discRoot) }) {
		return nil
	}
	f.disc = &f.dir
	if err := retryMovedBack(ctx, tx, account, *f.group, []string{f.dir}); err != nil {
		return err
	}
	// 内容有没有变，要等整组看完由 sumDiscs 判断。
	if err := forgetChanged(ctx, tx, account, *f.group, parents, []p115.File{{ID: f.dir, Name: name}}); err != nil {
		return err
	}
	_, err := tx.Exec(ctx, `
		WITH saved AS (
			INSERT INTO drive_files (account_id, group_id, folders, seen_at, file_id, pick_code, name, size, sha1, disc)
			VALUES ($1, $2, $3, now(), $4, '', $5, 0, '', true)
			ON CONFLICT (account_id, file_id) DO UPDATE SET group_id = EXCLUDED.group_id, folders = EXCLUDED.folders, seen_at = EXCLUDED.seen_at, name = EXCLUDED.name
			RETURNING id)
		INSERT INTO file_steps (file_id, step) SELECT id, 'scan' FROM saved ON CONFLICT (file_id, step) DO NOTHING`,
		account, *f.group, parents, f.dir, name)
	return err
}

func (f *scanFolder) saveDiscFiles(ctx context.Context, tx pgx.Tx, account, group int64, folders []string, files []p115.File) error {
	var ids, picks, names, sha1s []string
	var sizes []int64
	var subtitles []p115.File
	for _, file := range files {
		if fileKind(file.Name) == "subtitle" {
			subtitles = append(subtitles, file)
			continue
		}
		ids, picks, names = append(ids, file.ID), append(picks, file.PickCode), append(names, strings.ToLower(file.Name))
		sha1s, sizes = append(sha1s, file.SHA1), append(sizes, file.Size)
	}
	_, err := tx.Exec(ctx, `
		INSERT INTO disc_files (disc_id, file_id, pick_code, name, sha1, size)
		SELECT d.id, n.* FROM drive_files d, unnest($3::text[], $4::text[], $5::text[], $6::text[], $7::bigint[]) AS n
		WHERE d.account_id = $1 AND d.file_id = $2
		ON CONFLICT (disc_id, file_id) DO UPDATE SET pick_code = EXCLUDED.pick_code, name = EXCLUDED.name, sha1 = EXCLUDED.sha1,
			size = EXCLUDED.size, seen_at = now()`, account, *f.disc, ids, picks, names, sha1s, sizes)
	if err != nil {
		return err
	}
	return saveFiles(ctx, tx, account, group, folders, subtitles)
}

// sumDiscs 在看完一组后，由里面的文件算出每套原盘的 SHA1 和大小。内容换过的，步骤从头来，手动匹配的作品保留。
func sumDiscs(ctx context.Context, tx pgx.Tx, group int64) error {
	if _, err := tx.Exec(ctx, `
		DELETE FROM disc_files d USING drive_files f, pending_groups g
		WHERE f.id = d.disc_id AND g.id = f.group_id AND g.id = $1 AND d.seen_at < g.checking_at`, group); err != nil {
		return err
	}
	_, err := tx.Exec(ctx, `
		WITH sums AS (
			SELECT f.id, f.sha1 AS old, coalesce(sum(d.size) FILTER (WHERE d.name LIKE '%.m2ts'), 0) AS size,
				encode(sha256(convert_to(coalesce(string_agg(d.name || ' ' || d.sha1, ',' ORDER BY d.name, d.file_id), ''), 'UTF8')), 'hex') AS sha1
			FROM drive_files f LEFT JOIN disc_files d ON d.disc_id = f.id WHERE f.group_id = $1 AND f.disc GROUP BY f.id),
		stale AS (DELETE FROM file_steps s USING sums WHERE s.file_id = sums.id AND sums.old <> '' AND sums.old <> sums.sha1
			AND s.step <> 'scan' AND NOT (s.step = 'identify' AND s.status = 'done'
				AND EXISTS (SELECT FROM file_matches m WHERE m.file_id = s.file_id AND m.source = 'manual')))
		UPDATE drive_files f SET sha1 = sums.sha1, size = sums.size FROM sums WHERE f.id = sums.id`, group)
	return err
}
