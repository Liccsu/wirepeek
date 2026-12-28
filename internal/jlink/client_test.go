package jlink

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"strings"
	"syscall"
	"testing"
	"time"
)

// Run the actual worker protocol over OS pipes, replacing only the probe.
func TestJLinkWorkerProcess(t *testing.T) {
	args := flag.Args()
	if len(args) != 2 || args[0] != "wirepeek-test-jlink" {
		return
	}
	err := serve(os.Stdin, os.Stdout, func(cfg Config) (driver, error) {
		want := testConfig()
		want.AllowConnectRetries = args[1] == "accepted"
		if cfg != want {
			return nil, fmt.Errorf("unexpected configuration %+v", cfg)
		}
		if args[1] == "legacy" {
			return nil, errors.Join(&retryConfirmation{errors.New("InhibitConnectRetries: unknown command")}, errors.New("JLinkARM.dll"))
		}
		if args[1] == "busy" {
			return nil, errors.New("probe busy")
		}
		return &loopProbe{mode: args[1]}, nil
	})
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	os.Exit(0) // Keep the test runner's PASS line off the protocol pipe.
}

func testConfig() Config {
	return Config{DLL: "模拟.dll", Device: "GD32F307ZG", Transport: "swd", Channel: 2,
		ProbeSerial: "123456", SpeedKHz: 4000, SearchAddress: "0x20001000", ExactAddress: true}
}

type loopProbe struct {
	mode   string
	data   bytes.Buffer
	closes int
}

func (d *loopProbe) Read(p []byte) (int, error) {
	switch d.mode {
	case "stall":
		time.Sleep(time.Minute)
	case "partial":
		return copy(p, "rx"), errors.New("target disconnected")
	}
	if d.data.Len() == 0 {
		return 0, nil
	}
	return d.data.Read(p)
}

func (d *loopProbe) Write(p []byte) (int, error) {
	if d.mode == "partial" && len(p) < chunk {
		return len(p) - 1, nil
	}
	return d.data.Write(p)
}

func (d *loopProbe) Close() error {
	d.closes++
	if d.mode == "partial" {
		return errors.New("stop failed")
	}
	return nil
}

func testWorker(t *testing.T, mode string) *exec.Cmd {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	return exec.Command(exe, "-test.run=^TestJLinkWorkerProcess$", "--", "wirepeek-test-jlink", mode)
}

func testSession(t *testing.T, mode string, idle time.Duration) *Session {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel() // The startup context must not own the established session.
	s, err := Start(ctx, testWorker(t, mode), testConfig(), idle)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}

func TestSessionRoundTrip(t *testing.T) {
	s := testSession(t, "echo", 2*time.Second)
	payload := bytes.Repeat([]byte{0, 0xff, '\n', 'W'}, chunk/2+1)
	got := make([]byte, len(payload))
	done := make(chan error, 1)
	go func() {
		_, err := io.ReadFull(s, got)
		done <- err
	}()
	if n, err := s.Write(payload); err != nil || n != len(payload) {
		t.Fatalf("write = %d, %v", n, err)
	}
	if err := <-done; err != nil || !bytes.Equal(got, payload) {
		t.Fatalf("binary echo mismatch, err = %v", err)
	}
	if err := s.Close(); err != nil || !s.cmd.ProcessState.Success() {
		t.Fatalf("worker exit = %v, %v", s.cmd.ProcessState, err)
	}
}

func TestSessionPartialIO(t *testing.T) {
	s := testSession(t, "partial", 0)
	// The first full chunk succeeds. Return the exact acknowledged length
	// when the driver accepts only part of the final chunk.
	if n, err := s.Write(make([]byte, chunk+3)); n != chunk+2 || err == nil || !strings.Contains(err.Error(), io.ErrShortWrite.Error()) {
		t.Fatalf("short write = %d, %v", n, err)
	}
	var b [8]byte
	if n, err := s.Read(b[:]); n != 2 || string(b[:n]) != "rx" || err == nil || !strings.Contains(err.Error(), "target disconnected") {
		t.Fatalf("partial read = %d, %q, %v", n, b, err)
	}
	for range 2 {
		if err := s.Close(); err == nil || !strings.Contains(err.Error(), "stop failed") {
			t.Fatalf("lost close error: %v", err)
		}
	}
}

