//go:build windows && amd64

package transport

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// The embedded backend must land complete on disk: openocd.exe alone crashes
// because the xPack build links libusb/libftdi at load time.
func TestBundledOpenOCDExtractsComplete(t *testing.T) {
	cache := t.TempDir()
	t.Setenv("LOCALAPPDATA", cache)
	path, err := bundledOpenOCD()
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"openocd.exe", "libusb-1.0.dll", "libftdi1.dll"} {
		info, err := os.Stat(filepath.Join(filepath.Dir(path), name))
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if info.Size() == 0 {
			t.Fatalf("%s is empty", name)
		}
	}
	// A second call must reuse the extracted copy instead of rewriting it.
	if again, err := bundledOpenOCD(); err != nil || again != path {
		t.Fatalf("cache reuse: %s -> %s: %v", path, again, err)
	}
	if err := os.WriteFile(path, []byte("truncated"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := bundledOpenOCD(); err != nil {
		t.Fatal(err)
	}
	want, err := openocdBundle.ReadFile(openocdBundleRoot + "/openocd.exe")
	if err != nil {
		t.Fatal(err)
	}
	if got, err := os.ReadFile(path); err != nil || !bytes.Equal(got, want) {
		t.Fatalf("cache repair: %v", err)
	}
}

// Parse each generated target definition, stopping before USB initialization.
func TestBundledOpenOCDLoads(t *testing.T) {
	cache := t.TempDir()
	t.Setenv("LOCALAPPDATA", cache)
	path, err := bundledOpenOCD()
	if err != nil {
		t.Fatal(err)
	}
	for probe := range probeDrivers {
		for _, bus := range []string{"swd", "jtag"} {
			t.Run(probe+"-"+bus, func(t *testing.T) {
				cfg := Config{Kind: "rtt", Address: "127.0.0.1:19021", ReconnectMS: 100,
					RTT: RTTConfig{Backend: RTTBackendJLink, Probe: probe, Transport: bus,
						SpeedKHz: 4000, SearchAddress: "0x20000000", SearchSize: 65536}}
				if err := cfg.Validate(); err != nil {
					t.Fatal(err)
				}
				args := RTTArgs(cfg)
				if args[len(args)-3] != "init" {
					t.Fatal("expected init immediately before RTT setup")
				}
				args = append(args[:len(args)-4], "-c", "target names", "-c", "shutdown")
				ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
				defer cancel()
				out, err := exec.CommandContext(ctx, path, args...).CombinedOutput()
				if err != nil || !strings.Contains(string(out), "chip.cpu") || strings.Contains(string(out), "Error:") {
					t.Fatalf("target definition: %v\n%s", err, out)
				}
			})
		}
	}
}

func TestFindOpenOCDRejectsMissingExplicitPath(t *testing.T) {
	_, err := findOpenOCD(filepath.Join(t.TempDir(), "absent", "openocd.exe"))
	if err == nil {
		t.Fatal("missing explicit OpenOCD path accepted")
	}
}
