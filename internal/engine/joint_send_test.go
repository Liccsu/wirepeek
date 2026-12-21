package engine

import (
	"bytes"
	"encoding/binary"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// A stale target must not write to a reconnected channel, the primary,
// or a different channel with the original connection number.
func TestJointSendReconnect(t *testing.T) {
	primary := New()
	defer primary.Close()
	var g ExtraChannels
	defer g.Close()
	l := listen(t).(*net.TCPListener)
	accept := func() *net.TCPConn {
		t.Helper()
		if err := l.SetDeadline(time.Now().Add(5 * time.Second)); err != nil {
			t.Fatal(err)
		}
		c, err := l.AcceptTCP()
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { c.Close() })
		return c
	}
	cfg := config(l.Addr().String())
	if err := primary.Connect(cfg); err != nil {
		t.Fatal(err)
	}
	mainPeer := accept()
	open := func(reconnect bool) (uint64, *Engine, *net.TCPConn) {
		t.Helper()
		c := cfg
		c.Reconnect = reconnect
		id, err := g.Open(c)
		if err != nil {
			t.Fatal(err)
		}
		e, err := g.lookup(id)
		if err != nil {
			t.Fatal(err)
		}
		return id, e, accept()
	}
	observer, other, otherPeer := open(false)
	id, target, previous := open(true)
	engines := []*Engine{primary, other, target}
	paths := []string{"main.raw", "other.raw", "target.raw"}
	dir := t.TempDir()
	for i, e := range engines {
		paths[i] = filepath.Join(dir, paths[i])
		if err := e.StartRecording(paths[i]); err != nil {
			t.Fatal(err)
		}
	}
	link := func(e *Engine, after uint64) uint64 {
		t.Helper()
		var n uint64
		waitFor(t, "connected", func() bool {
			n = e.Poll(0).Status.ConnectionID
			return n > after
		})
		return n
	}
	old := link(target, 0)
	if link(primary, 0) != old || link(other, 0) != old {
		t.Fatal("expected overlapping connection numbers")
	}
	checkWire := func(peer *net.TCPConn, want string) {
		t.Helper()
		if err := peer.SetReadDeadline(time.Now().Add(4 * time.Second)); err != nil {
			t.Fatal(err)
		}
		// Demand EOF after the exact payload, not a quiet interval.
		got, err := io.ReadAll(io.LimitReader(peer, int64(len(want)+1)))
		if err != nil || string(got) != want {
			t.Fatalf("received %x, want %x followed by EOF: %v", got, want, err)
		}
	}
	if err := previous.SetWriteDeadline(time.Now().Add(4 * time.Second)); err != nil {
		t.Fatal(err)
	}
	write(t, previous, []byte("Hard"))
	if err := previous.CloseWrite(); err != nil {
		t.Fatal(err)
	}
	checkWire(previous, "")
	current := accept()
	fresh := link(target, old)
	send := func(generation uint64, data string) error {
		return g.Send(t.Context(), ChannelTarget{Channel: id, Connection: generation}, data, "ascii", "crlf")
	}
	if err := send(old, "STALE"); err == nil {
		t.Fatal("accepted obsolete connection")
	}
	peers := []*net.TCPConn{mainPeer, otherPeer, current}
	inputs := []string{"main\n", "other\n", "Fault\nHardFault target\r\n"}
	waitRows := func(e *Engine, n uint64) {
		t.Helper()
		waitFor(t, "received rows", func() bool {
			mark, err := e.Mark()
			return err == nil && mark.Line == n
		})
	}
	for i, peer := range peers {
		if err := peer.SetWriteDeadline(time.Now().Add(10 * time.Second)); err != nil {
			t.Fatal(err)
		}
		write(t, peer, []byte(inputs[i]))
		waitRows(engines[i], []uint64{1, 1, 3}[i])
	}
	// Overlap the one valid send with a separate RX burst on each lane.
	var writes sync.WaitGroup
	var failures [3]error
	for i, peer := range peers {
		burst := strings.Repeat([]string{"a\n", "b\n", "c\n"}[i], 720)
		inputs[i] += burst
		writes.Go(func() { _, failures[i] = io.WriteString(peer, burst) })
	}
	err := send(fresh, "ONCE")
	writes.Wait()
	if err != nil || send(old, "LATE") == nil {
		t.Fatal("unexpected send result", err)
	}
	for i, e := range engines {
		if failures[i] != nil {
			t.Fatal(failures[i])
		}
		waitRows(e, []uint64{721, 721, 723}[i])
	}
	sample, event, err := g.TriggeredTimeline(primary, id, 1, observer, id)
	if err != nil || event == nil || event.Channel != id || !event.InTail || event.Line.ID != 3 ||
		event.Line.Text != "HardFault target" || len(sample.Channels) != 3 {
		t.Fatal("wrong trigger", event, err)
	}
	lines := sample.Channels[2].Lines
	if len(lines) != 400 || lines[0].Text != "Hard" || lines[1].Text != "Fault" ||
		lines[1].Session == "" || lines[1].Trigger != 0 || lines[2] != event.Line {
		t.Fatal("joined separate connections")
	}
	inputs[2] = "Hard" + inputs[2]
	for i, e := range engines {
		e.Disconnect()
		checkWire(peers[i], []string{"", "", "ONCE\r\n"}[i])
		rec := e.StopRecording()
		raw, err := os.ReadFile(paths[i])
		if err != nil || rec.Error != "" || rec.Dropped != 0 || string(raw) != inputs[i] ||
			sample.Channels[i].DroppedBytes != 0 || len(sample.Channels[i].Lines) != 400 ||
			sample.Channels[i].Lines[0].Text != []string{"main", "other", "Hard"}[i] {
			t.Fatal("cross-channel RX or recording loss", i, rec, err)
		}
		if i < 2 {
			if rec.Index != "" {
				t.Fatal("unrelated connection changed", rec)
			}
			continue
		}
		idx, err := os.ReadFile(paths[i] + indexSuffix)
		if err != nil {
			t.Fatal(err)
		}
		entries, err := verifyIndex(t.Context(), bytes.NewReader(raw), int64(len(raw)), idx)
		if err != nil || len(entries) != entrySize || segment(entries[0]) != newConnection ||
			binary.LittleEndian.Uint64(entries[1:]) != 4 {
			t.Fatal("wrong recording boundary", entries, err)
		}
	}
}
