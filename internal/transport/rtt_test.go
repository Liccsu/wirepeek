package transport

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"regexp"
	"runtime"
	"strings"
	"syscall"
	"testing"
	"testing/synctest"
	"time"
)

func TestSplitProbeDiagnostics(t *testing.T) {
	var messages []string
	resets := 0
	d := diagnosticWriter{report: func(s Status) {
		messages = append(messages, s.Target)
		if s.TargetReset {
			resets++
		}
	}}
	for _, chunk := range []string{"Info: Target hal", "ted\r\n", "Info: 123\n", "Target reset\nTarget running\n"} {
		if _, err := io.WriteString(&d, chunk); err != nil {
			t.Fatal(err)
		}
	}
	if got := strings.Join(messages, "|"); got != "Info: Target halted|Target running" {
		t.Fatal(got)
	}
	if _, err := io.WriteString(&d, strings.Repeat("x", 1<<16)+"\nError: probe lost"); err != nil {
		t.Fatal(err)
	}
	if len(d.text()) != 8192 || messages[len(messages)-1] != "Error: probe lost" {
		t.Fatalf("tail=%d, last=%q", len(d.text()), messages[len(messages)-1])
	}
	for _, b := range []string{"\nreset_config none\n", "Target was re", "set", "\n"} {
		if _, err := io.WriteString(&d, b); err != nil {
			t.Fatal(err)
		}
	}
	if resets != 2 {
		t.Fatal("reset miscount", resets)
	}
}

// The test executable acts as an OpenOCD process, including its raw socket and
// diagnostic stream. This verifies lifecycle handling without a physical probe.
func TestMain(m *testing.M) {
	if mode := os.Getenv("WIREPEEK_COMMANDER_HELPER"); mode != "" {
		os.Exit(runFakeCommander(mode))
	}
	if os.Getenv("WIREPEEK_RTT_HELPER") == "1" {
		match := regexp.MustCompile(`rtt server start ([0-9]+) ([0-9]+)`).FindStringSubmatch(strings.Join(os.Args, " "))
		if len(match) != 3 {
			fmt.Fprintln(os.Stderr, "missing RTT server command")
			os.Exit(2)
		}
		l, err := net.Listen("tcp", "127.0.0.1:"+match[1])
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(3)
		}
		fmt.Fprintln(os.Stderr, "RTT control block found; Target halted; reset detected")
		c, err := l.Accept()
		if err != nil {
			os.Exit(4)
		}
		if _, err = io.WriteString(c, "RTT channel "+match[2]+"\n"); err != nil {
			os.Exit(5)
		}
		var command [1]byte
		if _, err = c.Read(command[:]); err != nil {
			os.Exit(6)
		}
		if command[0] == 'm' {
			// Stay alive until killed, even if the client closes its socket.
			l.Accept()
			runtime.KeepAlive(c)
			os.Exit(8)
		}
		if command[0] == 'w' {
			// Wait for the client's half-close before exiting.
			if _, err = c.Read(command[:]); err != io.EOF {
				os.Exit(9)
			}
		}
		if command[0] == 'k' {
			// End just the TCP stream. The backend must be stopped by Close.
			c.Close()
			l.Accept()
			os.Exit(8)
		}
		fmt.Fprintln(os.Stderr, "Error: target reset; probe disconnected")
		if command[0] == 'n' {
			// Leave the socket to the OS so EOF follows the start of process exit.
			os.Exit(7)
		}
		c.Close()
		l.Close()
		os.Exit(7)
	}
	os.Exit(m.Run())
}
func TestRTTQuickConnect(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("WIREPEEK_OPENOCD", exe)
	t.Setenv("WIREPEEK_RTT_HELPER", "1")
	cfg := Config{Kind: "rtt", ReconnectMS: 1500, RTT: RTTConfig{
		Backend: RTTBackendJLink, Probe: "jlink", Transport: "swd", SpeedKHz: 4000, Device: "GD32F307ZG",
	}}
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	// Two independent launches must coexist without an assigned listener.
	for range 2 {
		link, err := Open(ctx, cfg, func(Status) {})
		if err != nil {
			t.Fatal(err)
		}
		defer link.Close()
		socket := link.(*rttLink).Link.(*tcpLink)
		remote := socket.RemoteAddr().(*net.TCPAddr)
		if !remote.IP.IsLoopback() || remote.Port == 0 {
			t.Fatal(remote)
		}
		if err := socket.SetDeadline(time.Now().Add(5 * time.Second)); err != nil {
			t.Fatal(err)
		}
		const greeting = "RTT channel 0\n"
		got := make([]byte, len(greeting))
		if _, err := io.ReadFull(link, got); err != nil || string(got) != greeting {
			t.Fatalf("read %q: %v", got, err)
		}
		if _, err := io.WriteString(link, "m"); err != nil {
			t.Fatal(err)
		}
	}
	if cfg.Address != "" || cfg.RTT.SearchAddress != "" {
		t.Fatal("runtime addresses leaked into profile")
	}
}

