package transport

import (
	"errors"
	"io/fs"
	"slices"
	"testing"
	"testing/fstest"
)

// Any attempt to open a device, even read-only, must fail the test.
type directoryOnly struct {
	fs.FS
	t *testing.T
}

func (d directoryOnly) Open(name string) (fs.File, error) {
	if name != "." {
		d.t.Fatalf("enumeration opened %q", name)
	}
	return d.FS.Open(name)
}

func TestPortScanNeverOpensCandidates(t *testing.T) {
	entries := fstest.MapFS{}
	for _, name := range []string{"ttyS0", "ttyHS12", "ttyUSB0", "ttyACM2", "ttyAMA0", "rfcomm5", "ttyO0", "ttymxc1", "tty", "ttyUSB0.bak", "notttyS1", "ttySx", "console"} {
		entries[name] = &fstest.MapFile{Mode: fs.ModeDevice | fs.ModeCharDevice}
	}
	entries["ttyUSB1"] = &fstest.MapFile{}
	entries["ttyUSB2"] = &fstest.MapFile{Mode: fs.ModeSymlink}
	entries["ttyUSB3"] = &fstest.MapFile{Mode: fs.ModeDevice}
	entries["ttyS4"] = &fstest.MapFile{Mode: fs.ModeDir}
	got, err := linuxPorts(directoryOnly{entries, t})
	want := []string{"/dev/rfcomm5", "/dev/ttyACM2", "/dev/ttyAMA0", "/dev/ttyHS12", "/dev/ttyO0", "/dev/ttyS0", "/dev/ttyUSB0", "/dev/ttymxc1"}
	if err != nil || !slices.Equal(got, want) {
		t.Fatal(got, err)
	}
}

func TestPortScanEmptyAndUnavailable(t *testing.T) {
	entries := fstest.MapFS{}
	got, err := linuxPorts(entries)
	if err != nil || got == nil || len(got) != 0 {
		t.Fatal(got, err)
	}
	missing, err := fs.Sub(entries, "missing")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = linuxPorts(missing); !errors.Is(err, fs.ErrNotExist) {
		t.Fatal(err)
	}
}
