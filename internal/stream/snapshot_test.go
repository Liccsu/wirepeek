package stream

import (
	"bytes"
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func sampleSnapshot(t *testing.T) Capture {
	t.Helper()
	d, err := NewDetector(DefaultRules)
	if err != nil {
		t.Fatal(err)
	}
	codec, _ := NewTextCodec("gb18030")
	for i, b := range [][]byte{{0xff, 0, '\n'}, []byte("HardFault PC=0x08001234 CFSR=0x8200\r\n"), {0xd6, 0xd0, 0x81, 0x30, 0x81, 0x30}} {
		d.AddAt(codec.MakeLineAt(uint64(i+1), b, false, ""), map[string]string{"receive_encoding": "gb18030", "transport": "file"}, time.Time{})
	}
	d.Boundary("end of file")
	c, ok := d.Capture(1)
	if !ok {
		t.Fatal("no capture")
	}
	return c.WithRegisterHints()
}

func TestReadSnapshot(t *testing.T) {
	c := sampleSnapshot(t)
	b, _ := json.MarshalIndent(c, "", "  ")
	got, err := DecodeSnapshot(t.Context(), b)
	if err != nil {
		t.Fatal(err)
	}
	after, _ := json.MarshalIndent(got, "", "  ")
	if !bytes.Equal(b, after) || len(got.RegisterHints) != 2 || got.TriggeredAt != "" || got.Lines[2].Codec.kind != gb18030 || got.Lines[0].Hex != "ff000a" {
		t.Fatalf("changed evidence %s", after)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := DecodeSnapshot(ctx, b); err != context.Canceled {
		t.Fatal(err)
	}
}

func TestMalformedSnapshots(t *testing.T) {
	reject := func(b []byte) {
		t.Helper()
		if _, err := DecodeSnapshot(t.Context(), b); err == nil {
			t.Errorf("accepted %.80s", b)
		}
	}
	for _, alter := range []func(*Capture){
		func(c *Capture) { c.Before = -1 },
		func(c *Capture) { c.Complete = true; c.Reason = "" },
		func(c *Capture) { c.Lines[0].Hex = "ff00" },
		func(c *Capture) { c.RegisterHints[1].CortexM4.Flags = []string{"invented"} },
		func(c *Capture) { c.After = 1 << 30 },
		func(c *Capture) { c.TriggerID = 99 },
		func(c *Capture) { c.Lines[1].Trigger = 2 },
		func(c *Capture) { c.Lines[2].ID = 1 },
		func(c *Capture) { c.Lines[2].ID++ },
		func(c *Capture) { c.Lines[1].Hex = "0xx" },
		func(c *Capture) { c.Lines[1].Text = "no fault" },
		func(c *Capture) { c.Metadata["receive_encoding"] = "bad" },
		func(c *Capture) { c.RegisterHints[0].LineID = 90 },
		func(c *Capture) { c.RegisterHints[0].Value = "0x9999" },
		func(c *Capture) { c.Lines[0].Hex = strings.Repeat("00", MaxLineBytes+1) },
	} {
		c := sampleSnapshot(t)
		alter(&c)
		b, _ := json.Marshal(c)
		reject(b)
	}
	b, _ := json.Marshal(sampleSnapshot(t))
	reject(append(b, '{', '}'))
	reject(append([]byte(`{"id":1,`), b[1:]...))
	reject(append([]byte(`{"ID":1,`), b[1:]...))
	reject([]byte(`{"schema":"wirepeek.location-summary.v1"}`))
	reject([]byte(`{"lines":[` + strings.Repeat("{},", 12289) + `{}]}`))
	reject(make([]byte, MaxSnapshotBytes+1))
}

func TestReadLargestWindow(t *testing.T) {
	d, _ := NewTimedDetector(DefaultRules)
	at := time.Unix(10, 0)
	for i := 1; i <= 12289; i++ {
		line := "x\n"
		if i == 8193 {
			line = "HardFault\n"
		}
		d.AddAt(MakeLine(uint64(i), []byte(line), false), nil, at)
	}
	d.Advance(at.Add(time.Second))
	c, ok := d.Capture(1)
	if !ok || len(c.Lines) != 12289 {
		t.Fatal(ok, len(c.Lines))
	}
	b, _ := json.MarshalIndent(c, "", "  ")
	got, err := DecodeSnapshot(t.Context(), b)
	if err != nil || len(got.Lines) != 12289 || got.Before != 8192 || got.After != 4096 || !got.Complete {
		t.Fatal(err)
	}
}

func FuzzSnapshot(f *testing.F) {
	d, _ := NewDetector(DefaultRules)
	d.Add(MakeLine(1, []byte("HardFault PC=0x1234\n"), false), nil)
	d.Boundary("disconnect")
	c, _ := d.Capture(1)
	b, _ := json.Marshal(c.WithRegisterHints())
	f.Add(b)
	f.Add([]byte(`{"lines":[null]}`))
	f.Fuzz(func(t *testing.T, b []byte) {
		if len(b) > 1<<16 {
			return
		}
		got, err := DecodeSnapshot(t.Context(), b)
		if err != nil {
			return
		}
		if len(got.Lines) > maxWindow || got.Lines[got.Before].ID != got.TriggerID {
			t.Fatal("trigger mismatch")
		}
	})
}

func TestSnapshotExpiredContinuation(t *testing.T) {
	d, _ := NewTimedDetector(DefaultRules)
	at := time.Unix(100, 0)
	d.AddAt(MakeLine(1, bytes.Repeat([]byte{'x'}, 4096), true), nil, at)
	d.AddAt(MakeLine(2, []byte("HardFault DEVICE_ID=1234abcd GNU_BUILD_ID=aabbccddeeff1234\n"), false), nil, at.Add(3*time.Second))
	c, ok := d.Capture(1)
	if !ok || c.Before != 0 || c.TriggerBuildID() != "" || c.TriggerDeviceID() != "" {
		t.Fatal("invalid fixture")
	}
	b, _ := json.Marshal(c)
	got, err := DecodeSnapshot(t.Context(), b)
	if err != nil || got.TriggerBuildID() != "" || got.TriggerDeviceID() != "" {
		t.Fatal(err, got.TriggerBuildID(), got.TriggerDeviceID())
	}
}

func TestLegacyCFSRWithoutInterpretation(t *testing.T) {
	c := sampleSnapshot(t)
	c.RegisterHints[1].CortexM4 = nil
	data, _ := json.Marshal(c)
	got, err := DecodeSnapshot(t.Context(), data)
	if err != nil || got.RegisterHints[1].CortexM4 != nil {
		t.Fatal(err)
	}
}
