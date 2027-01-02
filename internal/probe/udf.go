package probe

import (
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"strings"
	"unicode/utf16"
)

// 蓝光 ISO 用的是 UDF 2.50。这里按 ECMA-167 和 UDF 2.50 只读目录和文件位置。

const (
	sector = 2048
	// 一个目录最多读这么大，损坏的镜像可能写着离谱的大小。
	maxDir = 16 << 20
)

var (
	errNotUDF = fmt.Errorf("%w: 不是 UDF 镜像", ErrUnreadable)
	errBadUDF = fmt.Errorf("%w: UDF 镜像的目录损坏", ErrUnreadable)
	le        = binary.LittleEndian
)

type extent struct{ at, size int64 } // 在镜像里的字节位置，at 为 -1 时内容全是 0

// isoFile 是镜像里的一个文件，由一段或几段拼成。
type isoFile struct {
	r       io.ReaderAt
	size    int64
	extents []extent
	dir     bool
}

func (f isoFile) ReadAt(p []byte, off int64) (n int, err error) {
	for _, x := range f.extents {
		if off >= x.size {
			off -= x.size
			continue
		}
		part := p[n:min(int64(len(p)), int64(n)+x.size-off)]
		if x.at < 0 {
			clear(part)
		} else if k, err := f.r.ReadAt(part, x.at+off); k < len(part) {
			return n + k, err
		}
		n, off = n+len(part), 0
		if n == len(p) {
			return n, nil
		}
	}
	return n, io.EOF
}

type udf struct {
	r     io.ReaderAt
	parts []func(block int64) int64 // 分区里的块号换算成镜像里的字节位置，-1 表示不存在
	root  isoFile
}

// openUDF 读出根目录。内容损坏时切片可能越界，统一当作读不出。
func openUDF(r io.ReaderAt) (u *udf, err error) {
	defer recoverBad(&err)
	u = &udf{r: r}
	anchor, err := u.sector(256 * sector)
	if errors.Is(err, io.EOF) || err == nil && le.Uint16(anchor) != 2 {
		return nil, errNotUDF
	}
	if err != nil {
		return nil, err
	}
	starts := map[uint16]int64{}
	var volume []byte
	at := int64(le.Uint32(anchor[20:])) * sector
	for range min(le.Uint32(anchor[16:])/sector, 64) {
		d, err := u.sector(at)
		if err != nil {
			return nil, err
		}
		at += sector
		tag := le.Uint16(d)
		if tag == 5 {
			starts[le.Uint16(d[22:])] = int64(le.Uint32(d[188:])) * sector
		} else if tag == 6 {
			volume = d
		} else if tag == 8 {
			break
		}
	}
	if volume == nil || le.Uint32(volume[212:]) != sector {
		return nil, errNotUDF
	}
	maps := volume[440:]
	for range min(le.Uint32(volume[268:]), 8) {
		switch {
		case maps[0] == 1:
			start := starts[le.Uint16(maps[4:])]
			u.parts = append(u.parts, func(block int64) int64 { return start + block*sector })
		case maps[0] == 2 && strings.HasPrefix(string(maps[5:28]), "*UDF Metadata"):
			// 目录集中放在一个元数据文件里，块号是文件内的位置。
			start := starts[le.Uint16(maps[38:])]
			u.parts = append(u.parts, func(block int64) int64 { return start + block*sector })
			part := len(u.parts) - 1
			meta, err := u.file(part, int64(le.Uint32(maps[40:])))
			if err != nil {
				return nil, err
			}
			u.parts[part] = meta.locate
		default:
			return nil, errBadUDF
		}
		maps = maps[maps[1]:]
	}
	set, err := u.read(volume[248:])
	if err != nil {
		return nil, err
	}
	if le.Uint16(set) != 256 {
		return nil, errBadUDF
	}
	u.root, err = u.open(set[400:])
	return u, err
}

func recoverBad(err *error) {
	if recover() != nil {
		*err = errBadUDF
	}
}

func (f isoFile) locate(block int64) int64 {
	off := block * sector
	for _, x := range f.extents {
		if off < x.size {
			return x.at + off
		}
		off -= x.size
	}
	return -1
}

