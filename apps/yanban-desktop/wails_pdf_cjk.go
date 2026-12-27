package main

// PDF 中文支持（纯标准库）：解析系统 TrueType 字体，按实际用到的字符做子集化，
// 以 Type0 / CIDFontType2 / Identity-H 嵌入 FontFile2，并生成 ToUnicode CMap。
// 边界：仅支持 glyf/loca 的 TrueType 轮廓字体（.ttf）；不处理 CFF/OTF 与 TTC；
// 找不到可覆盖全部字符的字体时如实报错，不输出乱码或假中文。

import (
	"bytes"
	"compress/zlib"
	"encoding/binary"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"unicode"
	"unicode/utf16"
)

type ttfTable struct {
	off, length uint32
}

type ttfFont struct {
	data        []byte
	tables      map[string]ttfTable
	unitsPerEm  int
	numGlyphs   int
	numHMetrics int
	advance     []uint16
	lsb         []int16
	loca        []uint32
	glyf        ttfTable
	cmap        map[rune]uint16
	ascender    int16
	descender   int16
	bbox        [4]int16
	name        string
}

func ttfU16(b []byte, off int) (uint16, bool) {
	if off < 0 || off+2 > len(b) {
		return 0, false
	}
	return binary.BigEndian.Uint16(b[off : off+2]), true
}
func ttfI16(b []byte, off int) (int16, bool) {
	v, ok := ttfU16(b, off)
	return int16(v), ok
}
func ttfU32(b []byte, off int) (uint32, bool) {
	if off < 0 || off+4 > len(b) {
		return 0, false
	}
	return binary.BigEndian.Uint32(b[off : off+4]), true
}

// parseTTFFaces parses a single .ttf or every usable TrueType face of a .ttc
// collection (TrueType Collection). CFF-based TTC faces are skipped with an
// explicit error; if no usable face remains an error is returned.
func parseTTFFaces(data []byte) ([]*ttfFont, error) {
	if len(data) < 12 {
		return nil, errors.New("字体文件过短")
	}
	tag := string(data[:4])
	if tag == "ttcf" {
		numFonts := int(binary.BigEndian.Uint32(data[8:12]))
		if numFonts <= 0 || numFonts > 256 || int64(12+numFonts*4) > int64(len(data)) {
			return nil, errors.New("TTC 字体集合头部无效")
		}
		var faces []*ttfFont
		var errs []string
		for i := 0; i < numFonts; i++ {
			off := binary.BigEndian.Uint32(data[12+i*4 : 16+i*4])
			if off < 12 || uint64(off)+12 > uint64(len(data)) {
				errs = append(errs, fmt.Sprintf("face %d 偏移无效", i))
				continue
			}
			f, e := parseTTFAt(data, int(off))
			if e != nil {
				errs = append(errs, fmt.Sprintf("face %d: %v", i, e))
				continue
			}
			f.name = fmt.Sprintf("TTC face %d", i)
			faces = append(faces, f)
		}
		if len(faces) == 0 {
			if len(errs) > 3 {
				errs = errs[:3]
			}
			return nil, fmt.Errorf("TTC 字体集合中没有可用的 TrueType 字体面：%s", strings.Join(errs, "; "))
		}
		return faces, nil
	}
	if tag == "OTTO" {
		return nil, errors.New("暂不支持 CFF/OpenType 轮廓字体")
	}
	if binary.BigEndian.Uint32(data[:4]) != 0x00010000 && tag != "true" {
		return nil, errors.New("不是 TrueType 字体文件")
	}
	f, e := parseTTFAt(data, 0)
	if e != nil {
		return nil, e
	}
	return []*ttfFont{f}, nil
}

func ttfFontHasAnyCJK(f *ttfFont) bool {
	for _, r := range []rune{'中', '国', '文', '字'} {
		if g, ok := f.cmap[r]; ok && g != 0 {
			return true
		}
	}
	return false
}

// parseTTF returns the preferred face of a .ttf or .ttc: for collections the
// first face containing a Chinese cmap is preferred.
func parseTTF(data []byte) (*ttfFont, error) {
	faces, e := parseTTFFaces(data)
	if e != nil {
		return nil, e
	}
	best := faces[0]
	for _, f := range faces {
		if ttfFontHasAnyCJK(f) {
			return f, nil
		}
	}
	return best, nil
}

