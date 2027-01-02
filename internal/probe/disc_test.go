package probe

import (
	"bytes"
	"encoding/binary"
	"errors"
	"io"
	"slices"
	"testing"
	"time"
)

// mpls 造一个播放列表，items 是 视频编号、起止秒数，languages 是音轨编号到语言。
func mpls(languages map[int]string, items ...any) []byte {
	be := binary.BigEndian
	var body []byte
	for i := 0; i < len(items); i += 3 {
		item := []byte(items[i].(string) + "M2TS")
		item = append(item, 0, 1, 0) // 连接方式、时钟编号
		item = be.AppendUint32(item, uint32(items[i+1].(int)*45000))
		item = be.AppendUint32(item, uint32(items[i+2].(int)*45000))
		item = append(item, make([]byte, 12)...)
		table := []byte{0, 0, 0, 0, 1, byte(len(languages)), 0, 0, 0, 0, 0, 0, 0, 0, 0, 0}
		table = append(table, 9, 1, 0x10, 0x11, 0, 0, 0, 0, 0, 0, 5, 0x24, 0x81, 0, 0, 0)
		for pid, lang := range languages {
			table = append(table, 9, 1, byte(pid>>8), byte(pid), 0, 0, 0, 0, 0, 0, 5, 0x83, 0x61)
			table = append(table, lang...)
		}
		item = append(item, table...)
		body = append(be.AppendUint16(body, uint16(len(item))), item...)
	}
	out := append([]byte("MPLS0300"), 0, 0, 0, 20, 0, 0, 0, 0, 0, 0, 0, 0)
	out = be.AppendUint32(out, uint32(len(body)+6))
	out = append(out, 0, 0)
	out = be.AppendUint16(out, uint16(len(items)/3))
	return append(append(out, 0, 0), body...)
}

func TestMainPlaylist(t *testing.T) {
	list := func(name string, items ...any) Playlist {
		t.Helper()
		p, err := ParsePlaylist(name, mpls(map[int]string{0x1100: "eng"}, items...))
		if err != nil {
			t.Fatal(err)
		}
		return p
	}
	menu := list("00001", "00009", 0, 30)
	loop := list("00002", "00009", 0, 5000, "00009", 0, 5000)
	film := list("00800", "00001", 10, 7210)
	same := list("00801", "00001", 10, 7210)
	split := list("00900", "00001", 0, 7000, "00002", 0, 300)
	chapters := list("00901", "00001", 0, 4000, "00001", 4000, 8000)
	for _, c := range []struct {
		name  string
		lists []Playlist
		want  string
		clips []string
	}{
		{"最长的，假列表不算", []Playlist{menu, loop, same, film}, "00800", []string{"00001"}},
		{"分成几段", []Playlist{menu, film, split}, "00900", []string{"00001", "00002"}},
		{"同一个文件分几次播", []Playlist{film, chapters}, "00901", []string{"00001"}},
	} {
		got, ok := MainPlaylist(c.lists)
		if !ok || got.Name != c.want || !slices.Equal(got.Clips(), c.clips) || got.Longest() != "00001" {
			t.Errorf("%s：%+v", c.name, got)
		}
	}
	if film.Duration() != 2*time.Hour || film.Languages[0x1100] != "eng" {
		t.Errorf("%s %v", film.Duration(), film.Languages)
	}
	if _, ok := MainPlaylist([]Playlist{loop}); ok {
		t.Error("只有假列表时不该有正片")
	}
	whole := mpls(nil, "00001", 0, 10)
	for n := range whole {
		if _, err := ParsePlaylist("x", whole[:n]); !errors.Is(err, ErrUnreadable) {
			t.Fatalf("截到 %d 字节：%v", n, err)
		}
	}
}

// image 造一个 UDF 2.50 镜像：目录在元数据分区里，文件内容在物理分区里。
type image struct {
	data []byte
	meta int64 // 元数据分区已经用掉的块
	next int64 // 物理分区已经用掉的块
}

const (
	partStart = 300
	metaFile  = 0  // 元数据文件的记录，在物理分区里的块号
	metaStart = 10 // 元数据文件的内容
)

func (m *image) at(block int64) []byte {
	if need := int((block + 1) * sector); len(m.data) < need {
		m.data = append(m.data, make([]byte, need-len(m.data))...)
	}
	return m.data[block*sector : (block+1)*sector]
}

// entry 写一条文件记录，内容和记录在同一个分区，位置是若干对“长度、块号”。
func (m *image) entry(block int64, dir bool, size int64, shorts ...uint32) {
	b := m.at(block)
	le.PutUint16(b, 266)
	if dir {
		b[27] = 4
	} else {
		b[27] = 5
	}
	le.PutUint64(b[56:], uint64(size))
	le.PutUint32(b[212:], uint32(len(shorts)*4))
	for i, n := range shorts {
		le.PutUint32(b[216+i*4:], n)
	}
}

// file 写一个文件，内容分成两段、各在不同的地方，返回它的记录在元数据分区里的块号。
func (m *image) file(content []byte) int64 {
	blocks := int64(len(content)+sector-1) / sector
	half := blocks / 2
	where := m.next
	for i := range blocks {
		at := where + i
		if i >= half {
			at++ // 中间空一块
		}
		copy(m.at(partStart+at), content[i*sector:])
	}
	m.next += blocks + 1
	id := m.meta
	m.meta++
	block := partStart + metaStart + id
	if half == 0 {
		m.longEntry(block, int64(len(content)), uint32(len(content)), uint32(where+1))
	} else {
		m.longEntry(block, int64(len(content)), uint32(half*sector), uint32(where), uint32(int64(len(content))-half*sector), uint32(where+half+1))
	}
	return id
}

