//go:build !windows || !amd64

package transport

import "runtime"

// openocdName is the executable the OpenOCD backends look for.
func openocdName() string {
	if runtime.GOOS == "windows" {
		return "openocd.exe"
	}
	return "openocd"
}

// bundledOpenOCD reports no embedded backend; these platforms fall back to
// an explicit path, WIREPEEK_OPENOCD, a sibling executable, or PATH.
func bundledOpenOCD() (string, error) { return "", nil }