// parseTTFAt parses a single sfnt table directory located at base (0 for a
// plain .ttf, a TTC face offset for a .ttc). Table offsets are absolute from
// the start of the file as required by the OpenType Collection spec.
func parseTTFAt(data []byte, base int) (*ttfFont, error) {
	if base < 0 || base+12 > len(data) {
		return nil, errors.New("字体文件过短")
	}
	tag := binary.BigEndian.Uint32(data[base : base+4])
	if tag != 0x00010000 && string(data[base:base+4]) != "true" {
		if string(data[base:base+4]) == "ttcf" {
			return nil, errors.New("TTC face 不是 sfnt 表目录")
		}
		if string(data[base:base+4]) == "OTTO" {
			return nil, errors.New("暂不支持 CFF/OpenType 轮廓字体")
		}
		return nil, errors.New("不是 TrueType 字体文件")
	}
	numTables := int(binary.BigEndian.Uint16(data[base+4 : base+6]))
	if numTables < 6 || numTables > 200 || base+12+numTables*16 > len(data) {
		return nil, errors.New("字体表目录无效")
	}
	f := &ttfFont{data: data, tables: map[string]ttfTable{}}
	for i := 0; i < numTables; i++ {
		p := base + 12 + i*16
		name := string(data[p : p+4])
		off := binary.BigEndian.Uint32(data[p+8 : p+12])
		ln := binary.BigEndian.Uint32(data[p+12 : p+16])
		if uint64(off)+uint64(ln) > uint64(len(data)) {
			return nil, errors.New("字体表越界：" + name)
		}
		f.tables[name] = ttfTable{off: off, length: ln}
	}
	need := []string{"head", "hhea", "maxp", "hmtx", "loca", "glyf", "cmap"}
	for _, n := range need {
		if _, ok := f.tables[n]; !ok {
			return nil, errors.New("字体缺少必要的表：" + n)
		}
	}
	head := data[f.tables["head"].off : f.tables["head"].off+f.tables["head"].length]
	if len(head) < 54 {
		return nil, errors.New("head 表损坏")
	}
	upem := int(binary.BigEndian.Uint16(head[18:20]))
	if upem == 0 {
		return nil, errors.New("head unitsPerEm 无效")
	}
	f.unitsPerEm = upem
	f.bbox = [4]int16{int16(binary.BigEndian.Uint16(head[36:38])), int16(binary.BigEndian.Uint16(head[38:40])), int16(binary.BigEndian.Uint16(head[40:42])), int16(binary.BigEndian.Uint16(head[42:44]))}
	locFmt := int16(binary.BigEndian.Uint16(head[50:52]))
	hhea := data[f.tables["hhea"].off : f.tables["hhea"].off+f.tables["hhea"].length]
	if len(hhea) < 36 {
		return nil, errors.New("hhea 表损坏")
	}
	f.ascender = int16(binary.BigEndian.Uint16(hhea[4:6]))
	f.descender = int16(binary.BigEndian.Uint16(hhea[6:8]))
	f.numHMetrics = int(binary.BigEndian.Uint16(hhea[34:36]))
	maxp := data[f.tables["maxp"].off : f.tables["maxp"].off+f.tables["maxp"].length]
	if len(maxp) < 6 {
		return nil, errors.New("maxp 表损坏")
	}
	f.numGlyphs = int(binary.BigEndian.Uint16(maxp[4:6]))
	if f.numGlyphs <= 0 || f.numGlyphs > 200000 || f.numHMetrics <= 0 || f.numHMetrics > f.numGlyphs {
		return nil, errors.New("字体字形数量无效")
	}
	// loca
	locaLen := f.tables["loca"].length
	locaRaw := data[f.tables["loca"].off : f.tables["loca"].off+locaLen]
	f.loca = make([]uint32, f.numGlyphs+1)
	switch locFmt {
	case 0:
		if int64(len(locaRaw)) < int64(f.numGlyphs+1)*2 {
			return nil, errors.New("loca 表过短")
		}
		for i := range f.loca {
			f.loca[i] = uint32(binary.BigEndian.Uint16(locaRaw[i*2:i*2+2])) * 2
		}
	case 1:
		if int64(len(locaRaw)) < int64(f.numGlyphs+1)*4 {
			return nil, errors.New("loca 表过短")
		}
		for i := range f.loca {
			f.loca[i] = binary.BigEndian.Uint32(locaRaw[i*4 : i*4+4])
		}
	default:
		return nil, errors.New("loca 格式不支持")
	}
	f.glyf = f.tables["glyf"]
	for i := 0; i < f.numGlyphs; i++ {
		if f.loca[i] > f.loca[i+1] || uint64(f.loca[i+1]) > uint64(f.glyf.length) {
			return nil, errors.New("loca 偏移无效")
		}
	}
	// hmtx
	hm := data[f.tables["hmtx"].off : f.tables["hmtx"].off+f.tables["hmtx"].length]
	needHm := f.numHMetrics * 4
	if len(hm) < needHm {
		return nil, errors.New("hmtx 表过短")
	}
	f.advance = make([]uint16, f.numGlyphs)
	f.lsb = make([]int16, f.numGlyphs)
	for i := 0; i < f.numGlyphs; i++ {
		if i < f.numHMetrics {
			f.advance[i] = binary.BigEndian.Uint16(hm[i*4 : i*4+2])
			f.lsb[i] = int16(binary.BigEndian.Uint16(hm[i*4+2 : i*4+4]))
		} else {
			f.advance[i] = f.advance[f.numHMetrics-1]
			p := needHm + (i-f.numHMetrics)*2
			if p+2 <= len(hm) {
				f.lsb[i] = int16(binary.BigEndian.Uint16(hm[p : p+2]))
			}
		}
	}
	cmapOff := f.tables["cmap"].off
	cmapLen := f.tables["cmap"].length
	if int64(cmapOff)+int64(cmapLen) > int64(len(data)) || cmapLen < 4 {
		return nil, errors.New("cmap 表损坏")
	}
	cm := data[cmapOff : cmapOff+cmapLen]
	f.cmap = parseTTFCmap(cm)
	if len(f.cmap) == 0 {
		return nil, errors.New("字体缺少可用的 Unicode cmap")
	}
	return f, nil
}

