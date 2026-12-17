package transport

import (
	"context"
	"fmt"
	"io"
	"net"
	"os"
	"regexp"
	"strings"
	"testing"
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
		fmt.Fprintln(os.Stderr, "Error: target reset; probe disconnected")
		c.Close()
		l.Close()
		os.Exit(7)
	}
	os.Exit(m.Run())
}
func TestManagedRTTProcess(t *testing.T) {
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
	link, err := Open(ctx, c, func(s Status) {
		select {
		case status <- s:
		default:
		}
	})
	if err != nil {
		t.Fatal(err)
	}
	defer link.Close()
	buf := make([]byte, 64)
	n, err := link.Read(buf)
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
	if _, err = link.Write([]byte{'x'}); err != nil {
		t.Fatal(err)
	}
	_, err = link.Read(buf)
	if err == nil || !strings.Contains(err.Error(), "exit status 7") {
		t.Fatalf("probe exit not surfaced: %v", err)
	}
}
