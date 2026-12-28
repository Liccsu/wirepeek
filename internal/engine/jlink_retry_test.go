package engine

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/Liccsu/wirepeek/internal/transport"
)

func TestJLinkRetryConfirmation(t *testing.T) {
	cfg := transport.Config{Kind: "rtt", Reconnect: true, ReconnectMS: 100, RTT: transport.RTTConfig{
		Backend: transport.RTTBackendNative, Probe: "jlink", Device: "STM32F103C8", Transport: "swd", SpeedKHz: 4000,
	}}
	var calls atomic.Int32
	port, peer := net.Pipe()
	defer peer.Close()
	defer port.Close()
	e := NewWithOpen(func(_ context.Context, c transport.Config, _ func(transport.Status)) (transport.Link, error) {
		i := calls.Add(1)
		if c.RTT.AllowConnectRetries != (i == 2) {
			t.Errorf("open %d: unexpected consent %v", i, c.RTT.AllowConnectRetries)
		}
		if i == 2 {
			return port, nil
		}
		return nil, errors.Join(transport.ErrJLinkRetryConfirmation, errors.New("InhibitConnectRetries"))
	})
	defer e.Close()

	warning := func() transport.Status {
		waitFor(t, "stopped without reconnect", func() bool { return e.Poll(0).Status.State == "DISCONNECTED" })
		s := e.Poll(0).Status
		if s.RetryAt != 0 || !strings.Contains(s.Error, "InhibitConnectRetries") {
			t.Fatalf("unsafe retry %+v", s)
		}
		return s
	}
	if err := e.OpenDesktop(cfg); err != nil {
		t.Fatal(err)
	}
	s := warning()
	other := cfg
	other.RTT.Device = "GD32F307ZG"
	if !s.JLinkRetryConfirmation || e.ConfirmJLinkRetry(other, s.At) == nil || e.ConfirmJLinkRetry(cfg, "stale") == nil || calls.Load() != 1 {
		t.Fatalf("stale consent or changed target accepted: %+v", s)
	}
	if err := e.ConfirmJLinkRetry(cfg, s.At); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "connected", func() bool { return e.Poll(0).Status.State == "CONNECTED" })
	if saved, ok := e.Configuration(); !ok || saved != cfg {
		t.Fatalf("configuration changed: %+v", saved)
	}
	if err := peer.Close(); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "protected reconnect", func() bool { return calls.Load() >= 3 })
	second := warning()
	if !second.JLinkRetryConfirmation || second.At == s.At || e.ConfirmJLinkRetry(cfg, s.At) == nil || calls.Load() != 3 {
		t.Fatalf("reused consent: %+v", second)
	}

	cfg.RTT.AllowConnectRetries = true
	data, err := json.Marshal(cfg)
	if err != nil || strings.Contains(strings.ToLower(string(data)), "allowconnectretries") {
		t.Fatalf("serialized consent: %s %v", data, err)
	}
	if err := e.Connect(cfg); err != nil {
		t.Fatal(err)
	}
	cfg.RTT.AllowConnectRetries = false
	remote := warning()
	if remote.JLinkRetryConfirmation || e.ConfirmJLinkRetry(cfg, remote.At) == nil || calls.Load() != 4 {
		t.Fatalf("remote consent accepted: %+v", remote)
	}
}

func TestRememberJLinkRetry(t *testing.T) {
	cfg := transport.Config{Kind: "rtt", Reconnect: true, ReconnectMS: 100, RTT: transport.RTTConfig{
		Backend: transport.RTTBackendNative, Probe: "jlink", Device: "STM32F103C8", Transport: "swd", SpeedKHz: 4000,
	}}
	const library = "test-library-identity"
	calls := make(chan transport.Config, 16)
	port, peer := net.Pipe()
	defer port.Close()
	defer peer.Close()
	var attempts atomic.Int32
	e := NewWithOpen(func(_ context.Context, c transport.Config, _ func(transport.Status)) (transport.Link, error) {
		calls <- c
		switch attempts.Add(1) {
		case 2:
			return port, nil
		case 4:
			return nil, &transport.JLinkRetryWarning{Err: transport.ErrJLinkRetryConfirmation, Library: "replacement"}
		}
		return nil, &transport.JLinkRetryWarning{Err: transport.ErrJLinkRetryConfirmation, Library: library}
	})
	defer e.Close()
	check := func(want bool) {
		t.Helper()
		waitFor(t, "J-Link open", func() bool { return len(calls) > 0 })
		got := <-calls
		if got.RTT.AllowConnectRetries != want || want && got.RTT.JLinkRetryLibrary != library || !want && got.RTT.JLinkRetryLibrary != "" {
			t.Fatalf("unexpected consent: %+v", got)
		}
		data, err := json.Marshal(got)
		if err != nil || strings.Contains(string(data), library) {
			t.Fatalf("leaked retry identity: %s %v", data, err)
		}
	}
	warning := func(remembered, manual, confirm bool) transport.Status {
		t.Helper()
		waitFor(t, "J-Link warning", func() bool { return e.Poll(0).Status.State == "DISCONNECTED" && e.Poll(0).Status.RetryAt == 0 })
		s := e.Poll(0).Status
		if e.DesktopJLinkRetry(&s) != remembered || s.JLinkRetryManual != manual || s.JLinkRetryConfirmation != confirm {
			t.Fatalf("unexpected desktop state: %+v", s)
		}
		if data, err := json.Marshal(s); err != nil || strings.Contains(string(data), library) {
			t.Fatalf("identity on desktop bridge: %s %v", data, err)
		}
		return s
	}
	if err := e.OpenDesktop(cfg); err != nil {
		t.Fatal(err)
	}
	check(false)
	s := warning(false, false, true)
	changed := cfg
	changed.RTT.ProbeSerial = "12345"
	if e.RememberJLinkRetry(cfg, "old") == nil || e.RememberJLinkRetry(changed, s.At) == nil {
		t.Fatal("accepted stale warning")
	}
	if err := e.RememberJLinkRetry(cfg, s.At); err != nil {
		t.Fatal(err)
	}
	check(true)
	waitFor(t, "remembered open", func() bool { return e.Poll(0).Status.State == "CONNECTED" })
	if current, ok := e.Configuration(); !ok || current != cfg {
		t.Fatalf("stored consent in configuration: %+v", current)
	}
	if e.RememberJLinkRetry(cfg, s.At) == nil {
		t.Fatal("reused stale warning")
	}
	peer.Close()
	check(false) // Auto reconnect may never use the remembered exception.
	warning(true, true, false)
	if err := e.OpenDesktop(cfg); err != nil {
		t.Fatal(err)
	}
	check(true)
	warning(true, false, true) // A different DLL requires new consent.
	if err := e.OpenDesktop(changed); err != nil {
		t.Fatal(err)
	}
	check(false)
	warning(true, false, true)
	changed = cfg
	changed.RTT.Device = "GD32F307ZG"
	if err := e.OpenDesktop(changed); err != nil {
		t.Fatal(err)
	}
	check(false)
	warning(true, false, true)
	if err := e.Connect(cfg); err != nil {
		t.Fatal(err)
	}
	check(false)
	remote := warning(true, false, false)
	if e.RememberJLinkRetry(cfg, remote.At) == nil {
		t.Fatal("accepted non-desktop warning")
	}
	e.ForgetJLinkRetry()
	if err := e.OpenDesktop(cfg); err != nil {
		t.Fatal(err)
	}
	check(false)
	warning(false, false, true)
}
