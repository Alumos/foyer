package library

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Alumos/foyer/internal/ai"
	"github.com/Alumos/foyer/internal/tmdb"
)

// 识别没有通过或暂时做不了的原因，显示在任务和待处理里。
const (
	reasonNotFound  = "not_found"
	reasonAmbiguous = "ambiguous"
	reasonEpisode   = "episode"
	reasonLowScore  = "low_score"
	reasonExtra     = "extra" // 整组都是花絮，没有正片
	reasonTMDbKey   = "tmdb_key"
	reasonTMDbDown  = "tmdb_down"
	reasonAIDown    = "ai_down"
)

// 一次最多给 AI 看这么多个文件名。
const maxAIFiles = 100

// Metadata 是识别用到的 TMDb 操作，由 *tmdb.Client 实现。
type Metadata interface {
	Search(ctx context.Context, kind, query string, year int) ([]tmdb.Work, error)
	Work(ctx context.Context, kind string, id int) (tmdb.Work, error)
	Episodes(ctx context.Context, id, season int) ([]tmdb.Episode, error)
}

// Assistant 是可选的 AI 识别，没有配置时返回 ai.ErrNotConfigured。
type Assistant interface {
	Identify(ctx context.Context, paths []string) (ai.Answer, error)
}

// Identifier 认出待整理里传完的视频是哪部作品，认不出的移到“未识别”。
type Identifier struct {
	pool  *pgxpool.Pool
	drive Drive
	meta  Metadata
	ai    Assistant
	log   *slog.Logger
	// ReadOnly 为 true 时只识别，不移动网盘里的文件。
	ReadOnly bool
}

func NewIdentifier(pool *pgxpool.Pool, drive Drive, meta Metadata, ai Assistant, log *slog.Logger) *Identifier {
	return &Identifier{pool: pool, drive: drive, meta: meta, ai: ai, log: log}
}

// video 是正在识别的一个视频。
type video struct {
	id       int64
	name     string
	path     string
	attempts int
	parsed   Parsed
	result
}

type result struct {
	status     string
	reason     string
	work       *tmdb.Work
	source     string
	score      int
	season     int
	episode    int
	episodeEnd int
	candidates []scored
}

// lookup 是要一起查的一批视频，它们的片名相同。
type lookup struct {
	kind    string
	guesses []Guess
	videos  []*video
}

// Work 处理一小段时间，由后台任务定时叫醒。
func (i *Identifier) Work(ctx context.Context) error {
	for deadline := time.Now().Add(workFor); time.Now().Before(deadline); {
		var group int64
		err := i.pool.QueryRow(ctx, `
			SELECT f.group_id FROM file_steps s JOIN drive_files f ON f.id = s.file_id JOIN pending_groups g ON g.id = f.group_id
			WHERE s.step = 'identify' AND s.status = 'pending' AND (s.next_at IS NULL OR s.next_at <= now())
				AND g.settled_at IS NOT NULL ORDER BY g.id LIMIT 1`).Scan(&group)
		if errors.Is(err, pgx.ErrNoRows) {
			break
		}
		if err != nil {
			return fmt.Errorf("查询待识别的文件: %w", err)
		}
		if stop, err := i.identify(ctx, group); err != nil || stop {
			return err
		}
	}
	if i.ReadOnly || ctx.Err() != nil {
		return ctx.Err()
	}
	return i.moveUnmatched(ctx)
}

// Preview 是只认一个名称的结果。
type Preview struct {
	Status, Reason string
	Score          int
	Best           *tmdb.Work
	Candidates     []tmdb.Work // 没有采用时，按得分排列
	Category       string
}

// Preview 只认一个名称，不写数据库，供核对规则的工具使用。
func (i *Identifier) Preview(ctx context.Context, folders []string, name string) (Preview, error) {
	v := &video{name: name, path: strings.Join(append(slices.Clone(folders), name), "/"), parsed: Parse(folders, name)}
	if err := i.resolve(ctx, []*video{v}); err != nil {
		return Preview{}, err
	}
	p := Preview{Status: v.status, Reason: v.reason, Score: v.score, Best: v.work}
	for _, c := range v.candidates {
		p.Candidates = append(p.Candidates, c.work)
	}
	if v.work != nil {
		p.Category = Classify(traits(*v.work), nil)
	}
	return p, nil
}

