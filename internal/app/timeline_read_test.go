package app

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Liccsu/wirepeek/internal/engine"
	"github.com/Liccsu/wirepeek/internal/stream"
	"github.com/Liccsu/wirepeek/internal/timeline"
)

func TestReadTimelineIsolation(t *testing.T) {
	var app Terminal
	src := timeline.DesktopTimeline{
		ID: 7, Schema: timeline.SchemaV1,
		Tabs: []timeline.ChannelInfo{{ID: 5, Kind: "tcp", Address: "localhost:1234", Encoding: "utf-8"}},
		Sample: engine.Timeline{Channels: []engine.TimelineChannel{
			{},
			{Lines: []stream.Line{stream.MakeLineAt(1, []byte("HardFault\n"), false, "")}, Received: []time.Time{{}}},
		}},
	}
	frozen, err := app.archive.freeze(src)
	if err != nil {
		t.Fatal(err)
	}
	data, _ := json.MarshalIndent(src, "", "  ")
	path := filepath.Join(t.TempDir(), "trace.JSON")
	if err = os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
	got, err := app.openTimeline(t.Context(), func() (string, error) { return path, nil })
	if err != nil || got == nil || got.ID != 0 || got.Sample.Channels[1].Lines[0].Hex != "486172644661756c740a" {
		t.Fatal(got, err)
	}
	if _, err = app.archive.lookup(frozen.ID); err != nil {
		t.Fatal(err)
	}
	if got, err = app.openTimeline(t.Context(), func() (string, error) { return "", nil }); err != nil || got != nil {
		t.Fatal(got, err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err = app.openTimeline(ctx, func() (string, error) { t.Fatal("picker on cancel"); return path, nil }); err == nil {
		t.Fatal("canceled")
	}
	if _, err = app.openTimeline(t.Context(), func() (string, error) { return path + ".txt", nil }); err == nil || strings.Contains(err.Error(), path) {
		t.Fatal("path")
	}
}
