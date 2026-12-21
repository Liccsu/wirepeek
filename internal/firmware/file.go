package firmware

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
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

func readImage(ctx context.Context, path string) ([]byte, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	ext := strings.ToLower(filepath.Ext(path))
	if ext != ".elf" && ext != ".axf" {
		return nil, errRead
	}
	return selectedfile.Read(ctx, path, 52, MaxSize, errRead)
}

// FileSHA256 binds a manual review even when there is no usable PC. This
// identifies the supplied bytes, without making a claim about ELF validity.
func FileSHA256(ctx context.Context, path string) (string, error) {
	data, err := readImage(ctx, path)
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("%x", sha256.Sum256(data)), ctx.Err()
}

func (c *Cache) Load(ctx context.Context, path string, addresses []uint32) (Result, error) {
	data, err := readImage(ctx, path)
	if err != nil {
		return Result{}, err
	}
	return resolve(ctx, data, addresses, c)
}

// FileIdentity reads the digest and GNU note from the same bounded image.
// Identifying a build does not require an address, symbols or DWARF.
func FileIdentity(ctx context.Context, path string) (Result, error) {
	data, err := readImage(ctx, path)
	if err != nil {
		return Result{}, err
	}
	sections, namesIndex, err := imageSections(data)
	if err != nil {
		return Result{}, errors.New("需要 ARM 小端 ELF32 可执行文件和有效的节表")
	}
	return Result{
		SHA256:  fmt.Sprintf("%x", sha256.Sum256(data)),
		BuildID: buildID(data, sections, namesIndex),
	}, ctx.Err()
}
