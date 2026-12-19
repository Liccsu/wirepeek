// Package selectedfile reads bounded regular files from native pickers.
package selectedfile

import (
	"context"
	"io"
	"os"
)

// Read checks the opened file against the user's selection and returns
// a caller-provided error without leaking paths to the web view.
func Read(ctx context.Context, path string, minimum, maximum int64, invalid error) ([]byte, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() || info.Size() < minimum || info.Size() > maximum {
		return nil, invalid
	}
	f, err := openSelected(path)
	if err != nil {
		return nil, invalid
	}
	defer f.Close()
	same := func() bool {
		current, err := f.Stat()
		return err == nil && os.SameFile(info, current) && info.Size() == current.Size() && info.ModTime().Equal(current.ModTime())
	}
	if !same() {
		return nil, invalid
	}
	data := make([]byte, info.Size())
	for pos := 0; pos < len(data); {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		end := min(len(data), pos+(1<<20))
		if _, err := io.ReadFull(f, data[pos:end]); err != nil {
			return nil, invalid
		}
		pos = end
	}
	if !same() {
		return nil, invalid
	}
	return data, ctx.Err()
}
