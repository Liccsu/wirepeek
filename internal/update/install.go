package update

import (
	"archive/tar"
	"archive/zip"
	"compress/gzip"
	"context"
	"debug/buildinfo"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

var invalid = errors.New("更新包校验失败，已停止安装。")

// Never extract archive paths. Stream only the expected top-level file into a
// fresh temporary file in the executable's directory.
func extract(src *os.File, dst io.Writer, name string) error {
	const limit = 256 << 20
	copyFile := func(r io.Reader, size int64) error {
		if size <= 0 || size > limit {
			return invalid
		}
		n, err := io.Copy(dst, io.LimitReader(r, size+1))
		if err != nil || n != size {
			return invalid
		}
		return nil
	}
	if strings.HasSuffix(name, ".exe") {
		size, err := src.Seek(0, io.SeekEnd)
		if err != nil {
			return err
		}
		z, err := zip.NewReader(src, size)
		if err != nil {
			return invalid
		}
		for _, f := range z.File {
			if f.Name != name || !f.Mode().IsRegular() {
				continue
			}
			r, err := f.Open()
			if err != nil {
				return invalid
			}
			defer r.Close()
			return copyFile(r, int64(f.UncompressedSize64))
		}
		return invalid
	}
	if _, err := src.Seek(0, io.SeekStart); err != nil {
		return err
	}
	gz, err := gzip.NewReader(src)
	if err != nil {
		return invalid
	}
	defer gz.Close()
	tr := tar.NewReader(io.LimitReader(gz, limit))
	for {
		f, err := tr.Next()
		if err != nil {
			return invalid
		}
		if f.Name == name && f.Typeflag == tar.TypeReg {
			return copyFile(tr, f.Size)
		}
	}
}

func isWirePeek(path string) bool {
	info, err := buildinfo.ReadFile(path)
	if err != nil || info.Path != "github.com/Liccsu/wirepeek" {
		return false
	}
	var osName, arch string
	for _, setting := range info.Settings {
		switch setting.Key {
		case "GOOS":
			osName = setting.Value
		case "GOARCH":
			arch = setting.Value
		}
	}
	return osName == runtime.GOOS && arch == runtime.GOARCH
}

func (c *Client) Install(ctx context.Context, r Release) error {
	_, err := c.InstallWithSource(ctx, r)
	return err
}

// InstallWithSource reports the source whose verified bytes were installed.
func (c *Client) InstallWithSource(ctx context.Context, r Release) (string, error) {
	if !r.Available || !r.Installable || r.asset.Name == "" || r.asset.Name != archiveName() ||
		!stable.MatchString(r.Latest) || r.asset.Size <= 0 || r.asset.Size > maxArchive {
		return "", invalid
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Minute)
	defer cancel()
	archive, err := os.CreateTemp("", "wirepeek-*.download")
	if err != nil {
		return "", err
	}
	defer os.Remove(archive.Name())
	defer archive.Close()
	name, err := c.download(ctx, r, archive)
	if err != nil {
		return "", err
	}
	if err := c.installArchive(ctx, archive); err != nil {
		return "", err
	}
	return name, nil
}

func (c *Client) installArchive(ctx context.Context, archive *os.File) error {
	tmp, err := os.CreateTemp(filepath.Dir(c.path), ".wirepeek-*.new")
	if err != nil {
		return errors.New("无法写入程序目录，请从发布记录手动安装。")
	}
	defer os.Remove(tmp.Name())
	err = extract(archive, tmp, executable())
	if err == nil {
		err = tmp.Chmod(c.original.Mode().Perm() & 0755)
	}
	if err == nil {
		err = tmp.Sync()
	}
	if closeErr := tmp.Close(); err == nil {
		err = closeErr
	}
	if err != nil || !isWirePeek(tmp.Name()) {
		return invalid
	}
	current, err := os.Lstat(c.path)
	if err != nil || !os.SameFile(current, c.original) || ctx.Err() != nil {
		return errors.New("主程序已变化或更新超时，请重新启动后再试。")
	}
	return replace(tmp.Name(), c.path)
}

func replace(next, path string) error {
	if runtime.GOOS != "windows" {
		return os.Rename(next, path)
	}
	// Windows can rename a running executable but cannot replace it in place.
	// Retain one backup and never overwrite an unrelated file.
	backup := path + ".previous"
	if st, err := os.Lstat(backup); !os.IsNotExist(err) && (err != nil || !st.Mode().IsRegular() || !isWirePeek(backup)) {
		return errors.New("备份路径已被占用，请从发布记录手动安装。")
	}
	if err := os.Rename(path, backup); err != nil {
		return err
	}
	if err := os.Rename(next, path); err != nil {
		if rollback := os.Rename(backup, path); rollback != nil {
			return fmt.Errorf("请将 %s 恢复为原程序：%w", backup, rollback)
		}
		return err
	}
	return nil
}
