package engine

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/Liccsu/wirepeek/internal/transport"
)

func config(address string) transport.Config {
	return transport.Config{Kind: "tcp-client", Address: address, ReconnectMS: 100, KeepAliveSeconds: 1}
}
func listen(t *testing.T) net.Listener {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := l.Close(); err != nil && !strings.Contains(err.Error(), "closed") {
			t.Error(err)
		}
	})
	return l
}
func waitFor(t *testing.T, desc string, pred func() bool) {
	t.Helper()
	deadline := time.Now().Add(4 * time.Second)
	for time.Now().Before(deadline) {
		if pred() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("timeout: " + desc)
}
func write(t *testing.T, w io.Writer, b []byte) {
	t.Helper()
	if _, err := w.Write(b); err != nil {
		t.Fatal(err)
	}
}
func TestTCPDisconnectSendAndPanic(t *testing.T) {
	l := listen(t)
	e := New()
	defer e.Close()
	if err := e.Connect(config(l.Addr().String())); err != nil {
		t.Fatal(err)
	}
	c, err := l.Accept()
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	waitFor(t, "connected", func() bool { return e.Poll(0).Status.State == "CONNECTED" })
	if err = e.Send("00 FF 0A", "hex", "raw"); err != nil {
		t.Fatal(err)
	}
	got := make([]byte, 3)
	if _, err = io.ReadFull(c, got); err != nil || !bytes.Equal(got, []byte{0, 255, 10}) {
		t.Fatalf("TX %x %v", got, err)
	}
	var logs strings.Builder
	for i := 0; i < 120; i++ {
		fmt.Fprintf(&logs, "normal %d\n", i)
	}
	logs.WriteString("HardFault\n")
	for i := 0; i < 30; i++ {
		fmt.Fprintf(&logs, "register %d\n", i)
	}
	write(t, c, []byte(logs.String()))
	waitFor(t, "capture complete", func() bool { caps := e.Poll(0).Frame.Captures; return len(caps) == 1 && caps[0].Complete })
	capture, err := e.Capture(1)
	if err != nil || len(capture.Lines) != 131 || capture.Before != 100 || capture.After != 30 {
		t.Fatalf("capture: %v %+v", err, capture)
	}
	if err = c.Close(); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "EOF disconnected", func() bool {
		s := e.Poll(0).Status
		return s.State == "DISCONNECTED" && strings.Contains(s.Error, "EOF")
	})
}
func TestTCPServerReacceptAndCancel(t *testing.T) {
	l := listen(t)
	address := l.Addr().String()
	if err := l.Close(); err != nil {
		t.Fatal(err)
	}
	e := New()
	defer e.Close()
	cfg := config(address)
	cfg.Kind = "tcp-server"
	cfg.ReconnectMS = 60000 // Longer than waitFor: clean EOF must bypass the retry timer.
	if err := e.Connect(cfg); err != nil {
		t.Fatal(err)
	}
	listening := func() bool { return e.Poll(0).Status.State == "LISTENING" }
	waitFor(t, "initial listener", listening)
	sessionID := e.Poll(0).Status.SessionID
	const sessions = 100
	var late int
	for i := range sessions {
		c, err := net.DialTimeout("tcp", address, time.Second)
		if err != nil {
			t.Fatal(i, err)
		}
		waitFor(t, "server connected", func() bool { return e.Poll(0).Status.State == "CONNECTED" })
		write(t, c, []byte([]string{"Hard", "Fault\n"}[i%2]))
		if err = c.Close(); err != nil {
			t.Fatal(err)
		}
		time.Sleep(50 * time.Millisecond)
		if !listening() {
			late++
			waitFor(t, "relisten after EOF", listening)
		}
		if s := e.Poll(0).Status; s.Error != "" || s.RetryAt != 0 || s.SessionID != sessionID {
			t.Fatal(i, s)
		}
	}
	t.Logf("listening at 50 ms check: %d/%d", sessions-late, sessions)
	if err := e.command(func(*worker) {}); err != nil {
		t.Fatal(err)
	}
	f := e.Snapshot()
	if len(f.Captures) != 0 || len(f.Lines) != sessions || f.Stats.DroppedBytes != 0 {
		t.Fatal(len(f.Captures), len(f.Lines), f.Stats)
	}
	for i, line := range f.Lines {
		if line.Text != []string{"Hard", "Fault"}[i%2] || (i > 0 && line.Session == "") {
			t.Fatal(i, line)
		}
	}
	if err := e.DisconnectSession(sessionID); err != nil {
		t.Fatal(err)
	}
	if e.Poll(0).Status.State != "DISCONNECTED" {
		t.Fatal("server still connected")
	}
}

