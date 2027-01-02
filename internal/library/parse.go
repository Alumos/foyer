package library

import (
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
)

// Parsed 是从文件名和目录名里认出来的内容。
type Parsed struct {
	TMDbID  int
	Guesses []Guess // 可能的片名，先文件名，后目录名，由近到远
	Series  bool    // 名称里有季、集或播出日期

	Season        int  // -1 表示没写
	SeasonUnclear bool // 写了“最终季”这类没有数字的季
	Episode       int  // -1 表示没写
	EpisodeEnd    int  // 一个文件含多集时是最后一集，否则为 0
	Special       bool // SP、OVA 等特别篇
	AirDate       string

	// 集数是猜的，查不到这部剧时，再把数字当作片名的一部分按电影查。
	AsMovie *Guess

	Extra   bool // 预告、花絮、样片、无字幕片头片尾等
	Version Version
}

// Guess 是同一个名称里的片名和年份，年份为 0 表示没写。
type Guess struct {
	Titles []string
	Year   int
}

// Version 是名称里写明的版本信息。
type Version struct {
	Edition    string `json:"edition,omitempty"`
	Resolution string `json:"resolution,omitempty"`
	Source     string `json:"source,omitempty"`
	HDR        string `json:"hdr,omitempty"`
	Video      string `json:"video,omitempty"`
	Audio      string `json:"audio,omitempty"`
	Group      string `json:"group,omitempty"`
}

const cnDigits = `零〇一二三四五六七八九十百`

