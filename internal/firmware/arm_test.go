package firmware

import (
	"context"
	"crypto/sha256"
	"debug/elf"
	"encoding/binary"
	"fmt"
	"testing"
)

func image(t *testing.T) []byte {
	t.Helper()
	b := make([]byte, 512)
	put := func(off int, v any) {
		if _, err := binary.Encode(b[off:], binary.LittleEndian, v); err != nil {
			t.Fatal(err)
		}
	}
	id := [16]byte{0x7f, 'E', 'L', 'F', 1, 1, 1}
	put(0, elf.Header32{Ident: id, Type: uint16(elf.ET_EXEC), Machine: uint16(elf.EM_ARM), Version: 1, Ehsize: 52, Shoff: 52, Shentsize: 40, Shnum: 4})
	put(92, elf.Section32{Type: uint32(elf.SHT_PROGBITS), Flags: uint32(elf.SHF_EXECINSTR | elf.SHF_ALLOC), Addr: 0x08001230, Off: 240, Size: 64})
	put(132, elf.Section32{Type: uint32(elf.SHT_STRTAB), Off: 320, Size: 32})
	copy(b[320:], "\x00handler\x00second\x00")
	put(172, elf.Section32{Type: uint32(elf.SHT_SYMTAB), Off: 352, Size: 48, Entsize: 16, Link: 2, Info: 1})
	put(368, elf.Sym32{Name: 1, Value: 0x08001231, Size: 16, Info: 0x12, Shndx: 1})
	put(384, elf.Sym32{Name: 9, Value: 0x08001241, Size: 8, Info: 0x12, Shndx: 1})
	return b
}

func TestARMThumbLookup(t *testing.T) {
	b := image(t)
	wantHash := fmt.Sprintf("%x", sha256.Sum256(b))
	got, err := Resolve(context.Background(), b, []uint32{0x08001234, 0x0800123f, 0x08001240, 0x08001248, 0xfffffff9})
	if err != nil || got.SHA256 != wantHash || len(got.Matches) != 5 {
		t.Fatal(got, err)
	}
	for i, want := range []Match{{Name: "handler", Offset: 4, Status: "matched"}, {Name: "handler", Offset: 14, Status: "matched"}, {Name: "second", Status: "matched"}, {Status: "unknown"}, {Status: "unknown"}} {
		if got.Matches[i] != want {
			t.Fatal(i, got.Matches[i])
		}
	}
	if fmt.Sprintf("%x", sha256.Sum256(b)) != wantHash {
		t.Fatal("modified input")
	}
}
func TestNeverGuessSymbol(t *testing.T) {
	for _, tc := range []struct {
		off  int
		v    uint32
		want string
	}{
		{388, 0x08001235, "ambiguous"}, {376, 0, "unknown"}, {372, 0x08001230, "unknown"}, {376, 0xffffffff, "unknown"}, {368, 32, "unknown"}, {96 + 4, 2, "unknown"}, {321, 0x0000000a, "unknown"},
	} {
		b := image(t)
		binary.LittleEndian.PutUint32(b[tc.off:], tc.v)
		r, err := Resolve(context.Background(), b, []uint32{0x08001234})
		if err != nil || r.Matches[0].Status != tc.want || r.Matches[0].Name != "" {
			t.Fatal(tc, r, err)
		}
	}
}
func TestRejectInvalidImage(t *testing.T) {
	for _, off := range []int{0, 4, 5, 6, 16, 18, 20, 32, 40, 46, 48, 136, 148, 176, 188, 192, 196, 208} {
		b := image(t)
		b[off] = 0xff
		if _, err := Resolve(context.Background(), b, []uint32{1}); err == nil {
			t.Fatal(off)
		}
	}
	b := image(t)
	for i := range 400 {
		if _, err := Resolve(context.Background(), b[:i], []uint32{1}); err == nil {
			t.Fatal(i)
		}
	}
	if _, err := Resolve(context.Background(), b, make([]uint32, 17)); err == nil {
		t.Fatal("unbounded request")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := Resolve(ctx, b, []uint32{1}); err != context.Canceled {
		t.Fatal(err)
	}
}

func TestUnusableAliasCannotProveUniqueMatch(t *testing.T) {
	for _, off := range []int{368, 384} {
		b := image(t)
		binary.LittleEndian.PutUint32(b[388:], 0x08001235)
		binary.LittleEndian.PutUint32(b[off:], 32)
		r, err := Resolve(context.Background(), b, []uint32{0x08001234})
		if err != nil || r.Matches[0].Status != "ambiguous" || r.Matches[0].Name != "" {
			t.Errorf("name at %d: %+v %v", off, r, err)
		}
	}
}

func TestDuplicateSymbolsBoundAllocations(t *testing.T) {
	b := image(t)
	const count = 2048
	b = append(b, make([]byte, 16*count)...)
	binary.LittleEndian.PutUint32(b[192:], 16*count)
	for i := 2; i < count; i++ {
		copy(b[352+i*16:], b[368:384])
	}
	addresses := make([]uint32, 16)
	for i := range addresses {
		addresses[i] = 0x08001234
	}
	if n := testing.AllocsPerRun(3, func() {
		got, err := Resolve(context.Background(), b, addresses)
		if err != nil || got.Matches[15].Name != "handler" {
			t.Fatal(got, err)
		}
	}); n > 150 {
		t.Fatalf("duplicate names allocated %.0f times", n)
	}
}

func TestIgnoreReservedSymbol(t *testing.T) {
	b := image(t)
	copy(b[352:368], b[368:384])
	clear(b[368:384])
	got, err := Resolve(context.Background(), b, []uint32{0x08001234})
	if err != nil || got.Matches[0].Status != "unknown" {
		t.Fatal(got, err)
	}
}

type cancelAfter struct {
	context.Context
	remaining int
}

func (c *cancelAfter) Err() error {
	c.remaining--
	if c.remaining <= 0 {
		return context.Canceled
	}
	return nil
}

func TestCancelDuringFingerprint(t *testing.T) {
	b := append(image(t), make([]byte, 2<<20)...)
	ctx := &cancelAfter{context.Background(), 3}
	got, err := Resolve(ctx, b, []uint32{0x08001234})
	if err != context.Canceled || got.SHA256 != "" || got.Matches != nil {
		t.Fatal(got, err)
	}
}
