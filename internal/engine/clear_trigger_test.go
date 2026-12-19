package engine

import (
	"encoding/json"
	"github.com/Liccsu/wirepeek/internal/stream"
	"strings"
	"testing"
)

func TestTriggerPrefixAfterClear(t *testing.T) {
	const fault = "DEVICE_TIME=2026-01-02T03:04:05Z HardFault DEVICE_ID=01234567 GNU_BUILD_ID=0123456789abcdef\n"
	for _, step := range []string{"pending", "segmented", "gap", "twice", "complete", "reconnect", "nextLF"} {
		t.Run(step, func(t *testing.T) {
			e := New()
			defer e.Close()
			e.input <- packet{boundary: "new connection", meta: map[string]string{"transport": "serial"}}
			switch step {
			case "segmented":
				feed(t, e, []byte(strings.Repeat("X", 4096)))
			case "gap":
				e.input <- packet{gap: 1}
			case "complete":
				feed(t, e, []byte("X\n"))
			default:
				feed(t, e, []byte("X"))
			}
			if err := e.Clear(); err != nil {
				t.Fatal(err)
			}
			switch step {
			case "twice":
				if err := e.Clear(); err != nil {
					t.Fatal(err)
				}
			case "reconnect":
				e.input <- packet{boundary: "new connection", meta: map[string]string{"transport": "serial"}}
			case "nextLF":
				feed(t, e, []byte("done\n"))
			}
			feed(t, e, []byte(fault+fault))
			c, err := e.Capture(1)
			if err != nil {
				t.Fatal(err)
			}
			incomplete := step != "complete" && step != "reconnect" && step != "nextLF"
			if (c.TriggerDeviceTime() == "") != incomplete || (c.TriggerDeviceID() == "") != incomplete || (c.TriggerBuildID() == "") != incomplete {
				t.Errorf("live %q", c.TriggerDeviceTime())
			}
			if c.Lines[c.Before].Text != strings.TrimSuffix(fault, "\n") || c.Lines[c.Before].Gap != 0 {
				t.Fatal("wrong evidence")
			}
			data, err := json.Marshal(c)
			if err != nil {
				t.Fatal(err)
			}
			offline, err := stream.DecodeSnapshot(t.Context(), data)
			if err != nil || incomplete && (offline.TriggerDeviceTime() != "" || offline.TriggerDeviceID() != "") {
				t.Errorf("offline %q %v", offline.TriggerDeviceTime(), err)
			}
			second, err := e.Capture(2)
			if err != nil || second.TriggerDeviceTime() == "" || second.Metadata["trigger_prefix_missing"] != "" {
				t.Fatal("prefix flag leaked", err)
			}
		})
	}
}