var (
	tmdbTag  = regexp.MustCompile(`(?i)[\[{(]\s*tmdb(?:id)?\s*[-=:]\s*(\d{1,9})\s*[\]})]`)
	otherTag = regexp.MustCompile(`(?i)[\[{(]\s*(?:imdb|tvdb|douban|bgm)(?:id)?\s*[-=:]\s*\w+\s*[\]})]`)
	adTag    = regexp.MustCompile(`(?i)[\[【(][^\[\]【】()]*(?:\.(?:com|net|org|cc|vip|xyz)\b|发布|电影天堂|阳光电影)[^\[\]【】()]*[\]】)]|[^\s\[\]【】().]*www\.[a-z0-9-]+\.[a-z]{2,4}\b|★?\d{1,2}月新番★?`)
	acronym  = regexp.MustCompile(`\b(?:[A-Za-z]\.){2,}(?:[A-Za-z]\b)?`)
	quoted   = regexp.MustCompile(`《([^》]+)》`)

	// 出现就说明片名已经结束。
	techPattern = regexp.MustCompile(`(?i)\b(?:(?:2160|1440|1080|720|576|540|480)[pi]|[48]K|\d{3,4}x\d{3,4}|Blu[- ]?Ray|BD-?Rip|BR-?Rip|BD-?Remux|BDMV|WEB[- ]?DL|WEB-?Rip|HDTV(?:-?Rip)?|DVD-?Rip|HD-?Rip|TV-?Rip|REMUX|UHD|[xh][ -]?26[456]|HEVC|AVC|AV1|10-?bits?|8-?bits?|Ma10p|Hi10p?|HDR10|DoVi|Dolby[ -]Vision|True-?HD|DTS(?:-?HD(?:[ -]?MA)?|-?X)?|E-?AC-?3|AC-?3|MPEG-?[24]|VC-?1|DDP ?\d?|DD\+? ?\d \d|AAC\d?|FLAC\d?|Atmos|\d{2,3}fps|Complete (?:Series|Collection|Seasons?))\b` +
		`|国语|粤语|国粤|国英|中英|双语|双字|中字|字幕|简体|繁体|简日|繁日|简繁|内封|内嵌|外挂|蓝光|原盘|超清|高清|修复|完结|无水印|[全共] ?\d+ ?[集话話期]|更新?至第? ?\d+ ?[集话話期]|\d+ ?集全`)
	editionPattern = regexp.MustCompile(`(?i)\b(?:Director'?s Cut|Extended (?:Cut|Edition)|Theatrical (?:Cut|Edition)|Final Cut|Ultimate (?:Cut|Edition)|Unrated|Remastered|Criterion(?: Collection)?)\b|导演剪辑版|加长版|未删减版?|终极版|重制版`)
	// 开头的 IMAX 是片名。
	imaxPattern = regexp.MustCompile(`\S\s+IMAX\b`)
	// 单独出现时可能是片名的一部分，只有紧挨在版本信息前面才去掉。区分大小写。
	weakTail = regexp.MustCompile(`(^|[\s-]|\p{Han})(?:BD|WEB|DVD|TS|CAM|TC|HDR|SDR|DV|3D|IMAX|PROPER|REPACK|COMPLETE|Complete|EXTENDED|UNCUT|INTERNAL|LIMITED|MULTi|JPN|CHS|CHT|CHS&CHT|GB|BIG5|AMZN|NF|DSNP|HMAX|MAX|ATVP|HULU|CR|Baha|Bilibili|B-Global|ViuTV|TV|CD\d|END|Fin)\s*$`)

	seasonEpisode = regexp.MustCompile(`(?i)\bS(\d{1,2}) ?-? ?EP?(\d{1,4})(?: ?- ?(?:S\d{1,2})?(?:EP?)?(\d{1,4})\b|(?: ?EP?(\d{1,4}))+)?`)
	crossEpisode  = regexp.MustCompile(`\b(\d{1,2})x(\d{2,3})\b`)
	manySeasons   = regexp.MustCompile(`(?i)\bS\d{1,2}(?: ?- ?S|-)\d{1,2}\b|第? ?[\d` + cnDigits + `]+ ?[-~至] ?第?[\d` + cnDigits + `]+ ?季|全[\d` + cnDigits + `]+季`)
	seasonOnly    = regexp.MustCompile(`(?i)\bSeason ?(\d{1,2})\b|\bS(\d{1,2})\b|\b(\d{1,2})(?:st|nd|rd|th) Season\b|第 ?([\d` + cnDigits + `]{1,3}) ?季`)
	finalSeason   = regexp.MustCompile(`(?i)\b(?:The )?Final Season\b|最[终終]季`)
	issue         = regexp.MustCompile(`第 ?([\d` + cnDigits + `]{1,4}) ?期`)
	episodeCN     = regexp.MustCompile(`第 ?([\d` + cnDigits + `]{1,5}) ?(?:[-~至] ?第? ?(\d{1,4}) ?)?[集话話回]`)
	episodeE      = regexp.MustCompile(`(?i)\b(?:(?:EP|Episode) ?(\d{1,4})|E(\d{2,4}))(?: ?- ?(?:EP?)?(\d{1,4})\b)?`)
	special       = regexp.MustCompile(`\b(?:SP|OVA|OAD) ?(\d{1,2})?\b|特别篇|番外篇?`)
	airDate       = regexp.MustCompile(`\b((?:19|20)\d{2})[ -]?([01]\d)[ -]?([0-3]\d)\b`)
	yearOnly      = regexp.MustCompile(`\b(?:19|20)\d{2}\b`)

	leadingYear   = regexp.MustCompile(`^((?:19|20)\d{2})[ -]+(\p{Han}.*)$`)
	bareEpisode   = regexp.MustCompile(`(?i)^(\d{1,4})(?: ?- ?(\d{1,4}))?(?:v\d)?(?: ?(?:END|FIN|完))?$`)
	dashEpisode   = regexp.MustCompile(`(?i)^(.*?)\s+-\s+(\d{1,4})(?:v\d)?(?: ?(?:END|FIN|完))?\s*(?:$|-\s)`)
	paddedEpisode = regexp.MustCompile(`^(.*[^\d\s])\s*\b(0\d{1,2})(?:v\d)?\s*$`)
	spacedEpisode = regexp.MustCompile(`^(.*\S)\s(\d{2,3})(?:v\d)?\s*$`)
	leadingNumber = regexp.MustCompile(`^(\d{1,3})(?:\s+-?\s*|-)(\D.*)$`)
	tailNumber    = regexp.MustCompile(`^(.*\D)(\d{1,4})$`)

	extraPart   = regexp.MustCompile(`(?i)^(?:NC ?)?(?:OP|ED) ?\d*[a-z]?$|^NC ?(?:OP|ED)\b.*$|^(?:PV|CM|Menu|Trailer|Teaser|Preview|IV|Creditless.*|.*特典.*|预告.*) ?\d*$`)
	extraName   = regexp.MustCompile(`(?i)\bNC ?(?:OP|ED) ?\d*[a-z]?\b|(?:^|[ -])(?:sample|trailer|teaser|featurette|behind the scenes|deleted scenes)$|预告片?$|花絮|幕后特辑|制作特辑|先导片`)
	extraFolder = regexp.MustCompile(`(?i)^(?:extras?|featurettes?|trailers?|samples?|bonus|menus?|scans|花絮|预告片?|(?:映像)?特典)$`)
	specials    = regexp.MustCompile(`(?i)^(?:specials?|sps?|特别篇|番外篇?)$`)
	genericName = regexp.MustCompile(`(?i)^(?:movies?|films?|tv(?: shows?| series)?|series|anime|video|videos|downloads?|new folder|stream|电影|影片|电视剧|剧集|连续剧|动漫|动画|番剧|国漫|日漫|新番|国产剧|美剧|英剧|日剧|韩剧|综艺|纪录片|视频|下载|新建文件夹.*|合集|正片|cd ?\d|dis[ck] ?\d|subs?|subtitles?)$`)
	regionTag   = regexp.MustCompile(`^(?:US|UK|AU|CA|JP|KR|CN|HK|TW)$`)

	groupWord = regexp.MustCompile(`(?i)字幕|[组組社]$|sub|raws?\b|fans|studio|压制|house|^(?:ANi|DMG|Airota|KTXP|CASO|VCB|漫游|喵萌奶茶|悠哈璃羽|诸神|轻之国度)`)
	tailGroup = regexp.MustCompile(`-([A-Za-z0-9@]+)$`)
	aka       = regexp.MustCompile(`(?i)\s+a\.?k\.?a\.?\s+|\s*/\s*|\s*\|\s*`)
)

