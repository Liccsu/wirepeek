package engine

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/Liccsu/wirepeek/internal/transport"
	"golang.org/x/sys/unix"
)

func TestLinuxPTYDuplexAndHangup(t *testing.T) {
	fd, err := unix.Open("/dev/ptmx", unix.O_RDWR|unix.O_NOCTTY|unix.O_CLOEXEC|unix.O_NONBLOCK, 0)
	if err != nil {
		t.Fatal(err)
	}
	master := os.NewFile(uintptr(fd), "ptmx")
	defer master.Close()
	if err := unix.IoctlSetPointerInt(fd, unix.TIOCSPTLCK, 0); err != nil {
		t.Fatal(err)
	}
	number, err := unix.IoctlGetInt(fd, unix.TIOCGPTN)
	if err != nil {
		t.Fatal(err)
	}
	cfg := transport.Config{Kind: "serial", Port: fmt.Sprintf("/dev/pts/%d", number), Baud: 921600, DataBits: 8, Parity: "none", StopBits: "1", ReconnectMS: 100, DTR: true}
	if _, err := transport.Open(context.Background(), cfg, func(transport.Status) {}); err == nil || !strings.Contains(transport.Describe(err), "ENOTTY") {
		t.Fatalf("unsupported modem control: %v", err)
	}
	cfg.DTR = false
	e := New()
	defer e.Close()
	if err = e.Connect(cfg); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "serial open", func() bool {
		s := e.Poll(0).Status
		if s.Error != "" {
			t.Fatal(s.Error)
		}
		return s.State == "CONNECTED"
	})
	write(t, master, []byte("启动\r\nHardFault\n"))
	waitFor(t, "UART RX", func() bool { return len(e.Poll(0).Frame.Captures) == 1 })
	if err = e.Send("00 FF 01", "hex", "raw"); err != nil {
		t.Fatal(err)
	}
	if err = master.SetReadDeadline(time.Now().Add(2 * time.Second)); err != nil {
		t.Fatal(err)
	}
	var got [3]byte
	if _, err = io.ReadFull(master, got[:]); err != nil || !bytes.Equal(got[:], []byte{0, 255, 1}) {
		t.Fatalf("UART TX %x %v", got, err)
	}
	if err = master.Close(); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "PTY disconnect", func() bool {
		v := e.Poll(0)
		return v.Status.State == "DISCONNECTED" && v.Frame.Captures[0].Reason != ""
	})
	c, err := e.Capture(1)
	if err != nil || c.Complete || c.Lines[0].Text != "启动" || c.Metadata["baud"] != "921600" || !strings.Contains(c.Reason, "PORT_CLOSED") && !strings.Contains(c.Reason, "EIO") {
		t.Fatalf("capture %+v: %v", c, err)
	}
}