func (u *udf) sector(at int64) ([]byte, error) {
	if at < 0 {
		return nil, errBadUDF
	}
	b := make([]byte, sector)
	if n, err := u.r.ReadAt(b, at); n < sector {
		return nil, err
	}
	return b, nil
}

// read 读 long_ad 指向的一块，open 读它指向的文件。
func (u *udf) read(ad []byte) ([]byte, error) {
	return u.sector(u.parts[le.Uint16(ad[8:])](int64(le.Uint32(ad[4:]))))
}

func (u *udf) open(ad []byte) (isoFile, error) {
	return u.file(int(le.Uint16(ad[8:])), int64(le.Uint32(ad[4:])))
}

func (u *udf) file(part int, block int64) (isoFile, error) {
	at := u.parts[part](block)
	entry, err := u.sector(at)
	if err != nil {
		return isoFile{}, err
	}
	head := 176
	switch le.Uint16(entry) {
	case 261:
	case 266: // 扩展文件记录
		head = 216
	default:
		return isoFile{}, errBadUDF
	}
	f := isoFile{r: u.r, size: int64(le.Uint64(entry[56:])), dir: entry[27] == 4}
	from := head + int(le.Uint32(entry[head-8:]))
	ads := entry[from : from+int(le.Uint32(entry[head-4:]))]
	kind := le.Uint16(entry[34:]) & 7
	if kind == 3 { // 内容直接写在记录里
		f.extents = []extent{{at + int64(from), f.size}}
		return f, nil
	}
	step := 8
	if kind == 1 {
		step = 16
	} else if kind != 0 {
		return isoFile{}, errBadUDF
	}
	left, chained := f.size, 0
	for left > 0 && len(ads) >= step {
		size, pos, in := int64(le.Uint32(ads)), int64(le.Uint32(ads[4:])), part
		if kind == 1 {
			in = int(le.Uint16(ads[8:]))
		}
		typ := size >> 30
		size &= 1<<30 - 1
		ads = ads[step:]
		if size == 0 {
			break
		}
		start := int64(-1)
		if typ != 2 { // 2 是没有分配也没有写过的空洞
			if start = u.parts[in](pos); start < 0 {
				return isoFile{}, errBadUDF
			}
		}
		if typ == 3 { // 位置表接在另一块里
			if chained++; chained > 1000 {
				return isoFile{}, errBadUDF
			}
			next, err := u.sector(start)
			if err != nil {
				return isoFile{}, err
			}
			ads = next[24 : 24+le.Uint32(next[20:])]
			continue
		}
		if typ == 1 { // 分配了但没有写过
			start = -1
		}
		size = min(size, left)
		f.extents = append(f.extents, extent{start, size})
		left -= size
	}
	if left > 0 {
		return isoFile{}, errBadUDF
	}
	return f, nil
}

// list 列出目录，名称统一成大写。
func (u *udf) list(dir isoFile) (out map[string]isoFile, err error) {
	defer recoverBad(&err)
	if dir.size > maxDir {
		return nil, errBadUDF
	}
	data := make([]byte, dir.size)
	if n, err := dir.ReadAt(data, 0); n < len(data) {
		return nil, err
	}
	out = map[string]isoFile{}
	for len(data) >= 38 {
		if le.Uint16(data) != 257 {
			return nil, errBadUDF
		}
		flags, length := data[18], int(data[19])
		from := 38 + int(le.Uint16(data[36:]))
		name := data[from : from+length]
		if flags&(4|8) == 0 && length > 1 { // 不是删除的，也不是上级目录
			f, err := u.open(data[20:])
			if err != nil {
				return nil, err
			}
			out[strings.ToUpper(udfName(name))] = f
		}
		data = data[min(len(data), (from+length+3)&^3):]
	}
	return out, nil
}

// udfName 的第一个字节是编码：8 是单字节，16 是 UTF-16 大端。
func udfName(b []byte) string {
	if b[0] != 16 {
		runes := make([]rune, 0, len(b))
		for _, c := range b[1:] {
			runes = append(runes, rune(c))
		}
		return string(runes)
	}
	var units []uint16
	for b = b[1:]; len(b) >= 2; b = b[2:] {
		units = append(units, binary.BigEndian.Uint16(b))
	}
	return string(utf16.Decode(units))
}
