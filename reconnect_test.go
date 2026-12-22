package main

import (
	"net"
	"testing"
	"time"

	"github.com/Liccsu/wirepeek/internal/transport"
)

func TestDesktopReconnectReplacedLink(t *testing.T) {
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
	cfg, _ := app.core.Configuration()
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
	for _, id := range []uint64{old.ConnectionID, 0} {
		if err := app.Reconnect(id, true); err == nil {
			t.Fatal("stale request", id)
		}
		if c, _ := app.core.Configuration(); c.Reconnect {
			t.Fatalf("old %d changed %d", old.ConnectionID, current.ConnectionID)
		}
	}
	for _, want := range []bool{true, false} {
		if err := app.Reconnect(current.ConnectionID, want); err != nil {
			t.Fatal(err)
		}
		f := app.Poll(0, 0, 0, true)
		if c, _ := app.core.Configuration(); c.Reconnect != want || f.LiveReconnect == nil || *f.LiveReconnect != want {
			t.Fatal(c, f)
		}
	}
	if err := peer.Close(); err != nil {
		t.Fatal(err)
	}
	for app.Poll(0, 0, 0, true).Status.State != "DISCONNECTED" {
		if time.Now().After(until) {
			t.Fatal("disconnect")
		}
		time.Sleep(time.Millisecond)
	}
	f := app.Poll(0, 0, 0, true)
	if f.LiveReconnect != nil || f.Status.RetryAt != 0 || app.Reconnect(current.ConnectionID, true) == nil {
		t.Fatal(f.Status)
	}
}

func TestDesktopReconnectAutoRetry(t *testing.T) {
	local, second := net.Pipe()
	defer second.Close()
	first := true
	app, peer := waitTerminal(t, func(c net.Conn) transport.Link {
		if first {
			first = false
			return c
		}
		return local
	})
	old := app.Poll(0, 0, 0, false)
	if err := app.Reconnect(old.ConnectionID, true); err != nil {
		t.Fatal(err)
	}
	if err := peer.Close(); err != nil {
		t.Fatal(err)
	}
	until := time.Now().Add(4 * time.Second)
	for {
		f := app.Poll(0, 0, 0, false)
		if f.ConnectionID != 0 && f.ConnectionID != old.ConnectionID {
			if f.SessionID != old.SessionID || f.LiveReconnect == nil || !*f.LiveReconnect {
				t.Fatal(f.Status)
			}
			if err := app.Reconnect(old.ConnectionID, false); err == nil {
				t.Fatal("old peer changed automatic retry")
			}
			if c, _ := app.core.Configuration(); !c.Reconnect {
				t.Fatal(c)
			}
			if err := app.Reconnect(f.ConnectionID, false); err != nil {
				t.Fatal(err)
			}
			return
		}
		if time.Now().After(until) {
			t.Fatal("no redial", f.Status)
		}
		time.Sleep(time.Millisecond)
	}
}
