package app

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/Liccsu/wirepeek/internal/engine"
	"github.com/Liccsu/wirepeek/internal/workspace"
	"github.com/egoist/mygo"
)

func testAssets(t *testing.T) Assets {
	t.Helper()
	read := func(name string) []byte {
		t.Helper()
		data, err := os.ReadFile(filepath.Join("..", "..", name))
		if err != nil {
			t.Fatal(err)
		}
		return data
	}
	return Assets{Example: read("examples/uart-fault.txt"), Manifest: read("mygo.json")}
}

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
				app.assets = testAssets(t)
				if err := app.OpenExample(); err != nil {
					t.Fatal(err)
				}
			} else {
				path := filepath.Join("..", "..", "examples", "uart-fault.txt")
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

func TestDeviceEvidenceOnlyOnDesktop(t *testing.T) {
	app := Terminal{core: engine.New()}
	defer app.core.Close()
	const line = "HardFault DEVICE_ID=1234ABCD PC=0x08001234"
	if err := app.core.ImportExample([]byte(line + "\n")); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if app.Poll(0, 0, 0, false).Status.State != "DISCONNECTED" {
			time.Sleep(time.Millisecond)
			continue
		}
		c, err := app.Capture(1)
		if err != nil || c.DeviceID != "1234abcd" || c.Lines[c.Before].Text != line || c.Metadata["transport"] != "file" {
			t.Fatal(c, err)
		}
		detail, err := json.Marshal(c)
		if err != nil || !bytes.Contains(detail, []byte(`"triggerDeviceId":"1234abcd"`)) || !bytes.Contains(detail, []byte(`"triggerId":1`)) {
			t.Fatal(string(detail), err)
		}
		original, err := app.core.Capture(1)
		if err != nil {
			t.Fatal(err)
		}
		evidence, err := json.Marshal(original)
		if err != nil || bytes.Contains(evidence, []byte("triggerDeviceId")) || !bytes.Contains(evidence, []byte(line)) {
			t.Fatal(string(evidence), err)
		}
		return
	}
	t.Fatal("offline import timed out")
}
