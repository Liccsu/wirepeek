package main

import (
	"context"
	"encoding/json"
	"github.com/Liccsu/wirepeek/internal/stream"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestOpenSnapshot(t *testing.T) {
	var app Terminal // no live engine or file path supplied by the frontend
	dir := t.TempDir()
	p := filepath.Join(dir, "fault.JSON")
	d, _ := stream.NewDetector(stream.DefaultRules)
	d.Add(stream.MakeLine(1, []byte("HardFault PC=0x08001234 DEVICE_TIME=2026-12-01T01:02:03Z\n"), false), nil)
	d.Boundary("disconnect")
	c, _ := d.Capture(1)
	b, _ := json.MarshalIndent(c.WithRegisterHints(), "", "  ")
	write := func(path string, b []byte) {
		if err := os.WriteFile(path, b, 0600); err != nil {
			t.Fatal(err)
		}
	}
	write(p, b)
	calls := 0
	choose := func() (string, error) { calls++; return p, nil }
	ctx := t.Context()
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	if _, e := app.openSnapshot(canceled, choose); e != context.Canceled || calls != 0 {
		t.Fatal(e, calls)
	}
	app.snapshotBusy.Store(true)
	if _, e := app.openSnapshot(ctx, choose); e == nil || calls != 0 {
		t.Fatal(e, calls)
	}
	app.snapshotBusy.Store(false)
	if out, e := app.openSnapshot(ctx, func() (string, error) { return "", nil }); e != nil || out != nil {
		t.Fatal(e)
	}
	out, e := app.openSnapshot(ctx, choose)
	if e != nil || out == nil || out.ID != 1 || out.DeviceTime != "2026-12-01T01:02:03Z" || out.TriggeredAt != "" || len(out.RegisterHints) != 1 {
		t.Fatal(out, e)
	}
	reject := func(path string) {
		t.Helper()
		if got, e := app.openSnapshot(ctx, func() (string, error) { return path, nil }); e == nil || got != nil || strings.Contains(e.Error(), dir) || app.snapshotBusy.Load() {
			t.Fatal(got, e)
		}
	}
	link := filepath.Join(dir, "link.json")
	if os.Symlink(p, link) == nil {
		reject(link)
	}
	write(p+"x", b)
	reject(p + "x")
	write(p, []byte(`{"schema":"wirepeek.location-summary.v1"}`))
	reject(p)
	if e := os.Truncate(p, stream.MaxSnapshotBytes+1); e != nil {
		t.Fatal(e)
	}
	reject(p)
}
