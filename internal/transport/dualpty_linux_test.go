package transport

import (
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"sync"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

// Pause the first driver return so close cannot race a scheduling delay
// between starting the read goroutine and actually entering the driver.
type heldPTYRead struct {
	serialPort
	ready   chan struct{}
	release chan struct{}
}

func (p *heldPTYRead) Read(b []byte) (int, error) {
	n, err := p.serialPort.Read(b)
	close(p.ready)
	<-p.release
	return n, err
}

func TestDualPTYConcurrentRetire(t *testing.T) {
	pair := func() (*os.File, Config) {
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
		return m, Config{Kind: "serial", Port: fmt.Sprintf("/dev/pts/%d", n), Baud: 115200, DataBits: 8, Parity: "none", StopBits: "1", ReconnectMS: 100}
	}
	open := func(c Config) Link {
		p, err := Open(t.Context(), c, func(Status) {})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { p.Close() })
		return p
	}
	check := func(p Link, m *os.File, send string) {
		if _, err := p.Write([]byte(send)); err != nil {
			t.Fatal(err)
		}
		if err := m.SetReadDeadline(time.Now().Add(time.Second)); err != nil {
			t.Fatal(err)
		}
		b := make([]byte, len(send))
		if _, err := io.ReadFull(m, b); err != nil || string(b) != send {
			t.Fatal(string(b), err)
		}
	}
	a, ca := pair()
	b, cb := pair()
	left, right := open(ca), open(cb)
	check(left, a, "left")
	check(right, b, "right")
	old := left
	for range 6 {
		raw := left.(*serialLink).serialPort.(*retiringPort)
		gate := &heldPTYRead{raw.port, make(chan struct{}), make(chan struct{})}
		raw.port = gate
		if _, err := a.Write([]byte("L")); err != nil {
			t.Fatal(err)
		}
		// A single request per goroutine. Join both before closing masters,
		// even if an assertion on the other channel fails.
		func() {
			var wg sync.WaitGroup
			defer wg.Wait()
			unblock := sync.OnceFunc(func() { close(gate.release) })
			defer unblock()
			wg.Go(func() {
				var b [1]byte
				n, err := left.Read(b[:])
				if n != 1 || b[0] != 'L' || !errors.Is(err, net.ErrClosed) {
					t.Errorf("retired RX: %d %x %v", n, b, err)
				}
			})
			select {
			case <-gate.ready:
			case <-time.After(2 * time.Second):
				t.Fatal("driver read not reached")
			}
			if _, err := b.Write([]byte("r")); err != nil {
				t.Fatal(err)
			}
			var data [1]byte
			if n, err := right.Read(data[:]); err != nil || n != 1 || data[0] != 'r' {
				t.Fatalf("peer RX: %d %x %v", n, data, err)
			}
			check(right, b, "B")
			wg.Go(func() {
				if err := left.Close(); err != nil {
					t.Error(err)
				}
			})
			deadline := time.Now().Add(time.Second)
			for {
				raw.mu.Lock()
				retired := raw.retired
				raw.mu.Unlock()
				if retired {
					break
				}
				if time.Now().After(deadline) {
					t.Fatal("close not started")
				}
				time.Sleep(time.Millisecond)
			}
			select {
			case <-raw.done:
				t.Fatal("released descriptor during read")
			default:
			}
		}()
		next := open(ca)
		for _, p := range []Link{old, left} {
			if n, err := p.Write([]byte("X")); n != 0 || !errors.Is(err, net.ErrClosed) {
				t.Fatal("stale write", n, err)
			}
		}
		check(next, a, "A")
		check(right, b, "B")
		left = next
	}
}