func parseTTFCmap(cm []byte) map[rune]uint16 {
	numTables, ok := ttfU16(cm, 2)
	if !ok || numTables > 100 {
		return nil
	}
	type sub struct {
		platform uint16
		enc      uint16
		off      int
		priority int
	}
	var subs []sub
	for i := 0; i < int(numTables); i++ {
		p := 4 + i*8
		off, ok := ttfU32(cm, p+4)
		if !ok || off >= uint32(len(cm)) {
			continue
		}
		plat, _ := ttfU16(cm, p)
		enc, _ := ttfU16(cm, p+2)
		format, ok := ttfU16(cm, int(off))
		if !ok {
			continue
		}
		pr := 99
		switch {
		case plat == 3 && enc == 10 && format == 12:
			pr = 0
		case plat == 0 && format == 12:
			pr = 1
		case plat == 3 && enc == 1 && format == 4:
			pr = 2
		case plat == 0 && format == 4:
			pr = 3
		}
		if pr < 99 {
			subs = append(subs, sub{plat, enc, int(off), pr})
		}
	}
	sort.SliceStable(subs, func(i, j int) bool { return subs[i].priority < subs[j].priority })
	for _, sb := range subs {
		var out map[rune]uint16
		if sb.priority <= 1 {
			out = parseTTFCmap12(cm[sb.off:])
		} else {
			out = parseTTFCmap4(cm[sb.off:])
		}
		if len(out) > 0 {
			return out
		}
	}
	return nil
}

func parseTTFCmap12(sub []byte) map[rune]uint16 {
	if len(sub) < 16 {
		return nil
	}
	numGroups, ok := ttfU32(sub, 12)
	if !ok || numGroups == 0 || numGroups > 200000 {
		return nil
	}
	out := map[rune]uint16{}
	for i := uint32(0); i < numGroups; i++ {
		p := 16 + int(i)*12
		start, ok1 := ttfU32(sub, p)
		end, ok2 := ttfU32(sub, p+4)
		glyph, ok3 := ttfU32(sub, p+8)
		if !ok1 || !ok2 || !ok3 || end < start || end-start > 0x10FFFF {
			continue
		}
		for r := start; r <= end; r++ {
			g := glyph + (r - start)
			if g == 0 || g > 0xFFFF {
				continue
			}
			if r <= 0x10FFFF && !(r >= 0xD800 && r <= 0xDFFF) {
				out[rune(r)] = uint16(g)
			}
			if len(out) > 300000 {
				break
			}
		}
	}
	return out
}

func parseTTFCmap4(sub []byte) map[rune]uint16 {
	if len(sub) < 14 {
		return nil
	}
	length, _ := ttfU16(sub, 2)
	if length == 0 || int(length) > len(sub) {
		length = uint16(len(sub))
	}
	segX2, ok := ttfU16(sub, 6)
	if !ok || segX2 == 0 || segX2%2 != 0 {
		return nil
	}
	seg := int(segX2 / 2)
	endOff := 14
	startOff := endOff + seg*2 + 2
	deltaOff := startOff + seg*2
	rangeOff := deltaOff + seg*2
	if rangeOff+seg*2 > int(length) {
		return nil
	}
	out := map[rune]uint16{}
	for i := 0; i < seg; i++ {
		end, _ := ttfU16(sub, endOff+i*2)
		start, _ := ttfU16(sub, startOff+i*2)
		delta, _ := ttfU16(sub, deltaOff+i*2)
		ro, _ := ttfU16(sub, rangeOff+i*2)
		if start > end {
			continue
		}
		for c := int(start); c <= int(end); c++ {
			if c == 0xFFFF {
				continue
			}
			var gid uint16
			if ro == 0 {
				gid = uint16(int(c) + int(int16(delta)))
			} else {
				addr := rangeOff + i*2 + int(ro) + (c-int(start))*2
				g, ok := ttfU16(sub, addr)
				if !ok {
					continue
				}
				if g != 0 {
					gid = uint16(int(g) + int(int16(delta)))
				}
			}
			if gid != 0 {
				out[rune(c)] = gid
			}
		}
	}
	return out
}

func (f *ttfFont) glyphBytes(gid uint16) []byte {
	if int(gid)+1 >= len(f.loca) {
		return nil
	}
	a, b := f.loca[gid], f.loca[gid+1]
	if a > b || uint64(b) > uint64(f.glyf.length) {
		return nil
	}
	return f.data[int(f.glyf.off+a):int(f.glyf.off+b)]
}

