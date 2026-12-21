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
