package main

import (
	"bytes"
	"context"
	"encoding/json"
	"net"
	"testing"
	"time"

	"github.com/Liccsu/wirepeek/internal/engine"
	"github.com/Liccsu/wirepeek/internal/transport"
)

func TestDesktopDisconnectReplacedSession(t *testing.T) {
	local, peer := net.Pipe()
	defer peer.Close()
	first := true
	app, _ := waitTerminal(t, func(c net.Conn) transport.Link {
		if first {
			first = false
			return c
		}
		return local
	})
	old := app.Poll(0, 0, 0, false)
	data, err := json.Marshal(old)
	var frame struct {
		SessionID uint64          `json:"sessionId"`
		Status    json.RawMessage `json:"status"`
	}
	if err != nil || json.Unmarshal(data, &frame) != nil || frame.SessionID != old.SessionID || len(frame.Status) == 0 || bytes.Contains(frame.Status, []byte("sessionId")) {
		t.Fatal(err, string(data))
	}
	cfg, _ := app.core.Configuration()
	// A controlling client replaces the connection between desktop polls.
	if err := app.core.Connect(cfg); err != nil {
		t.Fatal(err)
	}
	until := time.Now().Add(3 * time.Second)
	current := app.Poll(0, 0, 0, true)
	for current.ConnectionID == 0 {
		if time.Now().After(until) {
			t.Fatal("second connection")
		}
		time.Sleep(time.Millisecond)
		current = app.Poll(0, 0, 0, true)
	}
	if old.SessionID == 0 || current.SessionID == 0 || old.SessionID == current.SessionID {
		t.Fatal(old.Status, current.Status)
	}
	for _, id := range []uint64{0, old.SessionID} {
		if err := app.Disconnect(id); err == nil {
			t.Fatal("stopped replacement", id)
		}
	}
	if err := peer.SetWriteDeadline(until); err != nil {
		t.Fatal(err)
	}
	if _, err := peer.Write([]byte("still here\nlast")); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithDeadline(t.Context(), until)
	defer cancel()
	if _, err := app.core.WaitForLog(ctx, engine.Query{Text: "still here"}, nil, true); err != nil {
		t.Fatal(err)
	}
	if err := app.Disconnect(current.SessionID); err != nil {
		t.Fatal(err)
	}
	done := app.Poll(0, 0, 0, false)
	if done.SessionID != 0 || done.Status.State != "DISCONNECTED" || len(done.Frame.Lines) != 2 || done.Frame.Lines[1].Text != "last" {
		t.Fatal(done.Status, done.Frame.Lines)
	}
	if err := app.Disconnect(current.SessionID); err == nil {
		t.Fatal("accepted completed session")
	}
}
