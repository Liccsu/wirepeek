package transport

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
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

func TestSysfsPortInfo(t *testing.T) {
	root := t.TempDir()
	put := func(path, value string) {
		file := filepath.Join(root, path)
		if err := os.MkdirAll(filepath.Dir(file), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(file, []byte(value+"\n"), 0644); err != nil {
			t.Fatal(err)
		}
	}
	usb := "devices/hub/1-2/"
	put("devices/hub/serial", "NOT-A-BOARD")
	put(usb+"idVendor", "10c4")
	put(usb+"idProduct", "ea60")
	put(usb+"product", "CP210x")
	put(usb+"1-2:1.0/bInterfaceNumber", "00")
	put(usb+"1-2:1.1/bInterfaceNumber", "01")
	put(usb+"1-2:1.1/ttyUSB0/port_number", "0")
	link := func(name, dir string) {
		class := filepath.Join(root, "class/tty", name)
		if err := os.MkdirAll(class, 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(filepath.Join(root, dir), filepath.Join(class, "device")); err != nil {
			t.Fatal(err)
		}
	}
	link("ttyUSB0", usb+"1-2:1.1/ttyUSB0")
	link("ttyACM0", usb+"1-2:1.0")
	link("ttyUSB1", "class/tty")
	if got := sysfsPort(root, "/dev/ttyUSB0"); got.Serial != "" || got.Interface != "01" || got.Product != "CP210x" {
		t.Fatal(got)
	}
	put(usb+"serial", "board-A")
	if got := sysfsPort(root, "/dev/ttyACM0"); got.Serial != "board-A" || got.Interface != "00" || got.VID != "10c4" || got.PID != "ea60" {
		t.Fatal(got)
	}
	put(usb+"serial", strings.Repeat("a", 4096))
	if got := sysfsPort(root, "/dev/ttyACM0"); got.Serial != "" {
		t.Fatal(got)
	}
	for _, name := range []string{"/dev/ttyUSB1", "/dev/ttyUSB2", "/dev/ttyS0"} {
		if got := sysfsPort(root, name); got != (PortInfo{}) {
			t.Fatal(got)
		}
	}
}
