package transport

import (
	"io/fs"
	"os"
	"regexp"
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
