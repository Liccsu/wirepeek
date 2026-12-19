package engine

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Liccsu/wirepeek/internal/transport"
)

func TestRawReplayHonorsConnections(t *testing.T) {
	dir := t.TempDir()
	name := "sessions.raw"
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	e := New()
	defer e.Close()
	started, err := e.StartRecordingAt(root, name)
	if err := errors.Join(err, root.Close()); err != nil {
		t.Fatal(err)
	}
	if filepath.Base(started.Path) != name || !started.Active {
		t.Fatal(started)
	}
	l := listen(t)
	for _, data := range []string{"Hard", "", "Fault\n", "HardFault\n", "next"} {
		if err := e.Connect(config(l.Addr().String())); err != nil {
			t.Fatal(err)
		}
		peer, err := l.Accept()
		if err != nil {
			t.Fatal(err)
		}
		write(t, peer, []byte(data))
		if err := peer.Close(); err != nil {
			t.Fatal(err)
		}
		waitFor(t, "peer EOF", func() bool { return e.Poll(0).Status.State == "DISCONNECTED" })
	}
	e.Disconnect()
	e.StopRecording()
	if v := e.Poll(0); v.Recording.Error != "" || v.Recording.Dropped != 0 || v.Recording.Index != name+indexSuffix || len(v.Frame.Captures) != 1 {
		t.Fatal(v.Recording, v.Frame.Captures)
	}
	path := filepath.Join(dir, name)
	if raw, err := os.ReadFile(path); err != nil || string(raw) != "HardFault\nHardFault\nnext" {
		t.Fatal(err, string(raw))
	}
	for _, rooted := range []bool{false, true} {
		replay := New()
		defer replay.Close()
		if rooted {
			r, err := os.OpenRoot(dir)
			if err != nil {
				t.Fatal(err)
			}
			if err := errors.Join(replay.ImportAt(r, name, false), r.Close()); err != nil {
				t.Fatal(err)
			}
		} else if err := replay.Import(path); err != nil {
			t.Fatal(err)
		}
		waitFor(t, "replay", func() bool { return replay.Poll(0).Status.State == "DISCONNECTED" })
		v := replay.Poll(0)
		lines := v.Frame.Lines
		if v.Status.Error != "" || v.Status.IndexState != "verified" || len(lines) != 4 || lines[0].Text != "Hard" || lines[1].Text != "Fault" ||
			lines[1].Session == "" || len(v.Frame.Captures) != 1 {
			t.Fatal(v.Status, lines, v.Frame.Captures)
		}
		c, err := replay.Capture(1)
		if err != nil || c.TriggerID != 3 || c.Before != 0 || c.After != 0 || c.Reason != "new connection" ||
			c.Metadata["boundary_index"] != "verified" {
			t.Fatal(c, err)
		}
		ctx, cancel := context.WithTimeout(t.Context(), 30*time.Millisecond)
		_, err = replay.WaitForLog(ctx, Query{Text: "0A 6E", Hex: true}, nil, true)
		cancel()
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("HEX crossed session: %v", err)
		}
	}
}

func TestRawReplayHonorsRTTReset(t *testing.T) {
	reader, peer := net.Pipe()
	defer peer.Close()
	ready := make(chan func(transport.Status), 1)
	e := NewWithOpen(func(_ context.Context, _ transport.Config, report func(transport.Status)) (transport.Link, error) {
		ready <- report
		return reader, nil
	})
	defer e.Close()
	path := filepath.Join(t.TempDir(), "reset.raw")
	if err := e.StartRecording(path); err != nil {
		t.Fatal(err)
	}
	c := config("127.0.0.1:19021")
	c.Kind, c.RTT.Backend = "rtt", transport.RTTBackendSocket
	if err := e.Connect(c); err != nil {
		t.Fatal(err)
	}
	report := <-ready
	write(t, peer, []byte(strings.Repeat("A", 32763)+"\nHard"))
	waitFor(t, "RTT first fragment", func() bool { return e.Snapshot().Partial == "Hard" })
	report(transport.Status{TargetReset: true})
	report(transport.Status{TargetReset: true}) // empty boot between two resets
	write(t, peer, []byte("Fault\n"))
	e.Disconnect()
	e.StopRecording()
	if err := e.Import(path); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "replay reset", func() bool { return e.Poll(0).Status.State == "DISCONNECTED" })
	v := e.Poll(0)
	if v.Status.Error != "" || len(v.Frame.Captures) != 0 || len(v.Frame.Lines) == 0 ||
		!strings.Contains(v.Frame.Lines[len(v.Frame.Lines)-1].Session, "目标复位") {
		t.Fatal(v.Status, v.Frame.Captures)
	}
}

