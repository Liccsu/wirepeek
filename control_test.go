package main

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Liccsu/wirepeek/internal/engine"
	"github.com/Liccsu/wirepeek/internal/harness"
	"github.com/Liccsu/wirepeek/internal/stream"
	"github.com/Liccsu/wirepeek/internal/workspace"
)

func TestMCPModesAndRoot(t *testing.T) {
	for _, args := range [][]string{nil, {"--native-flag"}} {
		d, err := desktopFlags(args)
		if err != nil || d.mode != harness.Off {
			t.Fatal(d, err)
		}
	}
	d, err := desktopFlags([]string{"--mcp=control", "--mcp-root", "runs"})
	if err != nil || d.mode != harness.Control || d.root != "runs" {
		t.Fatal(d, err)
	}
	if _, err := desktopFlags([]string{"--mcp=unknown"}); err == nil {
		t.Fatal("bad mode accepted")
	}
	if err := runMCP([]string{"--attach", "--root", "runs"}); err == nil || !strings.Contains(err.Error(), "--attach") {
		t.Fatal("attach override", err)
	}
	if err := runMCP([]string{"--attach", "--read-only"}); err == nil {
		t.Fatal("ambiguous attach")
	}
	path := filepath.Join(t.TempDir(), "artifacts")
	tr := &Terminal{core: engine.New(), settings: workspace.Default()}
	defer tr.core.Close()
	o, err := tr.options(path, true)
	if err != nil || !o.ReadOnly || o.View != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("read-only startup wrote files", err)
	}
	if _, err := tr.options(path, false); err != nil {
		t.Fatal(err)
	}
	if fi, err := os.Stat(path); err != nil || !fi.IsDir() {
		t.Fatal(err)
	}
}

func TestMCPSettingsConflictAndCapture(t *testing.T) {
	dir := t.TempDir()
	tr := &Terminal{core: engine.New(), settings: workspace.Default(), path: filepath.Join(dir, "workspace.json")}
	defer tr.core.Close()
	o, err := tr.options(dir, false)
	if err != nil {
		t.Fatal(err)
	}
	startup := tr.Startup()
	_, err = o.Edit(func(p *workspace.Settings) error {
		p.Rules = []stream.Rule{{Name: "DMA", Pattern: "DMA stalled"}}
		p.Highlights = []string{"DMA"}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tr.SaveSettings(startup.Settings, startup.Revision); err == nil {
		t.Fatal("stale desktop write succeeded")
	}
	_, err = o.Edit(func(p *workspace.Settings) error { p.FontSize = 40; return nil })
	if err == nil || tr.Startup().Revision != startup.Revision+1 {
		t.Fatal("invalid settings changed revision")
	}
	saved, err := workspace.Load(tr.path)
	if err != nil || len(saved.Rules) != 1 || saved.Rules[0].Name != "DMA" || saved.FontSize != 14 {
		t.Fatal(saved, err)
	}
	if err := tr.OpenExample(); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer cancel()
	for tr.core.Poll(0).Status.State == "IMPORTING" && ctx.Err() == nil {
		time.Sleep(time.Millisecond)
	}
	c, err := tr.core.Capture(1)
	if err != nil || c.Rule != "DMA" || c.TriggerID != 119 || !c.Complete {
		t.Fatalf("custom rule #%d %q: %v", c.TriggerID, c.Rule, err)
	}
}

func TestViewCancellationReleasesSlot(t *testing.T) {
	tr := &Terminal{desktop: &desktop{}}
	d := tr.desktop
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer cancel()
	wait := func() *viewCommand {
		t.Helper()
		for ctx.Err() == nil {
			if cmd := d.poll().Command; cmd != nil {
				return cmd
			}
			time.Sleep(time.Millisecond)
		}
		t.Fatal("view command missing")
		return nil
	}
	done := make(chan error, 1)
	first, stop := context.WithCancel(ctx)
	defer stop()
	go func() { _, err := d.view(first, harness.ViewRequest{}); done <- err }()
	old := wait()
	if _, err := d.view(ctx, harness.ViewRequest{}); err == nil || err.Error() != "VIEW_BUSY" {
		t.Fatal(err)
	}
	stop()
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	go func() { _, err := d.view(ctx, harness.ViewRequest{Format: "hex"}); done <- err }()
	fresh := wait()
	tr.ViewApplied(old.ID, harness.ViewState{}, "stale reply")
	if fresh.ID == old.ID || fresh.Request.Format != "hex" {
		t.Fatal(fresh)
	}
	tr.ViewApplied(fresh.ID, harness.ViewState{Format: "hex"}, "")
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}