// collectCompositeComponents adds component glyph ids referenced by composite glyphs.
func (f *ttfFont) collectCompositeComponents(used map[uint16]bool) {
	queue := make([]uint16, 0, len(used))
	for g := range used {
		queue = append(queue, g)
	}
	for len(queue) > 0 {
		g := queue[0]
		queue = queue[1:]
		b := f.glyphBytes(g)
		if len(b) < 10 {
			continue
		}
		nc := int16(binary.BigEndian.Uint16(b[0:2]))
		if nc >= 0 {
			continue
		}
		p := 10
		for steps := 0; steps < 64 && p+4 <= len(b); steps++ {
			flags := binary.BigEndian.Uint16(b[p : p+2])
			comp := binary.BigEndian.Uint16(b[p+2 : p+4])
			p += 4
			if comp != 0 && !used[comp] {
				used[comp] = true
				queue = append(queue, comp)
			} else if comp != 0 {
				// already queued/visited; still continue to next component
			}
			if flags&0x0001 != 0 {
				p += 4
			} else {
				p += 2
			}
			if flags&0x0008 != 0 {
				p += 2
			} else if flags&0x0040 != 0 {
				p += 4
			} else if flags&0x0080 != 0 {
				p += 8
			}
			if flags&0x0020 == 0 {
				break
			}
		}
	}
}

func ttfChecksum(b []byte) uint32 {
	var sum uint32
	for i := 0; i < len(b); i += 4 {
		var w [4]byte
		copy(w[:], b[i:min(i+4, len(b))])
		sum += binary.BigEndian.Uint32(w[:])
	}
	return sum
}

func (f *ttfFont) subset(used map[uint16]bool) ([]byte, map[uint16]uint16, error) {
	if len(used) == 0 {
		return nil, nil, errors.New("没有需要嵌入的字形")
	}
	// Add composite glyph components recursively (loop until stable).
	for {
		before := len(used)
		f.collectCompositeComponents(used)
		if len(used) == before {
			break
		}
	}
	delete(used, 0)
	if len(used) == 0 {
		return nil, nil, errors.New("没有可嵌入的非空字形")
	}
	usedOrder := make([]uint16, 0, len(used))
	for g := range used {
		usedOrder = append(usedOrder, g)
	}
	sort.Slice(usedOrder, func(i, j int) bool { return usedOrder[i] < usedOrder[j] })
	numGlyphs := len(usedOrder)
	remap := make(map[uint16]uint16, numGlyphs)
	for newGID, oldGID := range usedOrder {
		remap[oldGID] = uint16(newGID)
	}
	// glyf + loca: remap glyph IDs densely and rewrite composite component IDs.
	var glyf bytes.Buffer
	offsets := make([]uint32, numGlyphs+1)
	for newGID, oldGID := range usedOrder {
		offsets[newGID] = uint32(glyf.Len())
		gb := append([]byte(nil), f.glyphBytes(oldGID)...)
		if len(gb) >= 10 {
			if nc := int16(binary.BigEndian.Uint16(gb[0:2])); nc < 0 {
				p := 10
				for steps := 0; steps < 64 && p+4 <= len(gb); steps++ {
					flags := binary.BigEndian.Uint16(gb[p : p+2])
					comp := binary.BigEndian.Uint16(gb[p+2 : p+4])
					if ng, ok := remap[comp]; ok {
						binary.BigEndian.PutUint16(gb[p+2:p+4], ng)
					}
					p += 4
					if flags&0x0001 != 0 {
						p += 4
					} else {
						p += 2
					}
					if flags&0x0008 != 0 {
						p += 2
					} else if flags&0x0040 != 0 {
						p += 4
					} else if flags&0x0080 != 0 {
						p += 8
					}
					if flags&0x0020 == 0 {
						break
					}
				}
			}
		}
		if len(gb) > 0 {
			glyf.Write(gb)
			for glyf.Len()%4 != 0 {
				glyf.WriteByte(0)
			}
		}
	}
	offsets[numGlyphs] = uint32(glyf.Len())
	loca := make([]byte, (numGlyphs+1)*4)
	for i, off := range offsets {
		binary.BigEndian.PutUint32(loca[i*4:i*4+4], off)
	}
	// hmtx + hhea + maxp：子集保留紧凑 GID，每个新字形写入完整长距（advance+lsb）
	nMetrics := numGlyphs
	var hmtx bytes.Buffer
	for _, oldGID := range usedOrder {
		var adv [2]byte
		binary.BigEndian.PutUint16(adv[:], f.advance[oldGID])
		hmtx.Write(adv[:])
		var lsb [2]byte
		binary.BigEndian.PutUint16(lsb[:], uint16(f.lsb[oldGID]))
		hmtx.Write(lsb[:])
	}
	hhea := append([]byte(nil), f.data[f.tables["hhea"].off:f.tables["hhea"].off+f.tables["hhea"].length]...)
	binary.BigEndian.PutUint16(hhea[34:36], uint16(nMetrics))
	maxp := append([]byte(nil), f.data[f.tables["maxp"].off:f.tables["maxp"].off+f.tables["maxp"].length]...)
	binary.BigEndian.PutUint16(maxp[4:6], uint16(numGlyphs))
	head := append([]byte(nil), f.data[f.tables["head"].off:f.tables["head"].off+f.tables["head"].length]...)
	binary.BigEndian.PutUint32(head[8:12], 0)
	binary.BigEndian.PutUint16(head[50:52], 1)
	tables := map[string][]byte{
		"glyf": glyf.Bytes(), "head": head, "hhea": hhea, "hmtx": hmtx.Bytes(), "loca": loca, "maxp": maxp,
	}
	tags := make([]string, 0, len(tables))
	for tag := range tables {
		tags = append(tags, tag)
	}
	sort.Strings(tags)
	nt := len(tags)
	var out bytes.Buffer
	var hdr [12]byte
	binary.BigEndian.PutUint32(hdr[0:4], 0x00010000)
	binary.BigEndian.PutUint16(hdr[4:6], uint16(nt))
	maxPow := 1
	entrySel := 0
	for maxPow*2 <= nt {
		maxPow *= 2
		entrySel++
	}
	binary.BigEndian.PutUint16(hdr[6:8], uint16(maxPow*16))
	binary.BigEndian.PutUint16(hdr[8:10], uint16(entrySel))
	binary.BigEndian.PutUint16(hdr[10:12], uint16(nt*16-maxPow*16))
	out.Write(hdr[:])
	dirStart := out.Len()
	out.Write(make([]byte, 16*nt))
	headFileOff := 0
	for i, tag := range tags {
		data := tables[tag]
		for out.Len()%4 != 0 {
			out.WriteByte(0)
		}
		off := out.Len()
		if tag == "head" {
			headFileOff = off
		}
		out.Write(data)
		for len(data)%4 != 0 {
			data = append(data, 0)
		}
		p := dirStart + i*16
		copy(out.Bytes()[p:p+4], []byte(tag))
		binary.BigEndian.PutUint32(out.Bytes()[p+4:p+8], ttfChecksum(data))
		binary.BigEndian.PutUint32(out.Bytes()[p+8:p+12], uint32(off))
		binary.BigEndian.PutUint32(out.Bytes()[p+12:p+16], uint32(len(tables[tag])))
	}
	for out.Len()%4 != 0 {
		out.WriteByte(0)
	}
	result := out.Bytes()
	if headFileOff+12 <= len(result) {
		sum := ttfChecksum(result)
		binary.BigEndian.PutUint32(result[headFileOff+8:headFileOff+12], 0xB1B0AFBA-sum)
	}
	return result, remap, nil
}

