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
	Field     string `json:"field"`
	Unit      string `json:"unit"`
	Threshold string `json:"threshold"`
}

var plotField = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_.-]{0,47}$`)
var plotNumber = regexp.MustCompile(`^[+-]?(?:[0-9]+(?:\.[0-9]*)?|\.[0-9]+)(?:[eE][+-]?[0-9]+)?$`)

func (p Plot) valid() bool {
	if !plotField.MatchString(p.Field) || len(p.Unit) > 64 || len(utf16.Encode([]rune(p.Unit))) > 16 ||
		strings.IndexFunc(p.Unit, func(r rune) bool { return unicode.IsControl(r) || unicode.In(r, unicode.Cf, unicode.Zl, unicode.Zp) }) >= 0 {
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
