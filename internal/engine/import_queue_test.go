package engine

import (
	"bytes"
	"encoding/hex"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
)

type gatedImport struct {
	*bytes.Reader
	cut, readThrough int64
	reached          bool
	resume           chan struct{}
}

func (r *gatedImport) ReadAt(p []byte, off int64) (int, error) {
	if off == r.cut {
		r.reached = true
		<-r.resume
	}
	n, err := r.Reader.ReadAt(p, off)
	r.readThrough = off + int64(n)
	return n, err
}

func TestImportQueuedClear(t *testing.T) {
	t.Run("available", func(t *testing.T) { testImportQueuedClear(t, false) })
	t.Run("full", func(t *testing.T) { testImportQueuedClear(t, true) })
}

func testImportQueuedClear(t *testing.T, full bool) {
	synctest.Test(t, func(t *testing.T) {
		e := New()
		defer e.Close()
		// The available case queues initialization, four reads, clear, the
		// second gate and EOF while the first gate holds the worker.
		if cap(e.input) < 8 {
			t.Fatal("fixture needs eight queue slots")
		}

		// Two 32 KiB reads end inside a potential trigger. Leave more than
		// one read after the clear, including a final line without LF.
		prefix := strings.Repeat(strings.Repeat("x", 255)+"\n", 255) + strings.Repeat("y", 252) + "Hard"
		suffix := "Fault\n" + strings.Repeat(strings.Repeat("z", 329)+"\n", 100) + "HardFault\nlast\xff"
		raw := []byte(prefix + suffix)
		r := &gatedImport{Reader: bytes.NewReader(raw), cut: int64(len(prefix)), resume: make(chan struct{})}
		closed := false
		source := logSource{ReaderAt: r, Close: func() error { closed = true; return nil }}

		// Keep the worker parked while the reader fills the queue.
		holdWorker := func() func() {
			gate := make(chan struct{})
			e.input <- packet{query: true, command: func(*worker) { <-gate }}
			return sync.OnceFunc(func() { close(gate) })
		}
		start := holdWorker()
		defer start()
		readRest := sync.OnceFunc(func() { close(r.resume) })
		defer readRest()
		if err := e.importLog("queued.raw", source, int64(len(raw)), false); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		if !r.reached {
			t.Fatal("reader did not reach the split trigger")
		}
		s := e.Poll(0).Status
		var receipt ClearBoundary
		var err error
		go func() { receipt, err = e.ClearForPoll(s.SessionID, s.ConnectionID, s.SourceID) }()
		synctest.Wait() // The clear is queued behind the prefix and waiting for its receipt.
		processRest := holdWorker()
		defer processRest()
		if full {
			// Both the worker and reader are parked. Fill the remaining
			// slots with read-only commands without changing the log.
			for range cap(e.input) - len(e.input) {
				e.input <- packet{query: true, command: func(*worker) {}}
			}
		}
		readRest()
		synctest.Wait()
		if full {
			// Only the first suffix block can be read before its send blocks.
			if closed || len(e.input) != cap(e.input) || r.readThrough != r.cut+32768 {
				t.Fatalf("full queue: closed=%t queued=%d read=%d", closed, len(e.input), r.readThrough)
			}
		} else if !closed {
			t.Fatal("reader did not close with queue space available")
		}
		if state := e.Poll(0).Status.State; receipt.Version != 0 || err != nil || state != "IMPORTING" {
			t.Fatalf("while queued: closed=%t state=%s receipt=%+v err=%v", closed, state, receipt, err)
		}

		start()
		synctest.Wait()
		if !closed || r.readThrough != int64(len(raw)) {
			t.Fatalf("after releasing queue space: closed=%t read=%d", closed, r.readThrough)
		}
		mid := e.Poll(0)
		if err != nil || receipt.Version == 0 || receipt.Through != 255 || mid.Frame.Cleared != receipt ||
			mid.Frame.Version != receipt.Version || mid.Frame.LastID != receipt.Through || len(mid.Frame.Lines) != 0 ||
			mid.Frame.PartialHex != "" || mid.Status.State != "IMPORTING" {
			t.Fatalf("after clear: receipt=%+v err=%v state=%s version=%d last=%d lines=%d partial=%d",
				receipt, err, mid.Status.State, mid.Frame.Version, mid.Frame.LastID, len(mid.Frame.Lines), len(mid.Frame.PartialHex))
		}

		select {
		case <-e.sessionDone:
			t.Fatal("import finished while the suffix was still queued")
		default:
		}
		processRest()
		synctest.Wait()
		select {
		case <-e.sessionDone:
		default:
			t.Fatal("import did not finish after draining the queue")
		}
		end := e.Poll(0)
		f := end.Frame
		want := strings.SplitAfter(suffix, "\n")
		if end.Status.State != "DISCONNECTED" || end.Status.Error != "" || end.Status.FileRead != int64(len(raw)) ||
			f.Cleared != receipt || f.Stats.DroppedBytes != 0 || f.PartialHex != "" ||
			len(f.Lines) != len(want) || f.LastID != receipt.Through+uint64(len(want)) {
			t.Fatalf("final status %+v, last line %d, stats %+v", end.Status, f.LastID, f.Stats)
		}
		for i, line := range f.Lines {
			if line.ID != receipt.Through+1+uint64(i) || line.Hex != hex.EncodeToString([]byte(want[i])) {
				t.Fatalf("post-clear line changed at offset %d (ID %d)", i, line.ID)
			}
		}
		if len(f.Captures) != 1 {
			t.Fatalf("expected only the intact trigger: %+v", f.Captures)
		}
		c, err := e.Capture(f.Captures[0].ID)
		if err != nil || c.Rule != "HardFault" || c.Complete || c.Reason != "文件结束" ||
			c.TriggerID != f.LastID-1 || c.TriggeredAt != "" || c.Before != 100 || c.After != 1 || len(c.Lines) != c.Before+2 ||
			c.Lines[c.Before].Hex != f.Lines[len(want)-2].Hex || c.Lines[c.Before+1].Hex != f.Lines[len(want)-1].Hex {
			t.Fatalf("incomplete EOF evidence: %+v err=%v", f.Captures[0], err)
		}
	})
}
