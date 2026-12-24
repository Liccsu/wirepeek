package app

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/Liccsu/wirepeek/internal/engine"
	"github.com/Liccsu/wirepeek/internal/stream"
	"github.com/Liccsu/wirepeek/internal/timeline"
)

func TestTimelineExport(t *testing.T) {
	var app Terminal
	path := filepath.Join(t.TempDir(), "frozen.json")
	ctx := context.Background()
	unexpected := func() (string, error) { t.Fatal("unexpected picker"); return "", nil }
	if _, err := app.saveTimeline(ctx, 0, unexpected); err == nil {
		t.Fatal("empty")
	}
	freeze := func() timeline.DesktopTimeline {
		f, err := app.archive.freeze(timeline.DesktopTimeline{Tabs: []timeline.ChannelInfo{{ID: 12, Kind: "tcp", Address: "localhost:1"}}, Sample: engine.Timeline{Channels: []engine.TimelineChannel{{}, {Lines: []stream.Line{{ID: 1, Hex: "ff0a", Text: "�", Gap: 12}}, Received: []time.Time{{}}, DroppedBytes: 12}}}})
		if err != nil || f.ID == 0 || f.Schema != "wirepeek.timeline.v1" {
			t.Fatal(f, err)
		}
		return f
	}
	first := freeze()
	f := freeze()
	app.ReleaseTimeline(first.ID)
	if _, err := app.saveTimeline(ctx, first.ID, unexpected); err == nil {
		t.Fatal("stale")
	}
	expected, err := json.Marshal(f)
	if err != nil {
		t.Fatal(err)
	}
	f.Sample.Channels[1].Lines[0].Hex = "modified"
	f.Tabs[0].Address = "changed"
	if got, err := app.saveTimeline(ctx, f.ID, func() (string, error) { return "", nil }); got != "" || err != nil {
		t.Fatal(got, err)
	}
	canceled, cancel := context.WithCancel(ctx)
	if _, err = app.saveTimeline(canceled, f.ID, func() (string, error) { cancel(); return path, nil }); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if _, err = os.Stat(path); !os.IsNotExist(err) {
		t.Fatal(err)
	}
	got, err := app.saveTimeline(ctx, f.ID, func() (string, error) {
		if _, err := app.saveTimeline(ctx, f.ID, unexpected); err == nil {
			t.Fatal("nested dialog")
		}
		return path, nil
	})
	if err != nil || got != path {
		t.Fatal(got, err)
	}
	data, err := os.ReadFile(path)
	if err != nil || !bytes.Equal(data, expected) {
		t.Fatal(string(data), err)
	}
	if runtime.GOOS != "windows" {
		if info, err := os.Stat(path); err != nil || info.Mode().Perm()&0077 != 0 {
			t.Fatal(info, err)
		}
	}
	if _, err = app.saveTimeline(ctx, f.ID, func() (string, error) { app.ReleaseTimeline(f.ID); return path, nil }); err == nil {
		t.Fatal("closed while choosing")
	}
	if _, err = app.saveTimeline(ctx, f.ID, unexpected); err == nil {
		t.Fatal("released")
	}
	again := freeze()
	if _, err = app.saveTimeline(ctx, again.ID, func() (string, error) { freeze(); return path, nil }); err == nil {
		t.Fatal("replaced while choosing")
	}
	if data, err = os.ReadFile(path); err != nil || !bytes.Equal(data, expected) {
		t.Fatal("overwrote previous evidence", err)
	}
}
