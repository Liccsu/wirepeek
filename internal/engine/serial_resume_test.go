package engine

import (
	"context"
	"net"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/Liccsu/wirepeek/internal/transport"
)

func TestSerialResumeExplicitAndTimed(t *testing.T) {
	cfg := flashConfig()
	cfg.SerialBinding = transport.SerialBinding(strings.Repeat("a", 64))
	links := make(chan net.Conn, 3)
	var calls atomic.Int32
	e := NewWithOpen(func(ctx context.Context, c transport.Config, _ func(transport.Status)) (transport.Link, error) {
		calls.Add(1)
		select {
		case link := <-links:
			return link, nil
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	})
	defer e.Close()
	connect := func(resumeAt string) net.Conn {
		r, w := net.Pipe()
		t.Cleanup(func() { w.Close() })
		links <- r
		var err error
		if resumeAt == "" {
			err = e.Open(cfg, false)
		} else {
			err = e.ResumeSerial(cfg, resumeAt)
		}
		if err != nil {
			t.Fatal(err)
		}
		waitFor(t, "serial open", func() bool { return e.Poll(0).Status.State == "CONNECTED" })
		return w
	}
	peer := connect("")
	write(t, peer, []byte("Hard"))
	s := e.Poll(0).Status
	original := s.SessionID
	if err := e.ReleaseSerial(s.Endpoint, s.At); err != nil {
		t.Fatal(err)
	}
	s = e.Poll(0).Status
	if !s.CanResume || s.ReleasedAtMS <= 0 || s.ResumedAtMS != 0 || s.FirstRXAtMS != 0 {
		t.Fatal(s)
	}
	for _, key := range []transport.SerialBinding{"", transport.SerialBinding(strings.Repeat("b", 64))} {
		wrong := cfg
		wrong.SerialBinding = key
		if err := e.ResumeSerial(wrong, s.At); err == nil {
			t.Fatal("resumed wrong device")
		}
	}
	if e.ResumeSerial(cfg, "stale") == nil || calls.Load() != 1 {
		t.Fatal("stale release opened driver")
	}
	cfg.Port = "COM9"
	peer = connect(s.At)
	if e.ResumeSerial(cfg, s.At) == nil {
		t.Fatal("reused release")
	}
	live := e.Poll(0).Status
	if !live.LocalSession || original == 0 || live.SessionID == 0 || live.SessionID == original || e.DisconnectSession(original) == nil {
		t.Fatal("stale disconnect after resume", live)
	}
	if live.CanResume || live.Endpoint != cfg.Port || live.ReleasedAtMS != s.ReleasedAtMS || live.ResumedAtMS < s.ReleasedAtMS || live.FirstRXAtMS != 0 {
		t.Fatal(live)
	}
	if e.Poll(0).Frame.Stats.TX != 0 {
		t.Fatal("resume transmitted bytes")
	}
	write(t, peer, []byte("Fault\n"))
	waitFor(t, "first bytes", func() bool { return e.Poll(0).Status.FirstRXAtMS != 0 })
	first := e.Poll(0).Status
	if first.FirstRXAtMS < live.ResumedAtMS || first.At != live.At {
		t.Fatal(first)
	}
	write(t, peer, []byte("ok\n"))
	e.Disconnect()
	v := e.Poll(0)
	if v.Status.FirstRXAtMS != first.FirstRXAtMS || len(v.Frame.Captures) != 0 || calls.Load() != 2 {
		t.Fatal(v.Status, v.Frame.Captures)
	}
	connect("")
	if s = e.Poll(0).Status; s.ReleasedAtMS != 0 || s.ResumedAtMS != 0 || s.FirstRXAtMS != 0 || s.CanResume {
		t.Fatal("old timing carried forward", s)
	}
}

func TestUnboundReleaseDoesNotEnableResume(t *testing.T) {
	r, w := net.Pipe()
	defer w.Close()
	e := NewWithOpen(func(context.Context, transport.Config, func(transport.Status)) (transport.Link, error) { return r, nil })
	defer e.Close()
	cfg := flashConfig()
	if err := e.Open(cfg, false); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "connected", func() bool { return e.Poll(0).Status.State == "CONNECTED" })
	s := e.Poll(0).Status
	if err := e.ReleaseSerial(s.Endpoint, s.At); err != nil {
		t.Fatal(err)
	}
	if s = e.Poll(0).Status; s.CanResume || e.ResumeSerial(cfg, s.At) == nil {
		t.Fatal(s)
	}
}

func TestSerialResumeFirstVisibleAfterFullQueue(t *testing.T) {
	// Deliberately leave the worker stopped. An already full queue must not
	// block the receive loop or date visible data from a discarded chunk.
	e := &Engine{input: make(chan packet, 1)}
	e.status.Store(&transport.Status{State: "CONNECTED", ReleasedAtMS: 1, ResumedAtMS: 2})
	e.input <- packet{}
	r, w := net.Pipe()
	defer w.Close()
	defer r.Close()
	done := make(chan struct{})
	go func() {
		defer close(done)
		e.read(t.Context(), r, &atomic.Uint64{}, false)
	}()
	write(t, w, []byte("lost"))
	waitFor(t, "drop", func() bool { return e.dropped.Load() == 4 })
	if e.status.Load().FirstRXAtMS != 0 {
		t.Fatal("unseen bytes dated as visible")
	}
	<-e.input
	write(t, w, []byte{0xff})
	w.Close()
	<-done
	p := <-e.input
	if p.gap != 4 || len(p.data) != 1 || p.data[0] != 0xff || e.status.Load().FirstRXAtMS != p.received.UnixMilli() {
		t.Fatal(p, e.status.Load())
	}
}

func TestSerialResumeFailurePreservesOfflineWindow(t *testing.T) {
	cfg := flashConfig()
	cfg.SerialBinding = transport.SerialBinding(strings.Repeat("a", 64))
	var calls atomic.Int32
	receivers := make(chan net.Conn, 2)
	for range 2 {
		r, w := net.Pipe()
		defer w.Close()
		defer r.Close()
		receivers <- r
	}
	e := NewWithOpen(func(ctx context.Context, c transport.Config, _ func(transport.Status)) (transport.Link, error) {
		if calls.Add(1) == 2 {
			return nil, transport.ErrSerialIdentity
		}
		select {
		case r := <-receivers:
			return r, nil
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	})
	defer e.Close()
	if err := e.Open(cfg, false); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "connected", func() bool { return e.Poll(0).Status.State == "CONNECTED" })
	s := e.Poll(0).Status
	if err := e.ReleaseSerial(s.Endpoint, s.At); err != nil {
		t.Fatal(err)
	}
	release := e.Poll(0).Status
	if err := e.ResumeSerial(cfg, release.At); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "refused", func() bool { return e.Poll(0).Status.Error != "" })
	failed := e.Poll(0).Status
	if !failed.CanResume || failed.RetryAt != 0 || failed.ResumedAtMS != 0 || failed.ReleasedAtMS != release.ReleasedAtMS {
		t.Fatal(failed)
	}
	if err := e.ResumeSerial(cfg, failed.At); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "recovered", func() bool { return e.Poll(0).Status.State == "CONNECTED" })
	if s = e.Poll(0).Status; s.ReleasedAtMS != release.ReleasedAtMS || s.ResumedAtMS == 0 || calls.Load() != 3 {
		t.Fatal(s)
	}
}