var versionPatterns = []struct {
	pattern *regexp.Regexp
	name    string // 为空时用原文
	field   func(*Version) *string
}{
	{regexp.MustCompile(`(?i)\b(?:2160p|4K)\b|\b3840x\d{4}\b`), "2160p", func(v *Version) *string { return &v.Resolution }},
	{regexp.MustCompile(`(?i)\b1080[pi]\b|\b1920x\d{3,4}\b`), "1080p", func(v *Version) *string { return &v.Resolution }},
	{regexp.MustCompile(`(?i)\b720p\b|\b1280x\d{3}\b`), "720p", func(v *Version) *string { return &v.Resolution }},
	{regexp.MustCompile(`(?i)\b(?:576|540|480)[pi]\b`), "", func(v *Version) *string { return &v.Resolution }},
	{regexp.MustCompile(`(?i)\b(?:BD-?)?REMUX\b`), "Remux", func(v *Version) *string { return &v.Source }},
	{regexp.MustCompile(`(?i)\bWEB[- ]?DL\b`), "WEB-DL", func(v *Version) *string { return &v.Source }},
	{regexp.MustCompile(`(?i)\bWEB-?Rip\b`), "WEBRip", func(v *Version) *string { return &v.Source }},
	{regexp.MustCompile(`(?i)\bBlu[- ]?Ray\b|\bBD-?Rip\b|\bBR-?Rip\b|\bBDMV\b|蓝光|原盘`), "BluRay", func(v *Version) *string { return &v.Source }},
	{regexp.MustCompile(`(?i)\bHDTV`), "HDTV", func(v *Version) *string { return &v.Source }},
	{regexp.MustCompile(`(?i)\bDVD-?Rip\b|\bDVD\b`), "DVD", func(v *Version) *string { return &v.Source }},
	{regexp.MustCompile(`\bWEB\b`), "WEB", func(v *Version) *string { return &v.Source }},
	{regexp.MustCompile(`\bBD\b`), "BluRay", func(v *Version) *string { return &v.Source }},
	{regexp.MustCompile(`(?i)\bDoVi\b|\bDolby[ -]Vision\b|\bDV\b`), "DV", func(v *Version) *string { return &v.HDR }},
	{regexp.MustCompile(`\bHDR(?:10)?\b`), "HDR", func(v *Version) *string { return &v.HDR }},
	{regexp.MustCompile(`(?i)\b[xh][ -]?265\b|\bHEVC\b`), "H.265", func(v *Version) *string { return &v.Video }},
	{regexp.MustCompile(`(?i)\b[xh][ -]?264\b|\bAVC\b`), "H.264", func(v *Version) *string { return &v.Video }},
	{regexp.MustCompile(`\bAV1\b`), "AV1", func(v *Version) *string { return &v.Video }},
	{regexp.MustCompile(`(?i)\bAtmos\b`), "Atmos", func(v *Version) *string { return &v.Audio }},
	{regexp.MustCompile(`(?i)\bTrue-?HD`), "TrueHD", func(v *Version) *string { return &v.Audio }},
	{regexp.MustCompile(`(?i)\bDTS-?HD`), "DTS-HD", func(v *Version) *string { return &v.Audio }},
	{regexp.MustCompile(`(?i)\bDTS`), "DTS", func(v *Version) *string { return &v.Audio }},
	{regexp.MustCompile(`(?i)\bDDP|\bE-?AC-?3`), "DDP", func(v *Version) *string { return &v.Audio }},
	{regexp.MustCompile(`(?i)\bFLAC`), "FLAC", func(v *Version) *string { return &v.Audio }},
	{regexp.MustCompile(`(?i)\bAAC`), "AAC", func(v *Version) *string { return &v.Audio }},
}

