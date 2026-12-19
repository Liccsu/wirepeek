package selectedfile

import (
	"errors"
	"io"
	"os"
)

// Stable exposes only reads of the descriptor checked at open. Call Check
// before publishing results. Metadata checks cannot exclude a writer that
// both edits in place and deliberately restores the original timestamps.
type Stable struct {
	io.ReaderAt
	path string
	file *os.File
	info os.FileInfo
}

var errChanged = errors.New("请选择可读取且没有变化的普通文件，不支持链接")

func OpenStable(path string) (*Stable, error) {
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() || info.Size() < 0 {
		return nil, errChanged
	}
	f, err := openSelected(path)
	if err != nil {
		return nil, errChanged
	}
	s := &Stable{ReaderAt: f, path: path, file: f, info: info}
	if err := s.Check(); err != nil {
		f.Close()
		return nil, err
	}
	return s, nil
}

func (s *Stable) Size() int64  { return s.info.Size() }
func (s *Stable) Close() error { return s.file.Close() }

func (s *Stable) Check() error {
	same := func(info os.FileInfo, err error) bool {
		return err == nil && info.Mode().IsRegular() && os.SameFile(s.info, info) && info.Size() == s.info.Size() && info.ModTime().Equal(s.info.ModTime())
	}
	if !same(s.file.Stat()) || !same(os.Lstat(s.path)) {
		return errChanged
	}
	return nil
}
