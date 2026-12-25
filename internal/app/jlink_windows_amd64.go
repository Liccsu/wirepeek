package app

import (
	"errors"
	"os/exec"
	"path/filepath"
	"sync"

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

// Open the system's Device Manager only on an explicit click. No shell,
// arbitrary arguments, elevation request or driver installation.
func (t *Terminal) OpenDeviceManager() error {
	dir, err := windows.GetSystemDirectory()
	if err != nil {
		return err
	}
	cmd := exec.Command(filepath.Join(dir, "mmc.exe"), filepath.Join(dir, "devmgmt.msc"))
	if err := cmd.Start(); err != nil {
		return err
	}
	return cmd.Process.Release()
}
