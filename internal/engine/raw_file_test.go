package engine

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestSearchRawFileStability(t *testing.T) {
	data := bytes.Repeat([]byte("a"), 128<<10)
	copy(data, "target")
	copy(data[65534:], "target")
	copy(data[len(data)-6:], "target")
	idx := rawTestIndex(data, 3)
	for _, mode := range []string{"plain", "indexed", "replace", "append", "truncate", "rewrite", "add index", "replace index", "remove index", "rewrite index", "cancel"} {
		t.Run(mode, func(t *testing.T) {
			p := filepath.Join(t.TempDir(), "secret.raw")
			side := p + indexSuffix
			write := func(path string, b []byte) {
				t.Helper()
				if e := os.WriteFile(path, b, 0600); e != nil {
					t.Fatal(e)
				}
			}
			write(p, data)
			indexed := mode == "indexed" || strings.HasSuffix(mode, " index") && mode != "add index"
			if indexed {
				write(side, idx)
			}
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			var last int64
			r, err := SearchRawFile(ctx, p, []byte("target"), func(n, size int64) {
				if n <= last || size != int64(len(data)) {
					t.Fatal(n, size)
				}
				last = n
				if n != 65536 {
					return
				}
				replace := func(name string, b []byte) {
					if e := os.Rename(name, name+".old"); e != nil {
						if runtime.GOOS == "windows" && name == p && errors.Is(e, syscall.Errno(32)) { // ERROR_SHARING_VIOLATION
							t.Skip("open handle prevents replacement", e)
						}
						t.Fatal(e)
					}
					write(name, b)
				}
				switch mode {
				case "replace":
					replace(p, bytes.Repeat([]byte("b"), len(data)))
				case "append":
					write(p, append(bytes.Clone(data), '!'))
				case "truncate":
					write(p, data[:65536])
				case "rewrite":
					write(p, bytes.Repeat([]byte("b"), len(data)))
					if e := os.Chtimes(p, time.Unix(1, 0), time.Unix(1, 0)); e != nil {
						t.Fatal(e)
					}
				case "add index":
					write(side, idx)
				case "replace index":
					replace(side, idx)
				case "remove index":
					if e := os.Remove(side); e != nil {
						t.Fatal(e)
					}
				case "rewrite index":
					info, e := os.Stat(side)
					if e != nil {
						t.Fatal(e)
					}
					write(side, rawTestIndex(data, 65536))
					if e = os.Chtimes(side, info.ModTime(), info.ModTime()); e != nil {
						t.Fatal(e)
					}
				case "cancel":
					cancel()
				}
			})
			if mode == "plain" || mode == "indexed" {
				want := []int64{0, 65534, int64(len(data) - 6)}
				if indexed {
					want = want[1:]
				}
				if err != nil || r.Indexed != indexed || r.Size != int64(len(data)) || last != r.Size || !slices.Equal(r.Offsets, want) || r.Count != int64(len(want)) {
					t.Fatal(r, err)
				}
				return
			}
			if mode == "cancel" && err != context.Canceled {
				t.Fatal(err)
			}
			if err == nil || strings.Contains(err.Error(), "secret") || r.Count != 0 || len(r.Offsets) > 0 {
				t.Fatal(r, err)
			}
		})
	}
}

func TestSearchRawFileInput(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "sample.raw")
	if e := os.WriteFile(path, nil, 0600); e != nil {
		t.Fatal(e)
	}
	scan := func(p string) error { _, err := SearchRawFile(t.Context(), p, []byte("x"), nil); return err }
	if scan(path) != nil || scan(dir) == nil || scan(path+"missing") == nil {
		t.Fatal("regular file guard")
	}
	if e := os.WriteFile(path+indexSuffix, nil, 0600); e != nil {
		t.Fatal(e)
	}
	if scan(path) == nil {
		t.Fatal("unfinished index")
	}
	if e := os.Remove(path + indexSuffix); e != nil {
		t.Fatal(e)
	}
	if os.Symlink(path, path+".link") == nil {
		if scan(path+".link") == nil {
			t.Fatal("raw symlink")
		}
		if e := os.Symlink(path, path+indexSuffix); e != nil {
			t.Fatal(e)
		}
		if scan(path) == nil {
			t.Fatal("index symlink")
		}
	}
}
