package library

import (
	"cmp"
	"fmt"
	"path/filepath"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/Alumos/foyer/internal/probe"
)

// 媒体库里的文件夹和文件名，按 Emby 的命名规范，规则见 docs/architecture.md 第 10 节。

const (
	extrasFolder = "extras"
	// 本地文件系统的一个名称最多 255 字节，给编号、季集、语言和序号留出余量。
	maxTitleBytes = 120
	maxLabelBytes = 80
)

// 网盘或本地不能用的字符换成全角。
var fullWidth = strings.NewReplacer(`/`, `／`, `\`, `＼`, `:`, `：`, `*`, `＊`, `?`, `？`, `"`, `＂`, `<`, `＜`, `>`, `＞`, `|`, `｜`)

func cleanName(s string, limit int) string {
	s = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return -1
		}
		return r
	}, fullWidth.Replace(s))
	s = strings.Join(strings.Fields(s), " ")
	if len(s) > limit {
		s = s[:limit]
		for !utf8.ValidString(s) {
			s = s[:len(s)-1]
		}
	}
	// 结尾的点和空格在有的系统上会丢掉。
	return strings.TrimRight(s, ". ")
}

// namedWork 是命名用到的作品信息。
type namedWork struct {
	Kind, Title string
	Year        int // 0 表示未知
	TMDbID      int
}

func (w namedWork) title() string {
	title := cleanName(w.Title, maxTitleBytes)
	if w.Year > 0 {
		title = strings.TrimSpace(fmt.Sprintf("%s (%d)", title, w.Year))
	}
	return title
}

// folder 是影片或剧集的文件夹名。
func (w namedWork) folder() string {
	return strings.TrimSpace(fmt.Sprintf("%s {tmdb-%d}", w.title(), w.TMDbID))
}

func seasonFolder(season int) string { return fmt.Sprintf("Season %02d", season) }

// stem 是视频不带扩展名的名称。电影要以文件夹名开头，Emby 才会合并多个版本。end 为 0 表示只含一集。
func (w namedWork) stem(season, episode, end int, label string) string {
	name := w.folder()
	if w.Kind == KindSeries {
		name = fmt.Sprintf("%s - S%02dE%02d", w.title(), season, episode)
		if end > episode {
			name += fmt.Sprintf("-E%02d", end)
		}
	}
	if label = cleanName(label, maxLabelBytes); label != "" {
		name += " - " + label
	}
	return name
}

// numbered 给重名的加序号，n 从 1 开始，第一个不加。
func numbered(stem string, n int) string {
	if n < 2 {
		return stem
	}
	return fmt.Sprintf("%s (%d)", stem, n)
}

// videoExt 是视频的扩展名，要和原来的一致，115 不允许改。原盘是文件夹，没有扩展名。
func videoExt(name string, disc bool) string {
	if disc {
		return ""
	}
	ext := filepath.Ext(name)
	if strings.EqualFold(ext, ".iso") {
		return ".bluray" + ext // 不写明时 Emby 当作 DVD。
	}
	return ext
}

// versionLabel 是用来区分多个版本的信息。info 为空表示没有探测到，全用名称里写的。
func versionLabel(v Version, info *MediaInfo) string {
	resolution, hdr, video, audio := v.Resolution, v.HDR, v.Video, v.Audio
	if info != nil && len(info.Video) > 0 {
		resolution, video = resolutionName(info.Video[0]), cmp.Or(videoCodecs[info.Video[0].Codec], video)
		hdr = hdrName(info.HDR)
	}
	if info != nil && len(info.Audio) > 0 {
		audio = cmp.Or(audioName(info.Audio), audio)
	}
	var parts []string
	for _, p := range []string{v.Edition, resolution, v.Source, hdr, video, audio} {
		if p != "" {
			parts = append(parts, strings.ReplaceAll(p, " ", "."))
		}
	}
	label := strings.Join(parts, ".")
	if v.Group != "" {
		label = strings.TrimPrefix(label+"-"+v.Group, "-")
	}
	return label
}

