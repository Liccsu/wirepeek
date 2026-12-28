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