// Retry 让等待重试的立即再试，改了设置后调用。
func (i *Identifier) Retry(ctx context.Context) error {
	if _, err := i.pool.Exec(ctx, `
		UPDATE file_steps SET next_at = NULL, attempts = 0, reason = '' WHERE step = 'identify' AND status = 'pending'`); err != nil {
		return fmt.Errorf("重试识别: %w", err)
	}
	return nil
}

// identify 识别一组。stop 为 true 时 TMDb 用不了，别的组也不用试了。
func (i *Identifier) identify(ctx context.Context, group int64) (stop bool, err error) {
	videos, err := i.load(ctx, group)
	if err != nil {
		return false, err
	}
	err = i.resolve(ctx, videos)
	if err == nil {
		err = i.strandedExtras(ctx, group, videos)
	}
	switch {
	case err == nil:
		return false, i.save(ctx, videos)
	case ctx.Err() != nil:
		return true, nil // 服务正在停止，下次接着做。
	case errors.Is(err, tmdb.ErrNoKey):
		return true, i.postpone(ctx, 0, reasonTMDbKey)
	case errors.Is(err, tmdb.ErrUnauthorized):
		i.log.Warn("TMDb 密钥无效，暂停识别")
		return true, i.postpone(ctx, 0, reasonTMDbKey)
	case errors.Is(err, tmdb.ErrUnavailable):
		i.log.Warn("TMDb 用不了，稍后重试识别", "error", err)
		return true, i.postpone(ctx, 0, reasonTMDbDown)
	case errors.Is(err, errAIDown):
		return false, i.postpone(ctx, group, reasonAIDown)
	}
	return false, err
}

// strandedExtras 处理没有正片的花絮。有正片时花絮跟着正片整理；没有正片就没有归宿，不能一直留在待整理里，算作失败。
func (i *Identifier) strandedExtras(ctx context.Context, group int64, videos []*video) error {
	if slices.ContainsFunc(videos, func(v *video) bool { return v.status != "skipped" }) {
		return nil
	}
	var features bool
	if err := i.pool.QueryRow(ctx, `
		SELECT EXISTS (SELECT FROM drive_files f JOIN file_steps s ON s.file_id = f.id
			WHERE f.group_id = $1 AND s.step = 'identify' AND s.status IN ('done', 'failed'))`, group).Scan(&features); err != nil {
		return fmt.Errorf("查询正片: %w", err)
	}
	if !features {
		for _, v := range videos {
			v.status, v.reason = "failed", reasonExtra
		}
	}
	return nil
}

// postpone 把等待中的识别往后推，越试越慢。group 为 0 时是全部。
func (i *Identifier) postpone(ctx context.Context, group int64, reason string) error {
	if _, err := i.pool.Exec(ctx, `
		UPDATE file_steps s SET attempts = attempts + 1, reason = $2, updated_at = now(),
			next_at = now() + least(interval '1 minute' * power(2, least(attempts, 10)), interval '1 hour')
		FROM drive_files f
		WHERE f.id = s.file_id AND s.step = 'identify' AND s.status = 'pending' AND ($1 = 0 OR f.group_id = $1)
			AND (s.next_at IS NULL OR s.next_at <= now())`, group, reason); err != nil {
		return fmt.Errorf("推迟识别: %w", err)
	}
	return nil
}