// Parse 从文件名和所在的目录名认出片名、年份、季集和版本。folders 从最外层到最里层。
func Parse(folders []string, name string) Parsed {
	file := parsePart(strings.TrimSuffix(name, filepath.Ext(name)), false)
	dirs := make([]part, 0, len(folders))
	for _, folder := range slices.Backward(folders) {
		dirs = append(dirs, parsePart(folder, true))
	}
	folderTitle, folderSeason := "", -1
	for _, d := range dirs {
		if folderTitle == "" && len(d.titles) > 0 {
			folderTitle = plain(d.titles[0])
		}
		if folderSeason < 0 {
			folderSeason = d.season
		}
	}
	file.useFolder(folderTitle, folderSeason)

	out := Parsed{
		TMDbID: file.tmdb, Season: file.season, SeasonUnclear: file.unclear, Episode: file.episode, EpisodeEnd: file.episodeEnd,
		Special: file.special, AirDate: file.date, AsMovie: file.movie, Extra: file.extra, Version: file.version,
	}
	if len(file.titles) > 0 {
		out.Guesses = append(out.Guesses, Guess{file.titles, file.year})
	}
	for _, d := range dirs {
		if out.AsMovie != nil && out.AsMovie.Year == 0 {
			out.AsMovie.Year = d.year
		}
		if out.TMDbID == 0 {
			out.TMDbID = d.tmdb
		}
		if out.Season < 0 && !out.SeasonUnclear && !out.Special {
			out.Season, out.SeasonUnclear = d.season, d.unclear
		}
		out.Extra = out.Extra || d.extra
		out.Version.fill(d.version)
		if len(d.titles) == 0 {
			continue
		}
		guess := Guess{d.titles, d.year}
		if guess.Year == 0 && len(out.Guesses) == 0 {
			guess.Year = file.year
		}
		same := slices.IndexFunc(out.Guesses, func(g Guess) bool {
			return slices.ContainsFunc(g.Titles, func(t string) bool {
				return slices.ContainsFunc(d.titles, func(o string) bool { return plain(t) == plain(o) })
			}) && (g.Year == 0 || d.year == 0 || g.Year == d.year)
		})
		if same < 0 {
			out.Guesses = append(out.Guesses, guess)
			continue
		}
		g := &out.Guesses[same]
		g.Year = max(g.Year, d.year)
		for _, t := range d.titles {
			if !slices.ContainsFunc(g.Titles, func(have string) bool { return plain(have) == plain(t) }) {
				g.Titles = append(g.Titles, t)
			}
		}
	}
	out.Series = out.Season >= 0 || out.SeasonUnclear || out.Episode >= 0 || out.Special || out.AirDate != ""
	return out
}

// part 是从一个名称里认出来的内容。
type part struct {
	titles              []string
	year, season        int
	episode, episodeEnd int
	unclear, special    bool
	extra               bool
	date                string
	tmdb                int
	version             Version
	numbered            bool // 括号里另有集数
	dated               int  // 括号里的年份
	movie               *Guess
}

// segment 是名称里括号内或括号外的一段。
type segment struct {
	text    string
	bracket rune // 0 表示不在括号里
	dotted  bool // 后面紧跟着点，例如“[片名].Title.2020”
}