type failedServerClose struct{ net.Conn }

func (c failedServerClose) Close() error {
	_ = c.Conn.Close()
	return fmt.Errorf("injected close failure")
}

func TestTCPServerEOFWithCloseErrorBacksOff(t *testing.T) {
	server, peer := net.Pipe()
	defer peer.Close()
	e := NewWithOpen(func(context.Context, transport.Config, func(transport.Status)) (transport.Link, error) {
		return failedServerClose{server}, nil
	})
	defer e.Close()
	cfg := config("127.0.0.1:9000")
	cfg.Kind, cfg.ReconnectMS = "tcp-server", 60000
	if err := e.Connect(cfg); err != nil {
		t.Fatal(err)
	}
	write(t, peer, []byte("HardFault"))
	if err := peer.Close(); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "close error retry", func() bool { return e.Poll(0).Status.RetryAt != 0 })
	if s := e.Poll(0).Status; !strings.Contains(s.Error, "injected close failure") {
		t.Fatal(s)
	}
	waitFor(t, "final fragment", func() bool {
		caps := e.Snapshot().Captures
		return len(caps) == 1 && caps[0].Reason != ""
	})
	if c := e.Snapshot().Captures[0]; c.Complete || !strings.Contains(c.Reason, "injected close failure") {
		t.Fatal(c)
	}
}

func TestTCPServerBindFailureStillBacksOff(t *testing.T) {
	l := listen(t)
	e := New()
	defer e.Close()
	cfg := config(l.Addr().String())
	cfg.Kind, cfg.Reconnect, cfg.ReconnectMS = "tcp-server", true, 60000
	if err := e.Connect(cfg); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "bind failure", func() bool { return e.Poll(0).Status.RetryAt != 0 })
	s := e.Poll(0).Status
	if s.State != "DISCONNECTED" || !strings.Contains(s.Error, "EADDRINUSE") || time.Until(time.UnixMilli(s.RetryAt)) < 30*time.Second {
		t.Fatal(s)
	}
}

func TestRefusalAndAutomaticReconnect(t *testing.T) {
	l := listen(t)
	address := l.Addr().String()
	if err := l.Close(); err != nil {
		t.Fatal(err)
	}
	e := New()
	defer e.Close()
	cfg := config(address)
	if err := e.Connect(cfg); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "connection refused", func() bool {
		s := e.Poll(0).Status
		return s.State == "DISCONNECTED" && strings.Contains(s.Error, "ECONNREFUSED")
	})
	cfg.Reconnect = true
	if err := e.Connect(cfg); err != nil {
		t.Fatal(err)
	}
	l2, err := net.Listen("tcp", address)
	if err != nil {
		t.Fatal(err)
	}
	defer l2.Close()
	if err = l2.(*net.TCPListener).SetDeadline(time.Now().Add(4 * time.Second)); err != nil {
		t.Fatal(err)
	}
	c, err := l2.Accept()
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	waitFor(t, "reconnected", func() bool { return e.Poll(0).Status.State == "CONNECTED" })
}
func TestIdleTimeout(t *testing.T) {
	l := listen(t)
	e := New()
	defer e.Close()
	cfg := config(l.Addr().String())
	cfg.IdleTimeoutSeconds = 1
	if err := e.Connect(cfg); err != nil {
		t.Fatal(err)
	}
	c, err := l.Accept()
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	waitFor(t, "idle timeout", func() bool {
		s := e.Poll(0).Status
		return s.State == "DISCONNECTED" && strings.Contains(s.Error, "ETIMEDOUT")
	})
}
func TestMockUnplugFlushAndNewSession(t *testing.T) {
	reader, writer := net.Pipe()
	e := NewWithOpen(func(context.Context, transport.Config, func(transport.Status)) (transport.Link, error) {
		return reader, nil
	})
	defer e.Close()
	if err := e.Connect(config("127.0.0.1:1")); err != nil {
		t.Fatal(err)
	}
	write(t, writer, []byte("HardFault\ntrailing"))
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "incomplete capture", func() bool { caps := e.Poll(0).Frame.Captures; return len(caps) == 1 && caps[0].Reason != "" })
	c, _ := e.Capture(1)
	if c.Complete || c.Lines[len(c.Lines)-1].Text != "trailing" {
		t.Fatalf("bad disconnect capture %+v", c)
	}
}

