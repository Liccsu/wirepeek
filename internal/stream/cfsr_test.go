package stream

import (
	"reflect"
	"testing"
)

func TestCortexM4CFSR(t *testing.T) {
	c := Capture{TriggerID: 1, Lines: []Line{
		{ID: 1, Text: "HardFault CFSR=0x00008200 BFAR=0x4000390C"},
		{ID: 2, Text: "CFSR=0X80000000 CFSR=0x0 CFSR=0xffffffff"},
	}}
	h := c.WithRegisterHints().RegisterHints
	if len(h) != 5 || h[1].CortexM4 != nil || h[1].Value != "0x4000390C" {
		t.Fatal(h)
	}
	all := []string{"IACCVIOL", "DACCVIOL", "MUNSTKERR", "MSTKERR", "MLSPERR", "MMARVALID", "IBUSERR", "PRECISERR", "IMPRECISERR", "UNSTKERR", "STKERR", "LSPERR", "BFARVALID", "UNDEFINSTR", "INVSTATE", "INVPC", "NOCP", "UNALIGNED", "DIVBYZERO"}
	for _, tc := range []struct {
		index   int
		flags   []string
		unknown string
		valid   bool
	}{
		{0, []string{"PRECISERR", "BFARVALID"}, "", true},
		{2, []string{}, "0x80000000", false},
		{3, []string{}, "", false},
		{4, all, "0xFCF04044", true},
	} {
		x := h[tc.index].CortexM4
		if x == nil || !reflect.DeepEqual(x.Flags, tc.flags) || x.UnknownBits != tc.unknown || x.BFARValidBit != tc.valid {
			t.Fatalf("%d: %+v", tc.index, x)
		}
	}
}

func TestCortexM4FaultGroups(t *testing.T) {
	for raw, flag := range map[string]string{
		"0x00000002": "DACCVIOL",
		"0x00000020": "MLSPERR",
		"0x00000080": "MMARVALID",
		"0x00000400": "IMPRECISERR",
		"0x00008000": "BFARVALID",
		"0x00040000": "INVPC",
		"0x02000000": "DIVBYZERO",
	} {
		x := cortexM4Status(raw)
		if x == nil || len(x.Flags) != 1 || x.Flags[0] != flag || x.UnknownBits != "" || x.BFARValidBit != (flag == "BFARVALID") {
			t.Fatalf("%s: %+v", raw, x)
		}
	}
}
