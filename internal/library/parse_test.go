package library

import (
	_ "embed"
	"fmt"
	"reflect"
	"strings"
	"testing"
)

//go:embed testdata/names.txt
var nameSamples string

// 每次改规则都跑一遍全部样本：go test -run TestNames -v 会按类别给出成功率。
func TestNames(t *testing.T) {
	section := ""
	var order []string
	total, passed := map[string]int{}, map[string]int{}
	for line := range strings.Lines(nameSamples) {
		line = strings.TrimSpace(line)
		if name, ok := strings.CutPrefix(line, "## "); ok {
			section = name
			order = append(order, name)
			continue
		}
		if line == "" || line[0] == '#' {
			continue
		}
		path, want, ok := strings.Cut(line, " => ")
		if !ok {
			t.Fatalf("样本写错了：%s", line)
		}
		total[section]++
		folders := strings.Split(path, "/")
		got := Parse(folders[:len(folders)-1], folders[len(folders)-1])
		if problem := compareSample(got, strings.Split(want, " | ")); problem != "" {
			t.Errorf("%s\n\t%s\n\t%+v", path, problem, got)
			continue
		}
		passed[section]++
	}
	all, good := 0, 0
	for _, name := range order {
		t.Logf("%s：%d/%d", name, passed[name], total[name])
		all, good = all+total[name], good+passed[name]
	}
	t.Logf("合计：%d/%d，成功率 %.1f%%", good, all, 100*float64(good)/float64(all))
}

func compareSample(got Parsed, want []string) string {
	expect := Parsed{Season: -1, Episode: -1}
	year := 0
	for _, field := range want[1:] {
		switch {
		case field == "special":
			expect.Special = true
		case field == "extra":
			expect.Extra = true
		case field == "unclear":
			expect.SeasonUnclear = true
		case strings.HasPrefix(field, "tmdb"):
			fmt.Sscanf(field, "tmdb%d", &expect.TMDbID)
		case field[0] == 'y':
			fmt.Sscanf(field, "y%d", &year)
		case field[0] == 's':
			fmt.Sscanf(field, "s%d", &expect.Season)
		case field[0] == 'e':
			fmt.Sscanf(field, "e%d-%d", &expect.Episode, &expect.EpisodeEnd)
		case field[0] == 'd':
			expect.AirDate = field[1:]
		case field[0] == 'v':
			have := reflect.ValueOf(got.Version)
			for _, v := range strings.Split(field[1:], ",") {
				found := strings.HasSuffix(v, "?")
				for i := range have.NumField() {
					found = found || have.Field(i).String() == v
				}
				if !found {
					return "版本里没有 " + v
				}
			}
		}
	}
	if want[0] == "none" {
		if len(got.Guesses) > 0 {
			return "不该认出片名"
		}
	} else {
		titles := strings.Split(want[0], " / ")
		if len(got.Guesses) == 0 || len(got.Guesses[0].Titles) < len(titles) || !reflect.DeepEqual(got.Guesses[0].Titles[:len(titles)], titles) {
			return fmt.Sprintf("片名应为 %q", titles)
		}
		if got.Guesses[0].Year != year {
			return fmt.Sprintf("年份应为 %d", year)
		}
	}
	got.Guesses, got.AsMovie, got.Series, got.Version = nil, nil, false, Version{}
	if !reflect.DeepEqual(got, expect) {
		return fmt.Sprintf("应为 %+v", expect)
	}
	return ""
}

func TestNumber(t *testing.T) {
	for s, want := range map[string]int{"12": 12, "三": 3, "十": 10, "十二": 12, "二十": 20, "三十六": 36, "一百零五": 105, "": -1, "x": -1} {
		if got := number(s); got != want {
			t.Errorf("%q → %d，应为 %d", s, got, want)
		}
	}
}