func parsePart(s string, folder bool) part {
	p := part{season: -1, episode: -1}
	s = halfWidth(s)
	if m := tmdbTag.FindStringSubmatch(s); m != nil {
		p.tmdb, _ = strconv.Atoi(m[1])
		s = tmdbTag.ReplaceAllString(s, " ")
	}
	s = otherTag.ReplaceAllString(s, " ")
	s = adTag.ReplaceAllString(s, " ")
	s = strings.TrimSpace(s)

	if folder {
		p.extra = extraFolder.MatchString(s)
		if specials.MatchString(s) {
			p.season = 0
			return p
		}
		if p.extra || genericName.MatchString(s) {
			return p
		}
	}
	if group := releaseGroup(s); group != "" {
		p.version.Group = group
		s = strings.TrimSuffix(s, "-"+group)
	}
	title := ""
	if m := quoted.FindStringSubmatchIndex(s); m != nil {
		title = s[m[2]:m[3]]
		s = s[:m[0]] + " " + s[m[1]:]
	}
	segments := split(s)
	all := make([]string, len(segments))
	for i := range segments {
		all[i] = segments[i].text
	}
	whole := strings.Join(all, " ")
	p.version.read(whole)
	p.extra = p.extra || extraName.MatchString(strings.TrimSpace(whole))

	release := isRelease(segments)
	if release {
		if p.version.Group == "" {
			p.version.Group = strings.TrimSpace(segments[0].text)
		}
		segments = segments[1:]
	}
	p.numbered = slices.ContainsFunc(segments, func(seg segment) bool {
		return seg.bracket != 0 && len(seg.text) < 4 && bareEpisode.MatchString(seg.text)
	})
	// 括号里另有年份时，片名里的四位数字就不是年份，例如“请回答1988 (2015)”。
	for _, seg := range segments {
		if n, err := strconv.Atoi(strings.TrimSpace(seg.text)); err == nil && seg.bracket != 0 && plausibleYear(n) {
			p.dated = n
		}
	}
	var pieces []string
	ended := false
	for _, seg := range segments {
		text := strings.TrimSpace(seg.text)
		if text == "" {
			continue
		}
		if seg.bracket != 0 && p.bracket(text, folder, title != "" || len(pieces) > 0) {
			ended = true
			continue
		}
		if seg.bracket != 0 && genericName.MatchString(text) {
			continue
		}
		piece, cut := p.scan(text, folder, release, title != "" || len(pieces) > 0)
		// 片名后面、版本信息之间的文字多半是单集标题，不当作片名。
		if piece = clean(piece); piece != "" && (!ended || len(pieces) == 0) && !regionTag.MatchString(piece) {
			pieces = append(pieces, piece)
		}
		ended = ended || cut
	}
	if title != "" {
		pieces = []string{clean(title)}
	}
	for _, piece := range pieces {
		for _, t := range splitTitle(piece) {
			if !slices.Contains(p.titles, t) {
				p.titles = append(p.titles, t)
			}
		}
	}
	if folder {
		p.episode, p.episodeEnd = -1, 0
		if len(p.titles) == 1 && genericName.MatchString(p.titles[0]) {
			p.titles = nil
		}
	}
	return p
}

// releaseGroup 找结尾“-组名”里的发布组，没有时为空。
func releaseGroup(s string) string {
	m := tailGroup.FindStringSubmatchIndex(s)
	if m == nil {
		return ""
	}
	group := s[m[2]:m[3]]
	if !techPattern.MatchString(spaced(s[:m[0]])) || techPattern.MatchString(group) || extraName.MatchString(group) ||
		weakTail.ReplaceAllString(group, "$1") == "" {
		return ""
	}
	// “WEB-DL”“DTS-HD”“Blu-Ray”自带连字符，后半截不是组名。
	words := strings.NewReplacer(".", " ", "_", " ").Replace(s)
	for _, word := range techPattern.FindAllStringIndex(words, -1) {
		if word[0] < m[0] && word[1] > m[0] {
			return ""
		}
	}
	return group
}

// bracket 处理整段都是集数、年份或版本信息的括号，返回 false 表示里面可能有片名。
func (p *part) bracket(text string, folder, titled bool) bool {
	if extraPart.MatchString(text) {
		p.extra = true
		return true
	}
	if m := bareEpisode.FindStringSubmatch(text); m != nil {
		n, _ := strconv.Atoi(m[1])
		switch {
		case len(m[1]) == 4 && plausibleYear(n):
			if p.year == 0 {
				p.year = n
			}
			return true
		case !titled:
			return false
		case !folder && p.episode < 0:
			p.setEpisode(m[1], m[2])
		}
		return true
	}
	return weakTail.ReplaceAllString(text, "$1") == ""
}

