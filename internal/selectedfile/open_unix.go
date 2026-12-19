//go:build linux || darwin

package selectedfile

import (
	"os"

	"golang.org/x/sys/unix"
)

func openSelected(path string) (*os.File, error) {
	// Refuse a symlink swapped in after Lstat and avoid waiting on a FIFO.
	return os.OpenFile(path, os.O_RDONLY|unix.O_NONBLOCK|unix.O_NOFOLLOW|unix.O_NOCTTY, 0)
}
