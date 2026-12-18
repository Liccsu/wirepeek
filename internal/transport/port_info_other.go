//go:build !windows && !linux

package transport

func portMetadata(names []string) map[string]PortInfo { return nil }