func TestManagedRTTProcess(t *testing.T) {
	for _, mode := range []string{"exited", "draining", "live", "natural", "write-exited", "write-draining", "write-live", "manual"} {
		t.Run(mode, func(t *testing.T) { testManagedRTT(t, mode) })
	}
}

func testManagedRTT(t *testing.T, mode string) {
	drain := mode == "draining" || mode == "write-draining"
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	address := l.Addr().String()
	if err = l.Close(); err != nil {
		t.Fatal(err)
	}
	t.Setenv("WIREPEEK_RTT_HELPER", "1")
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	status := make(chan Status, 16)
	c := Config{Kind: "rtt", Address: address, ReconnectMS: 100, RTT: RTTConfig{Backend: RTTBackendOpenOCD, Executable: exe, Interface: "interface/jlink.cfg", Target: "target/stm32f4x.cfg", SearchAddress: "0x20000000", SearchSize: 65536, Channel: 2}}
	entered, release := make(chan struct{}, 1), make(chan struct{})
	link, err := Open(ctx, c, func(s Status) {
		if drain && strings.Contains(s.Target, "probe disconnected") {
			select {
			case entered <- struct{}{}:
			default:
			}
			// Hold cmd.Wait in its diagnostic copy until Close starts.
			select {
			case <-release:
			case <-ctx.Done():
			}
		}

		select {
		case status <- s:
		default:
		}
	})
	if err != nil {
		t.Fatal(err)
	}
	defer link.Close()
	r := link.(*rttLink)
	wait := func() {
		select {
		case <-r.process.done:
		case <-ctx.Done():
			t.Fatal("OpenOCD helper did not exit")
		}
	}
	if drain {
		stop := r.cancel
		r.cancel = func() {
			defer stop()
			close(release)
			// Model cancellation losing to an already exited process.
			wait()
		}
	}
	buf := make([]byte, len("RTT channel 2\n"))
	n, err := io.ReadFull(link, buf)
	if err != nil || string(buf[:n]) != "RTT channel 2\n" {
		t.Fatalf("RTT read %s %v", buf[:n], err)
	}
	select {
	case s := <-status:
		if !strings.Contains(s.Target, "Target halted") {
			t.Fatal(s)
		}
	case <-ctx.Done():
		t.Fatal("diagnostics missing")
	}
	if mode == "manual" {
		if _, err := link.Write([]byte("m")); err != nil {
			t.Fatal(err)
		}
		if err := link.Close(); err != nil || !r.process.stopped() {
			t.Fatalf("manual close: %v process=%v", err, r.process.err)
		}
		return
	}
	command := byte('x')
	if mode == "write-live" {
		command = 'm'
	} else if strings.HasPrefix(mode, "write-") {
		command = 'w'
	}
	if mode == "natural" {
		command = 'n'
	}
	if mode == "live" {
		command = 'k'
	}
	if _, err = link.Write([]byte{command}); err != nil {
		t.Fatal(err)
	}
	if mode == "exited" {
		wait()
	}
	if strings.HasPrefix(mode, "write-") {
		// Fail a real TCP write without depending on when the peer sends RST.
		if err := r.Link.(*tcpLink).Conn.(*net.TCPConn).CloseWrite(); err != nil {
			t.Fatal(err)
		}
		if mode == "write-exited" {
			wait()
		}
		if _, err := link.Write([]byte("x")); err == nil {
			t.Fatal("write to a shut down socket succeeded")
		}
		if mode == "write-draining" {
			select {
			case <-entered:
			case <-ctx.Done():
				t.Fatal("diagnostics did not reach the reader")
			}
		}
		closeErr := r.CloseAfterWriteFailure()
		if mode == "write-live" {
			if !r.process.stopped() || closeErr == nil || strings.Count(closeErr.Error(), "Target halted") != 1 ||
				strings.Contains(closeErr.Error(), "OpenOCD exited") || link.Close() != closeErr {
				t.Fatalf("live backend: close=%v process=%v", closeErr, r.process.err)
			}
			return
		}
		_, readErr := link.Read(buf)
		if !errors.Is(readErr, net.ErrClosed) {
			t.Fatalf("local close: %v", readErr)
		}
		checkRTTExit(t, errors.Join(readErr, closeErr))
		return
	}
	_, err = link.Read(buf)
	if !managedRTTReadEnd(mode, runtime.GOOS, err) {
		t.Fatalf("unexpected socket error: %v", err)
	}
	var exit *exec.ExitError
	if mode == "live" {
		if errors.As(err, &exit) {
			t.Fatalf("unexpected backend exit: %v", err)
		}
		if err := link.Close(); err != nil || !r.process.stopped() {
			t.Fatalf("expected intentional termination: close=%v process=%v", err, r.process.err)
		}
		return
	}
	if drain || mode == "natural" {
		if drain && errors.As(err, &exit) {
			t.Fatalf("premature exit: %v", err)
		}
		err = errors.Join(err, link.Close())
	}
	checkRTTExit(t, err)
}

