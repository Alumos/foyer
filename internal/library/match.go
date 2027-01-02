package library

import (
	"cmp"
	"math"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"

	"github.com/Alumos/foyer/internal/tmdb"
)

// 可信度满分 100，规则见 docs/architecture.md 第 10 节。
const (
	adoptScore   = 90 // 达到才自动采用
	titlePoints  = 60
	yearPoints   = 30
	partPoints   = 10 // 电影直接得，剧集要查得到这一集
	ambiguous    = 20 // 第二名相差不到 rivalGap 时扣掉
	rivalGap     = 10
	minSimilar   = 0.6
	maxCandidate = 5
	// 分不清时，评分人数是其他几个的这么多倍，就是正主，其余多半是重复建的条目。
	dominant = 10
	minVotes = 5
)

// scored 是一个候选的得分，不含季集部分。
type scored struct {
	work        tmdb.Work
	title, year int
}

func (s scored) base() int { return s.title + s.year }

// scoreTitle 取片名和作品各个名称里最像的一对。
func scoreTitle(titles []string, w tmdb.Work) int {
	best := 0.0
	for _, name := range append([]string{w.Title, w.OriginalTitle}, w.Names...) {
		for _, t := range titles {
			best = max(best, similarity(t, name))
		}
	}
	if best < minSimilar {
		return 0
	}
	return int(math.Round(best * titlePoints))
}

// scoreYear 返回 false 表示电影年份差得太多，不可能是同一部。
func scoreYear(year int, w tmdb.Work) (int, bool) {
	if year == 0 {
		return 10, true
	}
	diff := abs(year - w.Year)
	// 剧集名称里的年份可能是某一季的。
	for _, s := range w.Seasons {
		if s.Year > 0 {
			diff = min(diff, abs(year-s.Year))
		}
	}
	switch {
	case diff == 0:
		return yearPoints, true
	case diff == 1:
		return 20, true
	}
	return 0, w.Kind == KindSeries
}

// rank 给候选打分，从高到低排序。rivals 表示分不清第一名和第二名。
//
// yearGuessed 表示年份是 AI 补的，名称里没有。这时不能靠它区分同名作品。
func rank(guess Guess, works []tmdb.Work, yearGuessed bool) (out []scored, rivals bool) {
	for _, w := range works {
		title := scoreTitle(guess.Titles, w)
		year, ok := scoreYear(guess.Year, w)
		if title > 0 && ok {
			out = append(out, scored{w, title, year})
		}
	}
	slices.SortStableFunc(out, func(a, b scored) int { return cmp.Compare(b.base(), a.base()) })
	if len(out) == 0 {
		return out, false
	}
	close := func(w tmdb.Work) bool {
		title := scoreTitle(guess.Titles, w)
		if yearGuessed {
			return out[0].title-title < rivalGap
		}
		year, ok := scoreYear(guess.Year, w)
		return ok && title > 0 && out[0].base()-title-year < rivalGap
	}
	// 只在得分并列第一的里面找正主，名气大不能让更像的让位。
	for n := 0; n < len(out) && out[n].base() == out[0].base(); n++ {
		best := out[n].work
		if !slices.ContainsFunc(works, func(w tmdb.Work) bool {
			return w.ID != best.ID && close(w) && best.Votes < max(dominant*w.Votes, minVotes)
		}) {
			if n > 0 {
				out = slices.Insert(slices.Delete(slices.Clone(out), n, n+1), 0, out[n])
			}
			return out, false
		}
	}
	return out, true
}

var (
	roman      = regexp.MustCompile(`(?i)\b(?:viii|vii|iii|vi|iv|ix|ii|v|x)\b`)
	romanValue = map[string]string{"ii": "2", "iii": "3", "iv": "4", "v": "5", "vi": "6", "vii": "7", "viii": "8", "ix": "9", "x": "10"}
	romanRunes = strings.NewReplacer("Ⅱ", " 2", "Ⅲ", " 3", "Ⅳ", " 4", "Ⅴ", " 5", "Ⅵ", " 6", "Ⅶ", " 7", "Ⅷ", " 8", "Ⅸ", " 9", "Ⅹ", " 10")
	digitRuns  = regexp.MustCompile(`\d+`)
)

// similarity 比较两个片名，1 为相同。数字不同的多半是续集，算作完全不像。
func similarity(a, b string) float64 {
	normal := func(s string) string {
		return roman.ReplaceAllStringFunc(s, func(m string) string { return romanValue[strings.ToLower(m)] })
	}
	a, b = romanRunes.Replace(a), romanRunes.Replace(b)
	if x := plain(a); x != "" && x == plain(b) {
		return 1
	}
	a, b = normal(a), normal(b)
	if !slices.Equal(digitRuns.FindAllString(a, -1), digitRuns.FindAllString(b, -1)) {
		return 0
	}
	x, y := []rune(plain(a)), []rune(plain(b))
	if len(x) == 0 || len(y) == 0 {
		return 0
	}
	return 1 - float64(distance(x, y))/float64(max(len(x), len(y)))
}

// distance 是编辑距离。
func distance(a, b []rune) int {
	row := make([]int, len(b)+1)
	for j := range row {
		row[j] = j
	}
	for i, x := range a {
		last := row[0]
		row[0] = i + 1
		for j, y := range b {
			cost := last
			if x != y {
				cost++
			}
			last = row[j+1]
			row[j+1] = min(cost, row[j]+1, last+1)
		}
	}
	return row[len(b)]
}

func abs(n int) int { return max(n, -n) }

// subtitleOwner 找出字幕属于哪个视频：先看文件名，再看季集号，只有一个视频时归它。对不上时返回 -1。
func subtitleOwner(subtitle string, videos []string) int {
	stem := strings.ToLower(subtitle)
	for {
		i := strings.LastIndexByte(stem, '.')
		if i < 0 {
			break
		}
		stem = stem[:i]
		for v, name := range videos {
			if stem == strings.ToLower(name[:max(strings.LastIndexByte(name, '.'), 0)]) {
				return v
			}
		}
	}
	found := -1
	if sub := Parse(nil, subtitle); sub.Episode >= 0 {
		for v, name := range videos {
			if p := Parse(nil, name); p.Episode == sub.Episode && p.Season == sub.Season {
				if found >= 0 {
					return -1
				}
				found = v
			}
		}
	}
	if found < 0 && len(videos) == 1 {
		return 0
	}
	return found
}

// label 是同一部作品的文件共用的标签，显示在待处理里。
func (p Parsed) label() string {
	if len(p.Guesses) == 0 {
		return ""
	}
	g := p.Guesses[0]
	if g.Year > 0 {
		return g.Titles[0] + " (" + strconv.Itoa(g.Year) + ")"
	}
	return strings.TrimFunc(g.Titles[0], unicode.IsSpace)
}
