//go:build !windows

package harness

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"syscall"

	"golang.org/x/sys/unix"
)

func privateSocket(dir string) (string, error) {
	fi, err := os.Lstat(dir)
	if err != nil {
		return "", err
	}
	if !fi.IsDir() || fi.Mode().Perm()&0077 != 0 || int(fi.Sys().(*syscall.Stat_t).Uid) != os.Getuid() {
		return "", fmt.Errorf("MCP directory must be private and owned by this user: %s", dir)
	}
	return filepath.Join(dir, "session.sock"), nil
}

type localListener struct {
	net.Listener
	lock *os.File
}

func (l *localListener) Close() error { return errors.Join(l.Listener.Close(), l.lock.Close()) }

func listenLocal(dir string) (net.Listener, error) {
	if err := os.MkdirAll(dir, 0700); err != nil {
		return nil, err
	}
	path, err := privateSocket(dir)
	if err != nil {
		return nil, err
	}
	lock, err := os.OpenFile(filepath.Join(dir, "session.lock"), os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return nil, err
	}
	if err := unix.Flock(int(lock.Fd()), unix.LOCK_EX|unix.LOCK_NB); err != nil {
		return nil, errors.Join(fmt.Errorf("MCP desktop already running: %w", err), lock.Close())
	}
	// Clean up only a stale socket in our private directory while holding
	// the instance lock. Never unlink a user file or another live session.
	if info, err := os.Lstat(path); err == nil && info.Mode()&os.ModeSocket != 0 {
		if err := os.Remove(path); err != nil {
			return nil, errors.Join(err, lock.Close())
		}
	} else if err != nil && !os.IsNotExist(err) {
		return nil, errors.Join(err, lock.Close())
	}
	l, err := net.Listen("unix", path)
	if err != nil {
		return nil, errors.Join(err, lock.Close())
	}
	return &localListener{l, lock}, nil
}

func dialLocal(ctx context.Context, dir string) (net.Conn, error) {
	path, err := privateSocket(dir)
	if err != nil {
		return nil, err
	}
	d := net.Dialer{}
	return d.DialContext(ctx, "unix", path)
}
