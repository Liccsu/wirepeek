package app

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/Liccsu/wirepeek/internal/timeline"
	"github.com/Liccsu/wirepeek/internal/transport"
)

func TestDesktopSerialChannelSelection(t *testing.T) {
	a := transport.PortInfo{Name: "COM7", VID: "10C4", PID: "EA60", Serial: "adapter-A0001", Interface: "00"}
	key, err := transport.BindSerial(a.Name, []transport.PortInfo{a})
	if err != nil {
		t.Fatal(err)
	}
	f := transport.SerialFormat{Baud: 9600, DataBits: 7, Parity: "even", StopBits: "2"}
	current := []transport.PortInfo{a}
	scan := func() ([]transport.PortInfo, error) { return current, nil }
	check := func(binding string) (transport.Config, error) {
		return checkedChannelSerial(a.Name, binding, "gbk", f, scan)
	}
	c, err := check(key)
	if err != nil || string(c.SerialBinding) != key || c.Kind != "serial" || c.Port != a.Name || c.ReceiveEncoding != "gbk" || c.Baud != 9600 || c.Parity != "even" || c.DataBits != 7 || c.StopBits != "2" || c.Reconnect || c.DTR || c.RTS {
		t.Fatal(c, err)
	}
	for _, bad := range []string{"", key[1:], strings.Repeat("a", 64)} {
		if _, err := check(bad); !errors.Is(err, transport.ErrSerialIdentity) {
			t.Fatal("accepted bad binding", err)
		}
	}
	changed, duplicate, passive := a, a, a
	changed.Serial = "adapter-B0001"
	duplicate.Name = "COM8"
	passive.DisplayOnly = true
	for _, current = range [][]transport.PortInfo{nil, {changed}, {a, duplicate}, {duplicate}, {passive}} {
		if _, err := check(key); !errors.Is(err, transport.ErrSerialIdentity) {
			t.Fatal("accepted stale scan", err)
		}
	}
	app := Terminal{}
	tab := timeline.ChannelInfo{ID: 1, Kind: "serial", Address: a.Name, Encoding: "gbk", Serial: f}
	app.channels.list = []timeline.ChannelInfo{tab}
	if _, err := app.channels.add(c, tab); err == nil {
		t.Fatal("duplicate tab")
	}
	c.Reconnect = true
	for _, name := range []string{"COM7", "com7", `\\.\COM7`} {
		c.Port = name
		if app.Connect(c) == nil || app.ResumeSerial(c, "old") == nil {
			t.Fatal("allowed primary to claim secondary", name)
		}
	}
	if _, err := app.AddChannel("serial", a.Name, "gbk"); err == nil {
		t.Fatal("socket form bypassed identity check")
	}
	b, err := json.Marshal(app.ChannelList())
	if err != nil || strings.Contains(string(b), key) || strings.Contains(string(b), a.Serial) || !strings.Contains(string(b), `"baud":9600`) {
		t.Fatal("unexpected tab metadata", err)
	}
}
