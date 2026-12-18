package transport

import (
	"context"
	"errors"
	"net"
	"strings"
	"syscall"
	"testing"
)

func TestConfigRejectsMissingEndpoints(t *testing.T) {
	for _, c := range []Config{{Kind: "tcp-client", Address: "", ReconnectMS: 100}, {Kind: "tcp-client", Address: ":23", ReconnectMS: 100}, {Kind: "serial", Baud: 115200, ReconnectMS: 100}, {Kind: "tcp-client", Address: "localhost:0", ReconnectMS: 100}} {
		if c.Validate() == nil {
			t.Errorf("accepted %+v", c)
		}
	}
}
func TestErrorsKeepCodes(t *testing.T) {
	for _, tc := range []struct {
		err  error
		code string
	}{{syscall.ECONNRESET, "ECONNRESET"}, {syscall.EADDRINUSE, "EADDRINUSE"}, {syscall.ECONNREFUSED, "ECONNREFUSED"}, {syscall.ETIMEDOUT, "ETIMEDOUT"}} {
		err := &net.OpError{Op: "read", Net: "tcp", Err: tc.err}
		if !strings.Contains(Describe(err), tc.code) {
			t.Fatal(Describe(err))
		}
	}
}
func TestOccupiedListenAddress(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	_, err = Open(context.Background(), Config{Kind: "tcp-server", Address: l.Addr().String(), ReconnectMS: 100}, func(Status) {})
	if !strings.Contains(Describe(err), "EADDRINUSE") {
		t.Fatalf("bind: %v", err)
	}
}
func TestRTTArgsAndValidation(t *testing.T) {
	c := Config{Kind: "rtt", Address: "127.0.0.1:19021", ReconnectMS: 100, RTT: RTTConfig{Backend: RTTBackendOpenOCD, Executable: "openocd", Interface: "interface/jlink.cfg", Target: "target/stm32f4x.cfg", ProbeSerial: "123456", SearchAddress: "0x20000000", SearchSize: 65536, Channel: 2}}
	if err := c.Validate(); err != nil {
		t.Fatal(err)
	}
	args := strings.Join(RTTArgs(c), " ")
	if !strings.Contains(args, "rtt server start 19021 2") || !strings.Contains(args, "adapter serial 123456") || !strings.Contains(args, "rtt setup 0x20000000 65536") {
		t.Fatal(args)
	}
	c.RTT.SearchAddress = "0; shutdown"
	if c.Validate() == nil {
		t.Fatal("Tcl injection accepted")
	}
	c.RTT.SearchAddress = "0x20000000"
	c.RTT.ProbeSerial = "bad; shutdown"
	if c.Validate() == nil {
		t.Fatal("probe injection accepted")
	}
}

func TestBundledRTTArgsNeedNoConfigFiles(t *testing.T) {
	c := Config{Kind: "rtt", Address: "127.0.0.1:19021", ReconnectMS: 100, RTT: RTTConfig{Backend: RTTBackendJLink, Probe: "jlink", Transport: "swd", SpeedKHz: 4000, SearchAddress: "0x20000000", SearchSize: 65536, Channel: 0}}
	if err := c.Validate(); err != nil {
		t.Fatal(err)
	}
	args := strings.Join(RTTArgs(c), " ")
	for _, want := range []string{"adapter driver jlink", "transport select swd", "adapter speed 4000", "target create chip.cpu cortex_m", "chip.cpu rtt setup 0x20000000 65536", "chip.cpu rtt start", "rtt server start 19021 0"} {
		if !strings.Contains(args, want) {
			t.Fatalf("missing %q in %s", want, args)
		}
	}
	if strings.Contains(args, ".cfg") {
		t.Fatalf("bundled backend referenced a config file: %s", args)
	}
	for _, bad := range []RTTConfig{
		{Backend: RTTBackendJLink, Probe: "jlink", Transport: "swim", SpeedKHz: 4000, SearchAddress: "0x20000000", SearchSize: 65536},
		{Backend: RTTBackendJLink, Probe: "jlink", Transport: "swd", SpeedKHz: 0, SearchAddress: "0x20000000", SearchSize: 65536},
		{Backend: RTTBackendJLink, Probe: "ft232", Transport: "swd", SpeedKHz: 4000, SearchAddress: "0x20000000", SearchSize: 65536},
	} {
		bad := Config{Kind: "rtt", Address: "127.0.0.1:19021", ReconnectMS: 100, RTT: bad}
		if bad.Validate() == nil {
			t.Fatalf("accepted invalid bundled config %+v", bad.RTT)
		}
	}
}

func TestSocketBackendSkipsAdapterValidation(t *testing.T) {
	c := Config{Kind: "rtt", Address: "127.0.0.1:19021", ReconnectMS: 100, RTT: RTTConfig{Backend: RTTBackendSocket, Channel: 3}}
	if err := c.Validate(); err != nil {
		t.Fatal(err)
	}
	if got := c.Metadata()["backend"]; got != RTTBackendSocket {
		t.Fatalf("backend metadata %q", got)
	}
	if _, exists := c.Metadata()["channel"]; exists {
		t.Fatal("raw RTT endpoint cannot confirm channel number")
	}
}

func TestSerialSetupErrorPreservesCleanup(t *testing.T) {
	setup, closeErr := errors.New("configure"), errors.New("release")
	if got := serialSetupError(setup, nil); got != setup {
		t.Fatal(got)
	}
	got := serialSetupError(setup, closeErr)
	for _, want := range []error{setup, closeErr, ErrSerialCleanup} {
		if !errors.Is(got, want) {
			t.Fatal(got)
		}
	}
}