func (i *Identifier) load(ctx context.Context, group int64) ([]*video, error) {
	rows, err := i.pool.Query(ctx, `
		SELECT f.id, f.name, CASE WHEN f.file_id = g.drive_id THEN '{}' WHEN g.dir THEN g.name || f.folders ELSE f.folders END, f.disc, s.attempts
		FROM drive_files f JOIN pending_groups g ON g.id = f.group_id JOIN file_steps s ON s.file_id = f.id
		WHERE g.id = $1 AND s.step = 'identify' AND s.status = 'pending' ORDER BY f.folders, f.name, f.id`, group)
	if err != nil {
		return nil, fmt.Errorf("读取待识别的文件: %w", err)
	}
	videos, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (*video, error) {
		v := &video{}
		var folders []string
		var disc bool
		if err := row.Scan(&v.id, &v.name, &folders, &disc, &v.attempts); err != nil {
			return nil, err
		}
		v.path = strings.Join(append(slices.Clone(folders), v.name), "/")
		if disc {
			// 一套原盘是文件夹，片名在文件夹上。
			v.parsed = Parse(append(folders, v.name), "")
		} else {
			v.parsed = Parse(folders, v.name)
		}
		v.season, v.episode, v.episodeEnd = v.parsed.Season, v.parsed.Episode, v.parsed.EpisodeEnd
		return v, nil
	})
	if err != nil {
		return nil, fmt.Errorf("读取待识别的文件: %w", err)
	}
	return videos, nil
}

// resolve 填好每个视频的结果。返回错误时一个都不保存，整组稍后重来。
func (i *Identifier) resolve(ctx context.Context, videos []*video) error {
	var order []string
	lookups := map[string]*lookup{}
	for _, v := range videos {
		p := v.parsed
		if p.Extra {
			v.status = "skipped"
			continue
		}
		if p.TMDbID != 0 {
			if done, err := i.byID(ctx, v); err != nil {
				return err
			} else if done {
				continue
			}
		}
		kind := KindMovie
		if p.Series {
			kind = KindSeries
		}
		key := kind + "\x00" + plain(p.label())
		l := lookups[key]
		if l == nil {
			l = &lookup{kind: kind, guesses: p.Guesses}
			lookups[key] = l
			order = append(order, key)
		}
		l.videos = append(l.videos, v)
	}
	for _, key := range order {
		if err := i.byName(ctx, lookups[key]); err != nil {
			return err
		}
	}
	return nil
}

// byID 采用名称里写明的编号。没写季集时先当电影查，片名对不上再看是不是剧集。返回 false 表示编号查不到。
func (i *Identifier) byID(ctx context.Context, v *video) (bool, error) {
	kinds := []string{KindMovie, KindSeries}
	if v.parsed.Series {
		kinds = []string{KindSeries}
		if v.parsed.AsMovie != nil {
			kinds = append(kinds, KindMovie)
		}
	}
	var found []tmdb.Work
	for _, kind := range kinds {
		w, err := i.meta.Work(ctx, kind, v.parsed.TMDbID)
		if errors.Is(err, tmdb.ErrNotFound) {
			continue
		}
		if err != nil {
			return false, err
		}
		found = append(found, w)
		if slices.ContainsFunc(v.parsed.Guesses, func(g Guess) bool { return scoreTitle(g.Titles, w) > 0 }) {
			found = []tmdb.Work{w}
			break
		}
	}
	if len(found) == 0 {
		return false, nil
	}
	return true, i.settle(ctx, v, scored{found[0], titlePoints, yearPoints}, "id", false)
}

// settle 在定下作品后核对季集，得出这个视频的结果。
func (i *Identifier) settle(ctx context.Context, v *video, best scored, source string, rivals bool) error {
	score, found := best.base(), true
	if best.work.Kind == KindSeries {
		season, episode, end, ok, err := i.locate(ctx, best.work, v.parsed)
		if err != nil {
			return err
		}
		if found = ok; ok {
			v.season, v.episode, v.episodeEnd = season, episode, end
		}
	}
	if found {
		score += partPoints
	}
	if rivals {
		score -= ambiguous
	}
	if score > v.score {
		v.score = score
	}
	switch {
	case score >= adoptScore && found:
		v.status, v.reason, v.work, v.source, v.score = "done", "", &best.work, source, score
	case rivals:
		v.status, v.reason = "failed", reasonAmbiguous
	case !found && score+partPoints >= adoptScore:
		v.status, v.reason = "failed", reasonEpisode
	default:
		v.status, v.reason = "failed", reasonLowScore
	}
	if v.status == "failed" && len(v.candidates) == 0 {
		v.candidates = []scored{best}
	}
	return nil
}