// 测试可覆盖候选字体列表（nil 时走系统字体探测）。
var pdfFontCandidatesOverride []string

func pdfCJKFontCandidates() []string {
	if pdfFontCandidatesOverride != nil {
		return append([]string{}, pdfFontCandidatesOverride...)
	}
	var out []string
	if p := strings.TrimSpace(os.Getenv("YANBAN_PDF_FONT")); p != "" {
		out = append(out, p)
	}
	win := os.Getenv("WINDIR")
	if win == "" {
		win = `C:\Windows`
	}
	for _, name := range []string{"simhei.ttf", "Deng.ttf", "simfang.ttf", "simkai.ttf", "simsunb.ttf", "NotoSansSC-VF.ttf", "msyh.ttc", "simsun.ttc"} {
		out = append(out, filepath.Join(win, "Fonts", name))
	}
	if la := os.Getenv("LOCALAPPDATA"); la != "" {
		for _, name := range []string{"simhei.ttf", "Deng.ttf", "msyh.ttc", "simsun.ttc"} {
			out = append(out, filepath.Join(la, "Microsoft", "Windows", "Fonts", name))
		}
	}
	return out
}

func pdfSelectCJKFont(text string) (*ttfFont, map[uint16]rune, error) {
	runes := []rune(strings.ReplaceAll(strings.ReplaceAll(text, "\r\n", "\n"), "\r", "\n"))
	var lastErr error
	for _, path := range pdfCJKFontCandidates() {
		fi, e := os.Stat(path)
		if e != nil || fi.IsDir() || fi.Size() > 64<<20 || fi.Size() < 1024 {
			continue
		}
		raw, e := os.ReadFile(path)
		if e != nil {
			lastErr = e
			continue
		}
		faces, e := parseTTFFaces(raw)
		if e != nil {
			lastErr = fmt.Errorf("%s: %w", filepath.Base(path), e)
			continue
		}
		for faceIdx, f := range faces {
			faceName := filepath.Base(path)
			if len(faces) > 1 {
				faceName = fmt.Sprintf("%s#face%d", faceName, faceIdx)
			}
			f.name = faceName
			missing := ""
			gidRune := map[uint16]rune{}
			ok := true
			for _, r := range runes {
				if r == '\n' || r == '\t' || r == ' ' {
					if r == '\t' || r == ' ' {
						if gid, ok2 := f.cmap[' ']; ok2 && gid != 0 {
							gidRune[gid] = ' '
						}
					}
					continue
				}
				if r < 0x20 || r == 0x7f {
					return nil, nil, fmt.Errorf("PDF 文本包含不可打印控制字符 U+%04X", r)
				}
				gid, has := f.cmap[r]
				if !has || gid == 0 {
					missing = string(r)
					ok = false
					break
				}
				gidRune[gid] = r
			}
			if !ok {
				lastErr = fmt.Errorf("字体 %s 缺少字符 %q", f.name, missing)
				continue
			}
			return f, gidRune, nil
		}
	}
	if lastErr == nil {
		lastErr = errors.New("未找到可用的 TrueType 中文字体文件（simhei.ttf/msyh.ttc 等）")
	}
	return nil, nil, fmt.Errorf("PDF 中文字体不可用：%v；请安装系统 TrueType 中文字体（.ttf 或含 TrueType 面的 .ttc），或设置 YANBAN_PDF_FONT 指向可用的中文字体文件", lastErr)
}

