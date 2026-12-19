package stream

import (
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestRegisterHints(t *testing.T) {
	c := Capture{Before: 1, TriggerID: 42, Lines: []Line{
		{ID: 41, Text: "PC=0xBAD"},
		{ID: 42, Text: "HardFault PC=0x08001234 cfsr: 0X00008200"},
		{ID: 43, Text: "SP=0x0123 RPC=0x42 LRX=0x31 BFAR=0x123456789 PC=0x01FFG PC=123"},
		{ID: 44, Text: "[error] BFAR=0x4000390C  LR = 0x0, LR=0x42"},
		{ID: 45, Text: "PC=0x12", Continued: true},
		{ID: 46, Text: "34 LR=0x3"},
	}}
	got := c.WithRegisterHints()
	want := []RegisterHint{
		{LineID: 42, Name: "PC", Value: "0x08001234"},
		{LineID: 42, Name: "CFSR", Value: "0X00008200", CortexM4: &CortexM4Status{Flags: []string{"PRECISERR", "BFARVALID"}, BFARValidBit: true}},
		{LineID: 44, Name: "BFAR", Value: "0x4000390C"},
		{LineID: 44, Name: "LR", Value: "0x0"},
		{LineID: 44, Name: "LR", Value: "0x42"},
		{LineID: 46, Name: "LR", Value: "0x3"},
	}
	if !reflect.DeepEqual(got.RegisterHints, want) || got.MoreRegisters || c.RegisterHints != nil {
		t.Fatal(got.RegisterHints)
	}
	c.Lines[1].Text = strings.Repeat("PC=0x1 ", 40)
	got = c.WithRegisterHints()
	if !got.MoreRegisters || len(got.RegisterHints) != 16 {
		t.Fatal(got.RegisterHints)
	}
}

func TestRegisterHintScope(t *testing.T) {
	c := Capture{TriggerID: 1}
	for i := 1; i <= 32; i++ {
		c.Lines = append(c.Lines, Line{ID: uint64(i)})
	}
	c.Lines[30].Text = "LR=0xA"
	c.Lines[31].Text = "PC=0xB"
	got := c.WithRegisterHints()
	if len(got.RegisterHints) != 1 || got.RegisterHints[0].LineID != 31 {
		t.Fatal(got.RegisterHints)
	}
}

func TestRegisterHintAfterExpiredPrefix(t *testing.T) {
	for _, boundary := range []bool{false, true} {
		d, _ := NewTimedDetector(DefaultRules)
		start := time.Unix(123, 0)
		d.AddAt(MakeLine(1, []byte(strings.Repeat("x", 4095)+"R"), true), nil, start)
		if boundary {
			d.Boundary("new connection")
		}
		d.AddAt(MakeLine(2, []byte("PC=0x1234 HardFault LR=0x1\n"), false), nil, start.Add(3*time.Second))
		c, ok := d.Capture(1)
		got := c.WithRegisterHints().RegisterHints
		if !ok || c.Before != 0 || len(got) != 1 && !boundary || len(got) != 2 && boundary || got[len(got)-1].Name != "LR" {
			t.Fatal(boundary, got)
		}
	}
}

func TestTriggerBuildID(t *testing.T) {
	const id = "0123456789abcdef0123456789abcdef01234567"
	const field = "GNU_BUILD_ID=" + id
	c := Capture{Before: 1, TriggerID: 2, Lines: []Line{{ID: 1, Text: field}, {ID: 2, Hex: "0a"}, {ID: 3, Text: field}}}
	for _, text := range []string{"HardFault", "X" + field, field + "-bad", field + "0", field + " " + field, "GNU_BUILD_ID=1234", "GNU_BUILD_ID=" + strings.Repeat("0", 40), "GNU_BUILD_ID=oops " + field} {
		c.Lines[1].Text = text
		if got := c.TriggerBuildID(); got != "" {
			t.Errorf("%s: %q", text, got)
		}
	}
	c.Lines[1].Text = "HardFault " + strings.ToUpper(field) + " PC=0x08001234"
	if got := c.TriggerBuildID(); got != id {
		t.Fatal(got)
	}
	c.Lines[1].Continued = true
	if c.TriggerBuildID() != "" {
		t.Fatal("continued")
	}
	c.Lines[1].Continued = false
	c.triggerContinued = true
	if c.TriggerBuildID() != "" {
		t.Fatal("expired prefix")
	}
}

func TestBuildIDFragmentLifetime(t *testing.T) {
	const id = "aabbccddaabbccddaabbccddaabbccdd"
	start := time.Unix(200, 0)
	for _, step := range []string{"expired", "rules", "clock", "retained", "connection", "gap", "noLF"} {
		d, _ := NewTimedDetector(DefaultRules)
		at := start.Add(3 * time.Second)
		text := "HardFault GNU_BUILD_ID=" + id + "\n"
		if step != "noLF" && step != "gap" {
			d.AddAt(MakeLine(1, []byte(strings.Repeat("x", 4095)+"\r"), true), nil, start)
		}
		switch step {
		case "rules":
			if err := d.SetRules(DefaultRules); err != nil {
				t.Fatal(err)
			}
		case "connection":
			d.Boundary("new connection")
		case "clock":
			at = start.Add(-time.Second)
		case "retained":
			at = start
		case "noLF":
			text = strings.TrimSuffix(text, "\n")
		}
		line := MakeLine(2, []byte(text), false)
		if step == "gap" {
			line.Gap = 10
		}
		d.AddAt(line, nil, at)
		c, ok := d.Capture(1)
		expected := ""
		if step == "connection" {
			expected = id
		}
		if !ok || c.TriggerBuildID() != expected {
			t.Errorf("%s got %q", step, c.TriggerBuildID())
		}
	}
}

func TestDeviceIDOnTriggerOnly(t *testing.T) {
	const id = "0123456789abcdefABCDEF00"
	const field = "DEVICE_ID=" + id
	c := Capture{Before: 1, TriggerID: 2, Lines: []Line{MakeLine(1, []byte(field+"\n"), false), {}, MakeLine(3, []byte(field+"\n"), false)}}
	for _, text := range []string{"HardFault", "GNU_BUILD_ID=" + id, "X" + field, field + " " + field, field + " DEVICE_ID=", field + "1", field + "!", "DEVICE_ID=00000000", "DEVICE_ID=012345", "DEVICE_ID=" + strings.Repeat("f", 130)} {
		c.Lines[1] = MakeLine(2, []byte(text+"\n"), false)
		if got := c.TriggerDeviceID(); got != "" {
			t.Errorf("%q = %q", text, got)
		}
	}
	c.Lines[1] = MakeLine(2, []byte("HardFault "+field+" GNU_BUILD_ID=ff00112233445566\r\n"), false)
	if c.TriggerDeviceID() != strings.ToLower(id) || c.TriggerBuildID() != "ff00112233445566" {
		t.Fatal(c)
	}
	for _, change := range []func(*Capture){
		func(x *Capture) { x.triggerContinued = true }, func(x *Capture) { x.Before = -1 }, func(x *Capture) { x.TriggerID = 1 },
		func(x *Capture) { x.Lines[1].Gap = 1 }, func(x *Capture) { x.Lines[0].Continued = true }, func(x *Capture) { x.Lines[1].Continued = true }, func(x *Capture) { x.Lines[1].Hex = "0d" },
	} {
		x := c
		x.Lines = append([]Line(nil), c.Lines...)
		change(&x)
		if x.TriggerDeviceID() != "" {
			t.Fatal("ambiguous device line")
		}
	}
}

func TestTriggerPC(t *testing.T) {
	for _, text := range []string{"PC=0x1.4", "PC=0x1+2", "old.PC=0x4", "非PC=0x2", "PC=0x1 PC=x", "PC=0x123456789", "RPC=0x1", "LR=0x4", "old-PC=0x1"} {
		c := Capture{TriggerID: 1, Lines: []Line{MakeLineAt(1, []byte(text+"\n"), false, "")}}
		if _, ok := c.TriggerPC(); ok {
			t.Errorf("accepted %q", text)
		}
	}
	c := Capture{TriggerID: 1, Lines: []Line{MakeLineAt(1, []byte("HardFault [pc : 0X08000101] LR=0x1\r\n"), false, "")}}
	if pc, ok := c.TriggerPC(); !ok || pc != 0x08000101 {
		t.Fatal(pc, ok)
	}
	for i, change := range []func(*Capture){
		func(c *Capture) { c.triggerContinued = true }, func(c *Capture) { c.Lines[0].Continued = true },
		func(c *Capture) { c.Lines[0].Gap = 4 }, func(c *Capture) { c.Lines[0].Hex = "00" },
	} {
		copyC := c
		copyC.Lines = []Line{c.Lines[0]}
		change(&copyC)
		if _, ok := copyC.TriggerPC(); ok {
			t.Error("incomplete trigger", i)
		}
	}
}
