package jlink

import (
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

// One worker owns one DLL and serializes all calls, including cleanup.
// J-Link APIs return signed 32-bit status codes, not Win32 last-error values.
type nativeDriver struct {
	dll             windows.Handle
	api             map[string]uintptr
	channel         int
	opened, started bool
	nextCheck       time.Time
	commandReply    [512]byte // Stable storage even across a native callback into Go.
}

const (
	rttStart      = 0
	rttStop       = 1
	rttDescriptor = 2
	rttCount      = 3
	rttNotFound   = -2
	up            = 0
	down          = 1
)

func openDriver(cfg Config) (driver, error) {
	if !filepath.IsAbs(cfg.DLL) {
		return nil, errors.New("J-Link DLL 需要绝对路径")
	}
	dll, err := windows.LoadLibraryEx(cfg.DLL, 0, windows.LOAD_LIBRARY_SEARCH_DLL_LOAD_DIR|windows.LOAD_LIBRARY_SEARCH_SYSTEM32)
	if err != nil {
		return nil, fmt.Errorf("J-Link LoadLibraryEx %s: %w", filepath.Base(cfg.DLL), err)
	}
	d := &nativeDriver{dll: dll, api: make(map[string]uintptr), channel: cfg.Channel}
	if err := d.bind(cfg); err != nil {
		return nil, errors.Join(err, d.Close())
	}
	if err := d.attach(cfg); err != nil {
		label := fmt.Sprintf("%s · %d 位", filepath.Base(cfg.DLL), strconv.IntSize)
		if fn, lookupErr := windows.GetProcAddress(d.dll, "JLINKARM_GetDLLVersion"); lookupErr == nil {
			version, _, _ := syscall.SyscallN(fn)
			label += fmt.Sprintf(" · DLL %d", uint32(version))
		}
		return nil, errors.Join(fmt.Errorf("%w\n%s", err, label), d.Close())
	}
	return d, nil
}

func (d *nativeDriver) bind(cfg Config) error {
	symbols := []string{
		"JLINKARM_ExecCommand", "JLINKARM_OpenEx", "JLINKARM_Close",
		"JLINKARM_DEVICE_GetIndex", "JLINKARM_TIF_Select", "JLINKARM_SetSpeed",
		"JLINKARM_Connect", "JLINKARM_IsConnected", "JLINKARM_EMU_IsConnected",
		"JLINK_RTTERMINAL_Control", "JLINK_RTTERMINAL_Read", "JLINK_RTTERMINAL_Write",
	}
	if cfg.ProbeSerial == "" {
		symbols = append(symbols, "JLINKARM_EMU_GetList", "JLINKARM_SelectUSB")
	} else {
		symbols = append(symbols, "JLINKARM_EMU_SelectByUSBSN")
	}
	for _, name := range symbols {
		addr, err := windows.GetProcAddress(d.dll, name)
		if err != nil {
			return fmt.Errorf("J-Link DLL 缺少 %s: %w", name, err)
		}
		d.api[name] = addr
	}
	return nil
}

type commandError struct {
	cmd     string
	rc      int32
	message string
}

func (e *commandError) Error() string {
	return fmt.Sprintf("JLINKARM_ExecCommand %q (%d) %s", e.cmd, e.rc, e.message)
}

func unknownCommand(err error) bool {
	e, ok := err.(*commandError)
	return ok && (e.rc == 0 || e.rc == 1) && strings.EqualFold(e.message, "ERROR: Unknown command")
}

func (d *nativeDriver) command(cmd string) error {
	in, err := windows.BytePtrFromString(cmd)
	if err != nil {
		return err
	}
	out := d.commandReply[:]
	clear(out)
	rc, _, _ := syscall.SyscallN(d.api["JLINKARM_ExecCommand"], uintptr(unsafe.Pointer(in)), uintptr(unsafe.Pointer(&out[0])), uintptr(len(out)))
	if int32(rc) < 0 || out[0] != 0 {
		return &commandError{cmd, int32(rc), strings.TrimSpace(windows.ByteSliceToString(out))}
	}
	return nil
}

func (d *nativeDriver) selectProbe(serial string) error {
	if serial != "" {
		sn, err := strconv.ParseUint(serial, 10, 32)
		if err != nil || sn == 0 {
			return errors.New("J-Link 序列号必须是非零十进制整数")
		}
		rc, _, _ := syscall.SyscallN(d.api["JLINKARM_EMU_SelectByUSBSN"], uintptr(sn))
		if int32(rc) < 0 {
			return fmt.Errorf("JLINKARM_EMU_SelectByUSBSN (%d) 未找到指定探针，请核对序列号", int32(rc))
		}
		return nil
	}
	// Host interface mask 1 enumerates USB only. Never choose arbitrarily.
	count, _, _ := syscall.SyscallN(d.api["JLINKARM_EMU_GetList"], 1, 0, 0)
	if int32(count) <= 0 {
		return fmt.Errorf("JLINKARM_EMU_GetList (%d) 未找到可用的 USB 探针，请检查连接与占用", int32(count))
	}
	if int32(count) != 1 {
		return fmt.Errorf("检测到 %d 支 J-Link，请指定探针序列号", int32(count))
	}
	rc, _, _ := syscall.SyscallN(d.api["JLINKARM_SelectUSB"], 0)
	if int32(rc) != 0 {
		return fmt.Errorf("JLINKARM_SelectUSB (%d) 请核对 USB 探针或指定序列号", int32(rc))
	}
	return nil
}

func (d *nativeDriver) attach(cfg Config) error {
	// Older DLLs need the normal UI mode. Only an explicit unknown
	// command can opt out of this preference, never of firmware protection.
	if err := d.command("SuppressGUI = 1"); err != nil && !unknownCommand(err) {
		return err
	}
	if err := d.command("DisableAutoUpdateFW"); err != nil {
		return err
	}
	if err := d.selectProbe(cfg.ProbeSerial); err != nil {
		return err
	}
	// A failed OpenEx can still hold resources until Close.
	d.opened = true
	msg, _, _ := syscall.SyscallN(d.api["JLINKARM_OpenEx"], 0, 0)
	if msg != 0 {
		// The DLL owns the error C string until the next call.
		reason := windows.BytePtrToString(*(**byte)(unsafe.Pointer(&msg)))
		return fmt.Errorf("JLINKARM_OpenEx 无法打开探针，请检查调试会话占用。%s", reason)
	}
	part, err := windows.BytePtrFromString(cfg.Device)
	if err != nil {
		return err
	}
	index, _, _ := syscall.SyscallN(d.api["JLINKARM_DEVICE_GetIndex"], uintptr(unsafe.Pointer(part)))
	if int32(index) <= 0 {
		return fmt.Errorf("JLINKARM_DEVICE_GetIndex (%d) 当前 J-Link DLL 不支持型号 %q", int32(index), cfg.Device)
	}
	// A DLL retry may connect under reset. Stop before touching the
	// target unless the user accepted this risk for this one attach.
	if err := d.command("InhibitConnectRetries = 1"); err != nil {
		if !unknownCommand(err) {
			return err
		}
		if !cfg.AllowConnectRetries {
			return &retryConfirmation{err}
		}
	}
	var tif uintptr
	switch cfg.Transport {
	case "swd":
		tif = 1
	case "jtag":
		tif = 0
	default:
		return fmt.Errorf("不支持的 J-Link 接口 %q", cfg.Transport)
	}
	rc, _, _ := syscall.SyscallN(d.api["JLINKARM_TIF_Select"], tif)
	if int32(rc) != 0 {
		return fmt.Errorf("JLINKARM_TIF_Select (%d) 无法选择 %s", int32(rc), cfg.Transport)
	}
	if cfg.SpeedKHz <= 0 || cfg.SpeedKHz >= 65535 {
		return fmt.Errorf("无效的 J-Link 固定速度 %d kHz", cfg.SpeedKHz)
	}
	syscall.SyscallN(d.api["JLINKARM_SetSpeed"], uintptr(cfg.SpeedKHz))
	if err := d.command("Device = " + cfg.Device); err != nil {
		return err
	}
	rc, _, _ = syscall.SyscallN(d.api["JLINKARM_Connect"])
	if int32(rc) < 0 {
		return fmt.Errorf("JLINKARM_Connect (%d) 无法连接 %s，请检查供电、%s 接线和速度", int32(rc), cfg.Device, cfg.Transport)
	}
	if cfg.SearchAddress != "" {
		addr, err := strconv.ParseUint(cfg.SearchAddress, 0, 32)
		if err != nil {
			return fmt.Errorf("无效的 RTT 控制块地址: %w", err)
		}
		cmd := fmt.Sprintf("SetRTTSearchRanges 0x%08X 0x%X", addr, cfg.SearchSize)
		if cfg.ExactAddress {
			cmd = fmt.Sprintf("SetRTTAddr 0x%08X", addr)
		}
		if err := d.command(cmd); err != nil {
			return err
		}
	}
	rc, _, _ = syscall.SyscallN(d.api["JLINK_RTTERMINAL_Control"], rttStart, 0)
	if int32(rc) < 0 {
		return fmt.Errorf("JLINK_RTTERMINAL_Control START (%d) 启动 RTT 失败", int32(rc))
	}
	d.started = true
	return d.waitReady(time.Now().Add(8 * time.Second))
}

// The DLL discovers RTT asynchronously. The channel count can include
// unconfigured slots, so also require a nonempty buffer for this channel.
func (d *nativeDriver) buffer(dir uint32) error {
	proc := d.api["JLINK_RTTERMINAL_Control"]
	rc, _, _ := syscall.SyscallN(proc, rttCount, uintptr(unsafe.Pointer(&dir)))
	count := int32(rc)
	if count == rttNotFound || count == 0 && dir == up {
		return fmt.Errorf("JLINK_RTTERMINAL_Control GETNUMBUF (%d): %w", count, errNoBlock)
	}
	if count < 0 || d.channel >= int(count) {
		return fmt.Errorf("JLINK_RTTERMINAL_Control GETNUMBUF (%d) 方向 %d 无可用通道 %d", count, dir, d.channel)
	}
	desc := struct {
		Index       int32
		Direction   uint32
		Name        [32]byte
		Size, Flags uint32
	}{Index: int32(d.channel), Direction: dir}
	rc, _, _ = syscall.SyscallN(proc, rttDescriptor, uintptr(unsafe.Pointer(&desc)))
	if int32(rc) == rttNotFound {
		return fmt.Errorf("JLINK_RTTERMINAL_Control GETDESC (%d): %w", int32(rc), errNoBlock)
	}
	if int32(rc) < 0 || desc.Size == 0 {
		return fmt.Errorf("JLINK_RTTERMINAL_Control GETDESC (%d) 方向 %d 通道 %d 未配置", int32(rc), dir, d.channel)
	}
	return nil
}

var errNoBlock = errors.New("未找到 RTT 控制块或通道，请核对固件初始化和搜索范围")

func (d *nativeDriver) waitReady(deadline time.Time) error {
	for {
		if err := d.checkConnection(); err != nil {
			return err
		}
		err := d.buffer(up)
		if !errors.Is(err, errNoBlock) || !time.Now().Before(deadline) {
			return err
		}
		time.Sleep(min(25*time.Millisecond, time.Until(deadline)))
	}
}

func (d *nativeDriver) checkConnection() error {
	if time.Now().Before(d.nextCheck) {
		return nil
	}
	d.nextCheck = time.Now().Add(250 * time.Millisecond)
	for _, name := range []string{"JLINKARM_EMU_IsConnected", "JLINKARM_IsConnected"} {
		rc, _, _ := syscall.SyscallN(d.api[name])
		if int32(rc) <= 0 {
			return fmt.Errorf("%s (%d) J-Link 探针或目标连接已断开", name, int32(rc))
		}
	}
	return nil
}

func (d *nativeDriver) transfer(name string, buf []byte) (int, error) {
	if len(buf) == 0 {
		return 0, nil
	}
	if err := d.checkConnection(); err != nil {
		return 0, err
	}
	rc, _, _ := syscall.SyscallN(d.api[name], uintptr(d.channel), uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)))
	n := int(int32(rc))
	if n < 0 || n > len(buf) {
		return 0, fmt.Errorf("%s (%d) RTT 通道 %d，检查目标是否复位或断开", name, n, d.channel)
	}
	return n, nil
}

