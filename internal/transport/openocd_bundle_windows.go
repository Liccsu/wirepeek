//go:build windows && amd64

package transport

import (
	"crypto/sha256"
	"embed"
	"errors"
	"io"
	"os"
	"path/filepath"
)

// The bundled OpenOCD keeps the RTT backend self-contained: no user install, no
// interface/target .cfg files. It is the xPack 0.12.0 build; its jlink driver is
// libusb based, so it does not load any SEGGER DLL.
//
//go:embed thirdparty/openocd/windows-amd64/openocd.exe thirdparty/openocd/windows-amd64/libusb-1.0.dll thirdparty/openocd/windows-amd64/libftdi1.dll
var openocdBundle embed.FS

const openocdBundleRoot = "thirdparty/openocd/windows-amd64"

func openocdName() string { return "openocd.exe" }

// Explicit embed paths make a missing binary a build error.
func bundledOpenOCD() (string, error) {
	entries, err := openocdBundle.ReadDir(openocdBundleRoot)
	if err != nil {
		return "", err
	}
	cache, err := os.UserCacheDir()
	if err != nil {
		return "", err
	}
	dir := filepath.Join(cache, "wirepeek", "openocd", "windows-amd64")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	for _, entry := range entries {
		data, err := openocdBundle.ReadFile(openocdBundleRoot + "/" + entry.Name())
		if err != nil {
			return "", err
		}
		if err := writeBundleFile(filepath.Join(dir, entry.Name()), data); err != nil {
			return "", err
		}
	}
	return filepath.Join(dir, openocdName()), nil
}

// writeBundleFile replaces the destination only when the bytes differ, so a
// running backend never has its executable pulled out from under it.
func writeBundleFile(path string, data []byte) error {
	f, err := os.Open(path)
	if err == nil {
		current, readErr := io.ReadAll(io.LimitReader(f, int64(len(data))+1))
		if err := errors.Join(readErr, f.Close()); err != nil {
			return err
		}
		if sha256.Sum256(current) == sha256.Sum256(data) {
			return nil
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	temp, err := os.CreateTemp(filepath.Dir(path), ".wirepeek-*")
	if err != nil {
		return err
	}
	name := temp.Name()
	if _, err = temp.Write(data); err != nil {
		return errors.Join(err, temp.Close(), os.Remove(name))
	}
	if err = temp.Close(); err != nil {
		return errors.Join(err, os.Remove(name))
	}
	if err = os.Rename(name, path); err != nil {
		return errors.Join(err, os.Remove(name))
	}
	return nil
}
