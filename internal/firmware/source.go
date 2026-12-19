package firmware

import (
	"bytes"
	"context"
	"crypto/md5"
	"errors"
	"path/filepath"
	"strconv"
	"strings"
)

var errSource = errors.New("请选择与定位结果同名的普通源码文件（最大 4 MiB），不支持链接、含 NUL 字节的内容或越界行号")

// CheckSource compares an explicitly selected local file with DW_LNCT_MD5.
// A matching checksum is a revision hint only. Never derive a path from ELF.
func (m Match) CheckSource(ctx context.Context, path string) (string, error) {
	name, number, ok := strings.Cut(m.Source, ":")
	line, err := strconv.ParseUint(number, 10, 32)
	if m.Status != "matched" || !ok || name != filepath.Base(path) || err != nil || line == 0 {
		return "", errSource
	}
	data, err := readSelected(ctx, path, 1, 4<<20, errSource)
	if err != nil {
		return "", err
	}
	if bytes.IndexByte(data, 0) >= 0 || line > uint64(1+bytes.Count(data[:len(data)-1], []byte{'\n'})) {
		return "", errSource
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if m.sourceMD5 == [16]byte{} {
		return "unknown", nil
	}
	h := md5.New()
	if _, err := h.Write(data); err != nil {
		return "unknown", nil
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if bytes.Equal(h.Sum(nil), m.sourceMD5[:]) {
		return "equal", nil
	}
	return "different", nil
}
