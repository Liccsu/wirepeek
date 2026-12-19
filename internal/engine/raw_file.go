package engine

import (
	"bytes"
	"context"
	"errors"
	"os"

	"github.com/Liccsu/wirepeek/internal/selectedfile"
)

type FileMatches struct {
	RawMatches
	Size    int64
	Indexed bool
}

var errRawChanged = errors.New("日志或分界索引不可读、已变化或校验失败，请重新选择稳定的文件")

// SearchRawFile reads a user-selected regular log and only its adjacent
// .wpidx. No engine state, recorder, ports or active connection are touched.
func SearchRawFile(ctx context.Context, path string, needle []byte, progress func(done, size int64)) (FileMatches, error) {
	if err := ctx.Err(); err != nil {
		return FileMatches{}, err
	}
	raw, err := selectedfile.OpenStable(path)
	if err != nil {
		return FileMatches{}, err
	}
	defer raw.Close()
	side := path + indexSuffix
	info, err := os.Lstat(side)
	indexed := err == nil
	if !indexed && !errors.Is(err, os.ErrNotExist) {
		return FileMatches{}, errRawChanged
	}
	readIndexFile := func() ([]byte, error) {
		b, err := selectedfile.Read(ctx, side, 1, int64(maxIndexSize), errRawChanged)
		if err != nil {
			return nil, err
		}
		now, err := os.Lstat(side)
		if err != nil || !os.SameFile(info, now) || info.Size() != now.Size() || !info.ModTime().Equal(now.ModTime()) {
			return nil, errRawChanged
		}
		return b, nil
	}
	var index []byte
	if indexed {
		index, err = readIndexFile()
		if err != nil {
			return FileMatches{}, err
		}
	}
	size := raw.Size()
	result, err := ScanRaw(ctx, raw, size, index, needle, func(n int64) {
		if progress != nil {
			progress(n, size)
		}
	})
	if ctx.Err() != nil {
		return FileMatches{}, ctx.Err()
	}
	if err != nil {
		return FileMatches{}, errRawChanged
	}
	// Re-read the bounded sidecar, including same-size edits with restored
	// timestamps. An initially absent sidecar must still be absent.
	if indexed {
		current, err := readIndexFile()
		if err != nil {
			return FileMatches{}, err
		}
		if !bytes.Equal(current, index) {
			return FileMatches{}, errRawChanged
		}
	} else if _, err := os.Lstat(side); !errors.Is(err, os.ErrNotExist) {
		return FileMatches{}, errRawChanged
	}
	if err := raw.Check(); err != nil {
		return FileMatches{}, errRawChanged
	}
	if err := ctx.Err(); err != nil {
		return FileMatches{}, err
	}
	return FileMatches{RawMatches: result, Size: size, Indexed: indexed}, nil
}