// longEntry 的内容在物理分区，所以用带分区号的 long_ad。
func (m *image) longEntry(block, size int64, pairs ...uint32) {
	b := m.at(block)
	le.PutUint16(b, 266)
	b[27] = 5
	le.PutUint16(b[34:], 1)
	le.PutUint64(b[56:], uint64(size))
	le.PutUint32(b[212:], uint32(len(pairs)/2*16))
	for i := 0; i < len(pairs); i += 2 {
		le.PutUint32(b[216+i*8:], pairs[i])
		le.PutUint32(b[220+i*8:], pairs[i+1])
	}
}

func (m *image) dir(names []string, ids []int64) int64 {
	var data []byte
	add := func(flags byte, name string, id int64) {
		b := make([]byte, 38)
		le.PutUint16(b, 257)
		b[18] = flags
		encoded := []byte{}
		if name != "" {
			encoded = append([]byte{8}, name...)
		}
		b[19] = byte(len(encoded))
		le.PutUint32(b[20:], sector)
		le.PutUint32(b[24:], uint32(id))
		le.PutUint16(b[28:], 1)
		b = append(b, encoded...)
		data = append(data, append(b, make([]byte, (4-len(b)%4)%4)...)...)
	}
	add(8|2, "", 0)
	for i, name := range names {
		add(0, name, ids[i])
	}
	content := m.meta
	m.meta += int64(len(data)+sector-1) / sector
	for i := int64(0); i*sector < int64(len(data)); i++ {
		copy(m.at(partStart+metaStart+content+i), data[i*sector:])
	}
	id := m.meta
	m.meta++
	m.entry(partStart+metaStart+id, true, int64(len(data)), uint32(len(data)), uint32(content))
	return id
}

func (m *image) finish(root int64) []byte {
	anchor := m.at(256)
	le.PutUint16(anchor, 2)
	le.PutUint32(anchor[16:], 16*sector)
	le.PutUint32(anchor[20:], 32)
	part := m.at(32)
	le.PutUint16(part, 5)
	le.PutUint32(part[188:], partStart)
	volume := m.at(33)
	le.PutUint16(volume, 6)
	le.PutUint32(volume[212:], sector)
	le.PutUint32(volume[252:], uint32(m.meta))
	le.PutUint16(volume[256:], 1)
	le.PutUint32(volume[268:], 2)
	copy(volume[440:], []byte{1, 6, 1, 0, 0, 0, 2, 64})
	copy(volume[440+6+5:], "*UDF Metadata Partition")
	le.PutUint32(volume[440+6+40:], metaFile)
	le.PutUint16(m.at(34), 8)
	set := m.at(partStart + metaStart + m.meta)
	le.PutUint16(set, 256)
	le.PutUint32(set[404:], uint32(root))
	le.PutUint16(set[408:], 1)
	m.meta++
	m.entry(partStart+metaFile, false, m.meta*sector, uint32(m.meta*sector), metaStart)
	return m.data
}

func TestOpenISO(t *testing.T) {
	film := bytes.Repeat([]byte("正片"), 2000)
	m := &image{next: 100}
	main := m.dir([]string{"BDMV"}, []int64{m.dir([]string{"PLAYLIST", "STREAM"}, []int64{
		m.dir([]string{"00000.mpls", "00800.mpls", "坏.mpls"}, []int64{m.file(mpls(nil, "00002", 0, 20)), m.file(mpls(map[int]string{0x1100: "zho"}, "00001", 0, 3600)), m.file([]byte("x"))}),
		m.dir([]string{"00001.m2ts", "00002.m2ts"}, []int64{m.file(film), m.file([]byte("菜单"))}),
	})})
	data := m.finish(main)

	d, err := OpenISO(bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	got, err := io.ReadAll(d.Video)
	if err != nil || !bytes.Equal(got, film) || d.Main.Name != "00800" || d.Main.Languages[0x1100] != "zho" {
		t.Errorf("读到 %d 字节，应为 %d，%+v，%v", len(got), len(film), d.Main, err)
	}

	// 损坏的镜像只能报错，不能崩溃或者一直读。
	for at := 32 * sector; at < len(data); at += 97 {
		if at > 36*sector && at < 256*sector {
			continue
		}
		bad := slices.Clone(data)
		for i := range min(8, len(bad)-at) {
			bad[at+i] ^= 0xFF
		}
		if _, err := OpenISO(bytes.NewReader(bad)); err != nil && !errors.Is(err, ErrUnreadable) && !errors.Is(err, io.EOF) {
			t.Fatalf("改坏 %d：%v", at, err)
		}
	}
	for _, c := range []struct {
		name string
		data []byte
	}{{"不是镜像", make([]byte, 300*sector)}, {"太短", []byte("x")}, {"没有 BDMV", (&image{next: 100}).finishEmpty()}} {
		if _, err := OpenISO(bytes.NewReader(c.data)); !errors.Is(err, ErrUnreadable) {
			t.Errorf("%s：%v", c.name, err)
		}
	}
}

func (m *image) finishEmpty() []byte {
	return m.finish(m.dir([]string{"VIDEO_TS"}, []int64{m.dir(nil, nil)}))
}
