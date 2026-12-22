package main

import (
	"context"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/Liccsu/wirepeek/internal/engine"
	"github.com/Liccsu/wirepeek/internal/transport"
)

func TestDesktopStopReplacedRecording(t *testing.T) {
	dir := t.TempDir()
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	app, peer := waitTerminal(t, func(c net.Conn) transport.Link { return c })
	send := func(line string) {
		t.Helper()
		ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
		defer cancel()
		if _, err := peer.Write([]byte(line + "\n")); err != nil {
			t.Fatal(err)
		}
		if _, err := app.core.WaitForLog(ctx, engine.Query{Text: line}, nil, true); err != nil {
			t.Fatal(err)
		}
	}
	if err := app.core.StartRecording(filepath.Join(dir, "B.raw")); err != nil {
		t.Fatal(err)
	}
	send("first")
	shown := app.Poll(0, 0, 0, false)
	if !shown.Recording.Active || shown.RecordingID == 0 || shown.RecordingFinished {
		t.Fatal(shown.Recording)
	}
	// Simulate a controlling MCP client replacing A between desktop polls.
	app.core.StopRecording()
	// Even the complete path and the connection can stay the same.
	if err := root.Rename("B.raw", "A.raw"); err != nil {
		t.Fatal(err)
	}
	if _, err = app.core.StartRecordingAt(root, "B.raw"); err != nil {
		t.Fatal(err)
	}
	send("before")
	for _, id := range []uint64{0, shown.RecordingID} {
		if err := app.StopRecording(id); err == nil {
			t.Errorf("accepted stale recording %d", id)
		}
	}
	send("after")
	current := app.Poll(0, 0, 0, true)
	if !current.Recording.Active || current.RecordingID == 0 || current.RecordingID == shown.RecordingID || current.Recording.Path != filepath.Join(dir, "B.raw") {
		t.Fatal(current.RecordingID, current.Recording)
	}
	if err := app.Disconnect(current.SessionID); err != nil {
		t.Fatal(err)
	}
	if err := app.StopRecording(current.RecordingID); err != nil {
		t.Fatal(err)
	}
	done := app.Poll(0, 0, 0, false)
	if done.RecordingID != current.RecordingID || !done.RecordingFinished || done.Recording.Active || done.Recording.Error != "" || done.Recording.Dropped != 0 || done.Recording.Bytes != 13 {
		t.Fatal(done.RecordingID, done.Recording)
	}
	for name, want := range map[string]string{"A.raw": "first\n", "B.raw": "before\nafter\n"} {
		data, err := root.ReadFile(name)
		if err != nil || string(data) != want {
			t.Fatalf("%s: got %q want %q: %v", name, data, want, err)
		}
	}
}
