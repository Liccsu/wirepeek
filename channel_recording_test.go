package main

import (
	"context"
	"errors"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/Liccsu/wirepeek/internal/engine"
)

func TestChannelRecordingDialog(t *testing.T) {
	app := Terminal{core: engine.New()}
	defer app.core.Close()
	defer app.channels.Close()
	l, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	open := func() engine.ChannelTarget {
		t.Helper()
		id, err := app.AddChannel("tcp", l.Addr().String(), "utf-8")
		if err != nil {
			t.Fatal(err)
		}
		deadline := time.Now().Add(5 * time.Second)
		if err := l.SetDeadline(deadline); err != nil {
			t.Fatal(err)
		}
		peer, err := l.Accept()
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { peer.Close() })
		for time.Now().Before(deadline) {
			p, err := app.PollChannels(id, 0, 0)
			if err != nil {
				t.Fatal(err)
			}
			if p.Secondary.ConnectionID != 0 {
				return engine.ChannelTarget{Channel: id, Connection: p.Secondary.ConnectionID}
			}
			time.Sleep(5 * time.Millisecond)
		}
		t.Fatal("connection timed out")
		return engine.ChannelTarget{}
	}
	old := open()
	path := filepath.Join(t.TempDir(), "target.raw")
	ctx := t.Context()
	choose := func() (string, error) { return path, nil }
	var next engine.ChannelTarget
	_, err = app.recordChannel(ctx, old, 0, func() (string, error) {
		if _, err := app.recordChannel(ctx, old, 0, choose); err == nil {
			t.Fatal("nested dialog")
		}
		if _, err := app.RemoveChannel(old.Channel); err != nil {
			t.Fatal(err)
		}
		next = open()
		return path, nil
	})
	if err == nil || next.Channel == old.Channel || next.Connection != old.Connection {
		t.Fatal("stale dialog", next, err)
	}
	canceled, cancel := context.WithCancel(ctx)
	defer cancel()
	if _, err := app.recordChannel(canceled, next, 0, func() (string, error) {
		cancel()
		return path, nil
	}); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if r, err := app.recordChannel(ctx, next, 0, func() (string, error) { return "", nil }); err != nil || r.ID != 0 {
		t.Fatal(r, err)
	}
	if err := os.WriteFile(path+".wpidx", []byte("reserved"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := app.recordChannel(ctx, next, 0, choose); err == nil {
		t.Fatal("ignored existing index")
	}
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("unexpected recording", err)
	}
	path += ".new"
	r, err := app.recordChannel(ctx, next, 0, choose)
	if err != nil || r.ID == 0 || !r.Active {
		t.Fatal(r, err)
	}
	p, err := app.PollChannels(next.Channel, 0, 0)
	if err != nil || p.Secondary.Recording.ID != r.ID || !p.Secondary.Recording.Active || app.core.Poll(0).Recording.Active {
		t.Fatal(p, err)
	}
	background, err := app.PollChannels(0, 0, 0)
	if err != nil || background.Secondary != nil || background.RecordingStates[next.Channel] != "active" {
		t.Fatal("missing background indicator", background, err)
	}
	if _, err := app.StopChannelRecording(old.Channel, r.ID); err == nil {
		t.Fatal("retired channel stopped replacement")
	}
	if final, err := app.StopChannelRecording(next.Channel, r.ID); err != nil || !final.Finished || final.ID != r.ID || final.Error != "" {
		t.Fatal(final, err)
	}
}

func desktopRecordingPeers(t *testing.T, app *Terminal) (string, func(string) (engine.ChannelTarget, net.Conn)) {
	t.Helper()
	l, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })
	address := l.Addr().String()
	return address, func(kind string) (engine.ChannelTarget, net.Conn) {
		t.Helper()
		id, err := app.AddChannel(kind, address, "utf-8")
		if err != nil {
			t.Fatal(err)
		}
		deadline := time.Now().Add(5 * time.Second)
		if err := l.SetDeadline(deadline); err != nil {
			t.Fatal(err)
		}
		c, err := l.Accept()
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { c.Close() })
		if err := c.SetWriteDeadline(deadline); err != nil {
			t.Fatal(err)
		}
		for time.Now().Before(deadline) {
			p, err := app.PollChannels(id, 0, 0)
			if err != nil {
				t.Fatal(err)
			}
			if p.Secondary.ConnectionID != 0 {
				return engine.ChannelTarget{Channel: id, Connection: p.Secondary.ConnectionID}, c
			}
			time.Sleep(5 * time.Millisecond)
		}
		t.Fatal("connection timeout")
		return engine.ChannelTarget{}, nil
	}
}

