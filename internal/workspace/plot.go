package workspace

import (
	"math"
	"regexp"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf16"
)

// Plot is an explicit desktop preference. Never persist samples or a view cursor.
type Plot struct {
	Filter    *PlotFilter `json:"filter,omitempty"`
	Suffix    bool        `json:"suffix,omitempty"`
	Field     string      `json:"field"`
	Unit      string      `json:"unit"`
	Threshold string      `json:"threshold"`
}

// Only the selected algorithm's parameters are saved. HideRaw affects
// the overlay only, never the recorded data or the trigger rules.
type PlotFilter struct {
	Kind    string  `json:"kind"`
	Window  int     `json:"window,omitempty"`
	Alpha   float64 `json:"alpha,omitempty"`
	Q       float64 `json:"q,omitempty"`
	R       float64 `json:"r,omitempty"`
	HideRaw bool    `json:"hideRaw,omitempty"`
}

func (f PlotFilter) valid() bool {
	switch f.Kind {
	case "mean", "weighted", "median", "trimmed":
		return f.Window >= 2 && f.Window <= 101 && (f.Kind != "trimmed" || f.Window >= 3) &&
			f.Alpha == 0 && f.Q == 0 && f.R == 0
	case "ema":
		return f.Alpha > 0 && f.Alpha <= 1 && f.Window == 0 && f.Q == 0 && f.R == 0
	case "kalman":
		return f.Q >= 1e-12 && f.Q <= 1e12 && f.R >= 1e-12 && f.R <= 1e12 && f.Window == 0 && f.Alpha == 0
	}
	return false
}

var plotSuffix = regexp.MustCompile(`^(°C|℃|C|°F|℉|F|K|%|µV|μV|uV|mV|V|kV|nA|µA|μA|uA|mA|A|mW|W|kW|Ω|kΩ|MΩ|Hz|kHz|MHz|GHz|ns|µs|μs|us|ms|s|rpm|mm|cm|m|Pa|kPa|MPa|bar|dB|dBm)$`)
var plotField = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_.-]{0,47}$`)
var plotNumber = regexp.MustCompile(`^[+-]?(?:[0-9]+(?:\.[0-9]*)?|\.[0-9]+)(?:[eE][+-]?[0-9]+)?$`)

func (p Plot) valid() bool {
	if !plotField.MatchString(p.Field) || len(p.Unit) > 64 || len(utf16.Encode([]rune(p.Unit))) > 16 ||
		strings.IndexFunc(p.Unit, func(r rune) bool { return unicode.IsControl(r) || unicode.In(r, unicode.Cf, unicode.Zl, unicode.Zp) }) >= 0 {
		return false
	}
	if p.Filter != nil && !p.Filter.valid() {
		return false
	}
	if p.Suffix && !plotSuffix.MatchString(p.Unit) {
		return false
	}
	s := p.Threshold
	if s == "" {
		return true
	}
	if len(s) > 64 || !plotNumber.MatchString(s) {
		return false
	}
	n, err := strconv.ParseFloat(s, 64)
	if err != nil || math.Abs(n) > 9007199254740991 {
		return false
	}
	mantissa, _, _ := strings.Cut(strings.ToLower(s), "e")
	return n != 0 || !strings.ContainsAny(mantissa, "123456789")
}