func pdfCJKWidth(f *ttfFont, r rune) float64 {
	gid, ok := f.cmap[r]
	if !ok {
		return float64(f.unitsPerEm)
	}
	return float64(f.advance[gid])
}

const (
	pdfCJKClosingPunct = "，。、；：？！）】》」』”’…—·.,;:!?)]}"
	pdfCJKOpeningPunct = "（【《「『“‘([{"
)

func pdfCJKIsClosing(r rune) bool { return strings.ContainsRune(pdfCJKClosingPunct, r) }
func pdfCJKIsOpening(r rune) bool { return strings.ContainsRune(pdfCJKOpeningPunct, r) }

type pdfLayoutToken struct {
	text    string
	width   float64
	space   bool
	closing bool
	opening bool
}

func pdfCJKLineWidth(f *ttfFont, line string, fontSize float64) float64 {
	w := 0.0
	for _, r := range line {
		w += pdfCJKWidth(f, r) / float64(f.unitsPerEm) * fontSize
	}
	return w
}

// pdfCJKTokenize splits a paragraph into layout tokens: ASCII words/numbers
// (with internal ./_+-/% etc) stay together, spaces are run tokens, Chinese
// and punctuation are single-rune tokens (with kinsoku flags). Tokens wider
// than maxWidth are split into rune tokens so nothing overflows horizontally.
func pdfCJKTokenize(f *ttfFont, para string, fontSize, maxWidth float64) []pdfLayoutToken {
	runeWidth := func(r rune) float64 { return pdfCJKWidth(f, r) / float64(f.unitsPerEm) * fontSize }
	runeToken := func(r rune) pdfLayoutToken {
		return pdfLayoutToken{text: string(r), width: runeWidth(r), closing: pdfCJKIsClosing(r), opening: pdfCJKIsOpening(r)}
	}
	var raw []pdfLayoutToken
	var word strings.Builder
	flushWord := func() {
		if word.Len() == 0 {
			return
		}
		s := word.String()
		word.Reset()
		w := 0.0
		for _, r := range s {
			w += runeWidth(r)
		}
		if w > maxWidth {
			for _, r := range s {
				raw = append(raw, pdfLayoutToken{text: string(r), width: runeWidth(r)})
			}
			return
		}
		raw = append(raw, pdfLayoutToken{text: s, width: w})
	}
	for _, r := range para {
		if r == ' ' {
			flushWord()
			rw := runeWidth(r)
			if n := len(raw); n > 0 && raw[n-1].space {
				raw[n-1].text += " "
				raw[n-1].width += rw
			} else {
				raw = append(raw, pdfLayoutToken{text: " ", width: rw, space: true})
			}
			continue
		}
		if r < 128 && (unicode.IsLetter(r) || unicode.IsDigit(r) || strings.ContainsRune("._-+/%#@&'", r)) {
			word.WriteRune(r)
			continue
		}
		flushWord()
		raw = append(raw, runeToken(r))
	}
	flushWord()
	// 超长空格串或单词拆成单字符 token，保证每 token 宽度 <= maxWidth。
	var out []pdfLayoutToken
	for _, t := range raw {
		if !t.space && t.width > maxWidth {
			for _, r := range t.text {
				out = append(out, runeToken(r))
			}
			continue
		}
		if t.space && t.width > maxWidth {
			for range []rune(t.text) {
				out = append(out, runeToken(' '))
			}
			continue
		}
		out = append(out, t)
	}
	return out
}

