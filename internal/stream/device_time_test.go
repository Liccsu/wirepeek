package stream

import (
	"encoding/json"
	"testing"
)

func TestTriggerDeviceTime(t *testing.T) {
	const stamp = "2024-02-29T07:08:09.001230000+08:00"
	const token = "DEVICE_TIME=" + stamp
	makeCapture := func(line string) Capture {
		return Capture{TriggerID: 2, Before: 1, Lines: []Line{
			MakeLineAt(1, []byte(token+"\n"), false, ""),
			MakeLineAt(2, []byte(line), false, ""),
		}}
	}
	for _, bad := range []string{"", "[07:08:09]", stamp, "X" + token, token + " " + token, "DEVICE_TIME= " + token,
		"DEVICE_TIME=2023-02-29T00:00:00Z", "DEVICE_TIME=2026-01-01T00:00:00", "DEVICE_TIME=2026-01-01T00:00:00+24:00",
		"DEVICE_TIME=2026-01-01T00:00:00+01:60", "DEVICE_TIME=2026-01-01T00:00:00.1234567890Z", "DEVICE_TIME=2026-01-01T0:00:00Z"} {
		if got := makeCapture("HardFault " + bad + "\n").TriggerDeviceTime(); got != "" {
			t.Fatal(bad, got)
		}
	}
	for _, s := range []string{stamp, "2000-01-01T00:00:00Z", "2026-12-31T23:59:59.0-04:30"} {
		c := makeCapture("HardFault\tDEVICE_TIME=" + s + " PC=0x00\r\n")
		before, _ := json.Marshal(c)
		if got := c.TriggerDeviceTime(); got != s || c.TriggeredAt != "" || c.Lines[1].Time != "" {
			t.Fatal(got)
		}
		after, _ := json.Marshal(c)
		if string(before) != string(after) {
			t.Fatal("changed evidence")
		}
	}
	for _, change := range []func(*Capture){
		func(c *Capture) { c.triggerContinued = true }, func(c *Capture) { c.Lines[0].Continued = true },
		func(c *Capture) { c.Lines[1].Continued = true }, func(c *Capture) { c.Lines[1].Gap = 7 },
		func(c *Capture) { c.Before = -1 }, func(c *Capture) { c.TriggerID = 3 }, func(c *Capture) { c.Lines[1].Hex = "ff" },
	} {
		c := makeCapture("HardFault " + token + "\n")
		change(&c)
		if c.TriggerDeviceTime() != "" {
			t.Fatal("partial or wrong line")
		}
	}
}
