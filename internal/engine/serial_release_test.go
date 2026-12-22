package engine

import (
	"context"
	"errors"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Liccsu/wirepeek/internal/transport"
)

func flashConfig() transport.Config {
	return transport.Config{Kind: "serial", Port: "COM7", Baud: 115200, DataBits: 8, Parity: "none", StopBits: "1", Reconnect: true, ReconnectMS: 100}
}

type closeFailure struct{ net.Conn }

func (l closeFailure) Close() error {
	_ = l.Conn.Close()
	return errors.New("mock close failure")
}

func TestSerialCloseFailureStopsRetry(t *testing.T) {
	port, peer := net.Pipe()
	defer peer.Close()
	e := NewWithOpen(func(context.Context, transport.Config, func(transport.Status)) (transport.Link, error) {
		return closeFailure{port}, nil
	})
	defer e.Close()
	if err := e.Connect(flashConfig()); err != nil {
		t.Fatal(err)
	}
	write(t, peer, []byte("trailing"))
	peer.Close()
	waitFor(t, "failed close", func() bool { return e.Poll(0).Status.State == "DISCONNECTED" })
	s := e.Poll(0).Status
	if s.RetryAt != 0 || !strings.Contains(s.Error, "mock close failure") {
		t.Fatalf("unsafe retry after failed close: %+v", s)
	}
}

func TestReleaseSerialWaitsAndPublishesBoundary(t *testing.T) {
	port, peer := net.Pipe()
	link := timedSlowClose{port, make(chan struct{}), make(chan struct{})}
	var calls atomic.Int32
	e := NewWithOpen(func(context.Context, transport.Config, func(transport.Status)) (transport.Link, error) {
		calls.Add(1)
		return link, nil
	})
	defer e.Close()
	defer peer.Close()
	defer func() {
		select {
		case <-link.release:
		default:
			close(link.release)
		}
	}()
	if err := e.Connect(flashConfig()); err != nil {
		t.Fatal(err)
	}
	write(t, peer, []byte("HardFault\ntrailing"))
	s := e.Poll(0).Status
	if e.ReleaseSerial("COM8", s.At) == nil || e.ReleaseSerial(s.Endpoint, "stale") == nil {
		t.Fatal("accepted stale selection")
	}
	done := make(chan error, 1)
	go func() { done <- e.ReleaseSerial(s.Endpoint, s.At) }()
	select {
	case <-link.started:
	case <-time.After(3 * time.Second):
		t.Fatal("close not started")
	}
	if err := e.Send("test", "text", "none"); err == nil || !strings.Contains(err.Error(), "TX_BUSY") {
		t.Fatal("TX allowed during close", err)
	}
	select {
	case <-done:
		t.Fatal("reported release before close")
	default:
	}
	close(link.release)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	s = e.Poll(0).Status
	if s.State != "DISCONNECTED" || s.RetryAt != 0 || calls.Load() != 1 {
		t.Fatal(s, calls.Load())
	}
	c, err := e.Capture(1)
	if err != nil || c.Complete || c.Reason == "" || c.Lines[len(c.Lines)-1].Text != "trailing" {
		t.Fatal(c, err)
	}
	if err := e.Send("test", "text", "none"); err == nil {
		t.Fatal("send after release")
	}
}

func TestReleaseSerialDuringRetry(t *testing.T) {
	var calls atomic.Int32
	e := NewWithOpen(func(context.Context, transport.Config, func(transport.Status)) (transport.Link, error) {
		calls.Add(1)
		return nil, errors.New("unplugged")
	})
	defer e.Close()
	cfg := flashConfig()
	cfg.ReconnectMS = 60000
	if err := e.Connect(cfg); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "retry", func() bool { return e.Poll(0).Status.RetryAt != 0 })
	s := e.Poll(0).Status
	if err := e.ReleaseSerial(s.Endpoint, s.At); err != nil {
		t.Fatal(err)
	}
	if s = e.Poll(0).Status; s.RetryAt != 0 || s.State != "DISCONNECTED" || calls.Load() != 1 {
		t.Fatal(s)
	}
	select {
	case <-e.sessionDone:
	default:
		t.Fatal("retry still running")
	}
}

func TestReleaseSerialRejectsOtherLinksAndReportsCloseError(t *testing.T) {
	for _, cfg := range []transport.Config{config("127.0.0.1:9000"), flashConfig()} {
		port, peer := net.Pipe()
		e := NewWithOpen(func(context.Context, transport.Config, func(transport.Status)) (transport.Link, error) {
			return closeFailure{port}, nil
		})
		defer e.Close()
		defer peer.Close()
		if err := e.Connect(cfg); err != nil {
			t.Fatal(err)
		}
		waitFor(t, "connected", func() bool { return e.Poll(0).Status.State == "CONNECTED" })
		s := e.Poll(0).Status
		err := e.ReleaseSerial(s.Endpoint, s.At)
		if err == nil {
			t.Fatal("reported successful release")
		}
		if cfg.Kind == "serial" {
			if !strings.Contains(err.Error(), "mock close failure") {
				t.Fatal(err)
			}
		} else if e.Poll(0).Status.State != "CONNECTED" {
			t.Fatal("stopped a network connection")
		}
	}
}

