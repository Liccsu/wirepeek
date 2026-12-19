package main

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/Liccsu/wirepeek/internal/firmware"
	"github.com/Liccsu/wirepeek/internal/stream"
)

func TestPrivateAnnotationExport(t *testing.T) {
	c := stream.Capture{ID: 7, TriggerID: 111, Rule: "SECRET", Metadata: map[string]string{"endpoint": "SECRET"}, Lines: []stream.Line{{ID: 111, Text: "SECRET", Hex: "deadbeef"}}, RegisterHints: []stream.RegisterHint{
		{LineID: 111, Name: "PC", Value: "0xdeadbeef"}, {LineID: 112, Name: "BFAR", Value: "0xdeadbeef"}, {LineID: 113, Name: "LR", Value: "0xdeadbeef"},
	}}
	r := firmware.Result{SHA256: "SECRET_digest", BuildID: "SECRET_ID", TriggerBuildID: "SECRET_ID", Matches: []firmware.Match{
		{Status: "matched", Name: "SECRET", Source: "SECRET.c:41", Offset: 0}, {Status: "unknown"},
	}}
	var app Terminal
	app.annotations = redact(c, r)
	path := filepath.Join(t.TempDir(), "summary.json")
	calls := 0
	choose := func() (string, error) { calls++; return path, nil }
	for _, item := range []struct {
		id  uint64
		sha string
	}{{8, r.SHA256}, {7, "old"}} {
		if _, err := app.saveAnnotations(context.Background(), item.id, item.sha, choose); err == nil || calls != 0 {
			t.Fatal("stale selection")
		}
	}
	if _, err := app.saveAnnotations(context.Background(), 7, r.SHA256, func() (string, error) { return "", nil }); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatal(err)
	}
	if _, err := app.saveAnnotations(context.Background(), 7, r.SHA256, choose); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(path)
	if err != nil || strings.Contains(string(b), "SECRET") || strings.Contains(string(b), "deadbeef") {
		t.Fatal(string(b), err)
	}
	if runtime.GOOS != "windows" {
		info, e := os.Stat(path)
		if e != nil || info.Mode().Perm()&0077 != 0 {
			t.Fatal(info, e)
		}
	}
	var obj map[string]any
	if err := json.Unmarshal(b, &obj); err != nil {
		t.Fatal(err)
	}
	if obj["buildIdComparison"] != "equal" || obj["targetVerified"] != false || obj["captureId"] != float64(7) {
		t.Fatal(obj)
	}
	rows := obj["rows"].([]any)
	if len(rows) != 2 || rows[0].(map[string]any)["sourceLine"] != float64(41) || rows[0].(map[string]any)["offset"] != float64(0) || rows[1].(map[string]any)["lineId"] != float64(113) {
		t.Fatal(rows)
	}
	if _, ok := rows[1].(map[string]any)["offset"]; ok {
		t.Fatal(rows)
	}
	if redact(c, r.WithTriggerID("different")) != nil {
		t.Fatal("mismatch")
	}
	if redact(c, firmware.Result{}) != nil {
		t.Fatal("missing result")
	}
}

func TestSummaryPickerCancellationAndExclusion(t *testing.T) {
	var app Terminal
	app.annotations = &annotationSummary{digest: "digest", CaptureID: 8}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	path := filepath.Join(t.TempDir(), "result.json")
	if err := os.WriteFile(path, []byte("original"), 0600); err != nil {
		t.Fatal(err)
	}
	_, err := app.saveAnnotations(ctx, 8, "digest", func() (string, error) {
		if _, e := app.saveAnnotations(ctx, 8, "digest", func() (string, error) { t.Fatal("second picker"); return "", nil }); e == nil {
			t.Fatal("second export accepted")
		}
		if _, e := app.ResolveFirmware(ctx, 8); e == nil {
			t.Fatal("concurrent resolution accepted")
		}
		cancel()
		return path, nil
	})
	if err != context.Canceled || app.firmwareBusy.Load() {
		t.Fatal(err)
	}
	if b, e := os.ReadFile(path); e != nil || string(b) != "original" {
		t.Fatal(e, string(b))
	}
}

func TestSelectSource(t *testing.T) {
	ctx := context.Background()
	var app Terminal
	r := firmware.Result{SHA256: "sha", Matches: []firmware.Match{{Status: "unknown"}, {Status: "matched", Source: "board.c:1"}}}
	c := stream.Capture{ID: 7, RegisterHints: []stream.RegisterHint{{Name: "PC"}, {Name: "LR"}}}
	app.annotations = redact(c, r)
	app.sources = r.Matches
	path := filepath.Join(t.TempDir(), "board.c")
	if err := os.WriteFile(path, []byte("private"), 0600); err != nil {
		t.Fatal(err)
	}
	calls := 0
	choose := func() (string, error) { calls++; return path, nil }
	for _, tc := range []struct {
		id  uint64
		sha string
		i   int
	}{{7, "sha", -1}, {7, "sha", 2}, {7, "sha", 0}, {8, "sha", 1}, {7, "other", 1}} {
		if _, err := app.selectSource(ctx, tc.id, tc.sha, tc.i, choose); err == nil || calls != 0 {
			t.Fatal(tc, err)
		}
	}
	app.firmwareBusy.Store(true)
	if _, err := app.selectSource(ctx, 7, "sha", 1, choose); err == nil || calls != 0 {
		t.Fatal(err)
	}
	app.firmwareBusy.Store(false)
	if got, err := app.selectSource(ctx, 7, "sha", 1, func() (string, error) { return "", nil }); err != nil || got != "" {
		t.Fatal(err, got)
	}
	canceled, cancel := context.WithCancel(ctx)
	if _, err := app.selectSource(canceled, 7, "sha", 1, func() (string, error) { cancel(); return path, nil }); err != context.Canceled {
		t.Fatal(err)
	}
	if got, err := app.selectSource(ctx, 7, "sha", 1, choose); err != nil || got != "unknown" || calls != 1 {
		t.Fatal(got, err)
	}
	app.annotations = nil
	if _, err := app.selectSource(ctx, 7, "sha", 1, choose); err == nil || calls != 1 {
		t.Fatal(err)
	}
}