type stalledWriter struct {
	release chan struct{}
	entered chan struct{}
	once    sync.Once
}

func (w *stalledWriter) Write(b []byte) (int, error) {
	w.once.Do(func() { close(w.entered) })
	<-w.release
	return len(b), nil
}
func (w *stalledWriter) Close() error { return nil }
func TestSlowDiskCannotBlockProducer(t *testing.T) {
	w := &stalledWriter{release: make(chan struct{}), entered: make(chan struct{})}
	r := newWriterRecorder("test", w, nil)
	b := make([]byte, 32768)
	r.offer(b, 0)
	r.offer(b, 0)
	r.offer(b, 0)
	<-w.entered
	start := time.Now()
	for i := 0; i < 1024; i++ {
		r.offer(b, 0)
	}
	if time.Since(start) > time.Second {
		t.Fatal("producer waited for disk")
	}
	if r.status().Dropped == 0 || r.status().Error == "" {
		t.Fatal("queue overflow not reported")
	}
	close(w.release)
	r.close()
}
func TestRawLogExactBytes(t *testing.T) {
	path := filepath.Join(t.TempDir(), "bytes.raw")
	r, err := newRecorder(path)
	if err != nil {
		t.Fatal(err)
	}
	want := []byte{0, 255, 13, 10, 1, 2}
	r.offer(want, 0)
	r.close()
	got, err := os.ReadFile(path)
	if err != nil || !bytes.Equal(want, got) {
		t.Fatalf("raw=%x %v", got, err)
	}
	if _, err := os.Stat(path + indexSuffix); !os.IsNotExist(err) {
		t.Fatalf("unexpected index for single stream: %v", err)
	}
	if _, err = newRecorder(path); err == nil {
		t.Fatal("overwrote existing log")
	}
}
func TestFloodWithoutUIPolling(t *testing.T) {
	l := listen(t)
	e := New()
	defer e.Close()
	if err := e.Connect(config(l.Addr().String())); err != nil {
		t.Fatal(err)
	}
	c, err := l.Accept()
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	if err = c.SetWriteDeadline(time.Now().Add(4 * time.Second)); err != nil {
		t.Fatal(err)
	}
	chunk := bytes.Repeat([]byte("high throughput\n"), 4096)
	for i := 0; i < 64; i++ {
		write(t, c, chunk)
	}
	waitFor(t, "read flood", func() bool { return e.rx.Load() == uint64(len(chunk)*64) })
	f := e.Poll(0).Frame
	if f.Stats.Memory > 16<<20 || len(f.Lines) > 400 {
		t.Fatal("unbounded UI or ring")
	}
}
func TestLivePartialHexHistoryAndIdleFrames(t *testing.T) {
	l := listen(t)
	e := New()
	defer e.Close()
	if err := e.Connect(config(l.Addr().String())); err != nil {
		t.Fatal(err)
	}
	c, err := l.Accept()
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	// This tests paging without loss. A burst of 451 small writes can
	// saturate the bounded input queue under -race before paging begins.
	var payload bytes.Buffer
	for i := 0; i < 450; i++ {
		fmt.Fprintf(&payload, "line %d\n", i)
	}
	payload.Write([]byte{0, 255})
	write(t, c, payload.Bytes())
	waitFor(t, "partial hex", func() bool { return e.Poll(0).Frame.PartialHex == "00ff" })
	frame := e.Poll(0).Frame
	if frame.Stats.DroppedBytes != 0 || frame.LastID != 450 {
		t.Fatalf("expected 450 lines without loss, got last ID %d, dropped %d bytes", frame.LastID, frame.Stats.DroppedBytes)
	}
	if len(frame.Lines) != 400 {
		t.Fatal(len(frame.Lines))
	}
	page, err := e.History(frame.Lines[0].ID)
	if err != nil || len(page) != 50 || page[0].ID != 1 {
		t.Fatalf("history %+v %v", page, err)
	}
	for i, line := range append(page, frame.Lines...) {
		if line.ID != uint64(i+1) || line.Text != fmt.Sprintf("line %d", i) {
			t.Fatalf("unexpected row %d at page join: %+v", i, line)
		}
	}
	time.Sleep(150 * time.Millisecond)
	version := e.Poll(0).Frame.Version
	time.Sleep(200 * time.Millisecond)
	if e.Poll(version).Frame != nil {
		t.Fatal("idle frame republished")
	}
}
func TestGapDoesNotCompletePanicWindow(t *testing.T) {
	e := New()
	defer e.Close()
	e.input <- packet{data: []byte("HardFault\n" + strings.Repeat("after\n", 29) + "fragment")}
	e.input <- packet{gap: 64, data: []byte("suffix\n")}
	waitFor(t, "gap snapshot", func() bool { return len(e.Poll(0).Frame.Lines) == 32 })
	c, err := e.Capture(1)
	if err != nil {
		t.Fatal(err)
	}
	if c.Complete || c.After != 29 || !strings.Contains(c.Reason, "INGEST_GAP") {
		t.Fatalf("false complete capture %+v", c)
	}
	lines := e.Poll(0).Frame.Lines
	if len(lines) != 32 || lines[30].Text != "fragment" || !lines[30].Continued || lines[31].Gap != 64 || lines[31].Text != "suffix" {
		t.Fatalf("lost gap marker: %v", lines)
	}
}

