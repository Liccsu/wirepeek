//go:build !linux && !darwin

package selectedfile

import "os"

func openSelected(path string) (*os.File, error) { return os.Open(path) }
