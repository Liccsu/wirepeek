//go:build !windows

package transport

import (
	"fmt"
	"runtime"
	"strings"
	"syscall"
	"time"

	"go.bug.st/serial"
)

func openSerial(c Config) (serialPort, error) {
	signals := &serial.ModemOutputBits{DTR: c.DTR, RTS: c.RTS}
	// Linux PTY slaves implement termios but have no modem pins.
	if runtime.GOOS == "linux" && strings.HasPrefix(c.Port, "/dev/pts/") {
		if c.DTR || c.RTS {
			return nil, fmt.Errorf("%s: PTY has no DTR/RTS: %w", c.Port, syscall.ENOTTY)
		}
		signals = nil
	}
	p, err := serial.Open(c.Port, &serial.Mode{
		BaudRate: c.Baud, DataBits: c.DataBits, Parity: parities[c.Parity],
		StopBits: stops[c.StopBits], InitialStatusBits: signals,
	})
	if err != nil {
		return nil, err
	}
	if err = p.SetReadTimeout(100 * time.Millisecond); err != nil {
		return nil, serialSetupError(err, p.Close())
	}
	return protectSerial(p), nil
}

func platformCode(syscall.Errno) (string, string) { return "", "" }
