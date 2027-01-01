package library

import "testing"

func TestParseName(t *testing.T) {
	for name, want := range map[string]struct {
		title string
		year  int
	}{
		"City.Walk.2023.1080p.WEB-DL.mkv":  {"City Walk", 2023},
		"海边的夏天 (2022) 2160p.mp4":           {"海边的夏天", 2022},
		"山中一日【2021】.mkv":                   {"山中一日", 2021},
		"2012.2009.BluRay.mkv":             {"2012", 2009},
		"1917.mkv":                         {"1917", 0},
		"没有年份的影片.mkv":                      {"没有年份的影片", 0},
		"some_home_video-20240101-raw.mov": {"some home video-20240101-raw", 0},
		".mkv":                             {".mkv", 0},
	} {
		if title, year := parseName(name); title != want.title || year != want.year {
			t.Errorf("%s → %q %d，应为 %q %d", name, title, year, want.title, want.year)
		}
	}
}
