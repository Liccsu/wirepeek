package engine

import (
	"context"
	"net"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Liccsu/wirepeek/internal/stream"
	"github.com/Liccsu/wirepeek/internal/transport"
)

func TestTimedSilentPublish(t *testing.T) {
	e := NewTimed()
	defer e.Close()
	e.input <- packet{data: []byte("HardFault\n"), received: time.Now()}
	waitFor(t, "silent deadline", func() bool { f := e.Snapshot(); return len(f.Captures) == 1 && f.Captures[0].Complete })
	c, err := e.Capture(1)
	if err != nil || !c.Timed || c.After != 0 || c.AfterMS != nil {
		t.Fatal(c, err)
	}
}

func TestTimedIdleOrdering(t *testing.T) {
	d, _ := stream.NewTimedDetector(stream.DefaultRules)
	e := &Engine{timed: true, input: make(chan packet, 1)}
	w := &worker{detector: d}
	at := time.Unix(1, 0)
	end := at.Add(time.Second)
	d.AddAt(stream.MakeLineAt(1, []byte("HardFault"), false, ""), nil, at)
	e.readPending.Store(true)
	if e.idleCapture(w, end) {
		t.Fatal("passed unqueued read")
	}
	e.input <- packet{data: []byte("stack\n"), received: end.Add(-time.Nanosecond)}
	e.readPending.Store(false)
	if e.idleCapture(w, end) {
		t.Fatal("passed queued packet")
	}
	p := <-e.input
	d.AddAt(stream.MakeLineAt(2, p.data, false, ""), nil, p.received)
	if !e.idleCapture(w, end) || e.idleCapture(w, end) {
		t.Fatal("expected exactly one publication")
	}
	c, _ := d.Capture(1)
	if !c.Complete || c.After != 1 || c.Lines[1].Text != "stack" {
		t.Fatal(c)
	}
	d.AddAt(stream.MakeLineAt(3, []byte("HardFault"), false, ""), nil, end)
	e.gapPending.Store(42)
	if !e.idleCapture(w, end.Add(time.Second)) {
		t.Fatal("gap not published")
	}
	c, _ = d.Capture(2)
	if c.Complete || c.Reason != "INGEST_GAP: 42 bytes" {
		t.Fatal(c)
	}
}

func TestTimedPendingTail(t *testing.T) {
	for _, end := range []string{"LF", "EOF"} {
		e := NewTimed()
		at := time.Now().Add(time.Hour)
		e.input <- packet{data: []byte("HardFault\nHardFault"), received: at}
		if err := e.command(func(w *worker) {
			if !e.idleCapture(w, at.Add(time.Second)) {
				t.Error("no cutoff")
			}
		}); err != nil {
			t.Fatal(err)
		}
		if end == "LF" {
			e.input <- packet{data: []byte("\n"), received: at.Add(2 * time.Second)}
		}
		e.input <- packet{boundary: "EOF"}
		a, err := e.Capture(1)
		if err != nil || a.Complete || a.Reason != "pending fragment" || a.After != 0 {
			t.Fatal(a, err)
		}
		b, err := e.Capture(2)
		if err != nil || b.Reason != "EOF" || b.Lines[b.Before].Text != "HardFault" {
			t.Fatal(b, err)
		}
		if end == "EOF" && b.TriggeredAt != at.Format(time.RFC3339Nano) {
			t.Fatal("fabricated timestamp")
		}
		e.Close()
	}
}

func TestTimedPacketDeadline(t *testing.T) {
	e := NewTimed()
	defer e.Close()
	base := time.Now().Add(time.Hour)
	e.input <- packet{data: []byte(strings.Repeat("before\n", 100) + "HardFault\n" + strings.Repeat("after\n", 30)), received: base}
	e.input <- packet{data: []byte("excluded\n"), received: base.Add(time.Second)}
	c, err := e.Capture(1)
	if err != nil || !c.Timed || !c.Complete || c.Before != 100 || c.After != 30 || c.BeforeReason != "short history" {
		t.Fatal(c.Before, c.After, c.Reason, err)
	}
}

func TestTimedEOFDeadline(t *testing.T) {
	for _, offset := range []time.Duration{-1, 0, 1} {
		e := NewTimed()
		at := time.Now().Add(time.Hour)
		e.input <- packet{data: []byte("HardFault\n"), received: at}
		e.input <- packet{boundary: "EOF", received: at.Add(time.Second + offset)}
		c, err := e.Capture(1)
		e.Close()
		if err != nil || c.Complete != (offset >= 0) || (offset < 0 && c.Reason != "EOF") {
			t.Fatal(offset, c, err)
		}
	}
}

func TestTimedMissingReset(t *testing.T) {
	d, _ := stream.NewTimedDetector(stream.DefaultRules)
	w := &worker{detector: d, resets: &atomic.Uint64{}}
	at := time.Unix(1, 0)
	d.AddAt(stream.MakeLineAt(1, []byte("HardFault"), false, ""), nil, at)
	w.resets.Add(1)
	w.expireCapture(at.Add(time.Second), 0, true)
	c, _ := d.Capture(1)
	if c.Complete || c.Reason != "Target reset" {
		t.Fatal(c)
	}
}

type timedSlowClose struct {
	net.Conn
	started, release chan struct{}
}

func (c timedSlowClose) Close() error {
	close(c.started)
	<-c.release
	return c.Conn.Close()
}

func TestTimedBlockedClose(t *testing.T) {
	server, peer := net.Pipe()
	link := timedSlowClose{server, make(chan struct{}), make(chan struct{})}
	e := newEngine(func(context.Context, transport.Config, func(transport.Status)) (transport.Link, error) {
		return link, nil
	}, true)
	defer e.Close()
	defer close(link.release)
	defer peer.Close()
	if err := e.Connect(config("127.0.0.1:9000")); err != nil {
		t.Fatal(err)
	}
	write(t, peer, []byte("HardFault\n"))
	peer.Close()
	select {
	case <-link.started:
	case <-time.After(3 * time.Second):
		t.Fatal("close not started")
	}
	if err := e.command(func(w *worker) {
		if !e.readPending.Load() || e.idleCapture(w, time.Now().Add(time.Second)) {
			t.Error("advanced past pending EOF")
		}
	}); err != nil {
		t.Fatal(err)
	}
}