// resolutionName 以宽为主：宽银幕影片的高常常不到标准值。
func resolutionName(v probe.Video) string {
	switch {
	case v.Width <= 0 || v.Height <= 0:
		return ""
	case v.Width > 2600 || v.Height > 1500:
		return "2160p"
	case v.Width > 1950 || v.Height > 1100:
		return "1440p"
	case v.Width > 1300 || v.Height > 740:
		return "1080p"
	case v.Width > 1050 || v.Height > 600:
		return "720p"
	case v.Height > 500:
		return "576p"
	}
	return "480p"
}

// hdrName 里，杜比视界写明它兼容的格式；HDR10+ 一定兼容 HDR10，不重复写。没有 HDR 时不写。
func hdrName(formats []string) string {
	var out []string
	for _, f := range formats {
		if f == "HDR10" && len(out) > 0 && out[len(out)-1] == "HDR10+" {
			continue
		}
		out = append(out, f)
	}
	return strings.Join(out, ".")
}

var videoCodecs = map[string]string{
	"hevc": "H.265", "h264": "H.264", "av1": "AV1", "vc1": "VC-1", "mpeg2video": "MPEG-2", "mpeg4": "MPEG-4", "vp9": "VP9",
}

// audioName 取规格最高的一条音轨，一样高时取声道多的。
func audioName(tracks []probe.Audio) string {
	best, name, channels := 0, "", 0
	for _, t := range tracks {
		rank, label := audioRank(t)
		if rank > best || rank == best && t.Channels > channels {
			best, name, channels = rank, label, t.Channels
		}
	}
	if name == "" {
		return ""
	}
	switch {
	case channels > 6:
		name += ".7.1"
	case channels == 6:
		name += ".5.1"
	case channels > 0:
		name += fmt.Sprintf(".%d.0", channels)
	}
	return name
}

func audioRank(t probe.Audio) (int, string) {
	atmos := strings.Contains(t.Profile, "Atmos")
	switch {
	case t.Codec == "truehd" && atmos:
		return 10, "TrueHD.Atmos"
	case strings.Contains(t.Profile, "DTS:X"):
		return 9, "DTS-X"
	case t.Codec == "truehd":
		return 8, "TrueHD"
	case strings.HasPrefix(t.Profile, "DTS-HD MA"):
		return 7, "DTS-HD.MA"
	case strings.HasPrefix(t.Codec, "pcm"):
		return 6, "LPCM"
	case t.Codec == "flac":
		return 6, "FLAC"
	case t.Codec == "eac3" && atmos:
		return 5, "DDP.Atmos"
	case strings.HasPrefix(t.Profile, "DTS-HD"):
		return 4, "DTS-HD"
	case t.Codec == "dts":
		return 3, "DTS"
	case t.Codec == "eac3":
		return 3, "DDP"
	case t.Codec == "ac3":
		return 2, "DD"
	case t.Codec == "aac":
		return 1, "AAC"
	case t.Codec == "opus":
		return 1, "Opus"
	case t.Codec == "mp3":
		return 1, "MP3"
	}
	return 0, ""
}

