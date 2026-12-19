package main

import (
	"context"
	"testing"

	"github.com/Liccsu/wirepeek/internal/stream"
)

func TestFirmwareSelection(t *testing.T) {
	var app Terminal
	c := stream.Capture{RegisterHints: []stream.RegisterHint{{Name: "CFSR", Value: "0x22"}, {Name: "PC", Value: "0x0"}}}
	calls := 0
	cancel := func() (string, error) { calls++; return "", nil }
	if _, err := app.chooseFirmware(context.Background(), c, cancel); err == nil || calls != 0 {
		t.Fatal("growing capture")
	}
	c.Complete = true
	if r, err := app.chooseFirmware(context.Background(), c, cancel); err != nil || r != nil || calls != 1 {
		t.Fatal(r, err, calls)
	}
	c.RegisterHints = c.RegisterHints[:1]
	if _, err := app.chooseFirmware(context.Background(), c, cancel); err == nil || calls != 1 {
		t.Fatal("CFSR is not an address")
	}
}

func TestCanceledFirmwarePicker(t *testing.T) {
	var app Terminal
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	c := stream.Capture{Complete: true, RegisterHints: []stream.RegisterHint{{Name: "PC", Value: "0x12"}}}
	if _, err := app.chooseFirmware(ctx, c, func() (string, error) { t.Fatal("canceled page opened picker"); return "", nil }); err != context.Canceled {
		t.Fatal(err)
	}
}

func TestFirmwareRequestWhileBusy(t *testing.T) {
	var app Terminal
	app.firmwareBusy.Store(true)
	if r, err := app.ResolveFirmware(context.Background(), 1); err == nil || r != nil || !app.firmwareBusy.Load() {
		t.Fatal(r, err)
	}
}
