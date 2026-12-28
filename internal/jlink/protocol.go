// Package jlink isolates the process-global probe library from the desktop.
// Each request has one reply. An acknowledged write counts bytes accepted by
// the down channel, not bytes buffered in an operating system pipe.
package jlink

import (
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"runtime"
)

type Config struct {
	DLL, Device, Transport, ProbeSerial, SearchAddress string
	SpeedKHz, SearchSize, Channel                      int
	ExactAddress, AllowConnectRetries                  bool
}

type driver interface {
	io.ReadWriteCloser
}

// An open response has no payload. Only this typed failure, never a
// substring in a DLL message, may request a desktop confirmation.
type retryConfirmation struct{ error }

const openNeedsConfirmation = 1

var ErrRetryConfirmation = errors.New("当前 J-Link 通信库无法禁用连接失败后的重试，重试可能复位目标板")

const chunk = 32 << 10
const maxError = 4096

// The worker uses a single locked thread for the entire DLL session, including
// close. EOF from a disappearing parent releases the probe.
func serve(in io.Reader, out io.Writer, open func(Config) (driver, error)) (err error) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	var head [5]byte
	var buf [chunk]byte
	next := func() (byte, int, error) {
		_, e := io.ReadFull(in, head[:])
		if e != nil {
			return 0, 0, e
		}
		n := binary.LittleEndian.Uint32(head[1:])
		if n > chunk {
			return 0, 0, errors.New("J-Link host: oversized request")
		}
		return head[0], int(n), nil
	}
	reply := func(n int, cause error) error {
		var h [8]byte
		var msg string
		if cause != nil {
			msg = cause.Error()
			msg = msg[:min(len(msg), maxError)]
		}
		binary.LittleEndian.PutUint32(h[:], uint32(n))
		binary.LittleEndian.PutUint32(h[4:], uint32(len(msg)))
		if _, e := out.Write(h[:]); e != nil {
			return e
		}
		if msg != "" {
			_, e := io.WriteString(out, msg)
			return e
		}
		return nil
	}
	op, n, err := next()
	if err != nil {
		return err
	}
	if op != 'O' {
		return errors.New("J-Link host: expected open")
	}
	if _, err = io.ReadFull(in, buf[:n]); err != nil {
		return err
	}
	var cfg Config
	if err = json.Unmarshal(buf[:n], &cfg); err != nil {
		return reply(0, err)
	}
	d, err := open(cfg)
	if err != nil {
		if _, ok := errors.AsType[*retryConfirmation](err); ok {
			return reply(openNeedsConfirmation, err)
		}
		return reply(0, err)
	}
	defer func() {
		if d != nil {
			err = errors.Join(err, d.Close())
		}
	}()
	if err = reply(0, nil); err != nil {
		return err
	}
	for {
		op, size, err := next()
		if err != nil {
			return err
		}
		switch op {
		case 'C':
			err = d.Close()
			d = nil
			return reply(0, err)
		case 'R':
			n, err = d.Read(buf[:size])
		case 'W':
			if _, err = io.ReadFull(in, buf[:size]); err != nil {
				return err
			}
			n, err = d.Write(buf[:size])
			if n < size && err == nil {
				err = io.ErrShortWrite
			}
		default:
			return fmt.Errorf("J-Link host: unknown request %q", op)
		}
		if n < 0 || n > size {
			return fmt.Errorf("J-Link host: invalid byte count %d", n)
		}
		if e := reply(n, err); e != nil {
			return e
		}
		if op == 'R' && n != 0 {
			if _, e := out.Write(buf[:n]); e != nil {
				return e
			}
		}
	}
}