// byName 先按规则查，不够可信的再请 AI 认一次。
func (i *Identifier) byName(ctx context.Context, l *lookup) error {
	if err := i.try(ctx, l, l.guesses, "rule", false); err != nil {
		return err
	}
	// 数字可能是片名的一部分，例如“片名 10”是第 10 部。
	var rest []*video
	for _, v := range l.videos {
		if v.status != "done" && v.parsed.AsMovie != nil {
			single := &lookup{kind: KindMovie, guesses: []Guess{*v.parsed.AsMovie}, videos: []*video{{parsed: v.parsed}}}
			if err := i.try(ctx, single, single.guesses, "rule", false); err != nil {
				return err
			}
			if r := single.videos[0].result; r.status == "done" || len(r.candidates) > 0 && r.candidates[0].title == titlePoints {
				r.season, r.episode, r.episodeEnd = -1, -1, 0
				v.result = r
				v.parsed.Guesses, v.parsed.Series = single.guesses, false
				if r.status != "done" {
					if err := i.askAI(ctx, &lookup{kind: KindMovie, guesses: single.guesses, videos: []*video{v}}); err != nil {
						return err
					}
				}
				continue
			}
		}
		if v.status != "done" {
			rest = append(rest, v)
		}
	}
	if len(rest) == 0 {
		return nil
	}
	return i.askAI(ctx, &lookup{kind: l.kind, guesses: l.guesses, videos: rest})
}

// try 逐个片名去查，直到有视频被采用。
func (i *Identifier) try(ctx context.Context, l *lookup, guesses []Guess, source string, yearGuessed bool) error {
	for _, v := range l.videos {
		if v.status == "" {
			v.status, v.reason = "failed", reasonNotFound
		}
	}
	for _, guess := range guesses {
		ranked, rivals, err := i.search(ctx, l.kind, guess, yearGuessed)
		if err != nil {
			return err
		}
		if len(ranked) == 0 {
			continue
		}
		if ranked[0].title == 0 {
			// 名称都不像，只留给人工匹配挑选。
			for _, v := range l.videos {
				if len(v.candidates) == 0 {
					v.candidates = ranked
				}
			}
			continue
		}
		adopted := false
		for _, v := range l.videos {
			if v.status == "done" {
				continue
			}
			if len(v.candidates) == 0 || ranked[0].base() > v.candidates[0].base() {
				v.candidates = ranked
			}
			if err := i.settle(ctx, v, ranked[0], source, rivals); err != nil {
				return err
			}
			adopted = adopted || v.status == "done"
		}
		if adopted {
			return nil
		}
	}
	return nil
}

