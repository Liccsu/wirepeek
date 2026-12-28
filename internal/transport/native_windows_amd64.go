package transport

import (
	"context"
	"crypto/sha256"
	"debug/pe"
	"embed"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"time"

	"github.com/Liccsu/wirepeek/internal/jlink"
	"golang.org/x/sys/windows"
)

//go:embed jlinkhost
var workers embed.FS

const host32 = "jlinkhost/wirepeek-jlink-386.exe"

type library struct {
	path         string
	bits         int
	expectedHash string // empty for automatic discovery
}

func (l library) info() JLinkRuntimeInfo {
	return JLinkRuntimeInfo{Name: fmt.Sprintf("%s · %d 位", filepath.Base(l.path), l.bits)}
}

// Inspect just the two fixed headers. Do not execute a DLL on startup, and
// never infer its machine type from the filename or the installation folder.
func inspectLibrary(path string) (library, error) {
	if !jlink.IsLibraryPath(path) {
		return library{}, errors.New("请选用本机可信的 JLink_x64.dll 或 JLinkARM.dll 文件。")
	}
	file, err := os.Open(path)
	if err != nil {
		return library{}, err
	}
	defer file.Close()
	var dos [64]byte
	var h [24]byte
	invalid := fmt.Errorf("%s 不是可用的 Windows DLL。", filepath.Base(path))
	if _, err = file.ReadAt(dos[:], 0); err != nil || string(dos[:2]) != "MZ" {
		return library{}, invalid
	}
	offset := int64(binary.LittleEndian.Uint32(dos[60:]))
	if _, err = file.ReadAt(h[:], offset); err != nil || string(h[:4]) != "PE\x00\x00" || binary.LittleEndian.Uint16(h[22:])&pe.IMAGE_FILE_DLL == 0 {
		return library{}, invalid
	}
	switch binary.LittleEndian.Uint16(h[4:]) {
	case pe.IMAGE_FILE_MACHINE_AMD64:
		return library{path: path, bits: 64}, nil
	case pe.IMAGE_FILE_MACHINE_I386:
		return library{path: path, bits: 32}, nil
	}
	return library{}, fmt.Errorf("%s 仅支持 x86 或 x64 通信库。", filepath.Base(path))
}

func usableLibrary(path string) (library, error) {
	l, err := inspectLibrary(path)
	if err == nil && l.bits == 32 {
		if _, e := fs.Stat(workers, host32); e != nil {
			return library{}, errors.New("当前构建缺少 32 位通信进程，请使用 Windows 发布包或通过 scripts/build.ps1 构建。")
		}
	}
	return l, err
}

// A user-selected library is machine-local and must be selected again after
// replacement. Shared workspace settings must not be able to opt into code loading.
type libraryChoice struct {
	Path string
	Hash string
}

func libraryFingerprint(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err = io.Copy(h, f); err != nil {
		return "", err
	}
	return fmt.Sprintf("%x", h.Sum(nil)), nil
}

func choiceFile() (string, error) {
	root, err := os.UserCacheDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(root, "wirepeek", "jlink", "runtime.json"), nil
}

func SelectJLinkLibrary(path string) (JLinkRuntimeInfo, error) {
	l, err := usableLibrary(path)
	if err != nil {
		return JLinkRuntimeInfo{}, err
	}
	hash, err := libraryFingerprint(path)
	if err != nil {
		return JLinkRuntimeInfo{}, err
	}
	file, err := choiceFile()
	if err != nil {
		return JLinkRuntimeInfo{}, err
	}
	if err = os.MkdirAll(filepath.Dir(file), 0700); err != nil {
		return JLinkRuntimeInfo{}, err
	}
	data, err := json.Marshal(libraryChoice{path, hash})
	if err != nil {
		return JLinkRuntimeInfo{}, err
	}
	if err = writeBundleFile(file, data); err != nil {
		return JLinkRuntimeInfo{}, err
	}
	return l.info(), nil
}