func TestRTTShutdownRace(t *testing.T) {
	for _, tt := range []struct {
		cancelled bool
		err       error
		stopped   bool
	}{
		{true, context.Canceled, true},
		{false, context.Canceled, false},
		{true, context.DeadlineExceeded, false},
		{true, errors.Join(context.Canceled, errors.New("backend failed")), false},
	} {
		p := &backendProcess{commander: true, killSent: tt.cancelled, err: tt.err}
		if got := p.failure(); (got == nil) != tt.stopped {
			t.Errorf("cancelled=%t err=%v: got %v", tt.cancelled, tt.err, got)
		}
	}
}

func checkRTTExit(t *testing.T, err error) {
	t.Helper()
	var exit *exec.ExitError
	if !errors.As(err, &exit) || exit.ExitCode() != 7 || strings.Count(err.Error(), "exit status 7") != 1 ||
		!strings.Contains(err.Error(), "Error: target reset; probe disconnected") {
		t.Fatalf("probe exit not surfaced: %v", err)
	}
	if strings.Count(err.Error(), "probe disconnected") != 1 {
		t.Fatalf("replayed diagnostic: %v", err)
	}
	if (&backendProcess{killSent: true, err: exit}).stopped() {
		t.Fatal("Kill raced exit 7")
	}
}

func managedRTTReadEnd(mode, goos string, err error) bool {
	// On Windows, process teardown may reset the socket left open by
	// natural. All helpers that explicitly close the socket must send FIN.
	const wsaConnReset = syscall.Errno(10054)
	var op *net.OpError
	return errors.Is(err, io.EOF) || (goos == "windows" && mode == "natural" &&
		errors.As(err, &op) && op.Op == "read" && errors.Is(op.Err, wsaConnReset))
}

func TestManagedRTTReadEnd(t *testing.T) {
	reset := fmt.Errorf("RTT: %w", &net.OpError{Op: "read", Net: "tcp", Err: os.NewSyscallError("wsarecv", syscall.Errno(10054))})
	for _, osName := range []string{"windows", "linux", "darwin"} {
		for _, mode := range []string{"exited", "draining", "live", "natural"} {
			if !managedRTTReadEnd(mode, osName, fmt.Errorf("RTT: %w", io.EOF)) {
				t.Errorf("%s/%s rejected EOF", osName, mode)
			}
			if got := managedRTTReadEnd(mode, osName, reset); got != (osName == "windows" && mode == "natural") {
				t.Errorf("%s/%s accepted reset = %v", osName, mode, got)
			}
			for _, err := range []error{
				nil, net.ErrClosed, syscall.Errno(10054), errors.New(reset.Error()),
				&net.OpError{Op: "read", Net: "tcp", Err: syscall.Errno(10053)},
				&net.OpError{Op: "write", Net: "tcp", Err: syscall.Errno(10054)},
			} {
				if managedRTTReadEnd(mode, osName, err) {
					t.Errorf("%s/%s accepted %v", osName, mode, err)
				}
			}
		}
	}
}