func pdfCJKLayoutLines(f *ttfFont, text string, fontSize, maxWidth float64) []string {
	text = strings.ReplaceAll(strings.ReplaceAll(text, "\r\n", "\n"), "\r", "\n")
	text = strings.ReplaceAll(text, "\t", "    ")
	var lines []string
	for _, para := range strings.Split(text, "\n") {
		if para == "" {
			lines = append(lines, "")
			continue
		}
		tokens := pdfCJKTokenize(f, para, fontSize, maxWidth)
		var cur []pdfLayoutToken
		curW := 0.0
		widthOf := func(tks []pdfLayoutToken) float64 {
			w := 0.0
			for _, t := range tks {
				w += t.width
			}
			return w
		}
		appendLine := func(tks []pdfLayoutToken) {
			for len(tks) > 0 && tks[len(tks)-1].space {
				tks = tks[:len(tks)-1]
			}
			if len(tks) == 0 {
				return
			}
			var b strings.Builder
			for _, t := range tks {
				b.WriteString(t.text)
			}
			lines = append(lines, strings.TrimRight(b.String(), " "))
		}
		flushCur := func() {
			if len(cur) > 0 {
				appendLine(cur)
			}
			cur = nil
			curW = 0
		}
		for _, tok := range tokens {
			if tok.space {
				if len(cur) == 0 {
					continue // 行首不保留换行处空格
				}
				if curW+tok.width > maxWidth {
					flushCur()
					continue
				}
				cur = append(cur, tok)
				curW += tok.width
				continue
			}
			if len(cur) > 0 && curW+tok.width > maxWidth {
				// 行尾不留开引号/开括号：把结尾的开括号带到下一行。
				var carry []pdfLayoutToken
				for len(cur) > 0 && cur[len(cur)-1].opening {
					carry = append([]pdfLayoutToken{cur[len(cur)-1]}, carry...)
					curW -= cur[len(cur)-1].width
					cur = cur[:len(cur)-1]
				}
				// 行首不出现闭合标点：把上一行最后一个 token 与标点一起移到下一行。
				if tok.closing {
					lastIdx := len(cur) - 1
					for lastIdx >= 0 && cur[lastIdx].space {
						lastIdx--
					}
					if lastIdx > 0 {
						rest := append([]pdfLayoutToken{}, cur[:lastIdx]...)
						last := cur[lastIdx]
						if widthOf(rest) > 0 && last.width+tok.width <= maxWidth {
							appendLine(rest)
							cur = []pdfLayoutToken{last}
							curW = last.width
							for _, c := range carry {
								cur = append(cur, c)
								curW += c.width
							}
							carry = nil
							cur = append(cur, tok)
							curW += tok.width
							continue
						}
					}
					if lastIdx == 0 {
						// 整行只有一个不可拆 token：允许标点悬挂（仍在页面右边距内），避免行首出现闭合标点。
						cur = append(cur, tok)
						curW += tok.width
						continue
					}
				}
				flushCur()
				for _, c := range carry {
					cur = append(cur, c)
					curW += c.width
				}
			}
			cur = append(cur, tok)
			curW += tok.width
		}
		flushCur()
	}
	if len(lines) == 0 {
		lines = []string{""}
	}
	return lines
}