// 字幕语言，写成 Emby 认识的代码。依次尝试，双语字幕按中文算。
var subtitleLanguages = []struct {
	code    string
	pattern *regexp.Regexp
}{
	{"zh-CN", regexp.MustCompile(`(?i)(?:^|[^a-z])(?:chs|sc|gb|zh-?(?:cn|hans|sg))(?:$|[^a-z])|简[体中英日韩]|中简`)},
	{"zh-TW", regexp.MustCompile(`(?i)(?:^|[^a-z])(?:cht|tc|big5|zh-?(?:tw|hant|hk))(?:$|[^a-z])|繁[体體中英日韩]|中繁`)},
	{"zh", regexp.MustCompile(`(?i)(?:^|[^a-z])(?:zh|chi|zho|cn|chinese)(?:$|[^a-z])|中[文字英日韩]|国语`)},
	{"en", regexp.MustCompile(`(?i)(?:^|[^a-z])(?:en|eng|english)(?:$|[^a-z])|英[文语]`)},
	{"ja", regexp.MustCompile(`(?i)(?:^|[^a-z])(?:ja|jp|jpn|japanese)(?:$|[^a-z])|日[文语]`)},
	{"ko", regexp.MustCompile(`(?i)(?:^|[^a-z])(?:ko|kr|kor|korean)(?:$|[^a-z])|韩[文语]`)},
	{"fr", regexp.MustCompile(`(?i)(?:^|[^a-z])(?:fr|fre|fra|french)(?:$|[^a-z])|法[文语]`)},
	{"de", regexp.MustCompile(`(?i)(?:^|[^a-z])(?:de|ger|deu|german)(?:$|[^a-z])|德[文语]`)},
	{"es", regexp.MustCompile(`(?i)(?:^|[^a-z])(?:es|spa|spanish)(?:$|[^a-z])|西班牙[文语]`)},
	{"th", regexp.MustCompile(`(?i)(?:^|[^a-z])(?:th|tha|thai)(?:$|[^a-z])|泰[文语]`)},
}

var (
	forcedSubtitle = regexp.MustCompile(`(?i)(?:^|[^a-z])(?:forced|foreign)(?:$|[^a-z])`)
	sdhSubtitle    = regexp.MustCompile(`(?i)(?:^|[^a-z])(?:sdh|cc)(?:$|[^a-z])`)
)

// subtitleTag 认出字幕的语言和用途，例如 zh-CN、en.forced，认不出时为空。
//
// 只看视频名之后的部分；和视频不同名时只看最后两段，免得把片名里的词当成语言。
func subtitleTag(subtitle, video string) string {
	stem := strings.TrimSuffix(subtitle, filepath.Ext(subtitle))
	videoStem := strings.TrimSuffix(video, filepath.Ext(video))
	if rest, ok := strings.CutPrefix(strings.ToLower(stem), strings.ToLower(videoStem)); ok && videoStem != "" {
		stem = rest
	} else if parts := strings.Split(stem, "."); len(parts) > 2 {
		stem = strings.Join(parts[len(parts)-2:], ".")
	} else if len(parts) == 2 {
		stem = parts[1]
	}
	var tags []string
	for _, l := range subtitleLanguages {
		if l.pattern.MatchString(stem) {
			tags = append(tags, l.code)
			break
		}
	}
	if forcedSubtitle.MatchString(stem) {
		tags = append(tags, "forced")
	} else if sdhSubtitle.MatchString(stem) {
		tags = append(tags, "sdh")
	}
	return strings.Join(tags, ".")
}

// subtitleNames 给同一个视频的字幕命名，stem 是视频的新名称，不带扩展名。同语言的从第二条起加序号，idx 和 sub 是一对，序号相同。
func subtitleNames(stem, video string, subtitles []string) []string {
	out := make([]string, len(subtitles))
	count, pairs := map[string]int{}, map[string]int{}
	for i, name := range subtitles {
		ext := filepath.Ext(name)
		tag, n := subtitleTag(name, video), 0
		pair := ""
		if lower := strings.ToLower(ext); lower == ".idx" || lower == ".sub" {
			pair = strings.ToLower(strings.TrimSuffix(name, ext))
			n = pairs[pair]
		}
		if n == 0 {
			count[tag]++
			n = count[tag]
			if pair != "" {
				pairs[pair] = n
			}
		}
		out[i] = stem
		if tag != "" {
			out[i] += "." + tag
		}
		if n > 1 {
			out[i] += fmt.Sprintf(".%d", n)
		}
		out[i] += ext
	}
	return out
}
