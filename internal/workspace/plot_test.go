package workspace

import (
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/Liccsu/wirepeek/internal/transport"
)

func TestPlotSettings(t *testing.T) {
	path := filepath.Join(t.TempDir(), "prefs.json")
	s := Default()
	want := Plot{Field: "adc.temp-1", Unit: "°C", Threshold: "-1.25e+2"}
	s.Profiles = []Profile{{Name: "dev", Mode: "ascii", Ending: "raw", Config: transport.Config{Kind: "tcp-client", Address: "localhost:1234", ReconnectMS: 500}, Plot: &want}}
	if err := Save(path, s); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []Plot{{}, {Field: "1temp"}, {Field: "temp", Unit: "V\n"}, {Field: "temp", Unit: strings.Repeat("😀", 9)}, {Field: "temp", Unit: "V\u202e"}, {Field: "temp", Threshold: "NaN"}, {Field: "t", Threshold: "0x04"}, {Field: "t", Threshold: "1e900"}, {Field: "t", Threshold: "1e-999"}, {Field: "t", Threshold: "9007199254740993"}} {
		s.Profiles[0].Plot = &bad
		if err := Save(path, s); err == nil {
			t.Fatal("invalid plot persisted", bad)
		}
	}
	got, err := Load(path)
	if err != nil || !reflect.DeepEqual(got.Profiles[0].Plot, &want) {
		t.Fatal(got, err)
	}
}

func TestPlotSuffix(t *testing.T) {
	for _, unit := range []string{"°C", "℃", "C", "°F", "F", "mV", "%", "µs", "rpm", "kΩ"} {
		if !(Plot{Field: "t", Unit: unit, Suffix: true}).valid() {
			t.Fatal(unit)
		}
	}
	for _, unit := range []string{"", "0", " V", "e", "xFF", "2V", "m V"} {
		if (Plot{Field: "t", Unit: unit, Suffix: true}).valid() {
			t.Fatal(unit)
		}
	}
}

func TestPlotFilters(t *testing.T) {
	path := filepath.Join(t.TempDir(), "prefs.json")
	s := Default()
	plot := Plot{Field: "temp1", Unit: "°C"}
	s.Profiles = []Profile{{Name: "dev", Mode: "ascii", Ending: "raw", Config: transport.Config{Kind: "tcp-client", Address: "localhost:1234", ReconnectMS: 500}, Plot: &plot}}
	for _, filter := range []PlotFilter{
		{Kind: "mean", Window: 2}, {Kind: "weighted", Window: 5}, {Kind: "median", Window: 101},
		{Kind: "trimmed", Window: 3}, {Kind: "ema", Alpha: 0.25, HideRaw: true}, {Kind: "kalman", Q: 0.01, R: 0.1},
	} {
		plot.Filter = &filter
		if err := Save(path, s); err != nil {
			t.Fatal(err)
		}
		got, err := Load(path)
		if err != nil || !reflect.DeepEqual(got.Profiles[0].Plot, &plot) {
			t.Fatalf("filter %+v: %v %+v", filter, err, got)
		}
	}
	for _, invalid := range []PlotFilter{
		{}, {Kind: "unknown"}, {Kind: "mean", Window: 1}, {Kind: "trimmed", Window: 2}, {Kind: "median", Window: 102},
		{Kind: "ema"}, {Kind: "ema", Alpha: 1.1}, {Kind: "kalman", Q: 0.1}, {Kind: "kalman", Q: 1e-14, R: 1}, {Kind: "mean", Window: 5, Alpha: 1},
	} {
		plot.Filter = &invalid
		if err := Save(path, s); err == nil {
			t.Fatalf("accepted invalid filter %+v", invalid)
		}
	}
}
