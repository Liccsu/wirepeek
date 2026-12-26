package transport

import (
	"strings"
	"testing"
)

func nativeRTTConfigForTest() Config {
	return Config{Kind: "rtt", ReconnectMS: 1500, RTT: RTTConfig{
		Backend: RTTBackendNative, Probe: "jlink", Device: "STM32F103C8",
		Transport: "swd", SpeedKHz: 4000,
	}}
}

func TestNativeRTTDetection(t *testing.T) {
	for _, tc := range []struct {
		name, address string
		size          int
		exact         bool
	}{
		{"auto", "", 0, false},
		{"exact", "0x20001100", 0, true},
		{"range", "0x20001000", 4096, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := nativeRTTConfigForTest()
			c.RTT.SearchAddress, c.RTT.SearchSize, c.RTT.ExactAddress = tc.address, tc.size, tc.exact
			if err := c.Validate(); err != nil {
				t.Fatal(err)
			}
			address, size, err := c.RTT.searchRange()
			if err != nil || address != tc.address || (!tc.exact && size != tc.size) {
				t.Fatalf("unexpected range %q, %d, %v", address, size, err)
			}
			m := c.Metadata()
			if m["backend"] != "native" || m["device"] != "STM32F103C8" || m["probe"] != "jlink" ||
				!strings.Contains(m["endpoint"], "J-Link") || !strings.Contains(m["endpoint"], c.RTT.Device) ||
				m["search_address"] != tc.address || (m["exact_address"] == "true") != tc.exact {
				t.Fatalf("incorrect native metadata: %v", m)
			}
			if tc.address == "" {
				// The DLL's device database owns automatic discovery. A hard-coded
				// Cortex-M base address would override its memory map.
				for _, key := range []string{"search_address", "search_size", "exact_address"} {
					if _, ok := m[key]; ok {
						t.Fatalf("unexpected %s in automatic mode: %v", key, m)
					}
				}
			} else if !tc.exact && m["search_size"] != "4096" {
				t.Fatalf("lost manual range: %v", m)
			}
			for _, invalid := range []string{"", "abc123", "STM32F103C8\n"} {
				c.RTT.Device = invalid
				if c.Validate() == nil {
					t.Errorf("accepted target %q", invalid)
				}
			}
			c.RTT.Device = "STM32F103C8"
			c.RTT.Backend = RTTBackendJLink
			if (c.Validate() == nil) != (tc.address == "") {
				t.Error("native mode changed the OpenOCD preset and manual mode exclusivity")
			}
		})
	}
}

func TestNativeRTTValidation(t *testing.T) {
	c := nativeRTTConfigForTest()
	for _, speed := range []int{100, 50000} {
		c.RTT.Transport, c.RTT.SpeedKHz = "jtag", speed
		c.RTT.Channel, c.RTT.ProbeSerial = 255, "4294967295"
		if err := c.Validate(); err != nil {
			t.Fatalf("speed %d: %v", speed, err)
		}
		m := c.Metadata()
		if m["debug_interface"] != "jtag" || m["channel"] != "255" || m["probe_serial"] != "4294967295" {
			t.Fatalf("lost probe selection: %v", m)
		}
	}
	for _, sn := range []string{"0", "4294967296", "00000000001", "-1", "+1", "0x10", "abc", "1.0", "12\n"} {
		c.RTT.ProbeSerial = sn
		if c.Validate() == nil {
			t.Errorf("accepted serial %q", sn)
		}
	}
	for name, change := range map[string]func(*RTTConfig){
		"retired backend": func(r *RTTConfig) { r.Backend = "segger" },
		"wrong probe":     func(r *RTTConfig) { r.Probe = "stlink" },
		"missing probe":   func(r *RTTConfig) { r.Probe = "" },
		"invalid bus":     func(r *RTTConfig) { r.Transport = "spi" },
		"executable":      func(r *RTTConfig) { r.Executable = "other.exe" },
		"interface":       func(r *RTTConfig) { r.Interface = "probe.cfg" },
		"target":          func(r *RTTConfig) { r.Target = "target.cfg" },
		"too slow":        func(r *RTTConfig) { r.SpeedKHz = 99 },
		"too fast":        func(r *RTTConfig) { r.SpeedKHz = 50001 },
		"low channel":     func(r *RTTConfig) { r.Channel = -1 },
		"high channel":    func(r *RTTConfig) { r.Channel = 256 },
		"missing address": func(r *RTTConfig) { r.ExactAddress = true },
		"exact with size": func(r *RTTConfig) { r.ExactAddress, r.SearchAddress, r.SearchSize = true, "0x20000000", 64 },
		"size only":       func(r *RTTConfig) { r.SearchSize = 64 },
		"missing size":    func(r *RTTConfig) { r.SearchAddress = "0x20000000" },
		"overflow":        func(r *RTTConfig) { r.SearchAddress, r.SearchSize = "0xfffffff8", 16 },
	} {
		c := nativeRTTConfigForTest()
		change(&c.RTT)
		if c.Validate() == nil {
			t.Errorf("accepted %s", name)
		}
	}
	c = nativeRTTConfigForTest()
	for _, addr := range []string{"127.0.0.1:19021", "localhost:19021", "192.0.2.5:1234"} {
		c.Address = addr
		if c.Validate() == nil {
			t.Errorf("accepted network endpoint %q in native mode", addr)
		}
	}
}
