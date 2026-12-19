package firmware

import (
	"context"
	"errors"
	"path/filepath"
	"strings"

	"github.com/Liccsu/wirepeek/internal/selectedfile"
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
	data, err := selectedfile.Read(ctx, path, 52, MaxSize, errRead)
	if err != nil {
		return Result{}, err
	}
	return resolve(ctx, data, addresses, c)
}
