package probe

import (
	"cmp"
	"encoding/binary"
	"fmt"
	"io"
	"slices"
	"strings"
	"time"
)

// MaxPlaylists 是一套原盘最多读的播放列表数。更多的多半是防拷盘，里面混着成百上千个假列表。
const MaxPlaylists = 100

var (
	errNotDisc  = fmt.Errorf("%w: 不是蓝光原盘", ErrUnreadable)
	errPlaylist = fmt.Errorf("%w: 播放列表损坏", ErrUnreadable)
)

// Playlist 是原盘里的一个播放列表（.mpls）。
type Playlist struct {
	Name  string // 例如 00800
	Items []PlayItem
	// 各轨道的语言，键是轨道在 m2ts 里的编号。m2ts 本身通常不写语言。
	Languages map[int]string
}

// PlayItem 是播放列表里的一段，时间单位是 1/45000 秒。
type PlayItem struct {
	Clip    string // 例如 00001，对应 STREAM/00001.m2ts
	In, Out uint32
}

func (p Playlist) Duration() (d time.Duration) {
	for _, i := range p.Items {
		d += time.Duration(i.Out-i.In) * time.Second / 45000
	}
	return d
}

// Clips 返回用到的视频，不重复。
func (p Playlist) Clips() []string {
	var clips []string
	for _, i := range p.Items {
		if !slices.Contains(clips, i.Clip) {
			clips = append(clips, i.Clip)
		}
	}
	return clips
}

// Longest 返回播放时间最长的视频。
func (p Playlist) Longest() string {
	total := map[string]uint32{}
	for _, i := range p.Items {
		total[i.Clip] += i.Out - i.In
	}
	return slices.MaxFunc(p.Clips(), func(a, b string) int { return cmp.Compare(total[a], total[b]) })
}

// ParsePlaylist 解析 .mpls 文件。
func ParsePlaylist(name string, data []byte) (p Playlist, err error) {
	defer func() {
		if recover() != nil { // 内容不完整
			err = errPlaylist
		}
	}()
	if string(data[:4]) != "MPLS" {
		return p, errPlaylist
	}
	be := binary.BigEndian
	p = Playlist{Name: name, Languages: map[int]string{}}
	at := data[be.Uint32(data[8:]):]
	count := be.Uint16(at[6:])
	at = at[10:]
	for range count {
		item := at[2 : 2+be.Uint16(at)]
		at = at[2+len(item):]
		i := PlayItem{Clip: string(item[:5]), In: be.Uint32(item[12:]), Out: be.Uint32(item[16:])}
		if i.Out < i.In {
			return p, errPlaylist
		}
		p.Items = append(p.Items, i)
		streams := item[32:]
		if item[10]&0x10 != 0 { // 多角度，后面每个角度 10 字节
			streams = streams[2+10*(int(streams[0])-1):]
		}
		p.languages(streams)
	}
	if len(p.Items) == 0 {
		return p, errPlaylist
	}
	return p, nil
}

// languages 读一段的轨道表。依次是视频、音轨、字幕，后面的用不到。
func (p *Playlist) languages(table []byte) {
	count := int(table[4]) + int(table[5]) + int(table[6])
	at := table[16:]
	for range count {
		entry := at[1 : 1+at[0]]
		at = at[1+len(entry):]
		attr := at[1 : 1+at[0]]
		at = at[1+len(attr):]
		// 类型 1 的轨道就在这一段的 m2ts 里，其他类型在别的文件里。
		if entry[0] != 1 {
			continue
		}
		lang := ""
		switch kind := attr[0]; {
		case kind == 0x03 || kind == 0x04 || kind >= 0x80 && kind <= 0x86 || kind == 0xA1 || kind == 0xA2 || kind == 0x92:
			lang = string(attr[2:5])
		case kind == 0x90 || kind == 0x91:
			lang = string(attr[1:4])
		default:
			continue
		}
		p.Languages[int(binary.BigEndian.Uint16(entry[1:]))] = lang
	}
}

// MainPlaylist 找正片：最长的一个。反复播放同一段的是菜单背景或假列表，不算。
func MainPlaylist(lists []Playlist) (Playlist, bool) {
	lists = slices.DeleteFunc(slices.Clone(lists), func(p Playlist) bool {
		seen := map[PlayItem]bool{}
		for _, i := range p.Items {
			if seen[i] {
				return true
			}
			seen[i] = true
		}
		return p.Duration() == 0
	})
	if len(lists) == 0 {
		return Playlist{}, false
	}
	// 一样长的，取段数少、轨道多的。
	return slices.MinFunc(lists, func(a, b Playlist) int {
		return cmp.Or(cmp.Compare(b.Duration().Round(time.Second), a.Duration().Round(time.Second)),
			len(a.Clips())-len(b.Clips()), len(b.Languages)-len(a.Languages), strings.Compare(a.Name, b.Name))
	}), true
}

// Disc 是一个蓝光 ISO 里的正片。
type Disc struct {
	Main Playlist
	// 正片的 m2ts，分成几段时是最长的一段。
	Video *io.SectionReader
}

// OpenISO 读蓝光 ISO 的目录，找出正片。
func OpenISO(r io.ReaderAt) (d Disc, err error) {
	defer recoverBad(&err)
	u, err := openUDF(r)
	if err != nil {
		return d, err
	}
	root, err := u.list(u.root)
	if err != nil {
		return d, err
	}
	dir, ok := root["BDMV"]
	if !ok {
		return d, errNotDisc
	}
	bdmv, err := u.list(dir)
	if err != nil {
		return d, err
	}
	files, err := u.list(bdmv["PLAYLIST"])
	if err != nil {
		return d, err
	}
	var lists []Playlist
	for name, f := range files {
		id, ok := strings.CutSuffix(name, ".MPLS")
		if !ok || f.size > maxDir {
			continue
		}
		data := make([]byte, f.size)
		if n, err := f.ReadAt(data, 0); n < len(data) {
			return d, err
		}
		if p, err := ParsePlaylist(id, data); err == nil {
			lists = append(lists, p)
		}
	}
	main, ok := MainPlaylist(lists)
	if !ok {
		return d, fmt.Errorf("%w: 没有播放列表", errNotDisc)
	}
	streams, err := u.list(bdmv["STREAM"])
	if err != nil {
		return d, err
	}
	f, ok := streams[main.Longest()+".M2TS"]
	if !ok {
		return d, fmt.Errorf("%w: 原盘不完整，缺少正片", ErrUnreadable)
	}
	d.Main, d.Video = main, io.NewSectionReader(f, 0, f.size)
	return d, nil
}
