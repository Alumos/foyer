package library

import "slices"

const (
	KindMovie  = "movie"
	KindSeries = "series"
)

// Traits 是分类要看的 TMDb 资料。
type Traits struct {
	Kind      string
	Genres    []int
	Type      string // 剧集的节目类型，例如 Documentary
	Language  string // 原语言，ISO 639-1；粤语在 TMDb 里是 cn
	Countries []string
}

// TMDb 的题材编号。
const (
	genreAnimation   = 16
	genreDrama       = 18
	genreDocumentary = 99
	genreMusic       = 10402
	genreReality     = 10764
	genreTalk        = 10767
)

type region int

const (
	regionOther region = iota
	regionChinese
	regionJPKR
	regionWestern
)

var languageRegions = map[string]region{"zh": regionChinese, "cn": regionChinese, "ja": regionJPKR, "ko": regionJPKR}

var countryRegions = map[string]region{
	"CN": regionChinese, "HK": regionChinese, "TW": regionChinese, "MO": regionChinese, "JP": regionJPKR, "KR": regionJPKR,
}

func init() {
	for _, lang := range []string{
		"fr", "de", "es", "pt", "it", "ru", "nl", "sv", "da", "no", "nb", "nn", "fi", "is", "pl", "cs", "sk", "hu", "ro", "bg", "el",
		"uk", "be", "sr", "hr", "bs", "sh", "sl", "mk", "sq", "et", "lv", "lt", "ca", "eu", "gl", "ga", "cy", "mt", "lb",
	} {
		languageRegions[lang] = regionWestern
	}
	for _, country := range []string{
		"US", "CA", "AU", "NZ",
		"GB", "IE", "FR", "DE", "ES", "PT", "IT", "RU", "NL", "BE", "LU", "CH", "AT", "SE", "DK", "NO", "FI", "IS", "PL", "CZ", "SK", "HU",
		"RO", "BG", "GR", "UA", "BY", "MD", "RS", "ME", "HR", "BA", "SI", "MK", "AL", "XK", "EE", "LV", "LT", "MT", "CY", "MC", "AD", "LI",
		"SU", "XC", "XG", "YU", // 苏联、捷克斯洛伐克、东德、南斯拉夫
		"MX", "BR", "AR", "CL", "CO", "PE", "VE", "UY", "PY", "BO", "EC", "CU", "DO", "PR", "GT", "HN", "SV", "NI", "CR", "PA",
	} {
		countryRegions[country] = regionWestern
	}
}

// region 以原语言为主，出品国家补充。country 是起决定作用的国家，由语言决定时为空。
func (t Traits) region() (r region, country string) {
	switch t.Language {
	case "en":
		for _, c := range t.Countries {
			if countryRegions[c] == regionWestern {
				return regionWestern, c
			}
		}
	case "", "xx": // xx 是 TMDb 的“无语言”
	default:
		return languageRegions[t.Language], ""
	}
	if len(t.Countries) == 0 {
		return regionOther, ""
	}
	return countryRegions[t.Countries[0]], t.Countries[0]
}

func (t Traits) genre(id int) bool { return slices.Contains(t.Genres, id) }

func (t Traits) in(want region) bool {
	r, _ := t.region()
	return r == want
}

type categoryRule struct {
	key   string
	match func(Traits) bool
}

// 从上往下匹配，命中就停。规则见 docs/architecture.md 第 10 节，不要改动顺序。
var categoryRules = map[string][]categoryRule{
	KindMovie: {
		{"movie_animation", func(t Traits) bool { return t.genre(genreAnimation) }},
		{"movie_other", func(t Traits) bool {
			return t.genre(genreDocumentary) || len(t.Genres) == 1 && t.Genres[0] == genreMusic
		}},
		{"movie_chinese", func(t Traits) bool { return t.in(regionChinese) }},
		{"movie_jpkr", func(t Traits) bool { return t.in(regionJPKR) }},
		{"movie_western", func(t Traits) bool { return t.in(regionWestern) }},
		{"movie_other", func(Traits) bool { return true }},
	},
	KindSeries: {
		{"series_donghua", func(t Traits) bool { return t.genre(genreAnimation) && t.in(regionChinese) }},
		{"series_anime", func(t Traits) bool {
			_, country := t.region()
			return t.genre(genreAnimation) && (t.Language == "ja" || country == "JP")
		}},
		{"series_docu", func(t Traits) bool { return t.genre(genreDocumentary) || t.Type == "Documentary" }},
		{"series_variety", func(t Traits) bool {
			return (t.genre(genreReality) || t.genre(genreTalk) || t.Type == "Reality" || t.Type == "Talk Show") && !t.genre(genreDrama)
		}},
		{"series_chinese", func(t Traits) bool { return t.in(regionChinese) }},
		{"series_jpkr", func(t Traits) bool { return t.in(regionJPKR) }},
		{"series_western", func(t Traits) bool { return t.in(regionWestern) }},
		{"series_other", func(Traits) bool { return true }},
	},
}

// Classify 返回分类的固定标识。停用的分类跳过，继续往下匹配；兜底的分类不能停用，所以总有结果。
func Classify(t Traits, disabled map[string]bool) string {
	rules := categoryRules[t.Kind]
	for _, rule := range rules {
		if !disabled[rule.key] && rule.match(t) {
			return rule.key
		}
	}
	return rules[len(rules)-1].key
}