// Hold the finish step explicitly: the engine tests cover blocked writes,
// while this test checks desktop membership and frozen evidence in the gap.
func TestChannelRecordingRemove(t *testing.T) {
	app := Terminal{core: engine.New()}
	defer app.core.Close()
	defer app.channels.Close()
	address, open := desktopRecordingPeers(t, &app)
	a, first := open("tcp")
	b, peer := open("rtt")
	fault := func(target engine.ChannelTarget, c net.Conn, raw string) {
		t.Helper()
		if n, err := c.Write([]byte(raw)); err != nil || n != len(raw) {
			t.Fatal(n, err)
		}
		until := time.Now().Add(5 * time.Second)
		for time.Now().Before(until) {
			if mark, err := app.ChannelTriggerMark(target.Channel); err != nil {
				t.Fatal(err)
			} else if mark == 1 {
				return
			}
			time.Sleep(5 * time.Millisecond)
		}
		t.Fatal("trigger timeout")
	}
	path := filepath.Join(t.TempDir(), "original.raw")
	r, err := app.recordChannel(t.Context(), a, 0, func() (string, error) { return path, nil })
	if err != nil || !r.Active {
		t.Fatal(r, err)
	}
	const raw = "HardFault old\r\n"
	fault(a, first, raw)
	before, err := app.TriggerTimeline(a.Channel, 1)
	if err != nil || len(before.Tabs) != 2 || before.Tabs[0].ID != a.Channel ||
		before.Trigger == nil || before.Trigger.Channel != a.Channel || before.Trigger.Line.Text != "HardFault old" {
		t.Fatal(before.Tabs, err)
	}
	finish, err := app.channels.detach(a.Channel)
	if err != nil {
		t.Fatal(err)
	}
	if list := app.ChannelList(); len(list) != 1 || list[0].ID != b.Channel {
		t.Fatal(list)
	}
	if _, err := app.RemoveChannel(a.Channel); err == nil {
		t.Fatal("duplicate removal")
	}
	if _, err := app.TriggerTimeline(a.Channel, 1); err == nil {
		t.Fatal("retired trigger accepted")
	}
	if _, err := app.PollChannels(a.Channel, 0, 0); err == nil {
		t.Fatal("retired channel visible")
	}
	if _, err := app.StopChannelRecording(a.Channel, r.ID); err == nil {
		t.Fatal("retired recorder accessible")
	}
	if err := app.SendChannel(t.Context(), a.Channel, a.Connection, "X", "ascii", "raw"); err == nil {
		t.Fatal("retired send accepted")
	}
	roundTripJointFile(t, &app, before)
	fault(b, peer, "HardFault live\n")
	manual, err := app.ChannelTimeline()
	if err != nil || len(manual.Tabs) != 1 || manual.Tabs[0].ID != b.Channel || len(manual.Sample.Channels) != 2 ||
		len(manual.Sample.Channels[1].Lines) != 1 || manual.Sample.Channels[1].Lines[0].Text != "HardFault live" {
		t.Fatal(manual.Tabs, err)
	}
	triggered, err := app.TriggerTimeline(b.Channel, 1)
	if err != nil || len(triggered.Tabs) != 1 || triggered.Tabs[0].ID != b.Channel ||
		len(triggered.Sample.Channels) != 2 || triggered.Trigger == nil || triggered.Trigger.Channel != b.Channel ||
		triggered.Trigger.Line.Text != "HardFault live" {
		t.Fatal(triggered.Trigger, err)
	}
	c, _ := open("tcp")
	if _, err := app.AddChannel("tcp", address, "utf-8"); err == nil {
		t.Fatal("retiring channel no longer counted")
	}
	final := finish()
	if final.ID != r.ID || !final.Finished || final.Error != "" || final.Dropped != 0 || final.Bytes != uint64(len(raw)) {
		t.Fatal(final)
	}
	if data, err := os.ReadFile(path); err != nil || string(data) != raw {
		t.Fatal(data, err)
	}
	next, _ := open("tcp")
	if list := app.ChannelList(); len(list) != 3 || list[0].ID != b.Channel || list[1].ID != c.Channel || list[2].ID != next.Channel || next.Channel == a.Channel {
		t.Fatal(list)
	}
	roundTripJointFile(t, &app, triggered)
}
