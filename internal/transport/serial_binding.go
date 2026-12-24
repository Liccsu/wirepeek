package transport

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"strings"
)

// ErrSerialIdentity is deliberately generic. Never put a serial number or a
// saved digest into diagnostics, recording metadata or a connection error.
var ErrSerialIdentity = errors.New("SERIAL_IDENTITY: 无法唯一核对串口设备，请刷新并手动核对端口、序列号和接口")

// A missing key preserves legacy behavior. Explicit empty, null or malformed
// values must never silently turn a bound profile into an unbound one.
type SerialBinding string

func (b SerialBinding) valid() bool {
	if len(b) != 2*sha256.Size || strings.ToLower(string(b)) != string(b) {
		return false
	}
	_, err := hex.DecodeString(string(b))
	return err == nil
}

func (b *SerialBinding) UnmarshalJSON(data []byte) error {
	var key string
	if json.Unmarshal(data, &key) != nil || !SerialBinding(key).valid() {
		return ErrSerialIdentity
	}
	*b = SerialBinding(key)
	return nil
}

// BindSerial derives a stable comparison key for the explicitly selected
// port. This avoids storing the raw serial, but cannot authenticate hardware
// or hide a guessable serial from someone who can read the digest.
func BindSerial(port string, ports []PortInfo) (string, error) {
	var selected PortInfo
	for _, p := range ports {
		if p.Name != port {
			continue
		}
		if selected.Name != "" {
			return "", ErrSerialIdentity
		}
		selected = p
	}
	if selected.DisplayOnly || port == "" || selected.Serial == "" || descriptor(selected.Serial) == "" ||
		hexID(selected.VID, 4) == "" || hexID(selected.PID, 4) == "" ||
		(selected.Interface != "" && hexID(selected.Interface, 2) == "") {
		return "", ErrSerialIdentity
	}
	selected.clean()
	for _, p := range ports {
		if p.Name == port || p.Serial != selected.Serial {
			continue
		}
		// Distinct, explicitly numbered interfaces can share a USB serial.
		other := hexID(p.Interface, 2)
		if other == "" || selected.Interface == "" || other == selected.Interface {
			return "", ErrSerialIdentity
		}
	}
	return string(selected.Binding), nil
}

func (selected PortInfo) comparisonKey() SerialBinding {
	if selected.DisplayOnly || selected.VID == "" || selected.PID == "" || selected.Serial == "" {
		return ""
	}
	// USB IDs have fixed widths. The final serial cannot contain NUL.
	sum := sha256.Sum256([]byte("wirepeek-usb-v1\x00" + selected.VID + selected.PID + "\x00" + selected.Interface + "\x00" + selected.Serial))
	return SerialBinding(hex.EncodeToString(sum[:]))
}

// CheckSerialBinding never substitutes a different path for the one the
// caller selected and authorized, even if the adapter moved to a new port.
func CheckSerialBinding(port, key string, ports []PortInfo) error {
	current, err := BindSerial(port, ports)
	if err != nil || current != key {
		return ErrSerialIdentity
	}
	return nil
}

// Re-enumerate for every attempt, including retries. Do not probe the device.
func openCheckedSerial(ctx context.Context, c Config, scan func() ([]PortInfo, error), open func(Config) (serialPort, error)) (serialPort, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if c.SerialBinding == "" {
		return open(c)
	}
	check := func() error {
		ports, err := scan()
		if err != nil || CheckSerialBinding(c.Port, string(c.SerialBinding), ports) != nil {
			return ErrSerialIdentity
		}
		return ctx.Err()
	}
	if err := check(); err != nil {
		return nil, err
	}
	p, err := open(c)
	if err != nil {
		return nil, err
	}
	// Enumeration and opening are separate operations. Do not publish a
	// writable connection if the port changed hands during driver setup.
	if err := check(); err != nil {
		return nil, serialSetupError(err, p.Close())
	}
	return p, nil
}
