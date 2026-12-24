//go:build !windows && !linux

package transport

func openSerial(c Config) (serialPort, error) {
	return unixSerialSlots.open(c, openNativeSerial)
}
