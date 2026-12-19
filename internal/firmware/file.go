package firmware

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
)

// Cache holds only the last address list, file digest and matched labels.
// The desktop serializes access and supplies a native picker path.
type Cache struct {
	addresses []uint32
	result    Result
}

var errRead = errors.New("请选择可读取的 ELF 或 AXF 普通文件（最大 64 MiB），不支持链接")

func (c *Cache) Load(ctx context.Context, path string, addresses []uint32) (Result, error) {
	if err := ctx.Err(); err != nil {
		return Result{}, err
	}
	ext := strings.ToLower(filepath.Ext(path))
	if ext != ".elf" && ext != ".axf" {
		return Result{}, errRead
	}
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() || info.Size() < 52 || info.Size() > MaxSize {
		return Result{}, errRead
	}
	f, err := openSelected(path)
	if err != nil {
		return Result{}, errRead
	}
	defer f.Close()
	same := func() bool {
		current, err := f.Stat()
		return err == nil && os.SameFile(info, current) && info.Size() == current.Size() && info.ModTime().Equal(current.ModTime())
	}
	if !same() {
		return Result{}, errRead
	}
	data := make([]byte, info.Size())
	for pos := 0; pos < len(data); {
		if err := ctx.Err(); err != nil {
			return Result{}, err
		}
		end := min(len(data), pos+(1<<20))
		if _, err := io.ReadFull(f, data[pos:end]); err != nil {
			return Result{}, errRead
		}
		pos = end
	}
	if !same() {
		return Result{}, errRead
	}
	return resolve(ctx, data, addresses, c)
}
