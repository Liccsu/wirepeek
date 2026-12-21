package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

const buildLabel = "GNU_BUILD_ID=6162636465666768"

func TestGroupEvidence(t *testing.T) {
	args := []string{"group", "--"}
	for i, sample := range []struct{ pc, rule, label string }{
		{"PC=0x1005", "HardFault", buildLabel + " DEVICE_ID=acdc1234"},
		{"PC=0x2006", "HardFault", buildLabel},
		{"PC=0x3004", "HardFault", "GNU_BUILD_ID=4142434445464748"},
		{"PC=0x4004", "Watchdog", buildLabel},
		{"PC=0x5004", "HardFault", ""},
		{"PC=0x6004", "HardFault", "GNU_BUILD_ID=1234567812345678"},
		{"LR=0x7004", "HardFault", buildLabel},
		{"PC=0x8006", "HardFault", buildLabel},
		{"PC=0x9004", "HardFault", "GNU_BUILD_ID=bad"},
		{"PC=0xa010", "HardFault", buildLabel},
		{"PC=0xb004", "HardFault", buildLabel},
		{"PC=0xc004", "HardFault", buildLabel},
		{"PC=0xd004", "HardFault", ""},
	} {
		a, x := inputs(t, uint32(i+1)*0x1000, sample.pc, sample.rule, sample.label)
		// Different builds need only agree with their own trigger.
		if i == 2 || i == 11 {
			image, err := os.ReadFile(x)
			if err != nil {
				t.Fatal(err)
			}
			if i == 2 {
				image = bytes.Replace(image, []byte("abcdefgh"), []byte("ABCDEFGH"), 1)
			} else {
				image = bytes.Replace(image, []byte("handler"), []byte("another"), 1)
			}
			if err := os.WriteFile(x, image, 0600); err != nil {
				t.Fatal(err)
			}
		}
		args = append(args, a, x)
	}
	digest := func(path string) string {
		t.Helper()
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		return fmt.Sprintf("%x", sha256.Sum256(data))
	}
	var hashes []string
	for _, path := range args[2:] {
		hashes = append(hashes, digest(path))
	}
	var out bytes.Buffer
	if err := run(t.Context(), args, &out); err != nil {
		t.Fatal(err)
	}
	var report groupReport
	if err := json.Unmarshal(out.Bytes(), &report); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(report.Candidates, [][]int{{1, 3, 11}, {2, 8}}) || !reflect.DeepEqual(report.Singletons, []int{4, 12}) ||
		!reflect.DeepEqual(report.Insufficient, []int{5, 6, 7, 9, 10, 13}) || len(report.Cases) != 13 ||
		!reflect.DeepEqual(report.Unverified, [][2]int{{1, 5}, {3, 5}, {5, 11}, {1, 13}, {3, 13}, {5, 13}, {11, 13}}) {
		t.Fatal(out.String())
	}
	for i, c := range report.Cases {
		if c.Snapshot != hashes[2*i] || c.Firmware != hashes[2*i+1] || c.Snapshot != digest(args[2+2*i]) || c.Firmware != digest(args[3+2*i]) {
			t.Fatal("missing fingerprint or evidence changed", i)
		}
	}
	missing, conflict := report.Cases[4], report.Cases[5]
	if missing.Build != "unknown" || missing.Function != "handler" || conflict.Build != "different" || conflict.Offset != nil {
		t.Fatal(missing, conflict)
	}
	for _, secret := range []string{"private", "acdc1234", "PC=0x", buildLabel} {
		if strings.Contains(out.String(), secret) {
			t.Fatal(secret)
		}
	}

	// Put the relocated build first and check that indices follow input order.
	out.Reset()
	reordered := []string{"group", args[6], args[7], args[22], args[23], args[2], args[3]}
	if err := run(t.Context(), reordered, &out); err != nil {
		t.Fatal(err)
	}
	var rotated groupReport
	if err := json.Unmarshal(out.Bytes(), &rotated); err != nil || !reflect.DeepEqual(rotated.Candidates, [][]int{{1, 2, 3}}) ||
		len(rotated.Cases) != 3 || rotated.Cases[0].Firmware != hashes[5] || rotated.Cases[1].Firmware != hashes[21] {
		t.Fatal(out.String(), err)
	}
}

func TestGroupReview(t *testing.T) {
	a, x := inputs(t, 0x1000, "PC=0x1004", "HardFault", buildLabel)
	b, y := inputs(t, 0x2000, "PC=0x2004", "HardFault", buildLabel)
	c, z := inputs(t, 0x3000, "LR=0x3004", "HardFault", buildLabel)
	save := func(a, x, b, y, decision string) string {
		t.Helper()
		path := filepath.Join(t.TempDir(), "review.json")
		var out bytes.Buffer
		if err := run(t.Context(), []string{"-before", a, "-before-elf", x, "-after", b, "-after-elf", y, "-decision", decision, "-save-review", path}, &out); err != nil {
			t.Fatal(err)
		}
		return path
	}
	split := save(a, x, b, y, "separate")
	left := save(a, x, c, z, "same")
	right := save(b, y, c, z, "same")
	var out bytes.Buffer
	if err := run(t.Context(), []string{"group", "-review", split, "-review", left, "-review", right, a, x, b, y, c, z}, &out); err != nil {
		t.Fatal(err)
	}
	var report groupReport
	want := []groupReview{{1, 2, "separate"}, {1, 3, "same"}, {2, 3, "same"}}
	if err := json.Unmarshal(out.Bytes(), &report); err != nil || !reflect.DeepEqual(report.Reviews, want) ||
		!reflect.DeepEqual(report.Candidates, [][]int{{1, 2}}) || !reflect.DeepEqual(report.Insufficient, []int{3}) {
		t.Fatal(out.String(), err)
	}
	for _, args := range [][]string{
		{"-review", split, b, y, a, x},
		{"-review", left, a, x, c, y},
		{"-review", right, a, x, b, y},
		{"-review", split, "-review", split, a, x, b, y},
	} {
		out.Reset()
		if err := run(t.Context(), append([]string{"group"}, args...), &out); err == nil || out.Len() != 0 {
			t.Fatal("accepted stale, reversed or repeated review", args)
		}
	}
}

func TestGroupBounds(t *testing.T) {
	args := []string{"group"}
	for i := 1; i <= 17; i++ {
		a, x := inputs(t, 0x1000, "LR=0x1004", "HardFault", fmt.Sprint(i))
		args = append(args, a, x)
	}
	var out bytes.Buffer
	if err := run(t.Context(), args[:33], &out); err != nil {
		t.Fatal(err)
	}
	for _, bad := range [][]string{args, args[:3], args[:4], {"group", args[1], args[2], args[1], args[4]},
		{"group", args[1], args[2], args[3], args[4] + ".missing.elf"}, {"group", "-decision", "same", args[1], args[2], args[3], args[4]}} {
		out.Reset()
		if err := run(t.Context(), bad, &out); err == nil || out.Len() != 0 {
			t.Fatal("invalid input produced output", bad)
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := run(ctx, args[:5], &out); err == nil || out.Len() != 0 {
		t.Fatal("cancelled group")
	}
}
