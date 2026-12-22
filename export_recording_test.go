package main

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/Liccsu/wirepeek/internal/engine"
	"github.com/Liccsu/wirepeek/internal/transport"
)

func emptyJSON() ([]byte, error) { return []byte("{}"), nil }

func TestDesktopExportRecording(t *testing.T) {
	dir := t.TempDir()
	app, peer := waitTerminal(t, func(c net.Conn) transport.Link { return c })
	defer app.channels.Close()
	_, open := desktopRecordingPeers(t, app)
	target, other := open("tcp")
	primary, secondary := filepath.Join(dir, "trace.json"), filepath.Join(dir, "plain")
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	if _, err := app.core.StartRecordingAt(root, filepath.Base(primary)); err != nil {
		t.Fatal(err)
	}
	r, err := app.recordChannel(t.Context(), target, 0, func() (string, error) { return secondary, nil })
	if err != nil {
		t.Fatal(err)
	}
	send := func(line string) {
		t.Helper()
		if _, err := peer.Write([]byte(line + "\n")); err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
		defer cancel()
		if _, err := app.core.WaitForLog(ctx, engine.Query{Text: line}, nil, true); err != nil {
			t.Fatal(err)
		}
	}
	send("HardFault")
	const raw = "HardFault extra\r\n"
	if _, err := other.Write([]byte(raw)); err != nil {
		t.Fatal(err)
	}
	until := time.Now().Add(3 * time.Second)
	for {
		mark, err := app.ChannelTriggerMark(target.Channel)
		if err != nil || time.Now().After(until) {
			t.Fatal("secondary trigger", mark, err)
		}
		if mark == 1 {
			break
		}
		time.Sleep(time.Millisecond)
	}
	frozen, err := app.ChannelTimeline()
	if err != nil {
		t.Fatal(err)
	}
	app.annotations = &annotationSummary{CaptureID: 1, digest: "probe", Schema: "wirepeek.location-summary.v1"}
	type picker = func() (string, error)
	for name, save := range map[string]func(picker) (string, error){
		"capture":     func(p picker) (string, error) { return app.saveCapture(t.Context(), 1, p) },
		"timeline":    func(p picker) (string, error) { return app.saveTimeline(t.Context(), frozen.ID, p) },
		"annotations": func(p picker) (string, error) { return app.saveAnnotations(t.Context(), 1, "probe", p) },
	} {
		for _, path := range []string{primary, secondary} {
			if got, err := save(func() (string, error) { return path, nil }); err == nil || got != "" || !errors.Is(err, engine.ErrExportRecording) && !errors.Is(err, engine.ErrExportChanged) {
				t.Errorf("%s replaced recording %q: %q %v", name, path, got, err)
			}
		}
	}
	finish, err := app.channels.detach(target.Channel)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := writeDesktopExport(t.Context(), secondary, emptyJSON); err == nil || got != "" {
		t.Error("detached writer", got, err)
	}
	if final := finish(); final.ID != r.ID || final.Error != "" || final.Dropped != 0 || final.Bytes != uint64(len(raw)) {
		t.Fatal(final)
	}
	send("after")
	if final := app.core.StopRecording(); final.Error != "" || final.Dropped != 0 || final.Bytes != 16 {
		t.Fatal(final)
	}
	if entries, err := os.ReadDir(dir); err != nil || len(entries) != 2 {
		t.Fatal(entries, err)
	}
	for path, want := range map[string]string{primary: "HardFault\nafter\n", secondary: raw} {
		if data, err := os.ReadFile(path); err != nil || string(data) != want {
			t.Errorf("%s: %q %v", path, data, err)
		}
		// Once the recording is finished, explicit replacement is allowed again.
		if _, err := writeDesktopExport(t.Context(), path, emptyJSON); err != nil {
			t.Fatal(err)
		}
		if data, err := os.ReadFile(path); err != nil || !json.Valid(data) {
			t.Fatal(path, err)
		}
	}
}

func TestDesktopExportChangedRecording(t *testing.T) {
	for _, state := range []string{"active", "finished", "replaced", "canceled"} {
		t.Run(state, func(t *testing.T) {
			dir := t.TempDir()
			path := filepath.Join(dir, "target.raw")
			old := filepath.Join(dir, "previous")
			if state == "replaced" {
				if err := os.WriteFile(path, []byte("before"), 0600); err != nil {
					t.Fatal(err)
				}
			}
			app, peer := waitTerminal(t, func(c net.Conn) transport.Link { return c })
			ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
			defer cancel()
			got, err := writeDesktopExport(ctx, path, func() ([]byte, error) {
				if state == "canceled" {
					cancel()
					return emptyJSON()
				}
				if state == "replaced" {
					if err := os.Rename(path, old); err != nil {
						t.Fatal(err)
					}
				}
				if err := app.core.StartRecording(path); err != nil {
					t.Fatal(err)
				}
				if _, err := peer.Write([]byte("recorded\n")); err != nil {
					t.Fatal(err)
				}
				if _, err := app.core.WaitForLog(ctx, engine.Query{Text: "recorded"}, nil, true); err != nil {
					t.Fatal(err)
				}
				if state != "active" {
					app.core.StopRecording()
				}
				return emptyJSON()
			})
			if got != "" || err == nil {
				t.Fatal(got, err)
			}
			if state == "canceled" {
				if entries, e := os.ReadDir(dir); !errors.Is(err, context.Canceled) || e != nil || len(entries) != 0 {
					t.Fatal(err, entries, e)
				}
				return
			}
			if !errors.Is(err, engine.ErrExportChanged) && !(state == "active" && errors.Is(err, engine.ErrExportRecording)) {
				t.Fatal(err)
			}
			app.core.StopRecording()
			if b, err := os.ReadFile(path); err != nil || string(b) != "recorded\n" {
				t.Fatal(string(b), err)
			}
			if state == "replaced" {
				if b, err := os.ReadFile(old); err != nil || string(b) != "before" {
					t.Fatal(string(b), err)
				}
			}
			if files, err := filepath.Glob(filepath.Join(dir, ".wirepeek-*")); err != nil || len(files) != 0 {
				t.Fatal(files, err)
			}
		})
	}
}
