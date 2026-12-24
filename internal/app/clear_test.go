package app

import (
	"context"
	"net"
	"os"
	"testing"
	"testing/synctest"
	"time"

	"github.com/Liccsu/wirepeek/internal/engine"
	"github.com/Liccsu/wirepeek/internal/transport"
)

func TestDesktopClearReplaced(t *testing.T) {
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
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	deadline, _ := ctx.Deadline()
	if err := peer.SetDeadline(deadline); err != nil {
		t.Fatal(err)
	}
	path := t.TempDir() + "/rx.raw"
	if err := app.core.StartRecording(path); err != nil {
		t.Fatal(err)
	}
	start := "NEW\nHardFault new\npartial"
	if _, err := peer.Write([]byte(start)); err != nil {
		t.Fatal(err)
	}
	if _, err := app.core.WaitForLog(ctx, engine.Query{Text: "partial"}, nil, false); err != nil {
		t.Fatal(err)
	}
	mark, _ := app.core.Mark()
	h, _ := app.core.History(0)
	c, err := app.core.Capture(1)
	if len(h) != 2 || err != nil || c.Reason != "" || mark.PartialBytes != 7 {
		t.Fatal(h, err, c.Reason, mark)
	}
	if _, err := app.Clear(old.SessionID, old.ConnectionID, old.SourceID); err == nil {
		t.Fatal("accepted a stale clear request")
	}
	next, _ := app.core.Mark()
	h2, _ := app.core.History(0)
	after, err := app.core.Capture(1)
	if len(h2) != 2 || err != nil || after.Reason != "" || next != mark {
		t.Fatal(h2, err, after.Reason, next)
	}
	end := "rest\n"
	if _, err := peer.Write([]byte(end)); err != nil {
		t.Fatal(err)
	}
	match, err := app.core.WaitForLog(ctx, engine.Query{Text: "rest"}, nil, true)
	if err != nil || match.Line.Text != "partialrest" {
		t.Fatal(match, err)
	}
	_, err = app.core.WaitForLog(ctx, engine.Query{Text: "rest"}, &mark, true)
	if err != nil {
		t.Fatal(err)
	}
	cur := app.Poll(0, 0, 0, false)
	rec := app.core.StopRecording()
	raw, readErr := os.ReadFile(path)
	if cur.SessionID == old.SessionID || cur.ConnectionID == old.ConnectionID || cur.Status.State != "CONNECTED" || readErr != nil || string(raw) != start+end || rec.Dropped != 0 || rec.Error != "" {
		t.Fatal(old, cur, readErr, string(raw), rec)
	}
	cleared, err := app.Clear(cur.SessionID, cur.ConnectionID, cur.SourceID)
	if err != nil || cleared.Through != next.Line+1 || cleared.Version <= cur.Frame.Version {
		t.Fatal(cleared, err)
	}
	paused := app.Poll(0, 0, 0, true).Frame
	if paused.Cleared != cleared || paused.LastID != cleared.Through {
		t.Fatal(paused)
	}
	if err := app.core.Highlights([]string{"ok"}); err != nil {
		t.Fatal(err)
	}
	if highlighted := app.Poll(0, 0, 0, false).Frame; highlighted.Cleared != cleared || highlighted.Epoch <= paused.Epoch {
		t.Fatal(highlighted)
	}
	again, err := app.Clear(cur.SessionID, cur.ConnectionID, cur.SourceID)
	if err != nil || again.Through != cleared.Through || again.Version <= cleared.Version {
		t.Fatal(again, err)
	}
	if h, err := app.core.History(0); err != nil || len(h) != 0 {
		t.Fatal(h, err)
	}
}

