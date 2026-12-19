//go:build !windows

package transport

import (
	"errors"
	"net"
	"sync"
	"time"
)

// The Unix driver stores a numeric descriptor. A check followed by an
// unprotected syscall can land on a different port after close and reuse.
// Count operations without holding a mutex across driver calls. In particular
// a blocked transmitter must never prevent an independent read.
type retiringPort struct {
	port     serialPort
	slots    serialSlots
	mu       sync.Mutex
	active   int
	retired  bool
	done     chan struct{}
	closeErr error // published by closing done
}

// A driver that never returns from I/O or Close keeps its own slot.
// Do not create another driver or schedule retries when exhausted.
type serialSlots chan struct{}

func (s serialSlots) open(c Config, driver func(Config) (serialPort, error)) (serialPort, error) {
	select {
	case s <- struct{}{}:
	default:
		return nil, ErrSerialCapacity
	}
	port, err := driver(c)
	if err != nil {
		<-s
		return nil, err
	}
	p := protectSerial(port)
	p.slots = s
	return p, nil
}

func protectSerial(port serialPort) *retiringPort {
	return &retiringPort{port: port, done: make(chan struct{})}
}

func (p *retiringPort) begin() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.retired {
		return false
	}
	p.active++
	return true
}

func (p *retiringPort) release() {
	p.closeErr = p.port.Close()
	if p.slots != nil {
		<-p.slots
	}
	close(p.done)
}

func (p *retiringPort) end(err error) error {
	p.mu.Lock()
	p.active--
	retired := p.retired
	last := retired && p.active == 0
	p.mu.Unlock()
	if last {
		go p.release()
	}
	if retired {
		return errors.Join(err, net.ErrClosed)
	}
	return err
}

func (p *retiringPort) Read(b []byte) (int, error) {
	if !p.begin() {
		return 0, net.ErrClosed
	}
	n, err := p.port.Read(b)
	return n, p.end(err)
}

func (p *retiringPort) Write(b []byte) (int, error) {
	if !p.begin() {
		return 0, net.ErrClosed
	}
	n, err := p.port.Write(b)
	return n, p.end(err)
}

func (p *retiringPort) SetDTR(on bool) error {
	if !p.begin() {
		return net.ErrClosed
	}
	return p.end(p.port.SetDTR(on))
}

func (p *retiringPort) SetRTS(on bool) error {
	if !p.begin() {
		return net.ErrClosed
	}
	return p.end(p.port.SetRTS(on))
}

func (p *retiringPort) Close() error {
	p.mu.Lock()
	idle := !p.retired && p.active == 0
	p.retired = true
	p.mu.Unlock()
	if idle {
		go p.release()
	}
	// Allow a normal 100 ms read timeout. A stuck syscall retains the
	// descriptor until it returns. A non-nil error prevents automatic retry
	// and prevents reporting the port as released for a firmware update.
	select {
	case <-p.done:
		return p.closeErr
	case <-time.After(300 * time.Millisecond):
		return errors.New("串口操作仍在进行，未确认端口释放")
	}
}
