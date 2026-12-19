package firmware

import (
	"context"
	"debug/elf"
	"encoding/binary"
	"testing"
)

func v5unit(entries []byte, program ...byte) []byte {
	// Address size 4, no segment selectors. As in Clang, file 0 is explicit.
	h := []byte{1, 1, 1, 251, 14, 13, 0, 1, 1, 1, 1, 0, 0, 0, 1, 0, 0, 1}
	h = append(h, entries...)
	b := []byte{0, 0, 0, 0, 5, 0, 4, 0, byte(len(h)), 0, 0, 0}
	b = append(b, h...)
	b = append(b, 0, 5, 2, 0x30, 0x12, 0, 8)
	b = append(b, program...)
	b = append(b, 1, 2, 8, 0, 1, 1)
	binary.LittleEndian.PutUint32(b, uint32(len(b)-4))
	return b
}

func v5image(t *testing.T, tab []byte) []byte {
	b := lineImage(t, tab)
	b[48] = 7
	copy(b[423:], ".debug_line_str\x00")
	b[692] = 29
	pool := []byte("/secret\x00src/board.c\x00")
	// Relocate the section table past the line data to make room.
	pos := len(b) + len(pool)
	b = append(b, pool...)
	b = append(b, b[512:752]...)
	b = append(b, make([]byte, 40)...)
	binary.LittleEndian.PutUint32(b[32:], uint32(pos))
	if _, err := binary.Encode(b[pos+240:], binary.LittleEndian, elf.Section32{Name: 13, Type: uint32(elf.SHT_PROGBITS), Off: uint32(pos - len(pool)), Size: uint32(len(pool))}); err != nil {
		t.Fatal(err)
	}
	return b
}
func clangEntries() []byte {
	// Directory path, file path, directory index, 16-byte metadata.
	return append([]byte{1, 1, 31, 1, 0, 0, 0, 0, 3, 1, 31, 2, 15, 5, 30, 1, 8, 0, 0, 0, 0}, make([]byte, 16)...)
}
func TestLine5(t *testing.T) {
	check := func(tab []byte, want string) {
		t.Helper()
		got, err := Resolve(context.Background(), v5image(t, tab), []uint32{0x8001235})
		if err != nil || got.Matches[0].Name != "handler" || got.Matches[0].Source != want {
			t.Fatal(got, err, want)
		}
	}
	check(v5unit(clangEntries(), 4, 0, 3, 9), "board.c:10")
	inline := []byte{1, 1, 8, 1, 'd', 0, 1, 1, 8, 2, 'a', 0, 'b', 0}
	check(v5unit(inline), "b:1")
	check(v5unit(inline, 4, 0), "a:1")
	check(v5unit(inline, 4, 2), "")
	check(v5unit(clangEntries(), 4, 0, 3, 9, 0, 1, 1), "")
	for _, i := range []int{1, 2, 4, 8, 9, 10, 15, 16, 20} {
		e := clangEntries()
		e[i] = 127
		check(v5unit(e, 4, 0), "")
	}
}

func TestDuplicateLineSections(t *testing.T) {
	for _, reverse := range []bool{false, true} {
		b := v5image(t, lineUnit(4, 1, 2, 8, 0, 1, 1))
		start := binary.LittleEndian.Uint32(b[32:]) + 5*40
		duplicated := b[start+40:]
		copy(duplicated, b[start:start+40])
		if reverse {
			duplicated = b[start : start+40]
		}
		binary.LittleEndian.PutUint32(duplicated[8:], uint32(elf.SHF_COMPRESSED))
		r, err := Resolve(context.Background(), b, []uint32{0x8001234})
		if err != nil || r.Matches[0].Source != "" {
			t.Errorf("reverse=%v: %v %v", reverse, r, err)
		}
	}
}

func TestLine5PoolsAndMixedVersions(t *testing.T) {
	entries := clangEntries()
	entries[2], entries[10] = formStrp, formStrp
	u := v5unit(entries, 4, 0, 3, 9)
	old := lineUnit(4, 1, 2, 8, 0, 1, 1)
	old[len(old)-10] = 0x40 // DW_LNE_set_address for the second function
	b := v5image(t, append(u, old...))
	clear(b[423:439])
	copy(b[423:], ".debug_str")
	got, err := Resolve(context.Background(), b, []uint32{0x8001234, 0x8001240})
	if err != nil || got.Matches[0].Source != "board.c:10" || got.Matches[1].Source != "board.c:1" {
		t.Fatal(got, err)
	}
	scan := lineScan{ctx: context.Background(), debugStrings: []byte("/secret\x00src/board.c\x00"), remaining: maxOps, stringBudget: 19}
	if scan.unit(&cursor{b: u[4:]}) {
		t.Fatal("indirect string budget exceeded")
	}
}

func FuzzLine5(f *testing.F) {
	f.Add(v5unit(clangEntries(), 4, 0))
	f.Fuzz(func(t *testing.T, tab []byte) {
		if len(tab) > 4096 {
			return
		}
		r, err := Resolve(context.Background(), v5image(t, tab), []uint32{0x8001234})
		if err != nil || r.Matches[0].Name != "handler" {
			t.Fatal(r, err)
		}
	})
}