// search 搜出候选，再取资料核对别名和各季年份后打分。
func (i *Identifier) search(ctx context.Context, kind string, guess Guess, yearGuessed bool) ([]scored, bool, error) {
	var found []tmdb.Work
	add := func(query string, year int) error {
		works, err := i.meta.Search(ctx, kind, query, year)
		for _, w := range works {
			if !slices.ContainsFunc(found, func(have tmdb.Work) bool { return have.ID == w.ID }) {
				found = append(found, w)
			}
		}
		return err
	}
	for _, title := range guess.Titles[:min(len(guess.Titles), 3)] {
		if err := add(title, 0); err != nil {
			return nil, false, err
		}
		// 同名的太多时，要找的那部可能排在第一页之外。
		if guess.Year > 0 && !slices.ContainsFunc(found, func(w tmdb.Work) bool { return abs(w.Year-guess.Year) <= 1 }) {
			if err := add(title, guess.Year); err != nil {
				return nil, false, err
			}
		}
		if ranked, _ := rank(guess, found, false); len(ranked) > 0 && ranked[0].base() == titlePoints+yearPoints {
			break
		}
	}
	// 搜索结果只有两个名称，片名对不上的可能是别名，所以这里只按年份排除。
	type preview struct {
		work  tmdb.Work
		score int
	}
	var previews []preview
	for _, w := range found {
		// 年份是 AI 补的时候，不能因为年份不符就当作没有同名的。
		if year, ok := scoreYear(guess.Year, w); ok || yearGuessed {
			previews = append(previews, preview{w, scoreTitle(guess.Titles, w) + year})
		}
	}
	slices.SortStableFunc(previews, func(a, b preview) int { return b.score - a.score })
	works := make([]tmdb.Work, 0, maxCandidate)
	for _, p := range previews[:min(len(previews), maxCandidate)] {
		w, err := i.meta.Work(ctx, kind, p.work.ID)
		if errors.Is(err, tmdb.ErrNotFound) {
			continue
		}
		if err != nil {
			return nil, false, err
		}
		works = append(works, w)
	}
	ranked, rivals := rank(guess, works, yearGuessed)
	if len(ranked) == 0 {
		for _, w := range works {
			ranked = append(ranked, scored{work: w})
		}
	}
	return ranked, rivals, nil
}

var errAIDown = errors.New("AI 暂时不可用")

// askAI 请 AI 认片名，结果仍按同样的分数在 TMDb 里核对。
func (i *Identifier) askAI(ctx context.Context, l *lookup) error {
	paths := make([]string, 0, len(l.videos))
	for _, v := range l.videos[:min(len(l.videos), maxAIFiles)] {
		paths = append(paths, v.path)
	}
	answer, err := i.ai.Identify(ctx, paths)
	if errors.Is(err, ai.ErrNotConfigured) {
		return nil
	}
	if err != nil {
		if ctx.Err() != nil {
			return err
		}
		// 一直连不上就按规则的结果算，不无限等下去。
		if l.videos[0].attempts < 3 {
			return errAIDown
		}
		return nil
	}
	if !answer.Certain || answer.Title == "" && answer.OriginalTitle == "" || answer.Kind != KindMovie && answer.Kind != KindSeries {
		return nil
	}
	for _, f := range answer.Files {
		if f.Index < 0 || f.Index >= len(paths) {
			continue
		}
		p := &l.videos[f.Index].parsed
		// 文件名里写明的以文件名为准，AI 只补缺的。
		if f.Season != nil && (p.Season < 0 || p.Special) {
			p.Season, p.SeasonUnclear = *f.Season, false
		}
		if f.Episode != nil && (p.Episode < 0 || p.Special) {
			p.Episode = *f.Episode
		}
		p.Special = p.Special && (f.Season == nil || f.Episode == nil)
	}
	guess := Guess{Year: answer.Year}
	for _, t := range []string{answer.Title, answer.OriginalTitle} {
		if t != "" && !slices.Contains(guess.Titles, t) {
			guess.Titles = append(guess.Titles, t)
		}
	}
	written := slices.ContainsFunc(l.guesses, func(g Guess) bool { return g.Year > 0 && abs(g.Year-answer.Year) <= 1 })
	return i.try(ctx, &lookup{kind: answer.Kind, videos: l.videos}, []Guess{guess}, "ai", !written)
}