func (d *nativeDriver) Read(buf []byte) (int, error) {
	return d.transfer("JLINK_RTTERMINAL_Read", buf)
}

func (d *nativeDriver) Write(buf []byte) (int, error) {
	if len(buf) == 0 {
		return 0, nil
	}
	if err := d.buffer(down); err != nil {
		return 0, fmt.Errorf("RTT 通道 %d 不能发送: %w", d.channel, err)
	}
	deadline := time.Now().Add(750 * time.Millisecond)
	sent := 0
	for sent < len(buf) {
		n, err := d.transfer("JLINK_RTTERMINAL_Write", buf[sent:])
		sent += n
		if err != nil {
			return sent, err
		}
		if sent < len(buf) {
			if time.Now().After(deadline) {
				return sent, fmt.Errorf("JLINK_RTTERMINAL_Write (%d/%d): %w", sent, len(buf), io.ErrShortWrite)
			}
			if n == 0 {
				time.Sleep(time.Millisecond)
			}
		}
	}
	return sent, nil
}

func (d *nativeDriver) Close() error {
	var err error
	if d.started {
		rc, _, _ := syscall.SyscallN(d.api["JLINK_RTTERMINAL_Control"], rttStop, 0)
		d.started = false
		if int32(rc) < 0 {
			err = fmt.Errorf("JLINK_RTTERMINAL_Control STOP (%d)", int32(rc))
		}
	}
	if d.opened {
		syscall.SyscallN(d.api["JLINKARM_Close"])
		d.opened = false
	}
	if d.dll != 0 {
		err = errors.Join(err, windows.FreeLibrary(d.dll))
		d.dll = 0
	}
	return err
}
