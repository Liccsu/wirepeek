package main

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLookup(t *testing.T) {
	a, x := inputs(t, 0x1000, "LR=0x1004", "HardFault", "")
	b, y := inputs(t, 0x2000, "PC=0x2004", "HardFault", buildLabel)
	c, z := inputs(t, 0x3000, "PC=0x3004", "HardFault", buildLabel)
	var out bytes.Buffer
	if err := run(t.Context(), []string{"group", a, x, b, y, c, z}, &out); err != nil {
		t.Fatal(err)
	}
	report := filepath.Join(t.TempDir(), "group.json")
	save := func(data string) {
		t.Helper()
		if err := os.WriteFile(report, []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	// An unselected case need not be accessible. Descriptions are untrusted.
	if err := os.Remove(b); err != nil {
		t.Fatal(err)
	}
	data := strings.ReplaceAll(out.String(), "handler", "private/path")
	save(data)
	args := []string{"lookup", "-report", report, "-context", "100", "--", "1", a, x, "3", c, z}
	out.Reset()
	if err := run(t.Context(), args, &out); err != nil {
		t.Fatal(err)
	}
	var got struct {
		BeforeCase int        `json:"beforeCase"`
		AfterCase  int        `json:"afterCase"`
		Comparison comparison `json:"comparison"`
	}
	if err := json.Unmarshal(out.Bytes(), &got); err != nil || got.BeforeCase != 1 || got.AfterCase != 3 ||
		got.Comparison.After.Function != "handler" || got.Comparison.Before.Firmware == "" ||
		got.Comparison.Changes == nil || got.Comparison.Decision != "" || strings.Contains(out.String(), "private") {
		t.Fatal(err, out.String())
	}
	reject := func(ctx context.Context, bad []string) {
		t.Helper()
		out.Reset()
		if err := run(ctx, bad, &out); err == nil || out.Len() != 0 {
			t.Fatal("invalid lookup", bad, out.String())
		}
	}
	for pos, values := range map[int][]string{
		4: {"0", "101", "-1", "0x1"}, 6: {"0", "3", "4", "+1", "1.0"}, 9: {"1", "2", "4"},
		7: {c}, 8: {z}, 10: {a}, 11: {x},
	} {
		for _, v := range values {
			bad := append([]string(nil), args...)
			bad[pos] = v
			reject(t.Context(), bad)
		}
	}
	reject(t.Context(), append([]string{"lookup", "-context", "2"}, args[1:]...))
	reject(t.Context(), append([]string{"lookup", "-decision", "same"}, args[1:]...))
	reject(t.Context(), append(args[:3:3], args[5:]...))
	reject(t.Context(), append(args[:6:6], "3", c, z, "1", a, x))
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	reject(ctx, args)

	var r groupReport
	if err := json.Unmarshal([]byte(data), &r); err != nil {
		t.Fatal(err)
	}
	// A well-formed but stale fingerprint must fail even without a PC.
	hash := r.Cases[0].Firmware
	changed := "0"
	if hash[0] == '0' {
		changed = "1"
	}
	save(strings.Replace(data, hash, changed+hash[1:], 1))
	out.Reset()
	if err := run(t.Context(), args, &out); err == nil || !strings.Contains(err.Error(), "指纹") || out.Len() != 0 {
		t.Fatal("accepted stale firmware for case without PC", err, out.String())
	}
	for _, invalid := range []string{
		data + "{}", strings.Repeat(" ", 65536) + data,
		strings.Replace(data, `"cases":`, `"cases":[],"cases":`, 1),
		strings.Replace(data, `"cases":`, `"path":"other.json","cases":`, 1),
		strings.Replace(data, `"cases":`, `"Cases":`, 1),
		strings.Replace(data, r.Cases[1].Snapshot, r.Cases[0].Snapshot, 1),
		strings.Replace(data, r.Cases[1].Firmware, strings.Repeat("z", 64), 1),
		strings.Replace(data, `"reviews":[]`, `"reviews":null`, 1),
		strings.Replace(data, `"reviews":[]`, `"reviews":[{"before":0,"after":3,"decision":"same"}]`, 1),
		strings.Replace(data, `"candidates":[[2,3]]`, `"candidates":[[1,4]]`, 1),
	} {
		save(invalid)
		reject(t.Context(), args)
	}
}

func TestReportShapeBounds(t *testing.T) {
	for _, tc := range []struct {
		data string
		ok   bool
	}{
		{`{"reviews":[` + strings.Repeat("1,", 119) + "1]}", true},
		{`{"reviews":[` + strings.Repeat("1,", 120) + "1]}", false},
		{`{"appliedReviews":{"sameGroups":[[1,2]]}}`, true},
		{`{"appliedReviews":{"sameGroups":[[[1,2]]]}}`, false},
	} {
		if err := checkReportShape(t.Context(), []byte(tc.data)); (err == nil) != tc.ok {
			t.Fatal(tc.data, err)
		}
	}
}
