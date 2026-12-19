package main

import (
	"bytes"
	"debug/elf"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Liccsu/wirepeek/internal/stream"
)

// Two synthetic Thumb builds can relocate the same symbol independently of
// the PC and Build ID recorded by the target.
func inputs(t *testing.T, base uint32, pc, rule, label string) (string, string) {
	t.Helper()
	dir := t.TempDir()
	file, image := filepath.Join(dir, "private.json"), filepath.Join(dir, "private.axf")
	raw := []byte(rule + " " + pc + " " + label + "\n")
	line := stream.MakeLineAt(1, raw, false, "")
	line.Trigger = 1
	c := stream.Capture{Rule: rule, ID: 1, TriggerID: 1, Lines: []stream.Line{line}}
	data, err := json.Marshal(c.WithRegisterHints())
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(file, data, 0600); err != nil {
		t.Fatal(err)
	}
	b := make([]byte, 512)
	put := func(off int, v any) {
		if _, err := binary.Encode(b[off:], binary.LittleEndian, v); err != nil {
			t.Fatal(err)
		}
	}
	id := [16]byte{0x7f, 'E', 'L', 'F', 1, 1, 1}
	put(0, elf.Header32{Ident: id, Type: uint16(elf.ET_EXEC), Machine: uint16(elf.EM_ARM), Version: 1, Ehsize: 52, Shoff: 52, Shentsize: 40, Shnum: 5, Shstrndx: 2})
	put(92, elf.Section32{Type: uint32(elf.SHT_PROGBITS), Flags: uint32(elf.SHF_EXECINSTR | elf.SHF_ALLOC), Addr: base, Off: 260, Size: 32})
	put(132, elf.Section32{Type: uint32(elf.SHT_STRTAB), Off: 304, Size: 48})
	copy(b[304:], "\x00handler\x00.note.gnu.build-id\x00")
	put(172, elf.Section32{Type: uint32(elf.SHT_SYMTAB), Off: 352, Size: 32, Entsize: 16, Link: 2, Info: 1})
	put(368, elf.Sym32{Name: 1, Value: base + 1, Size: 16, Info: 0x12, Shndx: 1})
	put(212, elf.Section32{Name: 9, Type: uint32(elf.SHT_NOTE), Off: 400, Size: 24})
	put(400, [3]uint32{4, 8, 3})
	copy(b[412:], "GNU\x00abcdefgh")
	if err = os.WriteFile(image, b, 0600); err != nil {
		t.Fatal(err)
	}
	return file, image
}

func TestCompareRelocated(t *testing.T) {
	a, x := inputs(t, 0x1000, "PC=0x1005", "HardFault", "DEVICE_ID=1234abcd GNU_BUILD_ID=6162636465666768")
	b, y := inputs(t, 0x2000, "PC=0x2004", "HardFault", "DEVICE_ID=1234abcd GNU_BUILD_ID=6162636465666768")
	var out bytes.Buffer
	if err := run(t.Context(), []string{"-before", a, "-before-elf", x, "-after", b, "-after-elf", y}, &out); err != nil {
		t.Fatal(err)
	}
	var r comparison
	if err := json.Unmarshal(out.Bytes(), &r); err != nil {
		t.Fatal(err)
	}
	if r.Suggestion != "candidate" || r.Device != "equal" || r.Before.Firmware == r.After.Firmware || r.Before.Snapshot == r.After.Snapshot || r.After.Build != "equal" || r.After.Function != "handler" || r.After.Offset == nil || *r.After.Offset != 4 {
		t.Fatal(out.String())
	}
	for _, bad := range []string{"1234abcd", "private", "0x2004", "abcdefgh"} {
		if strings.Contains(out.String(), bad) {
			t.Fatal(bad)
		}
	}
}

func TestConservativeGrouping(t *testing.T) {
	a, x := inputs(t, 0x1000, "PC=0x1004", "HardFault", "")
	for i, c := range []struct{ pc, rule, label, want string }{
		{"PC=0x3004", "HardFault", "", "candidate"},
		{"PC=0x3006", "HardFault", "", "different"},
		{"PC=0x3004", "Watchdog", "", "different"},
		{"PC=0x3004", "HardFault", "GNU_BUILD_ID=1234567812345678", "insufficient"},
		{"PC=0x3004 PC=0x3004", "HardFault", "", "insufficient"},
		{"PC=broken PC=0x3004", "HardFault", "", "insufficient"},
		{"LR=0x3004", "HardFault", "", "insufficient"},
		{"PC=0x3010", "HardFault", "", "insufficient"},
	} {
		t.Run(fmt.Sprint(i), func(t *testing.T) {
			b, y := inputs(t, 0x3000, c.pc, c.rule, c.label)
			r, err := compare(t.Context(), a, x, b, y, 0)
			if err != nil || r.Suggestion != c.want || r.Before.Build != "unknown" {
				t.Fatal(r, err)
			}
			if c.label != "" && (r.After.Function != "" || r.After.Offset != nil || r.After.Build != "different") {
				t.Fatal(r)
			}
		})
	}
}

func TestRejectMalformedSnapshot(t *testing.T) {
	a, x := inputs(t, 0x1000, "PC=0x1000", "HardFault", "")
	data, _ := os.ReadFile(a)
	if err := os.WriteFile(a, bytes.Replace(data, []byte("PC=0x1000"), []byte("PC=0x1002"), 1), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := compare(t.Context(), a, x, a, x, 0); err == nil {
		t.Fatal("changed text")
	}
}

func TestConflictingTriggerLabels(t *testing.T) {
	a, x := inputs(t, 0x1000, "PC=0x1000", "HardFault", "")
	for _, label := range []string{"GNU_BUILD_ID=6162636465666768 GNU_BUILD_ID=1234567812345678", "GNU_BUILD_ID=bad", "GNU_BUILD_ID=0000000000000000"} {
		b, y := inputs(t, 0x2000, "PC=0x2000", "HardFault", label)
		r, err := compare(t.Context(), a, x, b, y, 0)
		if err != nil || r.Suggestion != "insufficient" || r.After.Function != "" {
			t.Errorf("%q %v %v", label, r, err)
		}
	}
}
