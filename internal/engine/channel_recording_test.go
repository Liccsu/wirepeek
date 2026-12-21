package engine

import (
	"errors"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/Liccsu/wirepeek/internal/transport"
)

func TestChannelRecording(t *testing.T) {
	var g ExtraChannels
	defer g.Close()
	dir := t.TempDir()
	listener := listen(t).(*net.TCPListener)
	open := func(kind string) (ChannelTarget, net.Conn) {
		t.Helper()
		cfg := config(listener.Addr().String())
		if kind == "rtt" {
			cfg.Kind, cfg.RTT.Backend = kind, transport.RTTBackendSocket
		}
		id, err := g.Open(cfg)
		if err != nil {
			t.Fatal(err)
		}
		if err := listener.SetDeadline(time.Now().Add(5 * time.Second)); err != nil {
			t.Fatal(err)
		}
		c, err := listener.Accept()
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { c.Close() })
		target := ChannelTarget{Channel: id}
		waitFor(t, "connected", func() bool {
			v, err := g.Poll(id, 0)
			target.Connection = v.Status.ConnectionID
			return err == nil && target.Connection != 0
		})
		return target, c
	}
	start := func(target ChannelTarget, previous uint64, name string) uint64 {
		t.Helper()
		r, err := g.StartRecording(t.Context(), target, previous, filepath.Join(dir, name))
		if err != nil || !r.Active || r.ID == 0 || r.Finished {
			t.Fatal(r, err)
		}
		return r.ID
	}
	check := func(name, want string) {
		t.Helper()
		got, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil || string(got) != want {
			t.Fatalf("%s got %x want %x: %v", name, got, want, err)
		}
	}
	send := func(target ChannelTarget, peer net.Conn, raw string, total uint64) {
		t.Helper()
		if err := peer.SetWriteDeadline(time.Now().Add(5 * time.Second)); err != nil {
			t.Fatal(err)
		}
		write(t, peer, []byte(raw))
		e, err := g.lookup(target.Channel)
		if err != nil {
			t.Fatal(err)
		}
		// RX advances before offer. Wait for the whole first chunk sequence
		// of this recording, even if the peer's write is split across reads.
		waitFor(t, "received and queued", func() bool {
			v, err := g.Poll(target.Channel, 0)
			return err == nil && v.Frame.Stats.RX == total && v.Frame.Stats.TX == 0 &&
				e.record.Load().queued.Load() == uint64(len(raw))
		})
	}

	a, tcp := open("tcp")
	b, rtt := open("rtt")
	if a.Connection != b.Connection {
		t.Fatal("expected equal connection IDs")
	}
	unused := filepath.Join(dir, "unused.raw")
	reject := func(target ChannelTarget, previous uint64) {
		t.Helper()
		if _, err := g.StartRecording(t.Context(), target, previous, unused); err == nil {
			t.Fatal("accepted stale start", target)
		}
		if _, err := os.Stat(unused); !errors.Is(err, os.ErrNotExist) {
			t.Fatal("unexpected file", err)
		}
	}
	reject(ChannelTarget{}, 0)
	reject(ChannelTarget{a.Channel, a.Connection + 1}, 0)
	first := start(a, 0, "one.raw")
	reject(a, 0)
	for _, suffix := range []string{".wpidx", ".WpIdX", ".wpidx. "} {
		path := filepath.Join(dir, "one.raw"+suffix)
		if _, err := g.StartRecording(t.Context(), b, 0, path); err == nil {
			t.Fatal("occupied a sidecar path")
		}
	}
	entries, err := os.ReadDir(dir)
	if err != nil || len(entries) != 1 || entries[0].Name() != "one.raw" {
		t.Fatal("unexpected sidecar", entries, err)
	}
	if _, err := g.StartRecording(t.Context(), b, 0, filepath.Join(dir, "one.raw")); err == nil {
		t.Fatal("overwrote another recording")
	}
	second := start(b, 0, "two.raw")
	if _, err := g.StopRecording(b.Channel, first); err == nil {
		t.Fatal("cross-channel stop")
	}
	send(a, tcp, "\x00\xffA\r\n", 5)
	send(b, rtt, "B\n", 2)
	if err := rtt.Close(); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "disconnected", func() bool {
		v, err := g.Poll(b.Channel, 0)
		return err == nil && v.Status.State == "DISCONNECTED"
	})
	stop := func(id, generation, size uint64) {
		t.Helper()
		r, err := g.StopRecording(id, generation)
		if err != nil || r.ID != generation || !r.Finished || r.Active || r.Bytes != size || r.Dropped != 0 || r.Error != "" || r.Index != "" {
			t.Fatal(r, err)
		}
	}
	stop(b.Channel, second, 2)
	reject(b, second)
	stop(a.Channel, first, 5)
	reject(a, 0)
	third := start(a, first, "three.raw")
	if _, err := g.StopRecording(a.Channel, first); err == nil {
		t.Fatal("stale stop")
	}
	send(a, tcp, "tail", 9)
	final, err := g.RemoveWithRecording(a.Channel)
	if err != nil || final.ID != third || !final.Finished || final.Bytes != 4 || final.Error != "" {
		t.Fatal(final, err)
	}
	next, peer := open("tcp")
	reject(a, third)
	start(next, 0, "four.raw")
	send(next, peer, "exit", 4)
	g.Close()
	check("one.raw", "\x00\xffA\r\n")
	check("two.raw", "B\n")
	check("three.raw", "tail")
	check("four.raw", "exit")
}
