package firmware

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

func TestSelectedFile(t *testing.T) {
	var c Cache
	ctx := context.Background()
	p := filepath.Join(t.TempDir(), "Test.AXF")
	b := image(t)
	put := func() {
		if err := os.WriteFile(p, b, 0600); err != nil {
			t.Fatal(err)
		}
	}
	put()
	a := []uint32{0x08001234}
	first, e := c.Load(ctx, p, a)
	if e != nil || first.Matches[0].Name != "handler" {
		t.Fatal(first, e)
	}
	first.Matches[0].Name = "changed"
	again, e := c.Load(ctx, p, a)
	if e != nil || again.Matches[0].Name != "handler" {
		t.Fatal(again, e)
	}
	a[0] = 0x08001240
	other, e := c.Load(ctx, p, a)
	if e != nil || other.Matches[0].Name != "second" {
		t.Fatal(other, e)
	}
	copy(b[329:], "newer\x00")
	put()
	updated, e := c.Load(ctx, p, a)
	if e != nil || updated.Matches[0].Name != "newer" || updated.SHA256 == first.SHA256 {
		t.Fatal(updated, e)
	}
	if err := os.Truncate(p, MaxSize+1); err != nil {
		t.Fatal(err)
	}
	if _, e = c.Load(ctx, p, a); e == nil {
		t.Fatal("oversize")
	}
	for _, name := range []string{"dir.elf", "bad.txt", "link.elf"} {
		path := filepath.Join(t.TempDir(), name)
		var err error
		switch name {
		case "dir.elf":
			err = os.Mkdir(path, 0700)
		case "bad.txt":
			err = os.WriteFile(path, b, 0600)
		case "link.elf":
			put()
			if err = os.Symlink(p, path); err != nil {
				continue
			}
		}
		if err != nil {
			t.Fatal(err)
		}
		if _, e = c.Load(ctx, path, a); e == nil {
			t.Fatal(name)
		}
	}
}
