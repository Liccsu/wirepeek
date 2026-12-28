package jlink

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os/exec"
	"sync"
	"syscall"
	"time"
)

// Session serializes short requests to one worker. The receive loop only holds
// the lock during an actual read, so an idle up channel cannot starve writes.
type Session struct {
	cmd      *exec.Cmd
	in       io.WriteCloser
	out      io.ReadCloser
	mu       sync.Mutex
	closed   chan struct{}
	once     sync.Once
	closeErr error
	idle     time.Duration
	last     time.Time
	stderr   diagnostics
	broken   bool
}

type diagnostics []byte

func (d *diagnostics) Write(p []byte) (int, error) {
	if room := maxError - len(*d); room > 0 {
		*d = append(*d, p[:min(len(p), room)]...)
	}
	return len(p), nil
}

// Start returns only after the driver found the requested up buffer. Once
// open, the caller owns the worker until Close, just like other transports.
func Start(ctx context.Context, cmd *exec.Cmd, cfg Config, idle time.Duration) (*Session, error) {
	data, err := json.Marshal(cfg)
	if err != nil {
		return nil, err
	}
	if len(data) > chunk {
		return nil, errors.New("J-Link 配置过长")
	}
	if err = ctx.Err(); err != nil {
		return nil, err
	}
	s := &Session{cmd: cmd, closed: make(chan struct{}), idle: idle}
	cmd.Stderr = &s.stderr
	cmd.WaitDelay = time.Second
	if s.in, err = cmd.StdinPipe(); err != nil {
		return nil, err
	}
	if s.out, err = cmd.StdoutPipe(); err != nil {
		return nil, errors.Join(err, s.in.Close())
	}
	if err = cmd.Start(); err != nil {
		return nil, fmt.Errorf("启动 J-Link 通信进程失败: %w", err)
	}
	stop := context.AfterFunc(ctx, func() { s.cmd.Process.Kill() })
	_, err = s.exchange('O', data, 14*time.Second)
	if !stop() {
		err = ctx.Err()
	}
	if err != nil {
		return nil, errors.Join(err, s.finish())
	}
	s.last = time.Now()
	return s, nil
}

// Deadlines also cover a driver blocked inside a native call. A wedged DLL
// cannot be safely unloaded in-process. Terminate only our private worker.
func (s *Session) exchange(op byte, b []byte, limit time.Duration) (int, error) {
	if s.broken {
		return 0, net.ErrClosed
	}
	timer := time.AfterFunc(limit, func() { s.cmd.Process.Kill() })
	n, remote, err := s.roundTrip(op, b)
	if !timer.Stop() {
		err = fmt.Errorf("J-Link %c 超时 %s: %w", op, limit, syscall.ETIMEDOUT)
	}
	if err != nil {
		s.broken = true
		return n, fmt.Errorf("J-Link 通信进程 %c: %w", op, err)
	}
	return n, remote
}

func (s *Session) roundTrip(op byte, b []byte) (int, error, error) {
	var h [8]byte
	h[0] = op
	binary.LittleEndian.PutUint32(h[1:], uint32(len(b)))
	if _, err := s.in.Write(h[:5]); err != nil {
		return 0, nil, err
	}
	if op == 'W' || op == 'O' {
		if _, err := s.in.Write(b); err != nil {
			return 0, nil, err
		}
	}
	if _, err := io.ReadFull(s.out, h[:]); err != nil {
		return 0, nil, err
	}
	n := int(binary.LittleEndian.Uint32(h[:]))
	m := int(binary.LittleEndian.Uint32(h[4:]))
	confirm := op == 'O' && n == openNeedsConfirmation && m > 0
	if confirm {
		n = 0
	}
	if n < 0 || n > len(b) || m < 0 || m > maxError || ((op == 'O' || op == 'C') && n != 0) {
		return 0, nil, errors.New("J-Link 通信进程响应长度无效")
	}
	var cause error
	if m > 0 {
		msg := make([]byte, m)
		if _, err := io.ReadFull(s.out, msg); err != nil {
			return 0, nil, err
		}
		cause = errors.New(string(msg))
		if confirm {
			cause = errors.Join(ErrRetryConfirmation, cause)
		}
	}
	if op == 'R' && n != 0 {
		received, err := io.ReadFull(s.out, b[:n])
		return received, cause, err
	}
	return n, cause, nil
}

func (s *Session) Read(b []byte) (int, error) {
	if len(b) == 0 {
		return 0, nil
	}
	for {
		s.mu.Lock()
		select {
		case <-s.closed:
			s.mu.Unlock()
			return 0, net.ErrClosed
		default:
		}
		n, err := s.exchange('R', b[:min(len(b), chunk)], 3*time.Second)
		if n > 0 {
			s.last = time.Now()
		} else if err == nil && s.idle > 0 && time.Since(s.last) >= s.idle {
			err = fmt.Errorf("J-Link RTT RX idle %s: %w", s.idle, syscall.ETIMEDOUT)
		}
		s.mu.Unlock()
		if err != nil || n > 0 {
			return n, err
		}
		select {
		case <-s.closed:
			return 0, net.ErrClosed
		case <-time.After(5 * time.Millisecond):
		}
	}
}

func (s *Session) Write(b []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	sent := 0
	for len(b) > 0 {
		select {
		case <-s.closed:
			return sent, net.ErrClosed
		default:
		}
		size := min(len(b), chunk)
		n, err := s.exchange('W', b[:size], 3*time.Second)
		sent += n
		if err != nil {
			return sent, err
		}
		if n != size {
			return sent, io.ErrShortWrite
		}
		b = b[n:]
	}
	return sent, nil
}

func (s *Session) finish() error {
	s.in.Close()
	timer := time.AfterFunc(2*time.Second, func() { s.cmd.Process.Kill() })
	err := s.cmd.Wait()
	timer.Stop()
	if err != nil {
		return fmt.Errorf("J-Link 通信进程退出 (%w) %s", err, s.stderr)
	}
	return nil
}

func (s *Session) Close() error {
	s.once.Do(func() {
		close(s.closed)
		s.mu.Lock()
		defer s.mu.Unlock()
		if !s.broken {
			_, s.closeErr = s.exchange('C', nil, 2*time.Second)
		}
		s.closeErr = errors.Join(s.closeErr, s.finish())
	})
	return s.closeErr
}
