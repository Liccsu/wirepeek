package harness

import (
	"context"
	"encoding/json"
	"errors"
	"github.com/Liccsu/wirepeek/internal/engine"
	"strings"
	"testing"

	"github.com/Liccsu/wirepeek/internal/transport"
	"github.com/Liccsu/wirepeek/internal/workspace"
)

func TestMCPBoundSerialProfile(t *testing.T) {
	o := options(t)
	cfg := transport.Config{Kind: "serial", Port: "COM7", Baud: 115200, DataBits: 8, Parity: "none", StopBits: "1", ReconnectMS: 1500, SerialBinding: transport.SerialBinding(strings.Repeat("a", 64))}
	if _, err := o.Edit(func(s *workspace.Settings) error {
		s.Profiles = []workspace.Profile{{Name: "bound", Config: cfg, Mode: "ascii", Ending: "raw"}}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	s := service{Options: o}
	got, err := s.resolve(connectInput{Profile: "bound"})
	if err != nil || got != cfg {
		t.Fatal(got, err)
	}
	o.Engine = engine.NewWithOpen(func(context.Context, transport.Config, func(transport.Status)) (transport.Link, error) {
		return nil, errors.New("mock")
	})
	defer o.Engine.Close()
	if err := o.Engine.Connect(cfg); err != nil {
		t.Fatal(err)
	}
	ro := o
	ro.ReadOnly = true
	reader := start(t, ro)
	check := func(result fields) {
		t.Helper()
		data, _ := json.Marshal(result)
		if strings.Contains(string(data), string(cfg.SerialBinding)) || !strings.Contains(string(data), `"serialBinding":"bound"`) {
			t.Fatalf("missing redaction: %s", data)
		}
	}
	check(reader.call("get_settings", nil))
	check(reader.call("get_connection_status", nil))
	check(reader.call("wait_for_state", fields{"state": "DISCONNECTED"}))
	f := start(t, o)
	check(f.call("update_settings", fields{"timestamps": false}))
	if active, _ := o.Engine.Configuration(); active != cfg {
		t.Fatal("status changed binding")
	}
	f.fail("save_profile", fields{"name": "bound", "replace": true, "config": fields{"kind": "serial", "port": "COM7", "baud": 115200}, "mode": "ascii", "ending": "raw"}, "SERIAL_IDENTITY")
	if o.Settings().Profiles[0].Config != cfg {
		t.Fatal("binding removed")
	}
}
