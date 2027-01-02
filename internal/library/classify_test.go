package library

import "testing"

func TestClassify(t *testing.T) {
	const action = 28
	for _, c := range []struct {
		name     string
		traits   Traits
		disabled string
		want     string
	}{
		{"动画先于地区", Traits{KindMovie, []int{action, genreAnimation}, "", "zh", []string{"CN"}}, "", "movie_animation"},
		{"停用动画后按地区", Traits{KindMovie, []int{genreAnimation}, "", "ja", []string{"JP"}}, "movie_animation", "movie_jpkr"},
		{"纪录片", Traits{KindMovie, []int{genreDocumentary}, "", "zh", []string{"CN"}}, "", "movie_other"},
		{"演唱会", Traits{KindMovie, []int{genreMusic}, "", "zh", []string{"TW"}}, "", "movie_other"},
		{"音乐故事片", Traits{KindMovie, []int{genreDrama, genreMusic}, "", "en", []string{"US"}}, "", "movie_western"},
		{"粤语", Traits{KindMovie, []int{action}, "", "cn", []string{"HK"}}, "", "movie_chinese"},
		{"语言先于国家", Traits{KindMovie, []int{action}, "", "zh", []string{"US"}}, "", "movie_chinese"},
		{"韩语", Traits{KindMovie, []int{action}, "", "ko", []string{"KR"}}, "", "movie_jpkr"},
		{"拉美", Traits{KindMovie, []int{genreDrama}, "", "es", []string{"MX"}}, "", "movie_western"},
		{"英语合拍有欧美", Traits{KindMovie, []int{action}, "", "en", []string{"CN", "US"}}, "", "movie_western"},
		{"英语没有欧美", Traits{KindMovie, []int{action}, "", "en", []string{"HK", "JP"}}, "", "movie_chinese"},
		{"英语印度片", Traits{KindMovie, []int{action}, "", "en", []string{"IN"}}, "", "movie_other"},
		{"印地语", Traits{KindMovie, []int{action}, "", "hi", []string{"IN", "US"}}, "", "movie_other"},
		{"没有语言取第一个国家", Traits{KindMovie, []int{action}, "", "xx", []string{"JP", "US"}}, "", "movie_jpkr"},
		{"什么都没有", Traits{Kind: KindMovie}, "", "movie_other"},

		{"国产动画", Traits{KindSeries, []int{genreAnimation}, "Scripted", "zh", []string{"CN"}}, "", "series_donghua"},
		{"日番", Traits{KindSeries, []int{genreAnimation}, "Scripted", "ja", []string{"JP"}}, "", "series_anime"},
		{"英语但由日本出品的动画", Traits{KindSeries, []int{genreAnimation}, "Scripted", "en", []string{"JP"}}, "", "series_anime"},
		{"英语日美合拍动画", Traits{KindSeries, []int{genreAnimation}, "Scripted", "en", []string{"US", "JP"}}, "", "series_anime"},
		{"英语欧美动画", Traits{KindSeries, []int{genreAnimation}, "Scripted", "en", []string{"US", "KR"}}, "", "series_western"},
		{"韩日合拍的韩语动画", Traits{KindSeries, []int{genreAnimation}, "Scripted", "ko", []string{"KR", "JP"}}, "", "series_jpkr"},
		{"英语日美合拍真人剧", Traits{KindSeries, []int{genreDrama}, "Scripted", "en", []string{"JP", "US"}}, "", "series_western"},
		{"韩国动画", Traits{KindSeries, []int{genreAnimation}, "Scripted", "ko", []string{"KR"}}, "", "series_jpkr"},
		{"纪录片看节目类型", Traits{KindSeries, nil, "Documentary", "zh", []string{"CN"}}, "", "series_docu"},
		{"综艺", Traits{KindSeries, []int{genreReality}, "Reality", "ko", []string{"KR"}}, "", "series_variety"},
		{"带剧情的不算综艺", Traits{KindSeries, []int{genreReality, genreDrama}, "Reality", "ko", []string{"KR"}}, "", "series_jpkr"},
		{"台剧", Traits{KindSeries, []int{genreDrama}, "Scripted", "zh", []string{"TW"}}, "", "series_chinese"},
		{"英剧", Traits{KindSeries, []int{genreDrama}, "Miniseries", "en", []string{"GB"}}, "", "series_western"},
		{"泰剧", Traits{KindSeries, []int{genreDrama}, "Scripted", "th", []string{"TH"}}, "", "series_other"},
		{"停用日番后按地区", Traits{KindSeries, []int{genreAnimation}, "Scripted", "ja", []string{"JP"}}, "series_anime", "series_jpkr"},
	} {
		if got := Classify(c.traits, map[string]bool{c.disabled: true}); got != c.want {
			t.Errorf("%s：%s，应为 %s", c.name, got, c.want)
		}
	}
}
