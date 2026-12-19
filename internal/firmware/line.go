package firmware

import (
	"bytes"
	"context"
	"debug/elf"
	"encoding/binary"
	"math"
	"strconv"
	"unicode"
	"unicode/utf8"
)

// DWARF 2–5 §6.2. Read optional 32-bit line programs directly, without
// decompressing sections, following paths, or expanding rows into an index.
const (
	maxLineBytes = 8 << 20
	maxUnits     = 4096
	maxFiles     = 4096
	maxOps       = 2 << 20
)

func sourceRows(ctx context.Context, data []byte, sections []elf.Section32, namesIndex uint16, addresses []uint32, matches []Match) {
	if namesIndex == 0 || int(namesIndex) >= len(sections) {
		return
	}
	names := &sections[namesIndex]
	if !validSection(data, names, elf.SHT_STRTAB) {
		return
	}
	labels := data[names.Off : names.Off+names.Size]
	scan := lineScan{ctx: ctx, addresses: addresses, remaining: maxOps, stringBudget: maxLineBytes}
	var table []byte
	for i := range sections {
		s := &sections[i]
		var dst *[]byte
		switch string(symbolName(labels, s.Name)) {
		case ".debug_line":
			dst = &table
		case ".debug_line_str":
			dst = &scan.lineStrings
		case ".debug_str":
			dst = &scan.debugStrings
		default:
			continue
		}
		if *dst != nil {
			return
		}
		// An unusable first section must still count for duplicate detection.
		*dst = []byte{}
		if validSection(data, s, elf.SHT_PROGBITS) {
			*dst = data[s.Off : s.Off+s.Size]
		}
	}
	if len(table) == 0 || len(table) > maxLineBytes {
		return
	}
	r := cursor{b: table}
	for n := 0; len(r.b) > 0; n++ {
		if n >= maxUnits || ctx.Err() != nil {
			return
		}
		unit := cursor{b: r.take(r.u32())}
		if r.bad || !scan.unit(&unit) {
			return
		}
	}
	// Only publish after validating the entire table. Any second covering
	// sequence is ambiguous, even if two source paths have the same basename.
	for i, hit := range scan.hits[:len(matches)] {
		if matches[i].Status != "matched" || hit.count != 1 || hit.line <= 0 {
			continue
		}
		name := hit.name
		name = name[bytes.LastIndexAny(name, "/\\:")+1:]
		if len(name) == 0 || len(name) > 255 || !utf8.Valid(name) || bytes.Equal(name, []byte(".")) || bytes.Equal(name, []byte("..")) {
			continue
		}
		valid := true
		for _, ch := range string(name) {
			if !unicode.IsPrint(ch) {
				valid = false
				break
			}
		}
		if valid {
			copy(matches[i].sourceMD5[:], hit.checksum)
			matches[i].Source = string(name) + ":" + strconv.FormatInt(hit.line, 10)
		}
	}
}

type lineFile struct{ name, checksum []byte }
type lineHit struct {
	lineFile
	line  int64
	count int
}
type lineScan struct {
	lineStrings, debugStrings []byte
	stringBudget              int
	ctx                       context.Context
	addresses                 []uint32
	hits                      [16]lineHit
	remaining                 int
	files                     []lineFile
	dirs                      uint32
}
type row struct {
	pc   int64
	line int64
	file uint32
}

func (s *lineScan) file(r *cursor, name []byte) bool {
	if len(name) == 0 || len(s.files) >= maxFiles || r.uleb() > s.dirs {
		return false
	}
	r.uleb() // timestamp
	r.uleb() // file size
	s.files = append(s.files, lineFile{name: name})
	return !r.bad
}

