package jlink

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

// IsLibraryPath limits manual selection to local files, just like discovery.
func IsLibraryPath(path string) bool {
	base := filepath.Base(path)
	if !strings.EqualFold(base, "JLinkARM.dll") && !strings.EqualFold(base, "JLink_x64.dll") {
		return false
	}
	if !localInstallDir(filepath.Dir(path)) {
		return false
	}
	info, err := os.Lstat(path)
	return err == nil && info.Mode().IsRegular()
}

var deviceID = regexp.MustCompile("^[a-zA-Z0-9_+-]{1,64}$")

// RunHost is entered before desktop initialization. No stdout logging.
func RunHost() {
	err := serve(os.Stdin, os.Stdout, func(cfg Config) (driver, error) {
		if !IsLibraryPath(cfg.DLL) || !deviceID.MatchString(cfg.Device) || cfg.Channel < 0 || cfg.Channel > 255 {
			return nil, errors.New("J-Link 通信库、芯片型号或通道无效")
		}
		return openDriver(cfg)
	})
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
