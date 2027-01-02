package library

import (
	"slices"
	"strings"
	"testing"

	"github.com/Alumos/foyer/internal/probe"
)

func TestVideoNames(t *testing.T) {
	uhd := probe.Video{Codec: "hevc", Width: 3840, Height: 2160}
	atmos := probe.Audio{Codec: "truehd", Profile: "Dolby TrueHD + Dolby Atmos", Channels: 8}
	film := namedWork{KindMovie, "某片：续集", 2026, 12}
	show := namedWork{KindSeries, "某剧", 2024, 34}
	for _, c := range []struct {
		name         string
		work         namedWork
		original     string
		info         *MediaInfo
		season       int
		episode, end int
		disc         bool
		want         string
	}{
		{"以探测为准", film, "某片 (2026) - 2160p.Ultra HD BluRay.Remux.DV.HDR.H.265.TrueHD Dolby Atmos 7.1-XH.mkv",
			&MediaInfo{Info: probe.Info{Video: []probe.Video{uhd}, HDR: []string{"DV", "HDR10"}, Audio: []probe.Audio{{Codec: "ac3", Channels: 6, Default: true}, atmos}}},
			0, 0, 0, false, "某片：续集 (2026) {tmdb-12} - 2160p.Remux.DV.HDR10.H.265.TrueHD.Atmos.7.1-XH.mkv"},
		{"文件名写了 DV 但实际没有", film, "某片.Some.Film.2026.2160p.IMAX.CORE.BluRay.DV.HDR.HEVC.TrueHD.7.1Atmos-A@B.iso",
			&MediaInfo{Info: probe.Info{Video: []probe.Video{uhd}, HDR: []string{"HDR10+", "HDR10"}, Audio: []probe.Audio{atmos}}},
			0, 0, 0, false, "某片：续集 (2026) {tmdb-12} - IMAX.2160p.BluRay.HDR10+.H.265.TrueHD.Atmos.7.1-A@B.bluray.iso"},
		{"SDR 不写 HDR", film, "某片.2026.2160p.HDR.x265.mkv",
			&MediaInfo{Info: probe.Info{Video: []probe.Video{{Codec: "h264", Width: 1920, Height: 800}}, Audio: []probe.Audio{{Codec: "aac", Channels: 2}}}},
			0, 0, 0, false, "某片：续集 (2026) {tmdb-12} - 1080p.H.264.AAC.2.0.mkv"},
		{"没探测到就用文件名里的", film, "某片.2026.1080p.WEB-DL.H264.DDP5.1-ABC.mp4", nil, 0, 0, 0, false,
			"某片：续集 (2026) {tmdb-12} - 1080p.WEB-DL.H.264.DDP-ABC.mp4"},
		{"什么都没有", namedWork{KindMovie, "某片", 0, 12}, "某片.mkv", nil, 0, 0, 0, false, "某片 {tmdb-12}.mkv"},
		{"原盘没有扩展名", film, "某片 2026 2160p BluRay", nil, 0, 0, 0, true, "某片：续集 (2026) {tmdb-12} - 2160p.BluRay"},
		{"剧集", show, "某剧.S01E02.1080p.WEB-DL.mkv", nil, 1, 2, 0, false, "某剧 (2024) - S01E02 - 1080p.WEB-DL.mkv"},
		{"多集", show, "某剧.S01E02-E03.mkv", nil, 1, 2, 3, false, "某剧 (2024) - S01E02-E03.mkv"},
		{"特别篇", show, "某剧.S00E01.mkv", nil, 0, 1, 0, false, "某剧 (2024) - S00E01.mkv"},
		{"集数过千", show, "某剧.S01E1071.mkv", nil, 1, 1071, 0, false, "某剧 (2024) - S01E1071.mkv"},
	} {
		label := versionLabel(Parse(nil, c.original).Version, c.info)
		if got := c.work.stem(c.season, c.episode, c.end, label) + videoExt(c.original, c.disc); got != c.want {
			t.Errorf("%s：\n得到 %s\n应为 %s", c.name, got, c.want)
		}
	}
	if got := film.folder(); got != "某片：续集 (2026) {tmdb-12}" || !strings.HasPrefix(film.stem(0, 0, 0, "x"), got+" - ") {
		t.Errorf("文件夹 %s", got)
	}
	if got := numbered("甲", 1) + numbered("甲", 2); got != "甲甲 (2)" {
		t.Errorf("序号 %s", got)
	}
	if seasonFolder(0) != "Season 00" || seasonFolder(12) != "Season 12" {
		t.Error("季文件夹不对")
	}
}

func TestCleanName(t *testing.T) {
	for in, want := range map[string]string{
		"a/b\\c: d?": "a／b＼c： d？", "  多  空格 ": "多 空格", "结尾有点...": "结尾有点", "换\n行": "换行",
	} {
		if got := cleanName(in, 100); got != want {
			t.Errorf("%q → %q，应为 %q", in, got, want)
		}
	}
	// 很长的片名也放得进一个文件名，而且不会截断半个字。
	long := namedWork{KindMovie, strings.Repeat("长", 200), 2026, 1234567}
	name := numbered(long.stem(0, 0, 0, strings.Repeat("标", 100)), 12) + ".zh-CN.forced.12.srt"
	if len(name) > 255 || strings.ContainsRune(name, '\uFFFD') {
		t.Errorf("名称有 %d 字节：%s", len(name), name)
	}
}

func TestSubtitleNames(t *testing.T) {
	got := subtitleNames("新名", "某片.2026.mkv", []string{
		"某片.2026.chs.srt", "某片.2026.简英双语.ass", "某片.2026.cht.srt", "某片.2026.eng.forced.srt", "某片.2026.en.srt", "某片.2026.srt", "别的名字-XH.chs.srt",
		"某片.2026.jpn.idx", "某片.2026.jpn.sub", "The.Chi.Story.2020.x264.srt",
	})
	want := []string{"新名.zh-CN.srt", "新名.zh-CN.2.ass", "新名.zh-TW.srt", "新名.en.forced.srt", "新名.en.srt", "新名.srt", "新名.zh-CN.3.srt",
		"新名.ja.idx", "新名.ja.sub", "新名.2.srt"}
	if !slices.Equal(got, want) {
		t.Errorf("\n得到 %q\n应为 %q", got, want)
	}
}
