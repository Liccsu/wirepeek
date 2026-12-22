package engine

import (
	"context"
	"errors"
	"net"
	"testing"
	"time"

	"github.com/Liccsu/wirepeek/internal/transport"
)

func TestDisconnectSessionDial(t *testing.T) {
	e := NewWithOpen(func(ctx context.Context, c transport.Config, report func(transport.Status)) (transport.Link, error) {
		if c.Kind == "tcp-server" {
			report(transport.Status{State: "LISTENING"})
		}
		<-ctx.Done()
		return nil, ctx.Err()
	})
	defer e.Close()
	c := config("127.0.0.1:1234")
	var previous uint64
	for _, state := range []string{"CONNECTING", "LISTENING"} {
		if state == "LISTENING" {
			c.Kind = "tcp-server"
		}
		if err := e.Connect(c); err != nil {
			t.Fatal(err)
		}
		waitFor(t, state, func() bool { return e.Poll(0).Status.State == state })
		id := e.Poll(0).Status.SessionID
		if id == 0 || e.DisconnectSession(previous) == nil {
			t.Fatal("stale stop", id, previous)
		}
		if err := e.DisconnectSession(id); err != nil {
			t.Fatal(err)
		}
		previous = id
	}
}

func TestDisconnectSessionRetry(t *testing.T) {
	local, peer := net.Pipe()
	defer peer.Close()
	attempts := 0
	e := NewWithOpen(func(context.Context, transport.Config, func(transport.Status)) (transport.Link, error) {
		attempts++
		if attempts == 2 {
			return local, nil
		}
		return nil, errors.New("offline")
	})
	defer e.Close()
	c := config("127.0.0.1:1234")
	c.Reconnect = true
	c.ReconnectMS = 300
	if err := e.OpenDesktop(c); err != nil {
		t.Fatal(err)
	}
	id := e.Poll(0).Status.SessionID
	waitFor(t, "reconnected", func() bool { return e.Poll(0).Status.ConnectionID != 0 })
	if !e.Poll(0).Status.LocalSession {
		t.Fatal("desktop session lost during retry")
	}
	if err := e.DisconnectSession(id); err != nil {
		t.Fatal(err)
	}
	c.ReconnectMS = 60000
	if err := e.Connect(c); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "retry again", func() bool { return e.Poll(0).Status.RetryAt != 0 })
	current := e.Poll(0).Status.SessionID
	if e.Poll(0).Status.LocalSession || e.DisconnectSession(id) == nil || e.DisconnectSession(current) != nil || e.Poll(0).Status.RetryAt != 0 {
		t.Fatal(id, current, e.Poll(0).Status)
	}
}

type slowImport struct{}

func (slowImport) ReadAt(p []byte, _ int64) (int, error) {
	time.Sleep(time.Millisecond)
	clear(p)
	return len(p), nil
}

func TestDisconnectSessionImport(t *testing.T) {
	e := New()
	defer e.Close()
	var previous uint64
	for range 2 {
		f := logSource{ReaderAt: slowImport{}, Close: func() error { return nil }}
		if err := e.importLog("same", f, 1<<40, false); err != nil {
			t.Fatal(err)
		}
		state := e.Poll(0).Status
		if state.State != "IMPORTING" || state.SessionID == 0 || e.DisconnectSession(previous) == nil {
			t.Fatal(state)
		}
		if err := e.DisconnectSession(state.SessionID); err != nil {
			t.Fatal(err)
		}
		if s := e.Poll(0).Status; s.State != "DISCONNECTED" || s.SessionID != 0 || s.FileRead >= s.FileSize {
			t.Fatal(s)
		}
		previous = state.SessionID
	}
}

func TestDisconnectSessionLimit(t *testing.T) {
	e := NewWithOpen(func(ctx context.Context, _ transport.Config, _ func(transport.Status)) (transport.Link, error) {
		<-ctx.Done()
		return nil, ctx.Err()
	})
	defer e.Close()
	e.lastSessionID = 1<<53 - 2
	c := config("127.0.0.1:1234")
	if err := e.Connect(c); err != nil {
		t.Fatal(err)
	}
	if e.Connect(c) == nil || e.DisconnectSession(1<<53-1) != nil {
		t.Fatal("replaced final session")
	}
	if e.ImportExample([]byte("a")) == nil {
		t.Fatal("unsafe import session")
	}
}

func TestDisconnectSessionLateReport(t *testing.T) {
	callbacks := make(chan func(transport.Status), 2)
	e := NewWithOpen(func(_ context.Context, _ transport.Config, report func(transport.Status)) (transport.Link, error) {
		c, p := net.Pipe()
		t.Cleanup(func() { p.Close() })
		callbacks <- report
		return c, nil
	})
	defer e.Close()
	c := config("127.0.0.1:1234")
	open := func() func(transport.Status) {
		t.Helper()
		if err := e.Connect(c); err != nil {
			t.Fatal(err)
		}
		waitFor(t, "connected", func() bool { return e.Poll(0).Status.ConnectionID != 0 })
		return <-callbacks
	}
	old := open()
	current := open()
	id := e.Poll(0).Status.SessionID
	current(transport.Status{State: "CONNECTED", SessionID: id + 1, Target: "new"})
	old(transport.Status{State: "DISCONNECTED", Error: "late close"})
	if s := e.Poll(0).Status; s.SessionID != id || s.Target != "new" || s.State != "CONNECTED" {
		t.Fatal(s)
	}
	if err := e.DisconnectSession(id); err != nil {
		t.Fatal(err)
	}
}