func TestRTTExitWindow(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c, peer := net.Pipe()
		defer c.Close()
		p := &backendProcess{done: make(chan struct{})}
		r := &rttLink{Link: c, process: p, diag: &diagnosticWriter{}}
		start := time.Now()
		go func() { peer.Write([]byte{'x'}); peer.Close() }()
		var b [1]byte
		if n, err := r.Read(b[:]); err != nil || n != 1 || b[0] != 'x' || time.Since(start) != 0 {
			t.Fatalf("data read: %d %q %v at %v", n, b, err, time.Since(start))
		}
		failure := errors.New("backend failure")
		time.AfterFunc(50*time.Millisecond, func() { p.err = failure; close(p.done) })
		if _, err := r.Read(b[:]); !errors.Is(err, io.EOF) || !errors.Is(err, failure) || time.Since(start) != 50*time.Millisecond {
			t.Fatalf("exit inside window: %v at %v", err, time.Since(start))
		}
	})
}

func TestRTTLateDiagnostic(t *testing.T) {
	for _, tc := range []struct{ name, early, late, want string }{
		{"append", "early\n", "Error: late diagnostic\n", "Error: late diagnostic\n"},
		{"rollover", strings.Repeat("e", 8192), "Error: new\n", "Error: new\n"},
		{"repeated", strings.Repeat("e", 8192), "e", "e"},
		{"bounded", "early\n", strings.Repeat("e", 10000), strings.Repeat("e", 8192)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				c, peer := net.Pipe()
				peer.Close()
				failure := errors.New("late backend failure")
				p := &backendProcess{done: make(chan struct{})}
				diag := &diagnosticWriter{tail: tc.early, report: func(Status) {}}
				r := &rttLink{Link: c, process: p, diag: diag, cancel: func() {
					io.WriteString(diag, tc.late)
					p.err = failure
					close(p.done)
				}}
				start := time.Now()
				_, err := r.Read(make([]byte, 1))
				if time.Since(start) != 100*time.Millisecond || !errors.Is(err, io.EOF) || errors.Is(err, failure) || !strings.Contains(err.Error(), tc.early) {
					t.Fatalf("EOF before exit: %v at %v", err, time.Since(start))
				}
				for range 2 {
					if err := r.Close(); !errors.Is(err, failure) || err.Error() != "OpenOCD exited: late backend failure\nRTT late diagnostics: "+tc.want {
						t.Fatalf("missing final evidence: %v", err)
					}
				}
			})
		})
	}
}

// Hold the EOF already observed by the socket until the sender finishes Close.
type heldEOF struct {
	Link
	ready, release chan struct{}
}

func (c *heldEOF) Read(b []byte) (int, error) {
	n, err := c.Link.Read(b)
	close(c.ready)
	<-c.release
	return n, err
}

func TestRTTConcurrentClose(t *testing.T) {
	for _, early := range []bool{true, false} {
		t.Run(fmt.Sprintf("early=%v", early), func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) { testRTTConcurrentClose(t, early) })
		})
	}
}

func testRTTConcurrentClose(t *testing.T, early bool) {
	c, peer := net.Pipe()
	peer.Close()
	socket := &heldEOF{c, make(chan struct{}), make(chan struct{})}
	exit := errors.New("exit status 7")
	p := &backendProcess{done: make(chan struct{}), err: exit}
	if early {
		close(p.done)
	}
	r := &rttLink{Link: socket, process: p, diag: &diagnosticWriter{tail: "probe disconnected"}, cancel: func() {
		if !early {
			close(p.done)
		}
	}}
	read := make(chan error, 1)
	go func() { _, err := r.Read(make([]byte, 1)); read <- err }()
	<-socket.ready
	if _, err := r.Write([]byte("x")); err == nil {
		t.Error("expected write failure")
	}
	closeErr := r.Close()
	close(socket.release)
	err := errors.Join(<-read, closeErr)
	if !errors.Is(err, io.EOF) || !errors.Is(err, exit) || strings.Count(err.Error(), exit.Error()) != 1 ||
		strings.Count(err.Error(), "probe disconnected") != 1 {
		t.Fatalf("read and close: %v", err)
	}
}