func TestRawIndexCollisionDoesNotOverwriteOrJoin(t *testing.T) {
	for _, late := range []bool{false, true} {
		path := filepath.Join(t.TempDir(), "trace.raw")
		makeIndex := func() {
			if err := os.WriteFile(path+indexSuffix, []byte("preserve"), 0600); err != nil {
				t.Fatal(err)
			}
		}
		if !late {
			makeIndex()
		}
		r, err := newRecorder(path)
		if !late {
			if !errors.Is(err, os.ErrExist) {
				t.Fatal(err)
			}
		} else {
			if err != nil {
				t.Fatal(err)
			}
			makeIndex()
			r.offer([]byte("Hard"), newConnection)
			r.offer([]byte("Fault"), newConnection)
			r.close()
			if s := r.status(); !strings.Contains(s.Error, "RAW_INDEX") || s.Bytes != 4 || s.Dropped != 5 {
				t.Fatal(s)
			}
		}
		if b, err := os.ReadFile(path + indexSuffix); err != nil || string(b) != "preserve" {
			t.Fatal(err, string(b))
		}
	}
}

func TestRawIndexIntegrityAndCancellation(t *testing.T) {
	path := filepath.Join(t.TempDir(), "trace.raw")
	r, err := newRecorder(path)
	if err != nil {
		t.Fatal(err)
	}
	r.offer([]byte("Hard"), newConnection)
	r.offer([]byte("Fault\n"), newConnection)
	r.close()
	idx, err := os.ReadFile(path + indexSuffix)
	if err != nil {
		t.Fatal(err)
	}
	data := []byte("HardFault\n")
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := verifyIndex(ctx, bytes.NewReader(data), int64(len(data)), idx); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	for _, offset := range []uint64{0, 1, 10, ^uint64(0)} {
		bad := bytes.Clone(idx)
		binary.LittleEndian.PutUint64(bad[len(indexMagic)+1:], offset)
		if _, err := verifyIndex(t.Context(), bytes.NewReader(data), int64(len(data)), bad); err == nil {
			t.Fatalf("accepted corrupted offset %d", offset)
		}
	}
	// Same-length edits must not cause unverified replay or clear existing logs.
	e := New()
	defer e.Close()
	feed(t, e, []byte("keep\n"))
	if err := os.WriteFile(path, []byte("hardfault\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := e.Import(path); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "hash mismatch", func() bool { return e.Poll(0).Status.State == "DISCONNECTED" })
	v := e.Poll(0)
	if !strings.Contains(v.Status.Error, "SHA-256") || len(v.Frame.Lines) != 1 || v.Frame.Lines[0].Text != "keep" {
		t.Fatal(v.Status, v.Frame.Lines)
	}
	if err := os.Truncate(path+indexSuffix, 0); err != nil {
		t.Fatal(err)
	}
	if err := e.Import(path); err == nil || !strings.Contains(err.Error(), "RAW_INDEX") {
		t.Fatalf("accepted interrupted index: %v", err)
	}
}

func TestEncodedReplayAcrossIndex(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "encoded.raw")
	raw := []byte("\xd6\xd0\xd6@\xd6\xd0HardFault\n")
	if err := os.WriteFile(path, raw, 0600); err != nil {
		t.Fatal(err)
	}
	var idx indexWriter
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	if err := idx.add(root, "encoded.raw", newConnection, 3); err != nil {
		t.Fatal(err)
	}
	h := sha256.New()
	h.Write(raw)
	if err := idx.finish(nil, h, uint64(len(raw)), true); err != nil {
		t.Fatal(err)
	}
	e := New()
	defer e.Close()
	if err := e.ImportEncoded(path, "gbk"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "encoded replay", func() bool { return e.Poll(0).Status.State == "DISCONNECTED" })
	v := e.Poll(0)
	lines := v.Frame.Lines
	if v.Status.IndexState != "verified" || v.Status.ReceiveEncoding != "gbk" || len(lines) != 2 || lines[0].Text != "中�" || lines[0].Hex != "d6d0d6" || lines[1].Session == "" || lines[1].Text != "@中HardFault" || lines[1].Hex != "40d6d0486172644661756c740a" {
		t.Fatal(v.Status, lines)
	}
	p, err := e.Search(Query{Text: "@中"})
	if err != nil || len(p.Lines) != 1 || p.Lines[0].ID != lines[1].ID {
		t.Fatal(p, err)
	}
}
