package main

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/Liccsu/wirepeek/internal/engine"
	"github.com/Liccsu/wirepeek/internal/workspace"
	"github.com/egoist/mygo"
)

func TestDroppedPathMustComeFromSingleNativeEvent(t *testing.T) {
	app := Terminal{core: engine.New()}
	defer app.core.Close()
	path := filepath.Join(t.TempDir(), "调试.raw")
	if err := os.WriteFile(path, []byte("HardFault\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := app.OpenDropped(path, "utf-8"); err == nil {
		t.Fatal("read a path without a native file drop")
	}
	app.onFileDrop(&mygo.FileDropEvent{Paths: []string{path}})
	app.onFileDrop(&mygo.FileDropEvent{Paths: []string{path, path}})
	if err := app.OpenDropped(path, "utf-8"); err == nil {
		t.Fatal("stale drop consumed after another selection")
	}
	app.onFileDrop(&mygo.FileDropEvent{Paths: []string{path}})
	if err := app.OpenDropped(path, "utf-8"); err != nil {
		t.Fatal(err)
	}
	if err := app.OpenDropped(path, "utf-8"); err == nil {
		t.Fatal("drop token reused")
	}
}

func TestShippedExampleOffline(t *testing.T) {
	for _, embedded := range []bool{false, true} {
		name := "uart-fault.txt"
		if embedded {
			name = "示例 · uart-fault.txt"
		}
		t.Run(name, func(t *testing.T) {
			app := Terminal{core: engine.New()}
			defer app.core.Close()
			if embedded {
				if err := app.OpenExample(); err != nil {
					t.Fatal(err)
				}
			} else {
				path := filepath.Join("examples", "uart-fault.txt")
				app.onFileDrop(&mygo.FileDropEvent{Paths: []string{path}})
				if err := app.OpenDropped(path, "utf-8"); err != nil {
					t.Fatal(err)
				}
			}
			deadline := time.Now().Add(3 * time.Second)
			for time.Now().Before(deadline) {
				v := app.Poll(0, 0, 0, false)
				if v.Status.State == "DISCONNECTED" {
					c, err := app.Capture(1)
					if err != nil || v.Status.Error != "" || v.Status.Endpoint != name || c.Metadata["endpoint"] != name ||
						v.Frame.Stats.Lines != 151 || len(v.Frame.Captures) != 1 ||
						c.Rule != "HardFault" || c.TriggerID != 121 || c.Before != 100 || c.After != 30 || !c.Complete {
						t.Fatalf("offline example: %+v %+v %v", v.Status, v.Frame.Captures, err)
					}
					return
				}
				time.Sleep(10 * time.Millisecond)
			}
			t.Fatal("example import timed out")
		})
	}
}

func TestCorruptWorkspaceStaysUntouched(t *testing.T) {
	path := filepath.Join(t.TempDir(), "workspace.json")
	if err := os.WriteFile(path, []byte("{"), 0600); err != nil {
		t.Fatal(err)
	}
	_, err := workspace.Load(path)
	app := Terminal{path: path, loadErr: err, settings: workspace.Default()}
	if _, saveErr := app.SaveSettings(workspace.Default(), 0); app.Startup().Warning == "" || !errors.Is(saveErr, err) {
		t.Fatal("configuration load failure is hidden")
	}
	if data, err := os.ReadFile(path); err != nil || string(data) != "{" {
		t.Fatal("configuration overwritten", err)
	}
}