// scan 从一段文字里取出季集、年份等，返回它们前面的文字。cut 表示后面不会再有片名。
func (p *part) scan(text string, folder, release, titled bool) (piece string, cut bool) {
	end, byTech := len(text), false
	mark := func(at int) { end, cut = min(end, at), true }

	tech := len(text)
	for _, pattern := range []*regexp.Regexp{techPattern, editionPattern} {
		if m := pattern.FindStringIndex(text); m != nil {
			tech = min(tech, m[0])
		}
	}
	if m := airDate.FindStringSubmatchIndex(text); m != nil {
		date := text[m[2]:m[3]] + "-" + text[m[4]:m[5]] + "-" + text[m[6]:m[7]]
		if _, err := time.Parse(time.DateOnly, date); err == nil && (m[0] > 0 || titled) {
			p.date = date
			mark(m[0])
		} else if err == nil && letters(text[m[1]:]) > 0 {
			p.date = date
			return p.scan(strings.TrimLeft(text[m[1]:], " -"), folder, release, titled)
		}
	}
	if m := seasonEpisode.FindStringSubmatch(text); m != nil {
		p.season = number(m[1])
		p.setEpisode(m[2], m[3]+m[4])
		mark(seasonEpisode.FindStringIndex(text)[0])
	} else if m := crossEpisode.FindStringSubmatch(text); m != nil {
		p.season = number(m[1])
		p.setEpisode(m[2], "")
		mark(crossEpisode.FindStringIndex(text)[0])
	} else {
		if m := manySeasons.FindStringIndex(text); m != nil {
			mark(m[0])
		} else if m := seasonOnly.FindStringSubmatch(text); m != nil {
			if p.season < 0 {
				p.season = number(m[1] + m[2] + m[3] + m[4])
			}
			mark(seasonOnly.FindStringIndex(text)[0])
		} else if m := finalSeason.FindStringIndex(text); m != nil {
			p.unclear = true
			mark(m[0])
		}
		if m := episodeCN.FindStringSubmatch(text); m != nil {
			p.setEpisode(m[1], m[2])
			mark(episodeCN.FindStringIndex(text)[0])
		} else if m := episodeE.FindStringSubmatch(text); m != nil {
			p.setEpisode(m[1]+m[2], m[3])
			mark(episodeE.FindStringIndex(text)[0])
		}
	}
	if m := special.FindStringSubmatchIndex(text); m != nil && (m[0] > 0 || titled) {
		p.special = true
		if p.season < 0 {
			p.season = 0
		}
		if m[2] >= 0 && p.episode < 0 {
			p.setEpisode(text[m[2]:m[3]], "")
		}
		mark(m[0])
	}

	if m := leadingYear.FindStringSubmatch(text); m != nil && !titled && p.year == 0 && plausibleYear(number(m[1])) && !yearOnly.MatchString(m[2]) {
		p.year = number(m[1])
		return p.scan(m[2], folder, release, true)
	}
	// 年份取版本信息之前的最后一个，这样“2012 2009”“Blade Runner 2049 2017”里前面的数字仍是片名。
	if p.date == "" {
		for _, m := range slices.Backward(yearOnly.FindAllStringIndex(text[:tech], -1)) {
			year := number(text[m[0]:m[1]])
			if !plausibleYear(year) || m[0] == 0 && !titled || p.dated != 0 && p.dated != year {
				continue
			}
			p.year = year
			mark(m[0])
			break
		}
	}
	if tech < end {
		end, cut, byTech = tech, true, true
	}
	piece = text[:end]
	for byTech {
		trimmed := weakTail.ReplaceAllString(piece, "$1")
		if trimmed == piece || strings.TrimSpace(trimmed) == "" {
			break
		}
		piece = trimmed
	}

	if m := issue.FindStringSubmatch(text); m != nil {
		at := issue.FindStringIndex(text)[0]
		// “第3期”在综艺里是集，在动漫里是季：另有集数，或者用汉字写，就是季。
		_, err := strconv.Atoi(m[1])
		if p.episode >= 0 || err != nil && p.date == "" && p.season < 0 || release {
			if p.season < 0 {
				p.season = number(m[1])
			}
		} else {
			p.setEpisode(m[1], "")
		}
		if at < len(piece) {
			piece = piece[:at]
		}
		cut = true
	}
	if p.episode < 0 && !folder {
		// 集数可能在季的后面，例如“片名 S2 - 05”，所以看版本信息之前的全部文字。
		if m := dashEpisode.FindStringSubmatch(strings.TrimSpace(text[:tech]) + " "); m != nil && !(len(m[2]) == 4 && plausibleYear(number(m[2]))) {
			p.setEpisode(m[2], "")
			return piece[:min(len(piece), len(m[1]))], true
		}
		if m := paddedEpisode.FindStringSubmatch(piece); m != nil {
			p.setEpisode(m[2], "")
			return m[1], true
		}
		if m := spacedEpisode.FindStringSubmatch(piece); m != nil && !p.numbered && (release || hasHan(m[1]) && m[2][0] != '0') {
			p.setEpisode(m[2], "")
			if !release {
				p.asMovie(clean(piece))
			}
			return m[1], true
		}
	}
	return piece, cut
}