func resolveLibrary() (library, error) {
	file, err := choiceFile()
	if err != nil {
		return library{}, err
	}
	data, err := os.ReadFile(file)
	if err == nil {
		var choice libraryChoice
		if json.Unmarshal(data, &choice) != nil {
			return library{}, errors.New("J-Link 通信库设置已损坏，请重新选择。")
		}
		l, e := usableLibrary(choice.Path)
		if e != nil {
			return library{}, e
		}
		if choice.Hash == "" {
			return library{}, errors.New("J-Link 通信库设置已损坏，请重新选择。")
		}
		l.expectedHash = choice.Hash
		return l, nil
	}
	if !errors.Is(err, os.ErrNotExist) {
		return library{}, err
	}
	var firstErr error
	for _, path := range jlink.Discover() {
		l, e := usableLibrary(path)
		if e == nil {
			return l, nil
		}
		if firstErr == nil {
			firstErr = e
		}
	}
	if firstErr != nil {
		return library{}, firstErr
	}
	return library{}, errors.New("未检测到 J-Link 通信库。")
}

func (l library) identity() (string, error) {
	hash, err := libraryFingerprint(l.path)
	if err != nil {
		return "", err
	}
	if l.expectedHash != "" && hash != l.expectedHash {
		return "", errors.New("手动选择的 J-Link 通信库已变更，请重新确认来源并选择。")
	}
	// A second installation of the same DLL has its own device database.
	return fmt.Sprintf("%x", sha256.Sum256([]byte(l.path+"\x00"+hash))), nil
}

// Hold a read-only, share-read handle from identity verification through
// LoadLibraryEx in the worker. A path cannot be replaced between those steps.
func (l library) pin() (windows.Handle, error) {
	name, err := windows.UTF16PtrFromString(l.path)
	if err != nil {
		return 0, err
	}
	return windows.CreateFile(name, windows.GENERIC_READ, windows.FILE_SHARE_READ, nil, windows.OPEN_EXISTING, windows.FILE_ATTRIBUTE_NORMAL, 0)
}

func JLinkInfo() JLinkRuntimeInfo {
	l, err := resolveLibrary()
	if err == nil && l.expectedHash != "" {
		_, err = l.identity()
	}
	if err != nil {
		return JLinkRuntimeInfo{Error: err.Error()}
	}
	return l.info()
}

func workerCommand(bits int) (*exec.Cmd, error) {
	if bits == 64 {
		self, err := os.Executable()
		if err != nil {
			return nil, err
		}
		return exec.Command(self, "--jlink-host"), nil
	}
	data, err := workers.ReadFile(host32)
	if err != nil {
		return nil, err
	}
	root, err := os.UserCacheDir()
	if err != nil {
		return nil, err
	}
	dir := filepath.Join(root, "wirepeek", "jlink", fmt.Sprintf("%x", sha256.Sum256(data)))
	if err = os.MkdirAll(dir, 0700); err != nil {
		return nil, err
	}
	file := filepath.Join(dir, filepath.Base(host32))
	if err = writeBundleFile(file, data); err != nil {
		return nil, err
	}
	return exec.Command(file), nil
}

func openNative(ctx context.Context, c Config) (Link, error) {
	l, err := resolveLibrary()
	if err != nil {
		return nil, err
	}
	h, err := l.pin()
	if err != nil {
		return nil, fmt.Errorf("无法打开 J-Link 通信库 %s: %w", filepath.Base(l.path), err)
	}
	defer windows.CloseHandle(h)
	identity, err := l.identity()
	if err != nil {
		return nil, err
	}
	cmd, err := workerCommand(l.bits)
	if err != nil {
		return nil, err
	}
	hideProcess(cmd)
	r := c.RTT
	session, err := jlink.Start(ctx, cmd, jlink.Config{
		AllowConnectRetries: r.AllowConnectRetries && r.JLinkRetryLibrary == identity,
		DLL:                 l.path, Device: r.Device, Transport: r.Transport, SpeedKHz: r.SpeedKHz, ProbeSerial: r.ProbeSerial,
		SearchAddress: r.SearchAddress, ExactAddress: r.ExactAddress, SearchSize: r.SearchSize, Channel: r.Channel,
	}, time.Duration(c.IdleTimeoutSeconds)*time.Second)
	if errors.Is(err, ErrJLinkRetryConfirmation) {
		return nil, &JLinkRetryWarning{Err: err, Library: identity}
	}
	if err != nil {
		return nil, err
	}
	return session, nil
}
