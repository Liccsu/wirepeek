//go:build linux || darwin

package selectedfile

import (
	"os"
	"path/filepath"
	"testing"

	"golang.org/x/sys/unix"
)

func TestOpenDoesNotFollowReplacements(t *testing.T) {
	d := t.TempDir()
	p := filepath.Join(d, "fw.elf")
	if err := os.WriteFile(p, []byte("file"), 0600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(d, "link.elf")
	if err := os.Symlink(p, link); err != nil {
		t.Fatal(err)
	}
	if f, err := openSelected(link); err == nil {
		f.Close()
		t.Fatal("followed replaced file")
	}
	f, err := openSelected(p)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	flags, err := unix.FcntlInt(f.Fd(), unix.F_GETFL, 0)
	if err != nil || flags&unix.O_NONBLOCK == 0 {
		t.Fatal(flags, err)
	}
}
