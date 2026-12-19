package harness

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/Liccsu/wirepeek/internal/transport"
	"github.com/Liccsu/wirepeek/internal/workspace"
)

func TestMCPDoesNotExposeOrEraseFavorites(t *testing.T) {
	o := options(t)
	const secret = "private-command"
	p := workspace.Profile{Name: "board", Mode: "ascii", Ending: "raw", Config: transport.Config{Kind: "tcp-client", Address: "127.0.0.1:4000", ReconnectMS: 500}, Commands: []workspace.Command{{Data: secret, Mode: "ascii", Ending: "crlf"}}}
	if _, err := o.Edit(func(s *workspace.Settings) error { s.Profiles = []workspace.Profile{p}; return nil }); err != nil {
		t.Fatal(err)
	}
	ro := o
	ro.ReadOnly = true
	read := start(t, ro)
	f := start(t, o)
	for _, reply := range []fields{read.call("get_settings", nil), f.call("update_settings", fields{"timestamps": false})} {
		raw, _ := json.Marshal(reply)
		if strings.Contains(string(raw), secret) || strings.Contains(string(raw), "commands") {
			t.Fatalf("command leaked: %s", raw)
		}
	}
	f.fail("save_profile", fields{"name": "board", "replace": true, "mode": "ascii", "ending": "raw", "config": fields{"kind": "tcp-client", "address": "127.0.0.1:4001"}}, "PROFILE_COMMANDS")
	f.fail("delete_profile", fields{"name": "board"}, "PROFILE_COMMANDS")
	if o.Settings().Profiles[0].Commands[0].Data != secret {
		t.Fatal("favorite changed")
	}
}

func TestMCPKeepsDesktopPlotPrivate(t *testing.T) {
	o := options(t)
	p := workspace.Profile{Name: "board", Mode: "ascii", Ending: "raw", Config: transport.Config{Kind: "tcp-client", Address: "127.0.0.1:4000", ReconnectMS: 500}, Plot: &workspace.Plot{Field: "secret_signal", Unit: "mV", Threshold: "2.7"}}
	if _, err := o.Edit(func(s *workspace.Settings) error { s.Profiles = []workspace.Profile{p}; return nil }); err != nil {
		t.Fatal(err)
	}
	f := start(t, o)
	for _, reply := range []fields{f.call("get_settings", nil), f.call("update_settings", fields{"timestamps": false})} {
		raw, _ := json.Marshal(reply)
		if strings.Contains(string(raw), "secret_signal") || strings.Contains(string(raw), `"plot"`) {
			t.Fatal("plot leaked")
		}
	}
	f.fail("save_profile", fields{"name": "board", "replace": true, "mode": "ascii", "ending": "raw", "config": fields{"kind": "tcp-client", "address": "127.0.0.1:4001"}}, "PROFILE_PLOT")
	f.fail("delete_profile", fields{"name": "board"}, "PROFILE_PLOT")
	if o.Settings().Profiles[0].Plot.Field != "secret_signal" {
		t.Fatal("plot changed")
	}
}
