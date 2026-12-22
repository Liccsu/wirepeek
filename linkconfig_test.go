package main

import (
	"net"
	"testing"
	"time"

	"github.com/Liccsu/wirepeek/internal/transport"
)

func TestDesktopLinkConfig(t *testing.T) {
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
	read := func(f DesktopFrame) *transport.Config {
		return app.LinkConfig(f.SessionID, f.ConnectionID, f.SourceID)
	}
	old := app.Poll(0, 0, 0, false)
	cfg := read(old)
	if !old.LocalSession || cfg == nil || cfg.Reconnect {
		t.Fatal(cfg)
	}
	cfg.Reconnect, cfg.ReconnectMS = true, 4000
	if err := app.core.Connect(*cfg); err != nil {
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
	if current.LocalSession || read(old) != nil || app.LinkConfig(current.SessionID, old.ConnectionID, current.SourceID) != nil ||
		app.LinkConfig(old.SessionID, current.ConnectionID, current.SourceID) != nil {
		t.Fatal("returned a replacement configuration to a stale poll")
	}
	got := read(current)
	if got == nil || !got.Reconnect || got.ReconnectMS != 4000 || got.Address != cfg.Address {
		t.Fatal(got)
	}
	if err := app.Disconnect(current.SessionID); err != nil {
		t.Fatal(err)
	}
	idle := app.Poll(0, 0, 0, true)
	if idle.LocalSession || read(current) != nil || read(idle) == nil || app.LinkConfig(0, 0, 0) != nil {
		t.Fatal("idle poll identity")
	}
}
