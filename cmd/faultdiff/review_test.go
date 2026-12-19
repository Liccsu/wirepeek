package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestManualReview(t *testing.T) {
	a, x := inputs(t, 0x1000, "PC=0x1004", "HardFault", "DEVICE_ID=acdc1234")
	b, y := inputs(t, 0x2000, "PC=0x2004", "HardFault", "")
	args := []string{"-before", a, "-before-elf", x, "-after", b, "-after-elf", y}
	path := filepath.Join(t.TempDir(), "review.json")
	var output bytes.Buffer
	for i, extra := range [][]string{{"-decision", "separate", "-save-review", path}, {"-review", path}} {
		output.Reset()
		if err := run(t.Context(), append(args, extra...), &output); err != nil {
			t.Fatal(err)
		}
		var report map[string]any
		if err := json.Unmarshal(output.Bytes(), &report); err != nil || report["suggestion"] != "candidate" || report["decision"] != "separate" {
			t.Fatal(i, err, report)
		}
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	for _, secret := range []string{"private", "handler", "acdc1234", "HardFault", "0x1004"} {
		if bytes.Contains(raw, []byte(secret)) {
			t.Fatal(secret)
		}
	}
	for _, bad := range [][]string{{"-decision", "unknown"}, {"-decision", "same", "-review", path}, {"-save-review", path}, {"-decision", "same", "-save-review", path}, {"-decision", "same", "-save-review", a}, {"-decision", "same", "-save-review", path + ".txt"}} {
		output.Reset()
		if err := run(t.Context(), append(args, bad...), &output); err == nil || output.Len() != 0 {
			t.Fatalf("accepted %v", bad)
		}
	}
	if unchanged, _ := os.ReadFile(path); !bytes.Equal(raw, unchanged) {
		t.Fatal("overwritten")
	}
	for _, edit := range []string{strings.Replace(string(raw), "separate", "unknown", 1), "{\"decision\":\"same\"," + string(raw[1:]), "{\"path\":\"bad\"," + string(raw[1:]), strings.Repeat(" ", 4097) + string(raw)} {
		if err := os.WriteFile(path, []byte(edit), 0600); err != nil {
			t.Fatal(err)
		}
		if err := run(t.Context(), append(args, "-review", path), &output); err == nil {
			t.Fatal("invalid review")
		}
	}
}

func TestDecisionBoundToPair(t *testing.T) {
	a, x := inputs(t, 0x1000, "PC=0x1004", "HardFault", "")
	b, y := inputs(t, 0x2000, "PC=0x2006", "HardFault", "")
	path := filepath.Join(t.TempDir(), "correction.json")
	args := []string{"-before", a, "-before-elf", x, "-after", b, "-after-elf", y}
	var out bytes.Buffer
	if err := run(t.Context(), append(args, "-decision", "same", "-save-review", path), &out); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), `"suggestion":"different"`) || !strings.Contains(out.String(), `"decision":"same"`) {
		t.Fatal(out.String())
	}
	for i := range []string{a, x, b, y} {
		altered := append([]string{}, args...)
		altered[2*i+1] = args[(2*i+5)%8]
		out.Reset()
		if err := run(t.Context(), append(altered, "-review", path), &out); err == nil || out.Len() != 0 {
			t.Fatal("stale decision", i)
		}
	}
}

func TestNoPCDecisionStillBindsBothImages(t *testing.T) {
	a, x := inputs(t, 0x1000, "LR=0x1004", "HardFault", "")
	b, y := inputs(t, 0x2000, "PC=0x2004", "HardFault", "GNU_BUILD_ID=bad")
	path := filepath.Join(t.TempDir(), "review.json")
	var out bytes.Buffer
	runPair := func(left, right string, extra ...string) error {
		out.Reset()
		return run(t.Context(), append([]string{"-before", a, "-before-elf", left, "-after", b, "-after-elf", right}, extra...), &out)
	}
	if err := runPair(x, y, "-decision", "same", "-save-review", path); err != nil {
		t.Fatal(err)
	}
	if err := runPair(x, y, "-review", path); err != nil || !strings.Contains(out.String(), `"suggestion":"insufficient"`) {
		t.Fatal(out.String(), err)
	}
	for _, pair := range [][2]string{{y, y}, {x, x}, {x, x + ".missing.elf"}, {a, y}} {
		if err := runPair(pair[0], pair[1], "-review", path); err == nil || out.Len() != 0 {
			t.Errorf("accepted %v", pair)
		}
	}
}
