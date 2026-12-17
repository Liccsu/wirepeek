package harness

import (
	"fmt"
	"io"
	"os"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

func TestLinuxSerialPTY(t *testing.T) {
	master, err := os.OpenFile("/dev/ptmx", os.O_RDWR|unix.O_NOCTTY|unix.O_NONBLOCK, 0)
	if err != nil {
		t.Skip("PTY unavailable:", err)
	}
	defer master.Close()
	if err := unix.IoctlSetPointerInt(int(master.Fd()), unix.TIOCSPTLCK, 0); err != nil {
		t.Fatal(err)
	}
	number, err := unix.IoctlGetInt(int(master.Fd()), unix.TIOCGPTN)
	if err != nil {
		t.Fatal(err)
	}
	f := start(t, options(t))
	f.call("connect", fields{"kind": "serial", "port": fmt.Sprintf("/dev/pts/%d", number), "baud": 921600})
	sent := f.call("send", fields{"data": "aa 00 55 ff", "mode": "hex", "ending": "raw"})
	poll := []unix.PollFd{{Fd: int32(master.Fd()), Events: unix.POLLIN}}
	if n, err := unix.Poll(poll, int(2*time.Second/time.Millisecond)); err != nil || n == 0 {
		t.Fatalf("PTY poll: %d %v", n, err)
	}
	var packet [4]byte
	if _, err := io.ReadFull(master, packet[:]); err != nil || packet != [4]byte{0xaa, 0, 0x55, 0xff} {
		t.Fatal(packet, err)
	}
	for _, part := range []string{"READY \xe6\xb5", "\x8b\xe8\xaf\x95\r\n"} {
		if _, err := io.WriteString(master, part); err != nil {
			t.Fatal(err)
		}
	}
	f.call("wait_for_log", fields{"text": "READY 测试", "cursor": sent["cursor"], "completeOnly": true})
	f.fail("set_signals", fields{"dtr": true, "rts": false}, "ENOTTY")
	if err := master.Close(); err != nil {
		t.Fatal(err)
	}
	status := f.call("wait_for_state", fields{"state": "DISCONNECTED"})["status"].(fields)
	if msg := status["error"].(string); !strings.Contains(msg, "PORT_CLOSED") && !strings.Contains(msg, "EIO") {
		t.Fatalf("missing PTY close error: %s", msg)
	}
}