func (s *lineScan) unit(r *cursor) bool {
	version := r.u16()
	if version < 2 || version > 5 {
		return false
	}
	firstFile := uint32(1)
	if version == 5 {
		if r.byte() != 4 || r.byte() != 0 {
			return false
		}
		firstFile = 0
	}
	h := cursor{b: r.take(r.u32())}
	step := int64(h.byte())
	if step == 0 || version >= 4 && h.byte() != 1 {
		return false
	}
	h.byte() // default_is_stmt
	base := int64(int8(h.byte()))
	span, opBase := int64(h.byte()), int64(h.byte())
	if span == 0 || opBase < 10 || opBase > 13 {
		return false
	}
	lengths := []byte{0, 1, 1, 1, 1, 0, 0, 0, 1, 0, 0, 1}
	if !bytes.Equal(h.take(uint32(opBase-1)), lengths[:opBase-1]) {
		return false
	}
	s.files = s.files[:0]
	if version == 5 {
		if !s.entries(&h, false) || !s.entries(&h, true) {
			return false
		}
	} else {
		s.dirs = 0
		for len(h.str()) != 0 {
			s.dirs++
			if s.dirs > maxFiles {
				return false
			}
		}

		for name := h.str(); len(name) > 0; name = h.str() {
			if !s.file(&h, name) {
				return false
			}
		}
	}
	if h.bad || len(h.b) != 0 || r.bad {
		return false
	}

	initial := row{file: 1, line: 1}
	current := initial
	var prev row
	started, ended := false, false
	for len(r.b) > 0 {
		s.remaining--
		if s.remaining < 0 || s.remaining%1024 == 0 && s.ctx.Err() != nil {
			return false
		}
		emit := false
		ended = false
		op := int64(r.byte())
		switch {
		case op >= opBase:
			adj := op - opBase
			current.pc += (adj / span) * step
			current.line += base + adj%span
			emit = true
		case op == 0:
			ext := cursor{b: r.take(r.uleb())}
			switch ext.byte() {
			case 1:
				ended = true
				emit = true
			case 2:
				current.pc = int64(ext.u32())
			case 3:
				if version == 5 || !s.file(&ext, ext.str()) {
					return false
				}
			case 4:
				ext.uleb() // discriminator
			default:
				return false
			}
			if ext.bad || len(ext.b) != 0 {
				return false
			}
		case op == 1:
			emit = true
		case op == 2:
			current.pc += step * int64(r.uleb())
		case op == 3:
			current.line += r.leb(true)
		case op == 4:
			current.file = r.uleb()
		case op == 5 || op == 12:
			r.uleb()
		case op == 6 || op == 7 || op == 10 || op == 11: // flags do not affect location
		case op == 8:
			current.pc += ((255 - opBase) / span) * step
		case op == 9:
			current.pc += int64(r.u16())
		default:
			return false
		}
		if r.bad || current.pc > math.MaxUint32 || current.line < 0 || current.line > math.MaxInt32 {
			return false
		}
		if !emit {
			continue
		}
		if started {
			if current.pc < prev.pc {
				return false
			}
			for i, address := range s.addresses {
				pc := int64(address &^ 1)
				if prev.pc <= pc && pc < current.pc {
					s.hits[i].count++
					s.hits[i].lineFile = s.files[prev.file-firstFile]
					s.hits[i].line = prev.line
				}
			}
		}
		if ended {
			current = initial
			started = false
		} else {
			if current.file < firstFile || current.file-firstFile >= uint32(len(s.files)) {
				return false
			}
			prev = current
			started = true
		}
	}
	return ended
}

// A failed read poisons the whole unit. A string or LEB value never
// consumes bytes from the following header, program or extended opcode.
type cursor struct {
	b   []byte
	bad bool
}

func (r *cursor) take(n uint32) []byte {
	if n > uint32(len(r.b)) {
		r.bad = true
		r.b = nil
		return nil
	}
	p := r.b[:n]
	r.b = r.b[n:]
	return p
}
func (r *cursor) byte() byte {
	if len(r.b) == 0 {
		r.bad = true
		return 0
	}
	v := r.b[0]
	r.b = r.b[1:]
	return v
}
func (r *cursor) u16() uint16 {
	p := r.take(2)
	if p == nil {
		return 0
	}
	return binary.LittleEndian.Uint16(p)
}
func (r *cursor) u32() uint32 {
	p := r.take(4)
	if p == nil {
		return 0
	}
	return binary.LittleEndian.Uint32(p)
}
func (r *cursor) str() []byte {
	n := bytes.IndexByte(r.b[:min(4097, len(r.b))], 0)
	if n < 0 {
		r.bad = true
		return nil
	}
	return r.take(uint32(n + 1))[:n]
}
func (r *cursor) uleb() uint32 { return uint32(r.leb(false)) }
func (r *cursor) leb(signed bool) int64 {
	var x int64
	for shift := 0; shift < 35; shift += 7 {
		v := r.byte()
		x |= int64(v&127) << shift
		if v&128 == 0 {
			if signed && v&64 != 0 {
				x -= 1 << (shift + 7)
			}
			if x > math.MaxUint32 || signed && (x < math.MinInt32 || x > math.MaxInt32) {
				r.bad = true
			}
			return x
		}
	}
	r.bad = true
	return 0
}
