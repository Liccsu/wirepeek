package harness

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

const (
	Off      = "off"
	ReadOnly = "read-only"
	Control  = "control"
)

type Status struct {
	Mode     string `json:"mode"`
	Attached bool   `json:"attached"`
	Calls    uint64 `json:"calls"`
	LastTool string `json:"lastTool"`
	Error    string `json:"error"`
}

// Local holds one desktop authorization. Only one client may own the
// session. Removing authorization also closes its active transport.
type Local struct {
	listener net.Listener
	server   *mcp.Server
	ctx      context.Context
	cancel   context.CancelFunc
	wg       sync.WaitGroup
	mu       sync.Mutex
	conn     net.Conn
	state    Status
}

func Location() (string, error) {
	dir, err := os.UserCacheDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "wirepeek", "mcp"), nil
}

func Listen(dir string, o Options) (*Local, error) {
	ln, err := listenLocal(dir)
	if err != nil {
		return nil, err
	}
	l := &Local{listener: ln, state: Status{Mode: Control}}
	if o.ReadOnly {
		l.state.Mode = ReadOnly
	}
	l.ctx, l.cancel = context.WithCancel(context.Background())
	o.Activity = func(name string) {
		l.mu.Lock()
		defer l.mu.Unlock()
		l.state.Calls++
		l.state.LastTool = name
	}
	l.server = New(o)
	l.wg.Go(l.accept)
	return l, nil
}

func (l *Local) Status() Status {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.state
}

func (l *Local) Close() error {
	l.cancel()
	err := l.listener.Close()
	l.mu.Lock()
	conn := l.conn
	l.mu.Unlock()
	if conn != nil {
		if e := conn.Close(); e != nil && !errors.Is(e, net.ErrClosed) {
			err = errors.Join(err, e)
		}
	}
	l.wg.Wait()
	return err
}

func (l *Local) accept() {
	for {
		c, err := l.listener.Accept()
		if err != nil {
			if l.ctx.Err() == nil {
				l.mu.Lock()
				l.state.Error = fmt.Sprintf("MCP accept: %v", err)
				l.mu.Unlock()
			}
			return
		}
		l.mu.Lock()
		if l.conn != nil || l.ctx.Err() != nil {
			l.mu.Unlock()
			_, err := io.WriteString(c, "NO\n")
			if err = errors.Join(err, c.Close()); err != nil && l.ctx.Err() == nil {
				l.mu.Lock()
				l.state.Error = fmt.Sprintf("MCP busy response: %v", err)
				l.mu.Unlock()
			}
			continue
		}
		l.conn = c
		l.state.Attached = true
		l.state.Error = ""
		l.mu.Unlock()
		l.wg.Go(func() {
			_, err := io.WriteString(c, "OK\n")
			if err == nil {
				err = l.server.Run(l.ctx, &mcp.IOTransport{Reader: io.NopCloser(c), Writer: c, MaxLineLength: MaxMessage})
			} else {
				err = errors.Join(err, c.Close())
			}
			l.mu.Lock()
			if err != nil && l.ctx.Err() == nil {
				l.state.Error = fmt.Sprintf("MCP: %v", err)
			}
			l.conn = nil
			l.state.Attached = false
			l.mu.Unlock()
		})
	}
}

func attach(ctx context.Context, dir string) (net.Conn, error) {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	c, err := dialLocal(ctx, dir)
	if err != nil {
		return nil, fmt.Errorf("MCP_UNAVAILABLE: enable MCP in the wirepeek desktop: %w", err)
	}
	// Consume only the local handshake. The external client's stdout must
	// contain MCP frames exclusively.
	if err = c.SetReadDeadline(time.Now().Add(3 * time.Second)); err == nil {
		var header [3]byte
		if _, err = io.ReadFull(c, header[:]); err == nil {
			switch string(header[:]) {
			case "OK\n":
				err = c.SetReadDeadline(time.Time{})
			case "NO\n":
				err = fmt.Errorf("MCP_BUSY: another client controls the desktop")
			default:
				err = fmt.Errorf("unexpected wirepeek desktop handshake")
			}
		}
	}
	if err != nil {
		return nil, errors.Join(err, c.Close())
	}
	return c, nil
}

// Attach bridges the actual stdio process to the running desktop. Ending
// either stream terminates the proxy, never the user's device session.
func Attach(ctx context.Context, dir string) error {
	c, err := attach(ctx, dir)
	if err != nil {
		return err
	}
	done := make(chan error, 2)
	go func() { _, err := io.Copy(c, os.Stdin); done <- err }()
	go func() { _, err := io.Copy(os.Stdout, c); done <- err }()
	select {
	case <-ctx.Done():
		err = ctx.Err()
	case err = <-done:
	}
	return errors.Join(err, c.Close())
}
