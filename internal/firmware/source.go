package firmware

import (
	"bytes"
	"context"
	"crypto/md5"
	"crypto/sha256"
	"errors"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/Liccsu/wirepeek/internal/selectedfile"
)

var errSource = errors.New("请选择与定位结果同名的普通源码文件（最大 4 MiB），不支持链接、含 NUL 字节的内容或越界行号")

// CheckSource compares an explicitly selected local file with DW_LNCT_MD5.
// A matching checksum is a revision hint only. Never derive a path from ELF.
func (m Match) CheckSource(ctx context.Context, path string) (string, error) {
	revision, err := m.InspectSource(ctx, path)
	return revision.Comparison, err
}

// SourceRevision binds an editor confirmation to the bytes read, even when
// the compiler omitted its checksum. Keep this value local to the dialog.
type SourceRevision struct {
	Comparison string
	digest     [32]byte
}

func (m Match) InspectSource(ctx context.Context, path string) (SourceRevision, error) {
	name, number, ok := strings.Cut(m.Source, ":")
	line, err := strconv.ParseUint(number, 10, 32)
	if m.Status != "matched" || !ok || name != filepath.Base(path) || err != nil || line == 0 {
		return SourceRevision{}, errSource
	}
	data, err := selectedfile.Read(ctx, path, 1, 4<<20, errSource)
	if err != nil {
		return SourceRevision{}, err
	}
	if bytes.IndexByte(data, 0) >= 0 || line > uint64(1+bytes.Count(data[:len(data)-1], []byte{'\n'})) {
		return SourceRevision{}, errSource
	}
	if err := ctx.Err(); err != nil {
		return SourceRevision{}, err
	}
	revision := SourceRevision{Comparison: "unknown", digest: sha256.Sum256(data)}
	if m.sourceMD5 == [16]byte{} {
		return revision, ctx.Err()
	}
	h := md5.New()
	if _, err := h.Write(data); err != nil {
		return revision, ctx.Err()
	}
	if err := ctx.Err(); err != nil {
		return SourceRevision{}, err
	}
	if bytes.Equal(h.Sum(nil), m.sourceMD5[:]) {
		revision.Comparison = "equal"
	} else {
		revision.Comparison = "different"
	}
	return revision, ctx.Err()
}
