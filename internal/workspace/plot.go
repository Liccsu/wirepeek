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
	Suffix    bool   `json:"suffix,omitempty"`
	Field     string `json:"field"`
	Unit      string `json:"unit"`
	Threshold string `json:"threshold"`
}

var plotSuffix = regexp.MustCompile(`^(°C|℃|C|°F|℉|F|K|%|µV|μV|uV|mV|V|kV|nA|µA|μA|uA|mA|A|mW|W|kW|Ω|kΩ|MΩ|Hz|kHz|MHz|GHz|ns|µs|μs|us|ms|s|rpm|mm|cm|m|Pa|kPa|MPa|bar|dB|dBm)$`)
var plotField = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_.-]{0,47}$`)
var plotNumber = regexp.MustCompile(`^[+-]?(?:[0-9]+(?:\.[0-9]*)?|\.[0-9]+)(?:[eE][+-]?[0-9]+)?$`)

func (p Plot) valid() bool {
	if !plotField.MatchString(p.Field) || len(p.Unit) > 64 || len(utf16.Encode([]rune(p.Unit))) > 16 ||
		strings.IndexFunc(p.Unit, func(r rune) bool { return unicode.IsControl(r) || unicode.In(r, unicode.Cf, unicode.Zl, unicode.Zp) }) >= 0 {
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
