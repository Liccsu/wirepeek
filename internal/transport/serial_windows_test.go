package transport

import (
	"bytes"
	"errors"
	"fmt"
	"net"
	"os"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/windows"
)

func TestWindowsSerialParametersAndCodes(t *testing.T) {
	d := windows.DCB{Flags: ^uint32(0)}
	configureUART(&d, Config{Baud: 921600, DataBits: 8, StopBits: "1", Parity: "none", DTR: true})
	if d.BaudRate != 921600 || d.ByteSize != 8 || d.Parity != windows.NOPARITY ||
		d.StopBits != windows.ONESTOPBIT || d.Flags != binaryMode|windows.DTR_CONTROL_ENABLE {
		t.Fatalf("8N1 %+v", d)
	}
	configureUART(&d, Config{Baud: 123456, DataBits: 7, StopBits: "2", Parity: "even", RTS: true})
	if d.BaudRate != 123456 || d.ByteSize != 7 || d.Parity != windows.EVENPARITY ||
		d.StopBits != windows.TWOSTOPBITS || d.Flags != binaryMode|checkParity|windows.RTS_CONTROL_ENABLE {
		t.Fatalf("7E2 %+v", d)
	}
	if _, err := openSerial(Config{Port: "NUL"}); err == nil {
		t.Fatal("non-COM device accepted")
	}
	for err, name := range map[error]string{
		windows.ERROR_ACCESS_DENIED:        "ERROR_ACCESS_DENIED(5)",
		windows.ERROR_SHARING_VIOLATION:    "ERROR_SHARING_VIOLATION(32)",
		windows.ERROR_OPERATION_ABORTED:    "ERROR_OPERATION_ABORTED(995)",
		windows.ERROR_DEVICE_NOT_CONNECTED: "ERROR_DEVICE_NOT_CONNECTED(1167)",
	} {
		if got := Describe(fmt.Errorf("COM: %w", err)); !strings.Contains(got, name) {
			t.Fatalf("%s: %s", name, got)
		}
	}
}

// Use a real kernel pipe to exercise overlapped buffer lifetimes and
// CancelIoEx without connecting to any serial device on the test machine.
func TestWindowsDuplexAndCancel(t *testing.T) {
	name, err := windows.UTF16PtrFromString(fmt.Sprintf(`\\.\pipe\wirepeek-%d-%d`, os.Getpid(), time.Now().UnixNano()))
	if err != nil {
		t.Fatal(err)
	}
	server, err := windows.CreateNamedPipe(name, windows.PIPE_ACCESS_DUPLEX, windows.PIPE_TYPE_BYTE|windows.PIPE_REJECT_REMOTE_CLIENTS, 1, 4096, 4096, 1000, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := windows.CloseHandle(server); err != nil {
			t.Error(err)
		}
	}()
	client, err := windows.CreateFile(name, windows.GENERIC_READ|windows.GENERIC_WRITE, 0, nil, windows.OPEN_EXISTING, windows.FILE_FLAG_OVERLAPPED, 0)
	if err != nil {
		t.Fatal(err)
	}
	p, err := newWindowsPort(client)
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()
	if err := windows.ConnectNamedPipe(server, nil); err != nil && err != windows.ERROR_PIPE_CONNECTED {
		t.Fatal(err)
	}
	for i := 0; i < 12; i++ {
		data := []byte{byte(i), 0xff, 0x31, '\n'}
		buf := make([]byte, 32)
		var n uint32
		if err := windows.WriteFile(server, data, &n, nil); err != nil || int(n) != len(data) {
			t.Fatal(n, err)
		}
		if got, err := p.Read(buf); err != nil || !bytes.Equal(buf[:got], data) {
			t.Fatal(got, err)
		}
		if got, err := p.Write(data); err != nil || got != len(data) {
			t.Fatal(got, err)
		}
		if err := windows.ReadFile(server, buf, &n, nil); err != nil || !bytes.Equal(buf[:n], data) {
			t.Fatal(n, err)
		}
	}
	submitted := make(chan error, 2)
	completed := make(chan error, 2)
	start := func(op *windows.Overlapped, submit submitIO) {
		_, err := p.transfer(make([]byte, 256<<10), op, func(h windows.Handle, b []byte, n *uint32, ov *windows.Overlapped) error {
			err := submit(h, b, n, ov)
			submitted <- err
			return err
		})
		completed <- err
	}
	go start(&p.rx, windows.ReadFile)
	go start(&p.tx, windows.WriteFile)
	for range 2 {
		select {
		case err := <-submitted:
			if err != windows.ERROR_IO_PENDING {
				t.Fatalf("expected pending I/O: %v", err)
			}
		case <-time.After(3 * time.Second):
			t.Fatal("overlapped submission blocked")
		}
	}
	closed := make(chan error, 1)
	go func() { closed <- p.Close() }()
	select {
	case err := <-closed:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("serial close waited on peer")
	}
	for range 2 {
		if err := <-completed; err != windows.ERROR_OPERATION_ABORTED {
			t.Errorf("unexpected cancellation: %v", err)
		}
	}
	if _, err := p.Read(make([]byte, 1)); !errors.Is(err, net.ErrClosed) {
		t.Fatal(err)
	}
	if err := p.SetDTR(true); !errors.Is(err, net.ErrClosed) {
		t.Fatal(err)
	}
	if err := p.SetRTS(true); !errors.Is(err, net.ErrClosed) {
		t.Fatal(err)
	}
}