type failingWriter struct{}

func (failingWriter) Write([]byte) (int, error) { return 0, fmt.Errorf("DISK_FULL") }
func (failingWriter) Close() error              { return nil }
func TestRecordingFailureReported(t *testing.T) {
	r := newWriterRecorder("mock", failingWriter{}, nil)
	r.offer([]byte("data"), 0)
	r.close()
	if r.status().Active || r.status().Bytes != 0 || r.status().Dropped != 4 || !strings.Contains(r.status().Error, "DISK_FULL") {
		t.Fatal(r.status())
	}
}

func TestSlowFlushDoesNotHoldSessionControl(t *testing.T) {
	e := New()
	defer e.Close()
	w := &stalledWriter{release: make(chan struct{}), entered: make(chan struct{})}
	r := newWriterRecorder("test", w, nil)
	e.record.Store(r)
	r.offer([]byte("pending"), 0)
	stopped := make(chan Recording, 1)
	go func() { stopped <- e.StopRecording() }()
	<-w.entered
	path := filepath.Join(t.TempDir(), "next.raw")
	release := sync.OnceFunc(func() { close(w.release) })
	defer release()
	waitFor(t, "previous writer stopped accepting", func() bool { return !r.active.Load() })
	started := make(chan error, 1)
	go func() { started <- e.StartRecording(path) }()
	waitFor(t, "new recorder while previous file drains", func() bool {
		if e.record.Load() == r || !e.control.TryLock() {
			return false
		}
		e.control.Unlock()
		return true
	})
	release()
	previous := <-stopped
	if err := <-started; err != nil {
		t.Fatal(err)
	}
	if previous.Path != "test" || previous.Bytes != 7 || previous.Active {
		t.Fatalf("stopped the wrong recorder: %+v", previous)
	}
	if next := e.Poll(0).Recording; next.Path != path || !next.Active || next.Bytes != 0 {
		t.Fatal(next)
	}
}

func TestShutdownWaitsForReplacedRecorder(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		e := New()
		defer e.Close()
		w := &stalledWriter{release: make(chan struct{}), entered: make(chan struct{})}
		release := sync.OnceFunc(func() { close(w.release) })
		defer release()
		old := newWriterRecorder("old.raw", w, nil)
		e.record.Store(old)
		old.offer([]byte("pending"), 0)
		go e.StopRecording()
		<-w.entered

		next := newWriterRecorder("next.raw", &stalledWriter{}, nil)
		go func() {
			if _, err := e.startRecording(func() (*recorder, error) { return next, nil }); err != nil {
				next.close()
				t.Error(err)
			}
		}()
		synctest.Wait()
		if e.record.Load() != next {
			t.Fatal("second recorder did not take over")
		}
		closed := make(chan struct{})
		go func() {
			e.Close()
			close(closed)
		}()
		synctest.Wait()
		select {
		case <-next.done:
		default:
			t.Fatal("shutdown did not close the active writer")
		}
		select {
		case <-closed:
			t.Fatal("shutdown returned while old RAW data was still buffered")
		default:
		}
		release()
		<-closed
		if s := old.status(); s.Bytes != 7 || s.Dropped != 0 || s.Error != "" {
			t.Fatal(s)
		}
	})
}

type signalLink struct {
	net.Conn
	dtr, rts bool
	rtsErr   error
}

