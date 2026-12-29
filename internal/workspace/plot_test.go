package workspace

import (
	"encoding/json"
	"math"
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
		{Kind: "cascade", Alpha: 0.2}, {Kind: "cascade", Alpha: 1},
		{Kind: "butterworth", Cutoff: 0.1}, {Kind: "butterworth", Cutoff: 49.9, HideRaw: true},
		{Kind: "gaussian", Sigma: 0.5}, {Kind: "gaussian", Sigma: 16},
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
		{Kind: "cascade"}, {Kind: "cascade", Alpha: 1.01}, {Kind: "cascade", Alpha: 0.2, Window: 5},
		{Kind: "butterworth"}, {Kind: "butterworth", Cutoff: 0.099}, {Kind: "butterworth", Cutoff: 49.91},
		{Kind: "gaussian"}, {Kind: "gaussian", Sigma: 0.49}, {Kind: "gaussian", Sigma: 16.1},
		{Kind: "butterworth", Cutoff: 5, Sigma: 3}, {Kind: "gaussian", Sigma: 3, Alpha: 0.5},
		{Kind: "ema", Alpha: 0.5, Cutoff: 5}, {Kind: "kalman", Q: 1, R: 1, Sigma: 3},
		{Kind: "gaussian", Sigma: math.NaN()}, {Kind: "butterworth", Cutoff: math.Inf(1)},
	} {
		plot.Filter = &invalid
		if plot.valid() || Save(path, s) == nil {
			t.Fatalf("accepted invalid filter %+v", invalid)
		}
	}
}

func TestPlotInterpolationIndependentOfFilter(t *testing.T) {
	path := filepath.Join(t.TempDir(), "prefs.json")
	s := Default()
	plot := Plot{Field: "temp1", ChangesOnly: true}
	s.Profiles = []Profile{{Name: "dev", Mode: "ascii", Ending: "raw", Config: transport.Config{Kind: "tcp-client", Address: "localhost:1234", ReconnectMS: 500}, Plot: &plot}}
	for _, filter := range []*PlotFilter{nil, {Kind: "butterworth", Cutoff: 5}, {Kind: "gaussian", Sigma: 3, HideRaw: true}} {
		plot.Filter = filter
		for _, mode := range []string{"", "linear", "monotone"} {
			plot.Interpolation = mode
			if err := Save(path, s); err != nil {
				t.Fatal(err)
			}
			got, err := Load(path)
			if err != nil || !reflect.DeepEqual(got.Profiles[0].Plot, &plot) {
				t.Fatalf("mode %q filter %+v: %v %+v", mode, filter, err, got)
			}
		}
		plot.Interpolation = "spline"
		if err := Save(path, s); err == nil {
			t.Fatal("accepted unsupported interpolation")
		}
	}
}

func TestPlotJSONFields(t *testing.T) {
	for _, tc := range []struct {
		data string
		want Plot
	}{
		{`{"field":"temp1","changesOnly":true}`, Plot{Field: "temp1", ChangesOnly: true}},
		{`{"field":"temp1"}`, Plot{Field: "temp1"}},
		{`{"field":"temp1","interpolation":"monotone"}`, Plot{Field: "temp1", Interpolation: "monotone"}},
		{`{"field":"temp1","filter":{"kind":"butterworth","cutoff":5}}`, Plot{Field: "temp1", Filter: &PlotFilter{Kind: "butterworth", Cutoff: 5}}},
		{`{"field":"temp1","filter":{"kind":"gaussian","sigma":3}}`, Plot{Field: "temp1", Filter: &PlotFilter{Kind: "gaussian", Sigma: 3}}},
	} {
		var got Plot
		if err := json.Unmarshal([]byte(tc.data), &got); err != nil || !reflect.DeepEqual(got, tc.want) {
			t.Fatalf("plot JSON %s decoded to %+v: %v", tc.data, got, err)
		}
		data, err := json.Marshal(got)
		if err != nil {
			t.Fatal(err)
		}
		for _, field := range []string{`"changesOnly"`, `"interpolation"`, `"filter"`, `"cutoff"`, `"sigma"`} {
			if strings.Contains(string(data), field) != strings.Contains(tc.data, field) {
				t.Fatalf("unexpected field change %s to %s", tc.data, data)
			}
		}
	}
}