func TestReleaseSerialKeepsRecordingSegments(t *testing.T) {
	links := make(chan net.Conn, 2)
	e := NewWithOpen(func(context.Context, transport.Config, func(transport.Status)) (transport.Link, error) {
		select {
		case link := <-links:
			return link, nil
		default:
			return nil, errors.New("unexpected open")
		}
	})
	defer e.Close()
	path := filepath.Join(t.TempDir(), "flash.raw")
	if err := e.StartRecording(path); err != nil {
		t.Fatal(err)
	}
	for _, fragment := range []string{"Hard", "Fault\n"} {
		r, w := net.Pipe()
		defer w.Close()
		links <- r
		if err := e.Open(flashConfig(), false); err != nil {
			t.Fatal(err)
		}
		write(t, w, []byte(fragment))
		s := e.Poll(0).Status
		if err := e.ReleaseSerial(s.Endpoint, s.At); err != nil {
			t.Fatal(err)
		}
		if !e.Poll(0).Recording.Active {
			t.Fatal("release stopped recording")
		}
	}
	e.StopRecording()
	if raw, err := os.ReadFile(path); err != nil || string(raw) != "HardFault\n" {
		t.Fatal(string(raw), err)
	}
	replay := New()
	defer replay.Close()
	if err := replay.Import(path); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "replay", func() bool { return replay.Poll(0).Status.State == "DISCONNECTED" })
	v := replay.Poll(0)
	if v.Status.IndexState != "verified" || len(v.Frame.Captures) != 0 || len(v.Frame.Lines) != 2 || v.Frame.Lines[1].Session == "" {
		t.Fatal(v.Status, v.Frame.Lines)
	}
}

func TestReleaseSerialDuringTX(t *testing.T) {
	port, peer := net.Pipe()
	defer peer.Close()
	e := NewWithOpen(func(context.Context, transport.Config, func(transport.Status)) (transport.Link, error) {
		return port, nil
	})
	defer e.Close()
	if err := e.Connect(flashConfig()); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "connected", func() bool { return e.Poll(0).Status.State == "CONNECTED" })
	s := e.Poll(0).Status
	e.writeMu.Lock()
	err := e.ReleaseSerial(s.Endpoint, s.At)
	e.writeMu.Unlock()
	if err == nil || !strings.Contains(err.Error(), "TX_BUSY") || e.Poll(0).Status.State != "CONNECTED" {
		t.Fatal("released while TX was busy", err)
	}
}

func TestSerialSetupCleanupFailure(t *testing.T) {
	for _, cancel := range []bool{true, false} {
		e := NewWithOpen(func(ctx context.Context, _ transport.Config, _ func(transport.Status)) (transport.Link, error) {
			if cancel {
				<-ctx.Done()
			}
			return nil, errors.Join(errors.New("setup failed"), transport.ErrSerialCleanup)
		})
		defer e.Close()
		if err := e.Connect(flashConfig()); err != nil {
			t.Fatal(err)
		}
		if cancel {
			s := e.Poll(0).Status
			if err := e.ReleaseSerial(s.Endpoint, s.At); err == nil || !strings.Contains(err.Error(), "setup failed") {
				t.Fatal(err)
			}
		}
		waitFor(t, "setup failed", func() bool { return e.Poll(0).Status.State == "DISCONNECTED" })
		if s := e.Poll(0).Status; s.RetryAt != 0 || !strings.Contains(s.Error, "setup failed") {
			t.Fatal(s)
		}
	}
}

func TestSerialCapacityPreservesRelease(t *testing.T) {
	e := NewWithOpen(func(context.Context, transport.Config, func(transport.Status)) (transport.Link, error) {
		return nil, transport.ErrSerialCapacity
	})
	defer e.Close()
	e.control.Lock()
	e.startLocked(flashConfig(), 1234, true)
	e.control.Unlock()
	waitFor(t, "capacity failure", func() bool { return e.Poll(0).Status.State == "DISCONNECTED" })
	s := e.Poll(0).Status
	if s.RetryAt != 0 || !s.CanResume || s.ReleasedAtMS != 1234 || !strings.Contains(s.Error, transport.ErrSerialCapacity.Error()) || strings.Contains(s.Error, "关闭失败") {
		t.Fatal(s)
	}
}
