package firmware

import (
	"bytes"
	"context"
	"debug/elf"
	"encoding/binary"
	"testing"
)

func lineImage(t *testing.T, table []byte) []byte {
	t.Helper()
	b := append(image(t), make([]byte, 256)...)
	copy(b[512:], b[52:212])
	binary.LittleEndian.PutUint32(b[32:], 512)
	binary.LittleEndian.PutUint16(b[48:], 6)
	binary.LittleEndian.PutUint16(b[50:], 4)
	copy(b[410:], "\x00.debug_line\x00")
	for i, s := range []elf.Section32{
		{Type: uint32(elf.SHT_STRTAB), Off: 410, Size: 13},
		{Name: 1, Type: uint32(elf.SHT_PROGBITS), Off: 768, Size: uint32(len(table))},
	} {
		if _, err := binary.Encode(b[672+i*40:], binary.LittleEndian, s); err != nil {
			t.Fatal(err)
		}
	}
	return append(b, table...)
}
func lineUnit(version byte, program ...byte) []byte {
	header := []byte{1}
	if version >= 4 {
		header = append(header, 1)
	}
	header = append(header, 1, 251, 14, 13, 0, 1, 1, 1, 1, 0, 0, 0, 1, 0, 0, 1)
	header = append(header, []byte("/private/home\x00\x00C:\\project\\board.c\x00\x01\x00\x00irq.c\x00\x00\x00\x00\x00")...)
	unit := []byte{0, 0, 0, 0, version, 0, byte(len(header)), 0, 0, 0}
	unit = append(unit, header...)
	unit = append(unit, 0, 5, 2, 0x30, 0x12, 0, 8)
	unit = append(unit, program...)
	binary.LittleEndian.PutUint32(unit, uint32(len(unit)-4))
	return unit
}
func TestSourceRows(t *testing.T) {
	for _, v := range []byte{2, 3, 4} {
		// Same PC emitted twice; the last row applies. End is exclusive.
		u := lineUnit(v, 1, 3, 41, 1, 4, 2, 73, 9, 4, 0, 0, 1, 1)
		b := lineImage(t, u)
		before := bytes.Clone(b)
		r, err := Resolve(context.Background(), b, []uint32{0x8001231, 0x8001233, 0x8001234, 0x8001238})
		if err != nil || !bytes.Equal(b, before) {
			t.Fatal(v, err)
		}
		for i, want := range []string{"board.c:42", "board.c:42", "irq.c:41", ""} {
			if r.Matches[i].Source != want {
				t.Fatal(v, i, r.Matches)
			}
		}
	}
}
func TestUnsafeLineTablesPreserveFunctions(t *testing.T) {
	good := lineUnit(4, 1, 2, 8, 0, 1, 1)
	for _, tab := range [][]byte{
		lineUnit(5, 1, 2, 8, 0, 1, 1), lineUnit(4, 1, 2, 8), lineUnit(4, 4, 99, 1, 2, 8, 0, 1, 1),
		lineUnit(4, 4, 0x80, 0x80, 0x80, 0x80, 8, 1, 2, 8, 0, 1, 1),
		lineUnit(4, 1, 2, 255, 255, 255, 255, 127, 0, 1, 1),
		lineUnit(4, 1, 2, 8, 0, 8, 1), lineUnit(4, 3, 127, 1, 2, 8, 0, 1, 1),
		append(bytes.Clone(good), lineUnit(4, 3, 1, 1, 2, 8, 0, 1, 1)...),
		append(bytes.Clone(good), 0xff),
		bytes.Replace(good, []byte("board.c"), []byte("bad\n!.c"), 1),
	} {
		r, err := Resolve(context.Background(), lineImage(t, tab), []uint32{0x8001234})
		if err != nil || r.Matches[0].Source != "" || r.Matches[0].Name != "handler" {
			t.Fatal(r, err)
		}
	}
}
func FuzzSourceRows(f *testing.F) {
	f.Add(lineUnit(4, 1, 2, 8, 0, 1, 1))
	f.Fuzz(func(t *testing.T, tab []byte) {
		if len(tab) > 4096 {
			return
		}
		r, err := Resolve(context.Background(), lineImage(t, tab), []uint32{0x8001234})
		if err != nil || r.Matches[0].Name != "handler" {
			t.Fatal(r, err)
		}
	})
}

func TestLineLimitsAndCancellation(t *testing.T) {
	// Exercise the operation budget independently of the section size cap.
	program := bytes.Repeat([]byte{6}, maxOps)
	program = append(program, 1, 2, 8, 0, 1, 1)
	b := lineImage(t, lineUnit(4, program...))
	r, err := Resolve(context.Background(), b, []uint32{0x8001234})
	if err != nil || r.Matches[0].Name != "handler" || r.Matches[0].Source != "" {
		t.Fatal(r, err)
	}
	ctx := &cancelAfter{context.Background(), 8}
	if got, err := Resolve(ctx, b, []uint32{0x8001234}); err != context.Canceled || got.Matches != nil {
		t.Fatal(got, err)
	}
}
