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