func TestSessionOpenFailure(t *testing.T) {
	cmd := testWorker(t, "busy")
	s, err := Start(t.Context(), cmd, testConfig(), 0)
	if err == nil || !strings.Contains(err.Error(), "probe busy") || s != nil || cmd.ProcessState == nil {
		t.Fatalf("open = %v, %v, process = %v", s, err, cmd.ProcessState)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	cmd = testWorker(t, "echo")
	if _, err = Start(ctx, cmd, testConfig(), 0); !errors.Is(err, context.Canceled) || cmd.Process != nil {
		t.Fatalf("canceled startup launched worker: %v", err)
	}
}

func TestSessionRetryConfirmation(t *testing.T) {
	cfg := testConfig()
	s, err := Start(t.Context(), testWorker(t, "legacy"), cfg, 0)
	if s != nil || !errors.Is(err, ErrRetryConfirmation) || !strings.Contains(err.Error(), "InhibitConnectRetries") || !strings.Contains(err.Error(), "JLinkARM.dll") {
		t.Fatalf("confirmation lost in worker: %v %v", s, err)
	}
	cfg.AllowConnectRetries = true
	s, err = Start(t.Context(), testWorker(t, "accepted"), cfg, 0)
	if err != nil {
		t.Fatal(err)
	}
	if err = s.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestSessionIdleTimeout(t *testing.T) {
	s := testSession(t, "echo", 20*time.Millisecond)
	b := []byte{0}
	if n, err := s.Read(b); n != 0 || !errors.Is(err, syscall.ETIMEDOUT) {
		t.Fatalf("idle read = %d, %v", n, err)
	}
	if _, err := s.Write([]byte{42}); err != nil {
		t.Fatal(err)
	}
	if n, err := s.Read(b); n != 1 || err != nil || b[0] != 42 {
		t.Fatalf("read after idle = %d, %v, %v", n, b, err)
	}
}

func TestSessionStalledWorker(t *testing.T) {
	s := testSession(t, "stall", 0)
	_, err := s.exchange('R', make([]byte, 1), 50*time.Millisecond)
	if !errors.Is(err, syscall.ETIMEDOUT) {
		t.Fatalf("stalled read = %v", err)
	}
	if _, err = s.Write([]byte{42}); !errors.Is(err, net.ErrClosed) {
		t.Fatalf("write after timeout = %v", err)
	}
	if err = s.Close(); err == nil || s.cmd.ProcessState == nil || s.cmd.ProcessState.Success() {
		t.Fatalf("stalled worker not terminated: %v, %v", err, s.cmd.ProcessState)
	}
}

type notifyRead struct {
	io.ReadCloser
	started chan struct{}
}

func (r *notifyRead) Read(p []byte) (int, error) {
	if r.started != nil {
		close(r.started)
		r.started = nil
	}
	return r.ReadCloser.Read(p)
}

func TestSessionConcurrentClose(t *testing.T) {
	s := testSession(t, "echo", 0)
	started := make(chan struct{})
	s.out = &notifyRead{s.out, started}
	read := make(chan error, 1)
	go func() {
		_, err := s.Read(make([]byte, 1))
		read <- err
	}()
	<-started // The first read request has already reached the pipe.
	closed := make(chan error, 4)
	for range cap(closed) {
		go func() { closed <- s.Close() }()
	}
	for range cap(closed) {
		if err := <-closed; err != nil {
			t.Fatal(err)
		}
	}
	if err := <-read; !errors.Is(err, net.ErrClosed) {
		t.Fatalf("blocked reader = %v", err)
	}
	if _, err := s.Write([]byte{1}); !errors.Is(err, net.ErrClosed) {
		t.Fatalf("write after close = %v", err)
	}
}

func TestWorkerInterruptedRequest(t *testing.T) {
	// A parent that disappears mid-write must release the probe without
	// forwarding the truncated payload.
	var in bytes.Buffer
	in.WriteByte('O')
	in.Write(binary.LittleEndian.AppendUint32(nil, 2))
	in.WriteString("{}")
	in.WriteByte('W')
	in.Write(binary.LittleEndian.AppendUint32(nil, 3))
	in.WriteString("x")
	d := new(loopProbe)
	err := serve(&in, io.Discard, func(Config) (driver, error) { return d, nil })
	if !errors.Is(err, io.ErrUnexpectedEOF) || d.closes != 1 || d.data.Len() != 0 {
		t.Fatalf("interrupted write: %v, %d closes, %d bytes", err, d.closes, d.data.Len())
	}
}
