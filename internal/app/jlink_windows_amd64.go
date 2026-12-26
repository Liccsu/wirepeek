package app

import (
	"errors"
	"fmt"
	"path/filepath"
	"runtime"
	"sync"
	"syscall"

	"github.com/Liccsu/wirepeek/internal/transport"
	"golang.org/x/sys/windows"
)

var usbCheck sync.Mutex

func (t *Terminal) CheckJLinkUSB(open bool) (transport.USBReport, error) {
	if !usbCheck.TryLock() {
		return transport.USBReport{}, errors.New("正在检测 USB，请稍后重试")
	}
	defer usbCheck.Unlock()
	if s := t.core.Update(0, 0, 0, true).Status; open && (s.State != "DISCONNECTED" || s.RetryAt != 0) {
		return transport.USBReport{}, errors.New("请先断开连接并停止重连")
	}
	return transport.CheckJLinkUSB(open), nil
}

// Only Windows gets to decide whether the system console needs consent.
// Starting mmc with CreateProcess can fail with ERROR_ELEVATION_REQUIRED
// before the user gets a prompt. WirePeek itself stays at its current level.
func (t *Terminal) OpenDeviceManager() error {
	dir, err := windows.GetSystemDirectory()
	if err != nil {
		return deviceManagerError(err)
	}
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	err = windows.CoInitializeEx(0, windows.COINIT_APARTMENTTHREADED|windows.COINIT_DISABLE_OLE1DDE)
	// S_FALSE is a successful second initialization on this thread.
	if err == nil || err == syscall.Errno(1) {
		defer windows.CoUninitialize()
	} else if err != syscall.Errno(windows.RPC_E_CHANGED_MODE) {
		return deviceManagerError(err)
	}
	return openDeviceManager(dir, windows.ShellExecute)
}

func openDeviceManager(dir string, launch func(windows.Handle, *uint16, *uint16, *uint16, *uint16, int32) error) error {
	// System directory and literal file names only. No arguments from the WebView.
	verb, _ := windows.UTF16PtrFromString("open")
	program, _ := windows.UTF16PtrFromString(filepath.Join(dir, "mmc.exe"))
	console, _ := windows.UTF16PtrFromString(windows.EscapeArg(filepath.Join(dir, "devmgmt.msc")))
	cwd, _ := windows.UTF16PtrFromString(dir)
	return deviceManagerError(launch(0, verb, program, console, cwd, windows.SW_SHOWNORMAL))
}

func deviceManagerError(err error) error {
	switch {
	case err == nil, errors.Is(err, windows.ERROR_CANCELLED):
		return nil
	case errors.Is(err, windows.ERROR_ELEVATION_REQUIRED), errors.Is(err, windows.ERROR_ACCESS_DENIED):
		return errors.New("Windows 未授权打开设备管理器。可按 Win+X 选择「设备管理器」。无需以管理员身份运行 WirePeek。")
	default:
		return fmt.Errorf("无法打开设备管理器，可按 Win+X 手动打开。%w", err)
	}
}