func pdfGenerateTextCJK(text string, f *ttfFont, gidRune map[uint16]rune) ([]byte, error) {
	const fontSize, lineHeight, maxWidth = 12.0, 16.0, 495.0
	const linesPerPage = 45
	lines := pdfCJKLayoutLines(f, text, fontSize, maxWidth)
	pages := [][]string{}
	for i := 0; i < len(lines); i += linesPerPage {
		end := min(i+linesPerPage, len(lines))
		pages = append(pages, lines[i:end])
	}
	if len(pages) == 0 {
		pages = [][]string{{""}}
	}
	// Collect all GIDs actually used in rendered text.
	used := map[uint16]bool{}
	for _, ln := range lines {
		for _, r := range ln {
			if r == ' ' {
				if g, ok := f.cmap[' ']; ok {
					used[g] = true
				}
				continue
			}
			if g, ok := f.cmap[r]; ok && g != 0 {
				used[g] = true
			}
		}
	}
	if len(used) == 0 {
		// keep at least one glyph so embedded font is valid
		for g := range gidRune {
			used[g] = true
			break
		}
	}
	if len(used) == 0 {
		return nil, errors.New("PDF 文本没有可嵌入的字形")
	}
	textOld := make([]uint16, 0, len(used))
	for g := range used {
		textOld = append(textOld, g)
	}
	sort.Slice(textOld, func(i, j int) bool { return textOld[i] < textOld[j] })
	subset, remap, e := f.subset(used)
	if e != nil {
		return nil, e
	}
	// ToUnicode: 子集新 GID -> UTF-16BE（来自原 GID 对应字符）
	var cmapBuf strings.Builder
	cmapBuf.WriteString("/CIDInit /ProcSet findresource begin\n12 dict begin\nbegincmap\n")
	cmapBuf.WriteString("/CIDSystemInfo << /Registry (Adobe) /Ordering (UCS) /Supplement 0 >> def\n")
	cmapBuf.WriteString("/CMapName /Adobe-Identity-UCS def\n/CMapType 2 def\n")
	cmapBuf.WriteString("1 begincodespacerange\n<0000> <FFFF>\nendcodespacerange\n")
	type mapping struct {
		gid int
		old uint16
		utf string
	}
	maps := make([]mapping, 0, len(textOld))
	for _, oldGID := range textOld {
		newGID, ok := remap[oldGID]
		if !ok {
			continue
		}
		r, ok := gidRune[oldGID]
		if !ok {
			if oldGID == f.cmap[' '] {
				r = ' '
			} else {
				continue
			}
		}
		var units []uint16
		if r <= 0xFFFF {
			units = []uint16{uint16(r)}
		} else {
			units = utf16.Encode([]rune{r})
		}
		var sb strings.Builder
		for _, u := range units {
			fmt.Fprintf(&sb, "%04X", u)
		}
		maps = append(maps, mapping{gid: int(newGID), old: oldGID, utf: sb.String()})
	}
	sort.Slice(maps, func(i, j int) bool { return maps[i].gid < maps[j].gid })
	for i := 0; i < len(maps); i += 100 {
		end := min(i+100, len(maps))
		fmt.Fprintf(&cmapBuf, "%d beginbfchar\n", end-i)
		for _, m := range maps[i:end] {
			fmt.Fprintf(&cmapBuf, "<%04X> <%s>\n", m.gid, m.utf)
		}
		cmapBuf.WriteString("endbfchar\n")
	}
	cmapBuf.WriteString("endcmap\nCMapName currentdict /CMap defineresource pop\nend\nend\n")
	toUnicode := cmapBuf.String()
	// Widths（按子集新 GID 写 /W）
	var wBuf strings.Builder
	wBuf.WriteString("[")
	for _, m := range maps {
		w := int(math.Round(float64(f.advance[m.old]) * 1000 / float64(f.unitsPerEm)))
		if w < 0 {
			w = 0
		}
		fmt.Fprintf(&wBuf, " %d [ %d ]", m.gid, w)
	}
	wBuf.WriteString(" ]")
	scale := func(v int16) int {
		return int(math.Round(float64(v) * 1000 / float64(f.unitsPerEm)))
	}
	compress := func(b []byte) []byte {
		var z bytes.Buffer
		zw := zlib.NewWriter(&z)
		_, _ = zw.Write(b)
		_ = zw.Close()
		return z.Bytes()
	}
	fontCompressed := compress(subset)
	objs := map[int][]byte{}
	baseFont := "/YANBAN+YanbanCJK"
	objs[1] = []byte("<< /Type /Catalog /Pages 2 0 R >>")
	objs[3] = []byte(fmt.Sprintf("<< /Type /Font /Subtype /Type0 /BaseFont %s /Encoding /Identity-H /DescendantFonts [4 0 R] /ToUnicode 7 0 R >>", baseFont))
	objs[4] = []byte(fmt.Sprintf("<< /Type /Font /Subtype /CIDFontType2 /BaseFont %s /CIDSystemInfo << /Registry (Adobe) /Ordering (Identity) /Supplement 0 >> /FontDescriptor 5 0 R /DW 1000 /W %s /CIDToGIDMap /Identity >>", baseFont, wBuf.String()))
	objs[5] = []byte(fmt.Sprintf("<< /Type /FontDescriptor /FontName %s /Flags 4 /FontBBox [%d %d %d %d] /ItalicAngle 0 /Ascent %d /Descent %d /CapHeight %d /StemV 80 /FontFile2 6 0 R >>",
		baseFont, scale(f.bbox[0]), scale(f.bbox[1]), scale(f.bbox[2]), scale(f.bbox[3]),
		scale(f.ascender), scale(f.descender), max(0, scale(f.ascender)*3/4)))
	objs[6] = []byte(fmt.Sprintf("<< /Length %d /Length1 %d /Filter /FlateDecode >>\nstream\n%s\nendstream", len(fontCompressed), len(subset), fontCompressed))
	objs[7] = []byte(fmt.Sprintf("<< /Length %d >>\nstream\n%s\nendstream", len(toUnicode), toUnicode))
	kids := []string{}
	nextID := 8
	for _, pg := range pages {
		pageID, contentID := nextID, nextID+1
		nextID += 2
		kids = append(kids, fmt.Sprintf("%d 0 R", pageID))
		var content strings.Builder
		content.WriteString("BT\n/F1 12 Tf\n50 792 Td\n16 TL\n")
		for _, ln := range pg {
			if ln == "" {
				content.WriteString("T*\n")
				continue
			}
			content.WriteString("<")
			for _, r := range ln {
				g := f.cmap[r]
				if r == ' ' && g == 0 {
					g = f.cmap[' ']
				}
				if ng, ok := remap[g]; ok {
					fmt.Fprintf(&content, "%04X", ng)
				} else {
					fmt.Fprintf(&content, "%04X", 0)
				}
			}
			content.WriteString("> Tj\nT*\n")
		}
		content.WriteString("ET\n")
		cs := []byte(content.String())
		objs[contentID] = []byte(fmt.Sprintf("<< /Length %d >>\nstream\n%s\nendstream", len(cs), cs))
		objs[pageID] = []byte(fmt.Sprintf("<< /Type /Page /Parent 2 0 R /MediaBox [0 0 595 842] /Resources << /Font << /F1 3 0 R >> >> /Contents %d 0 R >>", contentID))
	}
	objs[2] = []byte(fmt.Sprintf("<< /Type /Pages /Kids [%s] /Count %d >>", strings.Join(kids, " "), len(kids)))
	maxID := 0
	for id := range objs {
		if id > maxID {
			maxID = id
		}
	}
	var buf bytes.Buffer
	buf.WriteString("%PDF-1.4\n%\xE2\xE3\xCF\xD3\n")
	offsets := make([]int, maxID+1)
	for id := 1; id <= maxID; id++ {
		offsets[id] = buf.Len()
		body := objs[id]
		fmt.Fprintf(&buf, "%d 0 obj\n", id)
		buf.Write(body)
		if len(body) > 0 && body[len(body)-1] != '\n' {
			buf.WriteByte('\n')
		}
		buf.WriteString("endobj\n")
	}
	xref := buf.Len()
	fmt.Fprintf(&buf, "xref\n0 %d\n0000000000 65535 f \n", maxID+1)
	for id := 1; id <= maxID; id++ {
		fmt.Fprintf(&buf, "%010d 00000 n \n", offsets[id])
	}
	fmt.Fprintf(&buf, "trailer\n<< /Size %d /Root 1 0 R >>\nstartxref\n%d\n%%%%EOF\n", maxID+1, xref)
	return buf.Bytes(), nil
}
