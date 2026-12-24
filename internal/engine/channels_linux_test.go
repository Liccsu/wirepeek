package engine

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/Liccsu/wirepeek/internal/transport"
	"golang.org/x/sys/unix"
)

// Exercise the real Linux serial driver, independently of USB enumeration.
// A PTY has no USB identity and cannot be selected by the desktop dialog.
func TestDualSerialChannels(t *testing.T) {
	pair := func() (*os.File, transport.Config) {
		t.Helper()
		fd, err := unix.Open("/dev/ptmx", unix.O_RDWR|unix.O_NOCTTY|unix.O_CLOEXEC|unix.O_NONBLOCK, 0)
		if err != nil {
			t.Fatal(err)
		}
		m := os.NewFile(uintptr(fd), "ptmx")
		t.Cleanup(func() { m.Close() })
		if err = unix.IoctlSetPointerInt(fd, unix.TIOCSPTLCK, 0); err != nil {
			t.Fatal(err)
		}
		n, err := unix.IoctlGetInt(fd, unix.TIOCGPTN)
		if err != nil {
			t.Fatal(err)
		}
		return m, transport.Config{Kind: "serial", Port: fmt.Sprintf("/dev/pts/%d", n), Baud: 115200, DataBits: 8, Parity: "none", StopBits: "1", ReconnectMS: 1500}
	}
	expect := func(m *os.File, want string) {
		t.Helper()
		if err := m.SetReadDeadline(time.Now().Add(2 * time.Second)); err != nil {
			t.Fatal(err)
		}
		b := make([]byte, len(want))
		if _, err := io.ReadFull(m, b); err != nil || string(b) != want {
			t.Fatalf("want %q, got %q (%v)", want, b, err)
		}
	}
	a, ca := pair()
	b, cb := pair()
	cb.Baud = 9600
	primary := New()
	defer primary.Close()
	var group ExtraChannels
	defer group.Close()
	if err := primary.Open(ca, false); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "primary", func() bool { return primary.Poll(0).Status.ConnectionID != 0 })
	open := func() ChannelTarget {
		t.Helper()
		id, err := group.Open(cb)
		if err != nil {
			t.Fatal(err)
		}
		var target ChannelTarget
		waitFor(t, "secondary", func() bool {
			v, err := group.Poll(id, 0)
			target = ChannelTarget{id, v.Status.ConnectionID}
			return err == nil && target.Connection != 0
		})
		return target
	}
	second := open()
	duplicateConfig := ca
	duplicateConfig.Reconnect = true
	duplicate, err := group.Open(duplicateConfig)
	if err != nil {
		t.Fatal(err)
	}
	waitFor(t, "duplicate refused", func() bool {
		v, err := group.Poll(duplicate, 0)
		return err == nil && v.Status.State == "DISCONNECTED" && v.Status.Error != "" && v.Status.ConnectionID == 0 && v.Status.RetryAt == 0
	})
	if err := group.Remove(duplicate); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "secondary.raw")
	rec, err := group.StartRecording(t.Context(), second, 0, path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.Write([]byte("temp=27C\n")); err != nil {
		t.Fatal(err)
	}
	if _, err := b.Write([]byte("HardFault\n")); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "joint capture", func() bool {
		snap, tr, err := group.TriggeredTimeline(primary, second.Channel, 1, second.Channel)
		if err != nil || tr == nil || tr.Channel != second.Channel || tr.Line.Text != "HardFault" || len(snap.Order) != 2 {
			return false
		}
		left, right := snap.Channels[0], snap.Channels[1]
		return len(left.Lines) == 1 && len(right.Lines) == 1 && left.Lines[0].Text == "temp=27C" && right.Lines[0].Text == "HardFault" && !left.Received[0].IsZero() && !right.Received[0].IsZero()
	})
	if r, err := group.StopRecording(second.Channel, rec.ID); err != nil || !r.Finished || r.Dropped != 0 || r.Error != "" {
		t.Fatal(r, err)
	}
	if data, err := os.ReadFile(path); err != nil || string(data) != "HardFault\n" {
		t.Fatal(string(data), err)
	}
	send := func(target ChannelTarget, s string) error { return group.Send(t.Context(), target, s, "ascii", "crlf") }
	if err := send(ChannelTarget{second.Channel, second.Connection + 1}, "stale"); err == nil {
		t.Fatal("stale connection")
	}
	if err := send(second, "B"); err != nil {
		t.Fatal(err)
	}
	if err := primary.Send("A", "ascii", "lf"); err != nil {
		t.Fatal(err)
	}
	expect(a, "A\n")
	expect(b, "B\r\n")
	if err := group.Remove(second.Channel); err != nil {
		t.Fatal(err)
	}
	next := open()
	if next.Channel == second.Channel || send(second, "old") == nil {
		t.Fatal("reused retired target")
	}
	if err := send(next, "new"); err != nil {
		t.Fatal(err)
	}
	expect(b, "new\r\n")
	if err := primary.Send("still A", "ascii", "raw"); err != nil {
		t.Fatal(err)
	}
	expect(a, "still A")
}
