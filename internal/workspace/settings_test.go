package workspace

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/Liccsu/wirepeek/internal/transport"
)

func TestRememberedRTTDevice(t *testing.T) {
	settings := Default()
	if settings.LastRTTDevice != "" {
		t.Fatal("defaulted to a particular target")
	}
	path := filepath.Join(t.TempDir(), "settings.json")
	settings.LastRTTDevice = "STM32F103C8"
	if err := Save(path, settings); err != nil {
		t.Fatal(err)
	}
	saved, err := Load(path)
	if err != nil || saved.LastRTTDevice != settings.LastRTTDevice {
		t.Fatalf("last chip: %q %v", saved.LastRTTDevice, err)
	}
	settings.LastRTTDevice = "abc123"
	if settings.Validate() == nil {
		t.Fatal("unknown target accepted")
	}
}

func TestWorkspaceRoundTripAndRejectedUpdates(t *testing.T) {
	path := filepath.Join(t.TempDir(), "app", "workspace.json")
	s, err := Load(path)
	if err != nil || !reflect.DeepEqual(s, Default()) {
		t.Fatal(s, err)
	}
	s.Profiles = []Profile{{
		Name: "温控板", Mode: "hex", Ending: "raw",
		Config: transport.Config{TimedCapture: true, Kind: "serial", Port: "COM8", Baud: 123456, Parity: "none", StopBits: "1", DataBits: 8, ReconnectMS: 1500},
	}}
	s.Highlights = []string{"device[2]", "/ADC[0-9]/"}
	s.UpdateMode = "auto"
	s.ConnectionWidth = 296
	s.InspectorWidth = 384
	s.Rules = s.Rules[:0]
	if err := Save(path, s); err != nil {
		t.Fatal(err)
	}
	got, err := Load(path)
	if err != nil || !reflect.DeepEqual(got, s) {
		t.Fatal(got, err)
	}
	if !reflect.DeepEqual(got.Patterns(), []string{"(?i)device\\[2\\]", "ADC[0-9]"}) {
		t.Fatal(got.Patterns())
	}
	original, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	for _, modify := range []func(*Settings){
		func(next *Settings) { next.Highlights = []string{"/[/"} },
		func(next *Settings) { next.Profiles = append(next.Profiles, next.Profiles[0]) },
		func(next *Settings) { next.FontSize = 999 },
		func(next *Settings) { next.Theme = "unknown" },
		func(next *Settings) { next.UpdateMode = "unknown" },
		func(next *Settings) { next.ConnectionWidth = 255 },
		func(next *Settings) { next.ConnectionWidth = 421 },
		func(next *Settings) { next.InspectorWidth = -1 },
		func(next *Settings) { next.InspectorWidth = 581 },
	} {
		next := s
		modify(&next)
		if err := Save(path, next); err == nil {
			t.Fatal("invalid settings saved")
		}
		b, err := os.ReadFile(path)
		if err != nil || !bytes.Equal(b, original) {
			t.Fatal("damaged last valid preferences", err)
		}
	}
	s.Theme = "light"
	if err := Save(path, s); err != nil {
		t.Fatal(err)
	}
	if got, err := Load(path); err != nil || got.Theme != "light" {
		t.Fatal(got, err)
	}
}

func TestLegacyDisplayPreferences(t *testing.T) {
	path := filepath.Join(t.TempDir(), "workspace.json")
	const saved = `{"theme":"dark","fontSize":16,"timestamps":true,"wrap":true,"profiles":[],"rules":[],"highlights":[]}`
	if err := os.WriteFile(path, []byte(saved), 0600); err != nil {
		t.Fatal(err)
	}
	got, err := Load(path)
	if err != nil || got.Theme != "dark" || got.FontSize != 16 || got.ConnectionWidth != 0 || got.InspectorWidth != 0 {
		t.Fatal(got, err)
	}
}

func TestInvalidFileIsNotOverwritten(t *testing.T) {
	path := filepath.Join(t.TempDir(), "workspace.json")
	for _, data := range []string{"{", `{"theme":"dark","fontSize":14}`, strings.Repeat(" ", maxFileBytes+1)} {
		if err := os.WriteFile(path, []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
		if _, err := Load(path); err == nil {
			t.Fatal("invalid file accepted")
		}
		if got, err := os.ReadFile(path); err != nil || string(got) != data {
			t.Fatal("configuration changed on read")
		}
	}
}

func TestRetiredRTTProfile(t *testing.T) {
	settings := Default()
	settings.LastRTTDevice = "STM32H743ZI"
	settings.Profiles = []Profile{{
		Name: "旧板", Mode: "hex", Ending: "raw",
		Config: transport.Config{Kind: "rtt", ReconnectMS: 100, RTT: transport.RTTConfig{
			Backend: "segger", Device: settings.LastRTTDevice, Probe: "jlink", Transport: "swd", SpeedKHz: 4000,
		}},
		Commands: []Command{{Data: "FF", Mode: "hex", Ending: "raw"}},
	}}
	path := filepath.Join(t.TempDir(), "settings.json")
	data, err := json.Marshal(settings)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
	loaded, err := Load(path)
	if err != nil || loaded.LastRTTDevice != "" || !reflect.DeepEqual(loaded.Profiles, settings.Profiles) {
		t.Fatalf("legacy profile lost: %+v, %v", loaded.Profiles, err)
	}
	if loaded.Profiles[0].Config.Validate() == nil {
		t.Fatal("retired backend is executable")
	}
	if err := Save(path, loaded); err != nil {
		t.Fatal(err)
	}
}
