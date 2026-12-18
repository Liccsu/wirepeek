//go:build !linux

package transport

import "go.bug.st/serial"

func portNames() ([]string, error) { return serial.GetPortsList() }
