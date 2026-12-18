package transport

import (
	"errors"
	"strings"
	"testing"
)

func TestSerialBindingRefusesAmbiguityAndPortReuse(t *testing.T) {
	a := PortInfo{Name: "COM7", VID: "10C4", PID: "EA60", Serial: "board-A82E4", Interface: "00", Product: "CP210x"}
	b := a
	b.Name, b.Serial = "COM8", "board-B82E4"
	key, err := BindSerial(a.Name, []PortInfo{a, b})
	if err != nil || len(key) != 64 || strings.Contains(key, a.Serial) {
		t.Fatal("invalid binding", err)
	}
	moved, duplicate, blank, pid, other, swap := a, a, a, a, a, b
	moved.Name = "COM9"
	duplicate.Name = "COM10"
	blank.Serial = ""
	pid.PID = "EA61"
	other.Interface = "01"
	swap.Name = a.Name
	for _, tc := range []struct {
		name  string
		ports []PortInfo
		ok    bool
	}{
		{"present", []PortInfo{b, a}, true},
		{"other interface also present", []PortInfo{a, {Name: "COM9", VID: a.VID, PID: a.PID, Serial: a.Serial, Interface: "01"}}, true},
		{"absent", nil, false},
		{"only B", []PortInfo{b}, false},
		{"same COM and suffix", []PortInfo{swap}, false},
		{"same COM and A moved", []PortInfo{swap, moved}, false},
		{"missing serial", []PortInfo{blank}, false},
		{"duplicate identity", []PortInfo{a, duplicate}, false},
		{"ambiguous port", []PortInfo{a, swap}, false},
		{"bootloader", []PortInfo{pid}, false},
		{"interface changed", []PortInfo{other}, false},
		{"moved requires manual port selection", []PortInfo{moved}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := CheckSerialBinding(a.Name, key, tc.ports)
			if tc.ok && err != nil || !tc.ok && !errors.Is(err, ErrSerialIdentity) {
				t.Fatalf("unexpected result %v", err)
			}
			if err != nil && (strings.Contains(err.Error(), a.Serial) || strings.Contains(err.Error(), key)) {
				t.Fatal("identity leaked")
			}
		})
	}
	if err := CheckSerialBinding(moved.Name, key, []PortInfo{moved}); err != nil {
		t.Fatal(err)
	}
	for _, p := range []PortInfo{blank, {Name: "COM7", Serial: "x"}, {Name: "COM7", Serial: "x", VID: a.VID, PID: a.PID, Interface: "bad"}} {
		if _, err := BindSerial(p.Name, []PortInfo{p}); !errors.Is(err, ErrSerialIdentity) {
			t.Fatal("accepted incomplete identity", p)
		}
	}
}

func TestSerialBindingCompatibility(t *testing.T) {
	p := PortInfo{Name: "COM7", VID: "10c4", PID: "ea60", Serial: "board-A82E4", Interface: "00", Product: "USB Serial"}
	const key = "37897ce08fd80cc2ff333b720c84a918fc202085875c749eaa3c8d018d3c3fba"
	if err := CheckSerialBinding(p.Name, key, []PortInfo{p}); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{"", "invalid", key[:63], strings.Repeat("0", 64)} {
		if err := CheckSerialBinding(p.Name, bad, []PortInfo{p}); !errors.Is(err, ErrSerialIdentity) {
			t.Fatal("invalid key accepted")
		}
	}
	unknown := p
	unknown.Name, unknown.Interface = "COM8", ""
	if _, err := BindSerial(p.Name, []PortInfo{p, unknown}); !errors.Is(err, ErrSerialIdentity) {
		t.Fatal("unknown sibling interface must not disambiguate")
	}
}