// locate 把名称里的季集对应到 TMDb。
func (i *Identifier) locate(ctx context.Context, w tmdb.Work, p Parsed) (season, episode, end int, ok bool, err error) {
	regular := slices.DeleteFunc(slices.Clone(w.Seasons), func(s tmdb.Season) bool { return s.Number == 0 })
	slices.SortFunc(regular, func(a, b tmdb.Season) int { return a.Number - b.Number })
	if p.AirDate != "" {
		// 综艺多按日期命名。从最近的一季往前找，最多看两季。
		tried := 0
		for _, s := range slices.Backward(regular) {
			if s.Year == 0 || s.Year > number(p.AirDate[:4]) || tried == 2 {
				continue
			}
			tried++
			episodes, err := i.meta.Episodes(ctx, w.ID, s.Number)
			if err != nil && !errors.Is(err, tmdb.ErrNotFound) {
				return 0, 0, 0, false, err
			}
			for _, e := range episodes {
				if e.Date == p.AirDate {
					return s.Number, e.Number, 0, true, nil
				}
			}
		}
	}
	if p.Episode < 0 || p.SeasonUnclear || p.Special {
		return 0, 0, 0, false, nil
	}
	span := 0
	if p.EpisodeEnd > 0 {
		span = p.EpisodeEnd - p.Episode
	}
	done := func(season, episode int) (int, int, int, bool, error) {
		if span > 0 {
			return season, episode, episode + span, true, nil
		}
		return season, episode, 0, true, nil
	}

	// 写明了季：这一季要有这一集。有的剧各季的集数接着上一季编号，要看实际的编号。
	if p.Season >= 0 {
		for _, s := range w.Seasons {
			if s.Number != p.Season {
				continue
			}
			if p.Episode >= 1 && p.Episode+span <= s.Episodes {
				return done(s.Number, p.Episode)
			}
			n, err := i.numbered(ctx, w.ID, s.Number, p.Episode, -1)
			if err != nil || n < 0 {
				return 0, 0, 0, false, err
			}
			return done(s.Number, n)
		}
		return 0, 0, 0, false, nil
	}
	// 没写季：从第一季往后数，动漫常用这种总集数。
	before := 0
	for n, s := range regular {
		if p.Episode >= 1 && p.Episode <= before+s.Episodes {
			if n == 0 {
				return done(s.Number, p.Episode)
			}
			number, err := i.numbered(ctx, w.ID, s.Number, p.Episode, p.Episode-before-1)
			if err != nil || number < 0 {
				return 0, 0, 0, false, err
			}
			return done(s.Number, number)
		}
		before += s.Episodes
	}
	return 0, 0, 0, false, nil
}

// numbered 在一季里找编号为 episode 的集，没有时取第 index 个。都没有时返回 -1。
func (i *Identifier) numbered(ctx context.Context, id, season, episode, index int) (int, error) {
	episodes, err := i.meta.Episodes(ctx, id, season)
	if err != nil && !errors.Is(err, tmdb.ErrNotFound) {
		return -1, err
	}
	for _, e := range episodes {
		if e.Number == episode {
			return episode, nil
		}
	}
	if index >= 0 && index < len(episodes) {
		return episodes[index].Number, nil
	}
	return -1, nil
}

// Candidate 是留给人工匹配的候选。
type Candidate struct {
	Kind          string `json:"kind"`
	TMDbID        int    `json:"tmdbId"`
	Title         string `json:"title"`
	OriginalTitle string `json:"originalTitle"`
	Year          int    `json:"year"`
	Poster        string `json:"poster"`
}

func candidate(w tmdb.Work) Candidate {
	return Candidate{w.Kind, w.ID, w.Title, w.OriginalTitle, w.Year, w.Poster}
}

func (i *Identifier) save(ctx context.Context, videos []*video) error {
	return pgx.BeginFunc(ctx, i.pool, func(tx pgx.Tx) error {
		for _, v := range videos {
			if err := saveResult(ctx, tx, v); err != nil {
				return fmt.Errorf("保存识别结果: %w", err)
			}
		}
		return nil
	})
}