// useFolder 用目录名判断文件名里的数字是不是集数，例如“剧名/01.mkv”“剧名/剧名12.mkv”。
func (p *part) useFolder(title string, season int) {
	if p.episode >= 0 || p.extra || len(p.titles) == 0 || title == "" {
		return
	}
	own := p.titles[0]
	if m := bareEpisode.FindStringSubmatch(own); m != nil {
		if len(m[1]) < 4 && plain(own) != title {
			p.asMovie(own)
			p.setEpisode(m[1], m[2])
			p.titles = nil
		}
		return
	}
	if m := leadingNumber.FindStringSubmatch(own); m != nil {
		if !strings.HasPrefix(title, m[1]) && (m[1][0] == '0' || season >= 0 || hasHan(m[2])) {
			p.asMovie(own)
			p.setEpisode(m[1], "")
			p.titles = nil
		}
		return
	}
	if m := tailNumber.FindStringSubmatch(own); m != nil && plain(m[1]) == title {
		p.asMovie(own)
		p.setEpisode(m[2], "")
		// “第十季/片名1001”是第 10 季第 1 集。
		if season >= 2 && p.episode/100 == season {
			p.episode %= 100
		}
		p.titles = []string{clean(m[1])}
	}
}

func (p *part) asMovie(title string) { p.movie = &Guess{Titles: []string{title}, Year: p.year} }

func (p *part) setEpisode(first, last string) {
	p.episode = number(first)
	// 差得太多的是别的数字，不是最后一集。
	if n := number(last); n > p.episode && n-p.episode < 50 {
		p.episodeEnd = n
	}
}

func (v *Version) read(s string) {
	for _, known := range versionPatterns {
		if field := known.field(v); *field == "" {
			if m := known.pattern.FindString(s); m != "" {
				*field = known.name
				if known.name == "" {
					*field = strings.ToLower(m)
				}
			}
		}
	}
	v.Edition = editionPattern.FindString(s)
	if v.Edition == "" && imaxPattern.MatchString(s) {
		v.Edition = "IMAX"
	}
}

func (v *Version) fill(from Version) {
	for _, f := range []struct{ to, from *string }{
		{&v.Edition, &from.Edition}, {&v.Resolution, &from.Resolution}, {&v.Source, &from.Source}, {&v.HDR, &from.HDR},
		{&v.Video, &from.Video}, {&v.Audio, &from.Audio}, {&v.Group, &from.Group},
	} {
		if *f.to == "" {
			*f.to = *f.from
		}
	}
}

// split 按括号分段，并把点和下划线换成空格。
func split(s string) []segment {
	var segments []segment
	var text strings.Builder
	open := rune(0)
	flush := func(next rune) {
		if text.Len() > 0 {
			segments = append(segments, segment{text: spaced(text.String()), bracket: open})
		}
		text.Reset()
		open = next
	}
	runes := []rune(s)
	for i, r := range runes {
		switch r {
		case '[', '【', '(':
			flush(r)
		case ']', '】', ')':
			n := len(segments)
			flush(0)
			if len(segments) > n && i+1 < len(runes) && runes[i+1] == '.' {
				segments[n].dotted = true
			}
		default:
			text.WriteRune(r)
		}
	}
	flush(0)
	return segments
}