func (s *signalLink) SetDTR(v bool) error { s.dtr = v; return nil }
func (s *signalLink) SetRTS(v bool) error {
	if s.rtsErr != nil {
		return s.rtsErr
	}
	s.rts = v
	return nil
}
func TestSerialSignals(t *testing.T) {
	r, w := net.Pipe()
	defer w.Close()
	mock := &signalLink{Conn: r}
	e := NewWithOpen(func(context.Context, transport.Config, func(transport.Status)) (transport.Link, error) {
		return mock, nil
	})
	defer e.Close()
	c := transport.Config{Kind: "serial", Port: "UART", Baud: 115200, DataBits: 8, Parity: "none", StopBits: "1", ReconnectMS: 100}
	if err := e.Connect(c); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "signal connected", func() bool { return e.Poll(0).Status.State == "CONNECTED" })
	if err := e.SetSignals(true, false); err != nil {
		t.Fatal(err)
	}
	if !mock.dtr || mock.rts {
		t.Fatal("signals not applied")
	}
	write(t, w, []byte("Watchdog\n"))
	waitFor(t, "first signal snapshot", func() bool { return len(e.Poll(0).Frame.Captures) == 1 })
	mock.rtsErr = fmt.Errorf("RTS_IOCTL_FAILED")
	if err := e.SetSignals(false, true); err == nil || !strings.Contains(err.Error(), "RTS_IOCTL_FAILED") {
		t.Fatal("missing partial signal error", err)
	}
	write(t, w, []byte("HardFault\n"))
	waitFor(t, "second signal snapshot", func() bool { return len(e.Poll(0).Frame.Captures) == 2 })
	for id, wantDTR := range map[uint64]string{1: "true", 2: "false"} {
		snapshot, err := e.Capture(id)
		if err != nil || snapshot.Metadata["dtr"] != wantDTR || snapshot.Metadata["rts"] != "false" {
			t.Fatalf("unexpected signals at trigger %d: %v %v", id, snapshot.Metadata, err)
		}
	}
}

type failedRTTWrite struct{ net.Conn }

func (failedRTTWrite) Write([]byte) (int, error) { return 0, fmt.Errorf("old write failed") }

func (c failedRTTWrite) CloseAfterWriteFailure() error {
	_ = c.Close()
	return fmt.Errorf("OpenOCD exited: exit status 7\nRTT diagnostics: old probe lost")
}

func TestRTTWriteFailureReconnect(t *testing.T) {
	first, oldPeer := net.Pipe()
	defer oldPeer.Close()
	second, newPeer := net.Pipe()
	defer newPeer.Close()
	for _, peer := range []net.Conn{oldPeer, newPeer} {
		if err := peer.SetWriteDeadline(time.Now().Add(10 * time.Second)); err != nil {
			t.Fatal(err)
		}
	}
	attempts := 0
	e := NewWithOpen(func(_ context.Context, _ transport.Config, report func(transport.Status)) (transport.Link, error) {
		attempts++
		if attempts == 1 {
			report(transport.Status{Target: "old probe"})
			return failedRTTWrite{first}, nil
		}
		return second, nil
	})
	defer e.Close()
	cfg := config("127.0.0.1:9000")
	cfg.Kind, cfg.RTT.Backend, cfg.Reconnect = "rtt", transport.RTTBackendSocket, true
	if err := e.Connect(cfg); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "first connection", func() bool { return e.Poll(0).Status.ConnectionID == 1 })
	if s := e.Poll(0).Status; s.Target != "old probe" {
		t.Fatalf("first target: %+v", s)
	}
	write(t, oldPeer, []byte("HardFault old\n"))
	checkOld := func(message string) {
		t.Helper()
		for _, want := range []string{"old write failed", "exit status 7", "old probe lost"} {
			if strings.Count(message, want) != 1 {
				t.Fatalf("expected %q once in %q", want, message)
			}
		}
	}
	err := e.Send("AB", "hex", "raw")
	if err == nil {
		t.Fatal("expected write failure")
	}
	checkOld(err.Error())
	waitFor(t, "reconnected", func() bool {
		s := e.Poll(0).Status
		return s.State == "CONNECTED" && s.ConnectionID == 2
	})
	if s := e.Poll(0).Status; s.Error != "" || s.Target != "" {
		t.Fatalf("stale diagnostics after reconnect: %+v", s)
	}
	write(t, newPeer, []byte("HardFault new\n"))
	e.Disconnect()
	if s := e.Poll(0).Status; s.State != "DISCONNECTED" || s.Error != "" || s.Target != "" {
		t.Fatalf("manual close of new link: %+v", s)
	}
	caps := e.Snapshot().Captures
	if len(caps) != 2 || caps[1].Reason != "manual disconnect" {
		t.Fatalf("session boundaries: %+v", caps)
	}
	checkOld(caps[0].Reason)
}
