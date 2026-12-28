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

func TestRTTControlBlockModes(t *testing.T) {
	c := Config{Kind: "rtt", ReconnectMS: 100, RTT: RTTConfig{
		Backend: RTTBackendJLink, Probe: "jlink", Transport: "swd", SpeedKHz: 4000, Device: "GD32F307ZG",
	}}
	meta := c.Metadata()
	if meta["endpoint"] != "J-Link · SWD · GD32F307ZG" || meta["search_address"] != "0x20000000" || meta["search_size"] != "98304" {
		t.Fatal(meta)
	}
	for _, addr := range []string{" ", "0.0.0.0:19021", "localhost:19021", "127.0.0.1:0"} {
		c.Address = addr
		if c.Validate() == nil {
			t.Errorf("accepted explicit listener %q", addr)
		}
	}
	c.Address = "127.0.0.1:19123"
	for _, tt := range []struct {
		device, addr string
		exact        bool
		size         int
		want         string
	}{
		{"GD32F307ZG", "", false, 0, "0x20000000 98304"},
		{"STM32F103C8", "", false, 0, "0x20000000 20480"},
		{"", "0x20015400", true, 0, "0x20015400 10"},
		{"", "0x20001000", false, 1024, "0x20001000 1024"},
		{"unknown", "", false, 0, ""},
		{"GD32F307ZG", "", true, 0, ""},
		{"GD32F307ZG", "0x20000000", false, 0, ""},
		{"GD32F307ZG", "", false, 65536, ""},
		{"", "0x20001000", true, 16, ""},
		{"", "0xfffffffe", true, 0, ""},
		{"", "", true, 0, ""},
		{"", "", false, 0, ""},
	} {
		c.RTT.Device, c.RTT.SearchAddress, c.RTT.ExactAddress, c.RTT.SearchSize = tt.device, tt.addr, tt.exact, tt.size
		err := c.Validate()
		if tt.want == "" {
			if err == nil {
				t.Errorf("accepted invalid mode %+v", tt)
			}
			continue
		}
		want := "chip.cpu rtt setup " + tt.want + " {SEGGER RTT}; chip.cpu rtt start; chip.cpu rtt channels; rtt server start 19123 0"
		if args := RTTArgs(c); err != nil || args[len(args)-1] != want {
			t.Errorf("%+v: %v %q", tt, err, args)
		}
	}
	c.Address = ""
	c.RTT = RTTConfig{Backend: RTTBackendOpenOCD, Executable: "openocd", Interface: "probe.cfg", Target: "target.cfg", Device: "GD32F307ZG"}
	if err := c.Validate(); err != nil {
		t.Fatal(err)
	}
	c.RTT = RTTConfig{Backend: RTTBackendSocket}
	if c.Validate() == nil {
		t.Fatal("socket RTT accepted a missing endpoint")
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
