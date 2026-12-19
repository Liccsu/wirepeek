//go:build !linux && !darwin

package firmware

import "os"

func openSelected(path string) (*os.File, error) { return os.Open(path) }