func saveResult(ctx context.Context, tx pgx.Tx, v *video) error {
	// 识别期间文件可能已经移走或换了内容。
	tag, err := tx.Exec(ctx, `
		UPDATE file_steps SET status = $2, reason = $3, next_at = NULL, updated_at = now()
		WHERE file_id = $1 AND step = 'identify' AND status <> 'done'`, v.id, v.status, v.reason)
	if err != nil || tag.RowsAffected() == 0 || v.status == "skipped" {
		return err
	}
	var work *int64
	if v.work != nil {
		id, err := saveWork(ctx, tx, *v.work)
		if err != nil {
			return err
		}
		work = &id
	}
	candidates := []Candidate{}
	if v.work == nil {
		for _, c := range v.candidates {
			candidates = append(candidates, candidate(c.work))
		}
	}
	optional := func(n int, ok bool) *int {
		if !ok {
			return nil
		}
		return &n
	}
	if v.work != nil && v.work.Kind == KindMovie {
		v.season, v.episode, v.episodeEnd = -1, -1, 0
	}
	if _, err := tx.Exec(ctx, `
		INSERT INTO file_matches (file_id, work_id, season, episode, episode_end, source, score, label, version, candidates)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10)
		ON CONFLICT (file_id) DO UPDATE SET work_id = EXCLUDED.work_id, season = EXCLUDED.season, episode = EXCLUDED.episode,
			episode_end = EXCLUDED.episode_end, source = EXCLUDED.source, score = EXCLUDED.score, label = EXCLUDED.label,
			version = EXCLUDED.version, candidates = EXCLUDED.candidates`,
		v.id, work, optional(v.season, v.season >= 0), optional(v.episode, v.episode >= 0), optional(v.episodeEnd, v.episodeEnd > 0),
		v.source, max(v.score, 0), v.parsed.label(), v.parsed.Version, candidates); err != nil {
		return err
	}
	if v.status != "done" {
		return nil
	}
	_, err = tx.Exec(ctx, `INSERT INTO file_steps (file_id, step) VALUES ($1, 'probe') ON CONFLICT (file_id, step) DO NOTHING`, v.id)
	return err
}

// saveWork 保存作品并定下分类。已有文件进了媒体库的，和手动指定过分类的，只更新资料，不换分类。
func saveWork(ctx context.Context, tx pgx.Tx, w tmdb.Work) (id int64, err error) {
	disabled, err := disabledCategories(ctx, tx)
	if err != nil {
		return 0, err
	}
	category := Classify(traits(w), disabled)
	err = tx.QueryRow(ctx, `
		INSERT INTO works (kind, tmdb_id, title, original_title, year, poster, genres, type, language, countries, library_id)
		SELECT $1, $2, $3, $4, nullif($5, 0), $6, $7, $8, $9, $10, id FROM libraries WHERE key = $11
		ON CONFLICT (kind, tmdb_id) DO UPDATE SET title = EXCLUDED.title, original_title = EXCLUDED.original_title, year = EXCLUDED.year,
			poster = EXCLUDED.poster, genres = EXCLUDED.genres, type = EXCLUDED.type, language = EXCLUDED.language, countries = EXCLUDED.countries,
			library_id = CASE WHEN works.library_manual OR `+workInLibrary+` THEN works.library_id ELSE EXCLUDED.library_id END
		RETURNING id`, w.Kind, w.ID, w.Title, w.OriginalTitle, w.Year, w.Poster, append([]int{}, w.Genres...), w.Type, w.Language,
		append([]string{}, w.Countries...), category).Scan(&id)
	return id, err
}

// workInLibrary 判断 works 里的一部作品有没有文件进了媒体库。
const workInLibrary = `EXISTS (SELECT FROM file_matches m JOIN drive_files f ON f.id = m.file_id JOIN pending_groups g ON g.id = f.group_id
	WHERE m.work_id = works.id AND g.place = 'library')`

func disabledCategories(ctx context.Context, tx pgx.Tx) (map[string]bool, error) {
	rows, err := tx.Query(ctx, `SELECT key FROM libraries WHERE NOT enabled`)
	if err != nil {
		return nil, err
	}
	keys, err := pgx.CollectRows(rows, pgx.RowTo[string])
	disabled := map[string]bool{}
	for _, key := range keys {
		disabled[key] = true
	}
	return disabled, err
}

func traits(w tmdb.Work) Traits {
	return Traits{Kind: w.Kind, Genres: w.Genres, Type: w.Type, Language: w.Language, Countries: w.Countries}
}
