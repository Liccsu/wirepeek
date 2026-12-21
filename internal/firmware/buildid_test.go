package firmware

import (
	"context"
	"debug/elf"
	"encoding/binary"
	"os"
	"path/filepath"
	"testing"
)

func buildImage(t *testing.T) []byte {
	b := lineImage(t, lineUnit(4, 1, 2, 8, 0, 1, 1))
	copy(b[410:], "\x00.note.gnu.build-id\x00")
	b[692] = 20
	if _, err := binary.Encode(b[712:], binary.LittleEndian, elf.Section32{Type: uint32(elf.SHT_NOTE), Name: 1, Off: 448, Size: 36, Addralign: 4}); err != nil {
		t.Fatal(err)
	}
	copy(b[448:], []byte{4, 0, 0, 0, 20, 0, 0, 0, 3, 0, 0, 0, 'G', 'N', 'U', 0})
	for i := range 20 {
		b[464+i] = byte(i + 1)
	}
	return b
}
func TestBuildIDOnCacheHit(t *testing.T) {
	b := buildImage(t)
	p := filepath.Join(t.TempDir(), "target.elf")
	if err := os.WriteFile(p, b, 0600); err != nil {
		t.Fatal(err)
	}
	var cache Cache
	const want = "0102030405060708090a0b0c0d0e0f1011121314"
	for _, id := range []string{"", "ff02030405060708090a0b0c0d0e0f1011121314", want} {
		r, err := cache.Load(context.Background(), p, []uint32{0x08001234})
		if err != nil || r.BuildID != want || r.TriggerBuildID != "" || len(r.Matches) != 1 {
			t.Fatal(r, err)
		}
		r = r.WithTriggerID(id)
		if r.TriggerBuildID != id || (len(r.Matches) == 0) != (id != "" && id != want) {
			t.Fatal(r)
		}
	}
}
func TestBuildIDMalformed(t *testing.T) {
	for _, off := range []int{448, 452, 456, 460, 463, 712, 716, 728, 732} {
		b := buildImage(t)
		b[off] = 255
		r, err := Resolve(context.Background(), b, []uint32{0x8001234})
		if err != nil || r.BuildID != "" || r.Matches[0].Name != "handler" {
			t.Fatal(off, r, err)
		}
	}
}

func TestIdentityWithoutSymbols(t *testing.T) {
	b := buildImage(t)
	path := filepath.Join(t.TempDir(), "target.axf")
	// Remove the symbol table without changing the separate note.
	sections, _, err := imageSections(b)
	if err != nil {
		t.Fatal(err)
	}
	start := int(binary.LittleEndian.Uint32(b[32:]))
	for i, section := range sections {
		if section.Type == uint32(elf.SHT_SYMTAB) {
			binary.LittleEndian.PutUint32(b[start+40*i+4:], 0)
		}
	}
	var last Result
	for _, prefix := range []byte{1, 0xab} {
		b[464] = prefix
		if err := os.WriteFile(path, b, 0600); err != nil {
			t.Fatal(err)
		}
		got, err := FileIdentity(t.Context(), path)
		if err != nil || len(got.BuildID) != 40 || got.BuildID == last.BuildID || got.SHA256 == last.SHA256 || len(got.Matches) != 0 {
			t.Fatal(got, err)
		}
		last = got
	}
}