// isRelease 判断开头的括号是不是发布组。
func isRelease(segments []segment) bool {
	if len(segments) < 2 || segments[0].bracket == 0 || segments[0].bracket == '(' || segments[0].dotted {
		return false
	}
	first := strings.TrimSpace(segments[0].text)
	if groupWord.MatchString(first) {
		return true
	}
	if bareEpisode.MatchString(first) || techPattern.MatchString(first) {
		return false
	}
	rest := ""
	for _, seg := range segments[1:] {
		if seg.bracket == 0 || !techPattern.MatchString(seg.text) && !bareEpisode.MatchString(strings.TrimSpace(seg.text)) {
			rest += seg.text
		}
	}
	// 中文括号后面只有外文，是“【中文名】Title”；后面只剩集数和版本信息，括号里就是片名。
	return strings.IndexFunc(rest, unicode.IsLetter) >= 0 && (!hasHan(first) || hasHan(rest)) && !startsWithSeason(rest) ||
		!hasHan(first) && hasHan(rest)
}

// startsWithSeason 用来认出“[片名] S01 …”，这时括号里是片名。
func startsWithSeason(s string) bool {
	at := seasonOnly.FindStringIndex(strings.TrimSpace(s))
	return at != nil && at[0] == 0
}

// splitTitle 把写在一起的中文名和外文名分开，最后附上完整的写法。
func splitTitle(s string) []string {
	var titles []string
	for _, t := range aka.Split(s, -1) {
		t = clean(t)
		if t == "" {
			continue
		}
		words := strings.Fields(t)
		for i := 1; i < len(words); i++ {
			left, right := strings.Join(words[:i], " "), strings.Join(words[i:], " ")
			if hasHan(words[i-1]) != hasHan(words[i]) && hasHan(left) != hasHan(right) && letters(left) >= 2 && letters(right) >= 2 {
				if hasHan(right) {
					left, right = right, left
				}
				titles = append(titles, clean(left), clean(right))
				break
			}
		}
		titles = append(titles, t)
	}
	return titles
}

func clean(s string) string {
	s = strings.Join(strings.Fields(s), " ")
	return strings.TrimFunc(s, func(r rune) bool {
		return unicode.IsSpace(r) || strings.ContainsRune("-–—~·★☆,，:：|/&+#", r)
	})
}

// plain 只留字母和数字，用来比较两个名称。
func plain(s string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			return unicode.ToLower(r)
		}
		return -1
	}, halfWidth(s))
}

func spaced(s string) string {
	s = acronym.ReplaceAllStringFunc(s, func(m string) string {
		out := strings.ReplaceAll(m, ".", "")
		if strings.HasSuffix(m, ".") {
			out += " "
		}
		return out
	})
	return strings.NewReplacer(".", " ", "_", " ").Replace(s)
}

func halfWidth(s string) string {
	return strings.Map(func(r rune) rune {
		switch {
		case r >= '！' && r <= '～':
			return r - 0xFEE0
		case r == '\u3000':
			return ' '
		}
		return r
	}, s)
}

func hasHan(s string) bool {
	return strings.ContainsFunc(s, func(r rune) bool {
		return unicode.In(r, unicode.Han, unicode.Hiragana, unicode.Katakana, unicode.Hangul)
	})
}

func letters(s string) (n int) {
	for _, r := range s {
		if unicode.IsLetter(r) {
			n++
		}
	}
	return n
}

func plausibleYear(n int) bool { return n >= 1900 && n <= time.Now().Year()+1 }

// number 读阿拉伯数字或一百以内的汉字数字，读不出来时为 -1。
func number(s string) int {
	if n, err := strconv.Atoi(s); err == nil {
		return n
	}
	total, digit := 0, 0
	for _, r := range s {
		switch i := strings.IndexRune("一二三四五六七八九", r); {
		case i >= 0:
			digit = i/len("一") + 1
		case r == '零', r == '〇':
		case r == '十':
			total, digit = total+max(digit, 1)*10, 0
		case r == '百':
			total, digit = total+max(digit, 1)*100, 0
		default:
			return -1
		}
	}
	if s == "" {
		return -1
	}
	return total + digit
}
