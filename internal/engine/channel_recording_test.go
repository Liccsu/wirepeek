package engine

import (
	"encoding/hex"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Liccsu/wirepeek/internal/transport"
)

func recordingPeers(t *testing.T, g *ExtraChannels) func(string) (ChannelTarget, net.Conn) {
	t.Helper()
	listener := listen(t).(*net.TCPListener)
	return func(kind string) (ChannelTarget, net.Conn) {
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
}

func TestChannelRecording(t *testing.T) {
	var g ExtraChannels
	defer g.Close()
	dir := t.TempDir()
	open := recordingPeers(t, &g)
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

// Block the first flush and retain only the exact prefix accepted by Write.
type channelDrainWriter struct {
	stalledWriter
	accepted []byte
	limit    int
	closeErr error
}

func (w *channelDrainWriter) Write(p []byte) (int, error) {
	n, err := w.stalledWriter.Write(p)
	n = min(n, w.limit-len(w.accepted))
	w.accepted = append(w.accepted, p[:n]...)
	return n, err
}

func (w *channelDrainWriter) Close() error { return w.closeErr }

func TestChannelRecordingDrain(t *testing.T) {
	const prefix, later, fault = "\x00\xffA\r\n", "after stop\n", "HardFault peer\r\n"
	for _, tc := range []struct {
		name     string
		limit    int
		closeErr error
		wantErr  string
	}{
		{"slow", len(prefix), nil, ""},
		{"short", 3, nil, io.ErrShortWrite.Error()},
		{"close", len(prefix), errors.New("close failed"), "close failed"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			primary := New()
			defer primary.Close()
			var g ExtraChannels
			defer g.Close()
			open := recordingPeers(t, &g)
			a, tcp := open("tcp")
			b, rtt := open("rtt")
			for _, peer := range []net.Conn{tcp, rtt} {
				if err := peer.SetWriteDeadline(time.Now().Add(10 * time.Second)); err != nil {
					t.Fatal(err)
				}
			}
			w := &channelDrainWriter{
				stalledWriter: stalledWriter{entered: make(chan struct{}), release: make(chan struct{})},
				limit:         tc.limit,
				closeErr:      tc.closeErr,
			}
			release := sync.OnceFunc(func() { close(w.release) })
			defer release()
			r := newWriterRecorder("blocked.raw", w, nil)
			if err := g.installRecording(a, 0, r); err != nil {
				r.close()
				t.Fatal(err)
			}
			path := filepath.Join(t.TempDir(), "peer.raw")
			other, err := g.StartRecording(t.Context(), b, 0, path)
			if err != nil {
				t.Fatal(err)
			}
			write(t, tcp, []byte(prefix))
			waitFor(t, "first prefix queued", func() bool { return r.queued.Load() == uint64(len(prefix)) })

			type result struct {
				rec ChannelRecording
				err error
			}
			done := make(chan result, 1)
			go func() {
				rec, err := g.StopRecording(a.Channel, r.channelRecordID)
				done <- result{rec, err}
			}()
			// A regression holding the group lock must fail, not hang cleanup.
			timer := time.AfterFunc(10*time.Second, release)
			defer timer.Stop()
			for _, signal := range []<-chan struct{}{r.stop, w.entered} {
				select {
				case <-signal:
				case <-time.After(5 * time.Second):
					t.Fatal("recording did not enter blocked drain")
				}
			}
			pending, states := g.Recordings(a.Channel)
			if pending.ID != r.channelRecordID || pending.Active || pending.Finished || pending.Dropped != 0 ||
				states[b.Channel] != "active" || g.CheckRecording(a, pending.ID) == nil {
				t.Fatal("incorrect drain state", pending, states)
			}
			active, states := g.Recordings(b.Channel)
			if active.ID != other.ID || !active.Active || states[a.Channel] != "draining" {
				t.Fatal("wrong background drain state", active, states)
			}
			// The first receiver stays live after recording stops. The second
			// must trigger and finish its own file before we allow A to flush.
			write(t, tcp, []byte(later))
			write(t, rtt, []byte(fault))
			waitFor(t, "joint sample during drain", func() bool {
				s, err := g.Timeline(primary, a.Channel, b.Channel)
				return err == nil && len(s.Channels) == 3 && len(s.Channels[1].Lines) == 2 && len(s.Channels[2].Lines) == 1
			})
			s, trigger, err := g.TriggeredTimeline(primary, b.Channel, 1, a.Channel, b.Channel)
			if err != nil || trigger == nil || trigger.Channel != b.Channel || !trigger.InTail ||
				trigger.Rule != "HardFault" || trigger.Line.Trigger != 1 ||
				len(s.Channels) != 3 || len(s.Channels[0].Lines) != 0 || len(s.Channels[1].Lines) != 2 || len(s.Channels[2].Lines) != 1 ||
				s.Channels[1].Lines[0].Hex != hex.EncodeToString([]byte(prefix)) ||
				s.Channels[1].Lines[1].Hex != hex.EncodeToString([]byte(later)) ||
				s.Channels[2].Lines[0] != trigger.Line || trigger.Line.Hex != hex.EncodeToString([]byte(fault)) ||
				s.Channels[1].DroppedBytes != 0 || s.Channels[2].DroppedBytes != 0 {
				t.Fatal("wrong frozen evidence", trigger, err)
			}
			peer, err := g.StopRecording(b.Channel, other.ID)
			if err != nil || peer.ID != other.ID || !peer.Finished || peer.Error != "" || peer.Dropped != 0 || peer.Bytes != uint64(len(fault)) {
				t.Fatal("peer stop", peer, err)
			}
			if raw, err := os.ReadFile(path); err != nil || string(raw) != fault {
				t.Fatal("peer bytes", raw, err)
			}
			if !timer.Stop() {
				t.Fatal("peer work waited for blocked writer")
			}
			select {
			case <-done:
				t.Fatal("stop returned before flush")
			default:
			}
			release()
			select {
			case got := <-done:
				rec := got.rec
				if got.err != nil || rec.ID != pending.ID || !rec.Finished || rec.Active ||
					rec.Bytes != uint64(tc.limit) || rec.Dropped != uint64(len(prefix)-tc.limit) ||
					string(w.accepted) != prefix[:tc.limit] || (tc.wantErr == "") != (rec.Error == "") || !strings.Contains(rec.Error, tc.wantErr) {
					t.Fatal("wrong drain result", rec, got.err, w.accepted)
				}
				wantState := ""
				if tc.wantErr != "" {
					wantState = "error"
				}
				if current, states := g.Recordings(b.Channel); current != peer || states[a.Channel] != wantState {
					t.Fatal("peer status changed or error attributed to wrong channel", current, states)
				}
				if final, err := g.RemoveWithRecording(a.Channel); err != nil || final != rec {
					t.Fatal("removal changed final status", final, err)
				}
			case <-time.After(5 * time.Second):
				t.Fatal("stop did not finish")
			}
		})
	}
}

// Remove an active recording directly. Unlike StopRecording, this must
// retire the receiver immediately but keep ownership until the flush ends.
func TestChannelRecordingRemove(t *testing.T) {
	const raw = "\x00\xffA\r\n"
	for _, tc := range []struct {
		name     string
		n        int
		closeErr error
		wantErr  string
	}{
		{"slow", len(raw), nil, ""},
		{"short", 3, nil, io.ErrShortWrite.Error()},
		{"close", len(raw), errors.New("close failed"), "close failed"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var g ExtraChannels
			defer g.Close()
			open := recordingPeers(t, &g)
			a, tcp := open("tcp")
			b, peer := open("rtt")
			w := &channelDrainWriter{
				stalledWriter: stalledWriter{entered: make(chan struct{}), release: make(chan struct{})},
				limit:         tc.n, closeErr: tc.closeErr,
			}
			release := sync.OnceFunc(func() { close(w.release) })
			defer release()
			r := newWriterRecorder("removed.raw", w, nil)
			if err := g.installRecording(a, 0, r); err != nil {
				r.close()
				t.Fatal(err)
			}
			path := filepath.Join(t.TempDir(), "peer.raw")
			other, err := g.StartRecording(t.Context(), b, 0, path)
			if err != nil {
				t.Fatal(err)
			}
			for _, c := range []net.Conn{tcp, peer} {
				if err := c.SetDeadline(time.Now().Add(10 * time.Second)); err != nil {
					t.Fatal(err)
				}
			}
			write(t, tcp, []byte(raw))
			waitFor(t, "accepted RAW", func() bool { return r.queued.Load() == uint64(len(raw)) })
			type result struct {
				rec ChannelRecording
				err error
			}
			done := make(chan result, 1)
			go func() { v, err := g.RemoveWithRecording(a.Channel); done <- result{v, err} }()
			timer := time.AfterFunc(10*time.Second, release)
			defer timer.Stop()
			for _, signal := range []<-chan struct{}{r.stop, w.entered} {
				select {
				case <-signal:
				case <-time.After(5 * time.Second):
					t.Fatal("removal did not reach flush")
				}
			}
			if _, err := g.Poll(a.Channel, 0); err == nil || g.Remove(a.Channel) == nil || g.CheckRecording(a, r.channelRecordID) == nil ||
				g.Send(t.Context(), a, "X", "ascii", "raw") == nil {
				t.Fatal("retiring target accepted")
			}
			if _, err := g.StopRecording(a.Channel, r.channelRecordID); err == nil {
				t.Fatal("duplicate stop")
			}
			if current, states := g.Recordings(b.Channel); current.ID != other.ID || !current.Active || len(states) != 0 {
				t.Fatal(current, states)
			}
			if data, err := io.ReadAll(tcp); err != nil || len(data) != 0 {
				t.Fatal(data, err)
			}
			write(t, peer, []byte("B\n"))
			waitFor(t, "live peer", func() bool {
				v, err := g.Poll(b.Channel, 0)
				return err == nil && len(v.Frame.Lines) == 1 && v.Frame.Lines[0].Text == "B"
			})
			if err := g.Send(t.Context(), b, "K", "ascii", "raw"); err != nil {
				t.Fatal(err)
			}
			var buf [1]byte
			if _, err := io.ReadFull(peer, buf[:]); err != nil || buf[0] != 'K' {
				t.Fatal(buf, err)
			}
			if final, err := g.StopRecording(b.Channel, other.ID); err != nil || !final.Finished || final.Error != "" || final.Dropped != 0 || final.Bytes != 2 {
				t.Fatal(final, err)
			}
			if data, err := os.ReadFile(path); err != nil || string(data) != "B\n" {
				t.Fatal(data, err)
			}
			open("tcp")
			if _, err := g.Open(config(peer.LocalAddr().String())); err == nil {
				t.Fatal("freed slot before flush")
			}
			exited := make(chan bool, 1)
			go func() {
				g.Close()
				select {
				case <-r.done:
					exited <- true
				default:
					exited <- false
				}
			}()
			waitFor(t, "group shutdown", func() bool { g.mu.Lock(); defer g.mu.Unlock(); return g.closed })
			if !timer.Stop() {
				t.Fatal("peer operation waited for flush")
			}
			select {
			case <-done:
				t.Fatal("removed before flush")
			case <-exited:
				t.Fatal("shutdown skipped retiring writer")
			default:
			}
			release()
			var got result
			select {
			case got = <-done:
			case <-time.After(5 * time.Second):
				t.Fatal("removal did not finish")
			}
			select {
			case drained := <-exited:
				if !drained {
					t.Fatal("shutdown returned before writer finished")
				}
			case <-time.After(5 * time.Second):
				t.Fatal("shutdown did not finish")
			}
			v := got.rec
			if got.err != nil || v.ID != r.channelRecordID || v.Path != "removed.raw" || !v.Finished || v.Active ||
				v.Bytes != uint64(tc.n) || v.Dropped != uint64(len(raw)-tc.n) || string(w.accepted) != raw[:tc.n] ||
				(tc.wantErr == "") != (v.Error == "") || !strings.Contains(v.Error, tc.wantErr) {
				t.Fatal(v, got.err, w.accepted)
			}
		})
	}
}