func TestDesktopClearIdle(t *testing.T) {
	app, _ := waitTerminal(t, func(c net.Conn) transport.Link { return c })
	active := app.Poll(0, 0, 0, false)
	if err := app.Disconnect(active.SessionID); err != nil {
		t.Fatal(err)
	}
	idle := app.Poll(0, 0, 0, false)
	if _, err := app.Clear(0, 0, idle.SourceID); err != nil {
		t.Fatal(err)
	}
	app.assets = testAssets(t)
	if err := app.OpenExample(); err != nil {
		t.Fatal(err)
	}
	until := time.Now().Add(3 * time.Second)
	f := app.Poll(0, 0, 0, false)
	for f.Status.State != "DISCONNECTED" {
		if time.Now().After(until) {
			t.Fatal("import timeout")
		}
		time.Sleep(time.Millisecond)
		f = app.Poll(0, 0, 0, false)
	}
	if _, err := app.Clear(0, 0, idle.SourceID); err == nil {
		t.Fatal("cleared a newer import")
	}
	if h, err := app.core.History(0); err != nil || len(h) == 0 {
		t.Fatal(len(h), err)
	}
	if _, err := app.Clear(0, 0, f.SourceID); err != nil {
		t.Fatal(err)
	}
	if h, err := app.core.History(0); err != nil || len(h) != 0 {
		t.Fatal(len(h), err)
	}
}

func TestDesktopClearRetry(t *testing.T) {
	local, peer := net.Pipe()
	defer peer.Close()
	first := true
	app, a := waitTerminal(t, func(c net.Conn) transport.Link {
		if first {
			first = false
			return c
		}
		return local
	})
	timeout := time.Now().Add(4 * time.Second)
	poll := func(check func(DesktopFrame) bool) DesktopFrame {
		for {
			f := app.Poll(0, 0, 0, true)
			if check(f) {
				return f
			}
			if time.Now().After(timeout) {
				t.Fatal(f.Status)
			}
			time.Sleep(time.Millisecond)
		}
	}
	waiting := func(f DesktopFrame) bool { return f.Status.RetryAt != 0 }
	f := app.Poll(0, 0, 0, false)
	if err := app.Reconnect(f.ConnectionID, true); err != nil {
		t.Fatal(err)
	}
	if err := a.Close(); err != nil {
		t.Fatal(err)
	}
	old := poll(waiting)
	if err := peer.SetDeadline(timeout); err != nil {
		t.Fatal(err)
	}
	if _, err := peer.Write([]byte("NEW\nHardFault new\n")); err != nil {
		t.Fatal(err)
	}
	if _, err := app.Clear(f.SessionID, f.ConnectionID, f.SourceID); err == nil {
		t.Fatal("accepted old live peer")
	}
	peer.Close()
	now := poll(waiting)
	before, _ := app.core.History(0)
	if len(before) != 2 || old.SourceID == now.SourceID || old.SessionID != now.SessionID || old.ConnectionID != 0 || now.ConnectionID != 0 {
		t.Fatal(before, old.Status, now.Status)
	}
	_, err := app.Clear(old.SessionID, old.ConnectionID, old.SourceID)
	after, _ := app.core.History(0)
	if err == nil || len(after) != 2 {
		t.Fatal("old retry cleared new peer")
	}
	if _, err := app.Clear(now.SessionID, now.ConnectionID, now.SourceID); err != nil {
		t.Fatal(err)
	}
}

func TestDesktopClearSameTick(t *testing.T) {
	assets := testAssets(t)
	synctest.Test(t, func(t *testing.T) {
		app, _ := waitTerminal(t, func(c net.Conn) transport.Link { return c })
		active := app.Poll(0, 0, 0, false)
		if err := app.Disconnect(active.SessionID); err != nil {
			t.Fatal(err)
		}
		old := app.Poll(0, 0, 0, false)
		app.assets = assets
		for range 2 {
			if err := app.OpenExample(); err != nil {
				t.Fatal(err)
			}
			synctest.Wait()
			now := app.Poll(0, 0, 0, false)
			if now.Status.State != "DISCONNECTED" || now.Status.At != old.Status.At {
				t.Fatal(old.Status, now.Status)
			}
			if app.LinkConfig(0, 0, old.SourceID) != nil {
				t.Error("accepted stale configuration at the same timestamp")
			}
			if _, err := app.Clear(0, 0, old.SourceID); err == nil {
				t.Fatal("cleared a newer import at the same timestamp")
			}
			if _, err := app.Clear(0, 0, now.SourceID); err != nil {
				t.Fatal(err)
			}
			old = now
		}
	})
}
