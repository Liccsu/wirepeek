//go:build windows && amd64

package transport

import (
	"context"
	"strings"
	"testing"
	"time"
)

// With no probe attached the bundled backend must fail fast with the adapter
// message instead of burning the full startup timeout or hanging.
func TestBundledBackendReportsMissingProbe(t *testing.T) {
	t.Setenv("LOCALAPPDATA", t.TempDir())
	t.Setenv("WIREPEEK_OPENOCD", "")
	c := Config{Kind: "rtt", ReconnectMS: 100, RTT: RTTConfig{
		Backend: RTTBackendJLink, Probe: "jlink", ProbeSerial: "999999999", Transport: "swd", SpeedKHz: 4000,
		Device: "GD32F307ZG",
	}}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	start := time.Now()
	link, openErr := Open(ctx, c, func(Status) {})
	if link != nil {
		link.Close()
	}
	if openErr == nil {
		t.Skip("a J-Link probe is attached; missing-probe path not exercised")
	}
	if elapsed := time.Since(start); elapsed > 12*time.Second {
		t.Fatalf("missing probe took %v: %v", elapsed, openErr)
	}
	if !strings.Contains(openErr.Error(), "J-Link") && !strings.Contains(openErr.Error(), "adapter") {
		t.Fatalf("unhelpful error: %v", openErr)
	}
}
