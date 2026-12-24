package transport

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
)

func TestBoundOpenAlwaysChecksBeforeDriver(t *testing.T) {
	p := PortInfo{Name: "COM7", VID: "10C4", PID: "EA60", Serial: "board-A82E4", Interface: "00"}
	p.clean()
	if p.Binding == "" {
		t.Fatal("no binding offered")
	}
	c := Config{Kind: "serial", Port: p.Name, SerialBinding: p.Binding}
	var scans, opens int
	var scanErr error
	ports := []PortInfo{p}
	scan := func() ([]PortInfo, error) { scans++; return ports, scanErr }
	driverErr := errors.New("mock driver")
	driver := func(Config) (serialPort, error) { opens++; return nil, driverErr }
	attempt := func(want error) {
		t.Helper()
		if _, err := openCheckedSerial(t.Context(), c, scan, driver); !errors.Is(err, want) {
			t.Fatalf("got %v, want %v", err, want)
		}
	}
	attempt(driverErr)
	ports[0].Serial = "board-B82E4"
	attempt(ErrSerialIdentity)
	ports = []PortInfo{p}
	scanErr = errors.New("private enumeration error")
	attempt(ErrSerialIdentity)
	scanErr = nil
	ctx, cancel := context.WithCancel(t.Context())
	if _, err := openCheckedSerial(ctx, c, func() ([]PortInfo, error) { cancel(); return ports, nil }, driver); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if scans != 3 || opens != 1 {
		t.Fatal(scans, opens)
	}
	c.SerialBinding = ""
	attempt(driverErr)
	if scans != 3 || opens != 2 {
		t.Fatal("legacy link changed", scans, opens)
	}
}

func TestSerialBindingConfig(t *testing.T) {
	for _, value := range []string{"null", `""`, `"bad"`, `"ABCDEF"`, `{}`} {
		var c Config
		if err := json.Unmarshal([]byte(`{"serialBinding":`+value+`}`), &c); err == nil {
			t.Fatal("accepted malformed binding", value)
		}
	}
	key := SerialBinding(strings.Repeat("a", 64))
	c := Config{Kind: "tcp-client", Address: "127.0.0.1:80", ReconnectMS: 100, SerialBinding: key}
	if !errors.Is(c.Validate(), ErrSerialIdentity) {
		t.Fatal("binding accepted for TCP")
	}
	c.Kind = "serial"
	c.Port, c.Baud, c.DataBits, c.Parity, c.StopBits = "COM7", 115200, 8, "none", "1"
	if err := c.Validate(); err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(c.Metadata())
	if strings.Contains(string(raw), string(key)) {
		t.Fatal("digest in recording metadata")
	}
}

type setupTestPort struct {
	serialPort
	closed int
}

func (p *setupTestPort) Close() error { p.closed++; return nil }

func TestBoundOpenRechecksBeforePublishing(t *testing.T) {
	info := PortInfo{Name: "COM7", VID: "10C4", PID: "EA60", Serial: "board-A", Interface: "00"}
	info.clean()
	cfg := Config{Kind: "serial", Port: info.Name, SerialBinding: info.Binding}
	for _, replace := range []bool{false, true} {
		current := info
		driver := &setupTestPort{}
		p, err := openCheckedSerial(t.Context(), cfg, func() ([]PortInfo, error) { return []PortInfo{current}, nil }, func(Config) (serialPort, error) {
			if replace {
				current.Serial = "board-B"
			}
			return driver, nil
		})
		if replace {
			if !errors.Is(err, ErrSerialIdentity) || p != nil || driver.closed != 1 {
				t.Fatal("replacement published or handle leaked", p, err, driver.closed)
			}
		} else if err != nil || p != driver || driver.closed != 0 {
			t.Fatal("unchanged device refused", err)
		}
	}
}
