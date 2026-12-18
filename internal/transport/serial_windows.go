package transport

import (
	"errors"
	"fmt"
	"net"
	"regexp"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

// A port has one reader and one writer. Each owns an OVERLAPPED and a manual
// reset event for the entire session, including cancellation on USB removal.
type windowsPort struct {
	handle  windows.Handle
	rx, tx  windows.Overlapped
	gate    sync.RWMutex // protects submission only, never held waiting for I/O
	closed  bool
	pending sync.WaitGroup
}

var comName = regexp.MustCompile(`(?i)^COM[1-9][0-9]*$`)

func openSerial(c Config) (serialPort, error) {
	name := strings.TrimPrefix(c.Port, `\\.\`)
	if !comName.MatchString(name) {
		return nil, fmt.Errorf("无效串口名 %q，请刷新端口列表", c.Port)
	}
	path, err := windows.UTF16PtrFromString(`\\.\` + name)
	if err != nil {
		return nil, err
	}
	h, err := windows.CreateFile(path, windows.GENERIC_READ|windows.GENERIC_WRITE, 0, nil, windows.OPEN_EXISTING, windows.FILE_FLAG_OVERLAPPED, 0)
	if err != nil {
		return nil, fmt.Errorf("CreateFile %s: %w", name, err)
	}
	state := windows.DCB{}
	state.DCBlength = uint32(unsafe.Sizeof(state))
	if err := windows.GetCommState(h, &state); err != nil {
		return nil, serialSetupError(fmt.Errorf("GetCommState %s: %w", name, err), windows.CloseHandle(h))
	}
	configureUART(&state, c)
	if err := windows.SetCommState(h, &state); err != nil {
		return nil, serialSetupError(fmt.Errorf("SetCommState %s %d %d/%s/%s: %w", name, c.Baud, c.DataBits, c.Parity, c.StopBits, err), windows.CloseHandle(h))
	}
	// MAXDWORD interval and multiplier return buffered bytes immediately,
	// otherwise wait up to 100 ms for the first byte. Allow slow UART TX.
	timeout := windows.CommTimeouts{
		ReadIntervalTimeout: ^uint32(0), ReadTotalTimeoutMultiplier: ^uint32(0), ReadTotalTimeoutConstant: 100,
		WriteTotalTimeoutConstant: 3000, WriteTotalTimeoutMultiplier: 12000 / uint32(c.Baud),
	}
	if err := windows.SetCommTimeouts(h, &timeout); err != nil {
		return nil, serialSetupError(fmt.Errorf("SetCommTimeouts %s: %w", name, err), windows.CloseHandle(h))
	}
	return newWindowsPort(h)
}

const (
	binaryMode  = 1
	checkParity = 2
	dtrMask     = 0x30
	rtsMask     = 0x3000
)

func configureUART(d *windows.DCB, c Config) {
	d.BaudRate = uint32(c.Baud)
	d.ByteSize = uint8(c.DataBits)
	d.Parity = map[string]uint8{"none": windows.NOPARITY, "even": windows.EVENPARITY, "odd": windows.ODDPARITY, "mark": windows.MARKPARITY, "space": windows.SPACEPARITY}[c.Parity]
	d.StopBits = map[string]uint8{"1": windows.ONESTOPBIT, "1.5": windows.ONE5STOPBITS, "2": windows.TWOSTOPBITS}[c.StopBits]
	// Clear inherited handshakes, software flow control and NUL stripping.
	d.Flags = binaryMode
	d.XonChar, d.XoffChar = 0x11, 0x13
	if d.Parity != windows.NOPARITY {
		d.Flags |= checkParity
	}
	if c.DTR {
		d.Flags |= windows.DTR_CONTROL_ENABLE
	}
	if c.RTS {
		d.Flags |= windows.RTS_CONTROL_ENABLE
	}
}

func newWindowsPort(h windows.Handle) (*windowsPort, error) {
	read, err := windows.CreateEvent(nil, 1, 0, nil)
	if err != nil {
		return nil, serialSetupError(err, windows.CloseHandle(h))
	}
	write, err := windows.CreateEvent(nil, 1, 0, nil)
	if err != nil {
		return nil, serialSetupError(err, windows.CloseHandle(read), windows.CloseHandle(h))
	}
	p := &windowsPort{handle: h}
	p.rx.HEvent, p.tx.HEvent = read, write
	return p, nil
}

func (p *windowsPort) Read(b []byte) (int, error) {
	return p.transfer(b, &p.rx, windows.ReadFile)
}

func (p *windowsPort) Write(b []byte) (int, error) {
	return p.transfer(b, &p.tx, windows.WriteFile)
}

type submitIO func(windows.Handle, []byte, *uint32, *windows.Overlapped) error

func (p *windowsPort) transfer(b []byte, op *windows.Overlapped, submit submitIO) (int, error) {
	if !p.gate.TryRLock() {
		return 0, net.ErrClosed
	}
	if p.closed {
		p.gate.RUnlock()
		return 0, net.ErrClosed
	}
	*op = windows.Overlapped{HEvent: op.HEvent}
	if err := windows.ResetEvent(op.HEvent); err != nil {
		p.gate.RUnlock()
		return 0, err
	}
	p.pending.Add(1)
	var n uint32
	err := submit(p.handle, b, &n, op)
	p.gate.RUnlock()
	if err == windows.ERROR_IO_PENDING {
		err = windows.GetOverlappedResult(p.handle, op, &n, true)
	}
	runtime.KeepAlive(b)
	p.pending.Done()
	return int(n), err
}

func (p *windowsPort) SetDTR(on bool) error { return p.signal(dtrMask, windows.DTR_CONTROL_ENABLE, on) }
func (p *windowsPort) SetRTS(on bool) error { return p.signal(rtsMask, windows.RTS_CONTROL_ENABLE, on) }

func (p *windowsPort) signal(mask, enable uint32, on bool) error {
	p.gate.RLock()
	defer p.gate.RUnlock()
	if p.closed {
		return net.ErrClosed
	}
	var state windows.DCB
	state.DCBlength = uint32(unsafe.Sizeof(state))
	if err := windows.GetCommState(p.handle, &state); err != nil {
		return fmt.Errorf("GetCommState: %w", err)
	}
	state.Flags &^= mask
	if on {
		state.Flags |= enable
	}
	if err := windows.SetCommState(p.handle, &state); err != nil {
		return fmt.Errorf("SetCommState: %w", err)
	}
	return nil
}

func (p *windowsPort) Close() error {
	p.gate.Lock()
	if p.closed {
		p.gate.Unlock()
		return nil
	}
	p.closed = true
	p.gate.Unlock()
	err := windows.CancelIoEx(p.handle, nil)
	if err == windows.ERROR_NOT_FOUND {
		err = nil // no request remained outstanding
	}
	p.pending.Wait()
	return errors.Join(err, windows.CloseHandle(p.rx.HEvent), windows.CloseHandle(p.tx.HEvent), windows.CloseHandle(p.handle))
}

func platformCode(errno syscall.Errno) (string, string) {
	switch errno {
	case windows.ERROR_ACCESS_DENIED:
		return "ERROR_ACCESS_DENIED", "检查端口占用和访问权限"
	case windows.ERROR_SHARING_VIOLATION:
		return "ERROR_SHARING_VIOLATION", "关闭占用端口的程序"
	case windows.ERROR_FILE_NOT_FOUND:
		return "ERROR_FILE_NOT_FOUND", "检查设备连接并刷新端口列表"
	case windows.ERROR_INVALID_PARAMETER:
		return "ERROR_INVALID_PARAMETER", "检查驱动支持的参数"
	case windows.ERROR_DEVICE_NOT_CONNECTED:
		return "ERROR_DEVICE_NOT_CONNECTED", "设备已移除，请重新接入"
	case windows.ERROR_OPERATION_ABORTED:
		return "ERROR_OPERATION_ABORTED", "检查 USB 连接和驱动状态"
	case windows.ERROR_GEN_FAILURE:
		return "ERROR_GEN_FAILURE", "检查设备和驱动状态"
	case windows.ERROR_INVALID_HANDLE:
		return "ERROR_INVALID_HANDLE", "设备句柄已失效，请重连"
	}
	return "", ""
}
