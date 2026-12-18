package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"sync"
	"time"

	"github.com/Liccsu/wirepeek/internal/engine"
	"github.com/Liccsu/wirepeek/internal/harness"
	"github.com/Liccsu/wirepeek/internal/transport"
)

type DesktopFrame struct {
	ConnectionID uint64 `json:"connectionId"`
	engine.View
	Revision uint64      `json:"revision"`
	Remote   remoteState `json:"remote"`
}

type remoteState struct {
	MCP     harness.Status `json:"mcp"`
	Link    uint64         `json:"link"`
	Policy  uint64         `json:"policy"`
	Reset   uint64         `json:"reset"`
	Command *viewCommand   `json:"command,omitempty"`
}

type viewCommand struct {
	ID      uint64              `json:"id"`
	Request harness.ViewRequest `json:"request"`
}
type viewResult struct {
	state harness.ViewState
	err   error
}

// The desktop only needs revisions and one bounded view request. UI polls
// can be delayed indefinitely without holding the serial, RTT or TCP loop.
type desktop struct {
	root     string
	gate     sync.Mutex
	mu       sync.Mutex
	local    *harness.Local
	state    remoteState
	sequence uint64
	reply    chan viewResult
}

func (d *desktop) report(err error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.state.MCP.Error = err.Error()
}

func (d *desktop) poll() remoteState {
	d.mu.Lock()
	defer d.mu.Unlock()
	result := d.state
	if d.local != nil {
		result.MCP = d.local.Status()
	} else {
		result.MCP.Mode = harness.Off
	}
	return result
}

func (d *desktop) changed(kind harness.Change) {
	d.mu.Lock()
	defer d.mu.Unlock()
	switch kind {
	case harness.Link:
		d.state.Link++
	case harness.Policy:
		d.state.Policy++
	case harness.Reset:
		d.state.Reset++
	}
}

func (d *desktop) view(ctx context.Context, in harness.ViewRequest) (harness.ViewState, error) {
	d.mu.Lock()
	if d.reply != nil {
		d.mu.Unlock()
		return harness.ViewState{}, fmt.Errorf("VIEW_BUSY")
	}
	d.sequence++
	d.state.Command = &viewCommand{ID: d.sequence, Request: in}
	reply := make(chan viewResult, 1)
	d.reply = reply
	d.mu.Unlock()
	defer func() {
		d.mu.Lock()
		d.reply = nil
		d.state.Command = nil
		d.mu.Unlock()
	}()
	ctx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	select {
	case <-ctx.Done():
		return harness.ViewState{}, fmt.Errorf("desktop view: %w", ctx.Err())
	case result := <-reply:
		return result.state, result.err
	}
}

func (t *Terminal) ViewApplied(id uint64, state harness.ViewState, message string) {
	d := t.desktop
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.state.Command == nil || d.state.Command.ID != id {
		return
	}
	r := viewResult{state: state}
	if message != "" {
		r.err = errors.New(message)
	}
	d.reply <- r
	d.state.Command = nil
}

func (t *Terminal) LinkConfig() transport.Config {
	c, _ := t.core.Configuration()
	return c
}

type MCPConfig struct {
	Status  harness.Status `json:"status"`
	Command string         `json:"command"`
	Root    string         `json:"root"`
}

func (t *Terminal) MCPConfig() (MCPConfig, error) {
	exe, err := os.Executable()
	if err != nil {
		return MCPConfig{}, err
	}
	root, err := artifactRoot(t.desktop.root)
	if err != nil {
		return MCPConfig{}, err
	}
	return MCPConfig{Status: t.desktop.poll().MCP, Command: exe, Root: root}, nil
}

func (t *Terminal) SetMCPMode(mode string) (harness.Status, error) {
	d := t.desktop
	d.gate.Lock()
	defer d.gate.Unlock()
	switch mode {
	case harness.Off, harness.ReadOnly, harness.Control:
	default:
		return harness.Status{}, fmt.Errorf("unknown MCP mode %q", mode)
	}
	d.mu.Lock()
	old := d.local
	d.local = nil
	d.state.MCP = harness.Status{Mode: harness.Off}
	d.mu.Unlock()
	if old != nil {
		if err := old.Close(); err != nil {
			return harness.Status{}, err
		}
	}
	if mode == harness.Off {
		return d.poll().MCP, nil
	}
	dir, err := harness.Location()
	if err != nil {
		return harness.Status{}, err
	}
	o, err := t.options(d.root, mode == harness.ReadOnly)
	if err != nil {
		return harness.Status{}, err
	}
	l, err := harness.Listen(dir, o)
	if err != nil {
		return harness.Status{}, err
	}
	d.mu.Lock()
	d.local = l
	d.mu.Unlock()
	return l.Status(), nil
}
