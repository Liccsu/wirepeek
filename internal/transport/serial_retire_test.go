//go:build !windows

package transport

import (
	"errors"
	"net"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"
)

type delayedPort struct {
	started, release chan struct{}
	closes, calls    atomic.Int32
	closeErr         error
}

func (p *delayedPort) op() error {
	if p.calls.Add(1) == 1 {
		close(p.started)
		<-p.release
	}
	return nil
}
func (p *delayedPort) Read([]byte) (int, error)    { return 0, p.op() }
func (p *delayedPort) Write(b []byte) (int, error) { return len(b), p.op() }
func (p *delayedPort) SetDTR(bool) error           { return p.op() }
func (p *delayedPort) SetRTS(bool) error           { return p.op() }
func (p *delayedPort) Close() error                { p.closes.Add(1); return p.closeErr }

func TestSerialRetirement(t *testing.T) {
	for _, action := range []string{"write", "DTR", "RTS"} {
		t.Run(action, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				raw := &delayedPort{started: make(chan struct{}), release: make(chan struct{})}
				p := protectSerial(raw)
				finished := make(chan error, 1)
				go func() {
					switch action {
					case "write":
						_, err := p.Write([]byte("old"))
						finished <- err
					case "DTR":
						finished <- p.SetDTR(true)
					case "RTS":
						finished <- p.SetRTS(true)
					}
				}()
				<-raw.started
				closed := make(chan error, 1)
				go func() { closed <- p.Close() }()
				select {
				case err := <-closed:
					if err == nil || err == net.ErrClosed || raw.closes.Load() != 0 {
						t.Error("reported release before driver finished", err, raw.closes.Load())
					}
				case <-time.After(2 * time.Second):
					close(raw.release)
					t.Fatal("close blocked by write")
				}
				_, w := p.Write([]byte("late"))
				_, r := p.Read(nil)
				if !errors.Is(w, net.ErrClosed) || !errors.Is(r, net.ErrClosed) || !errors.Is(p.SetDTR(true), net.ErrClosed) || !errors.Is(p.SetRTS(true), net.ErrClosed) || raw.calls.Load() != 1 {
					t.Error("operation entered retired port")
				}
				close(raw.release)
				if err := <-finished; !errors.Is(err, net.ErrClosed) {
					t.Error("late operation reported success", err)
				}
				synctest.Wait()
				if raw.closes.Load() != 1 {
					t.Fatal("driver not released")
				}
				_ = p.Close()
				if raw.closes.Load() != 1 {
					t.Fatal("double close")
				}
			})
		})
	}
}

func TestSerialCloseOverlap(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		failure := errors.New("driver cleanup failed")
		raw := &delayedPort{started: make(chan struct{}), release: make(chan struct{}), closeErr: failure}
		p := protectSerial(raw)
		rx := make(chan error, 1)
		go func() { _, err := p.Read(nil); rx <- err }()
		<-raw.started
		if n, err := p.Write([]byte("x")); n != 1 || err != nil {
			t.Fatal("TX blocked by RX", n, err)
		}
		closed := make(chan error, 2)
		for range 2 {
			go func() { closed <- p.Close() }()
		}
		synctest.Wait()
		if raw.closes.Load() != 0 {
			t.Fatal("closed during read")
		}
		close(raw.release)
		for range 2 {
			if err := <-closed; !errors.Is(err, failure) {
				t.Fatal(err)
			}
		}
		if !errors.Is(<-rx, net.ErrClosed) || raw.closes.Load() != 1 {
			t.Fatal("lost close")
		}
	})
}

func TestSerialBlockedWriteAllowsRead(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		raw := &delayedPort{started: make(chan struct{}), release: make(chan struct{})}
		p := protectSerial(raw)
		go func() { _, _ = p.Write([]byte("x")) }()
		<-raw.started
		if _, err := p.Read(nil); err != nil {
			t.Fatal(err)
		}
		close(raw.release)
		synctest.Wait()
		if err := p.Close(); err != nil || raw.closes.Load() != 1 {
			t.Fatal(err)
		}
	})
}

type stuckClose struct {
	*delayedPort
	unblock chan struct{}
}

func (p *stuckClose) Close() error {
	<-p.unblock
	return p.delayedPort.Close()
}

func TestSerialStuckDriverClose(t *testing.T) {
	for _, busy := range []bool{false, true} {
		synctest.Test(t, func(t *testing.T) {
			failure := errors.New("late driver failure")
			raw := &stuckClose{&delayedPort{started: make(chan struct{}), release: make(chan struct{}), closeErr: failure}, make(chan struct{})}
			p := protectSerial(raw)
			returned := make(chan error, 1)
			if busy {
				go func() { _, err := p.Read(nil); returned <- err }()
				<-raw.started
			}
			closed := make(chan error, 2)
			for range 2 {
				go func() { closed <- p.Close() }()
			}
			synctest.Wait()
			close(raw.release)
			time.Sleep(time.Second)
			synctest.Wait()
			if len(closed) != 2 || busy && len(returned) != 1 {
				t.Error("driver close blocked a caller")
			}
			for len(closed) > 0 {
				if err := <-closed; err == nil || errors.Is(err, net.ErrClosed) || errors.Is(err, failure) {
					t.Errorf("expected pending cleanup, got %v", err)
				}
			}
			close(raw.unblock)
			synctest.Wait()
			if err := p.Close(); !errors.Is(err, failure) || raw.closes.Load() != 1 {
				t.Fatal(err, raw.closes.Load())
			}
		})
	}
}

func TestSerialPortBudget(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		slots := make(serialSlots, 2)
		opens := 0
		stop := make(chan struct{})
		driver := func(Config) (serialPort, error) {
			opens++
			return &stuckClose{&delayedPort{}, stop}, nil
		}
		for range 2 {
			p, err := slots.open(Config{}, driver)
			if err != nil {
				t.Fatal(err)
			}
			if p.Close() == nil {
				t.Fatal("unconfirmed release")
			}
		}
		for range 16 {
			p, err := slots.open(Config{}, driver)
			if !errors.Is(err, ErrSerialCapacity) || p != nil || opens != 2 {
				t.Fatal("budget bypass", p, err, opens)
			}
		}
		close(stop)
		synctest.Wait()
		if len(slots) != 0 {
			t.Fatal("leaked capacity")
		}
		for range 3 {
			if _, err := slots.open(Config{}, func(Config) (serialPort, error) { return nil, errors.New("failed setup") }); err == nil || len(slots) != 0 {
				t.Fatal("setup failure retained capacity")
			}
		}
		p, err := slots.open(Config{}, driver)
		if err != nil || p.Close() != nil || p.Close() != nil || len(slots) != 0 {
			t.Fatal("failed to reuse capacity", err)
		}
	})
}

func TestSerialSetupReservesSlot(t *testing.T) {
	if cap(unixSerialSlots) != 4 {
		t.Fatal("process limit")
	}
	slots := make(serialSlots, 1)
	started, release := make(chan struct{}), make(chan struct{})
	done := make(chan error, 1)
	go func() {
		_, err := slots.open(Config{}, func(Config) (serialPort, error) {
			close(started)
			<-release
			return nil, errors.New("setup failed")
		})
		done <- err
	}()
	<-started
	_, err := slots.open(Config{}, func(Config) (serialPort, error) {
		t.Error("driver opened twice")
		return nil, errors.New("unexpected open")
	})
	close(release)
	if <-done == nil || !errors.Is(err, ErrSerialCapacity) || len(slots) != 0 {
		t.Fatal(err)
	}
}
