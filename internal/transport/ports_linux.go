package transport

import (
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

var linuxPortName = regexp.MustCompile(`^(ttyS|ttyHS|ttyUSB|ttyACM|ttyAMA|ttyO|ttymxc|rfcomm)[0-9]+$`)

// serial.GetPortsList opens ttyS and ttyHS to test availability on Linux.
// A refresh (including read-only MCP) must never probe a device by opening it.
func portNames() ([]string, error) { return linuxPorts(os.DirFS("/dev")) }

func linuxPorts(dev fs.FS) ([]string, error) {
	entries, err := fs.ReadDir(dev, ".")
	if err != nil {
		return nil, err
	}
	names := []string{}
	for _, entry := range entries {
		if entry.Type()&fs.ModeCharDevice != 0 && linuxPortName.MatchString(entry.Name()) {
			names = append(names, "/dev/"+entry.Name())
		}
	}
	return names, nil
}

func portMetadata(names []string) map[string]PortInfo {
	info := make(map[string]PortInfo, len(names))
	for _, name := range names {
		info[name] = sysfsPort("/sys", name)
	}
	return info
}

func sysfsPort(root, name string) PortInfo {
	tty := filepath.Base(name)
	if !strings.HasPrefix(tty, "ttyACM") && !strings.HasPrefix(tty, "ttyUSB") {
		return PortInfo{}
	}
	device, err := filepath.EvalSymlinks(filepath.Join(root, "class/tty", tty, "device"))
	if err != nil {
		return PortInfo{}
	}
	// ttyUSB has a serial-port child below the USB interface. Never
	// continue up the tree looking for missing attributes on a hub.
	if filepath.Base(device) == tty {
		device = filepath.Dir(device)
	}
	usb := filepath.Dir(device)
	if !strings.HasPrefix(usb, filepath.Join(root, "devices")+"/") {
		return PortInfo{}
	}
	dir, err := os.OpenRoot(usb)
	if err != nil {
		return PortInfo{}
	}
	defer dir.Close()
	read := func(attr string) string {
		f, err := dir.Open(attr)
		if err != nil {
			return ""
		}
		defer f.Close()
		data, err := io.ReadAll(io.LimitReader(f, 514))
		if err != nil || len(data) > 513 {
			return ""
		}
		return strings.TrimSuffix(string(data), "\n")
	}
	iface := read(filepath.Join(filepath.Base(device), "bInterfaceNumber"))
	if hexID(iface, 2) == "" {
		return PortInfo{}
	}
	return PortInfo{Product: read("product"), Serial: read("serial"), VID: read("idVendor"), PID: read("idProduct"), Interface: iface}
}
