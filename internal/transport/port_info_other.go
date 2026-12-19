//go:build !windows && !linux && !darwin

package transport

func portMetadata(names []string) map[string]PortInfo { return nil }
