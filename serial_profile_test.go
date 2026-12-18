package main

import (
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Liccsu/wirepeek/internal/transport"
	"github.com/Liccsu/wirepeek/internal/workspace"
)

func TestBoundProfileSaveChecksFreshScan(t *testing.T) {
	p := transport.PortInfo{Name: "COM7", VID: "10C4", PID: "EA60", Serial: "A", Interface: "01"}
	key, err := transport.BindSerial(p.Name, []transport.PortInfo{p})
	if err != nil {
		t.Fatal(err)
	}
	c := transport.Config{Kind: "serial", Port: p.Name, SerialBinding: transport.SerialBinding(key), Baud: 115200, DataBits: 8, Parity: "none", StopBits: "1", ReconnectMS: 1500}
	next := workspace.Default()
	next.Profiles = []workspace.Profile{{Name: "board", Config: c, Mode: "ascii", Ending: "raw"}}
	scans := 0
	scan := func() ([]transport.PortInfo, error) { scans++; return []transport.PortInfo{p}, nil }
	if err := checkProfileBindings(nil, next.Profiles, scan); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "settings.json")
	if err := workspace.Save(path, next); err != nil {
		t.Fatal(err)
	}
	got, err := workspace.Load(path)
	if err != nil || got.Profiles[0].Config != c {
		t.Fatal(got, err)
	}
	for _, replacement := range []transport.SerialBinding{"", transport.SerialBinding(strings.Repeat("b", 64))} {
		changed := got.Profiles[0]
		changed.Config.SerialBinding = replacement
		if err := checkProfileBindings(got.Profiles, []workspace.Profile{changed}, scan); !errors.Is(err, transport.ErrSerialIdentity) {
			t.Fatal("binding replaced", err)
		}
	}
	if err := checkProfileBindings(got.Profiles, nil, scan); err != nil {
		t.Fatal("deletion rejected", err)
	}
	p.Serial = "B"
	if err := checkProfileBindings(nil, next.Profiles, scan); !errors.Is(err, transport.ErrSerialIdentity) {
		t.Fatal("swap before save", err)
	}
	if err := checkProfileBindings(got.Profiles, next.Profiles, scan); err != nil || scans != 2 {
		t.Fatal("unrelated edit scanned a port", err, scans)
	}
}

func TestProfileCommandsCannotMoveToNewTarget(t *testing.T) {
	p := workspace.Profile{Name: "A", Config: transport.Config{Kind: "tcp-client", Address: "127.0.0.1:1"}, Commands: []workspace.Command{{Data: "erase", Mode: "ascii", Ending: "lf"}}}
	scan := func() ([]transport.PortInfo, error) { t.Fatal("unexpected scan"); return nil, nil }
	next := p
	next.Config.Address = "127.0.0.1:2"
	if err := checkProfileBindings([]workspace.Profile{p}, []workspace.Profile{next}, scan); err == nil {
		t.Fatal("commands moved to another device")
	}
	next = p
	next.Config.Reconnect = true
	if err := checkProfileBindings([]workspace.Profile{p}, []workspace.Profile{next}, scan); err != nil {
		t.Fatal(err)
	}
}
