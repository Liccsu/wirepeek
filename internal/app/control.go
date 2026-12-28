package app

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
	LocalSession  bool   `json:"localSession"`
	SourceID      uint64 `json:"sourceId"`
	LiveReconnect *bool  `json:"liveReconnect,omitempty"`
	SessionID     uint64 `json:"sessionId"`
	ConnectionID  uint64 `json:"connectionId"`
	engine.View
	Revision uint64      `json:"revision"`
	Remote   remoteState `json:"remote"`

	JLinkRetryRemembered bool `json:"jlinkRetryRemembered"`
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

// Each listener owns one authorization. A callback from a previous listener
// cannot inherit the privileges of its replacement.
type viewSession struct {
	desktop *desktop
	control bool
}

type pendingView struct {
	session *viewSession
	ctx     context.Context
	permit  bool
	done    chan struct{}
	state   harness.ViewState
	err     error
}

func (p *pendingView) expired() error {
	if err := p.ctx.Err(); err != nil {
		return err
	}
	// The timer callback may not have run yet.
	if deadline, ok := p.ctx.Deadline(); ok && !time.Now().Before(deadline) {
		return context.DeadlineExceeded
	}
	return nil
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
	session  *viewSession
	pending  *pendingView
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

func (s *viewSession) view(ctx context.Context, in harness.ViewRequest) (harness.ViewState, error) {
	ctx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	d := s.desktop
	p := &pendingView{session: s, ctx: ctx, done: make(chan struct{})}
	d.mu.Lock()
	if d.session != s || (!s.control && in != (harness.ViewRequest{})) {
		d.mu.Unlock()
		return harness.ViewState{}, fmt.Errorf("view not authorized")
	}
	if err := p.expired(); err != nil {
		d.mu.Unlock()
		return harness.ViewState{}, fmt.Errorf("desktop view: %w", err)
	}
	if d.pending != nil {
		d.mu.Unlock()
		return harness.ViewState{}, fmt.Errorf("VIEW_BUSY")
	}
	d.sequence++
	d.state.Command = &viewCommand{ID: d.sequence, Request: in}
	d.pending = p
	d.mu.Unlock()

	select {
	case <-ctx.Done():
		d.mu.Lock()
		if d.pending == p {
			d.cancelView(ctx.Err())
		}
		d.mu.Unlock()
	case <-p.done:
	}
	return p.state, p.err
}

// Finish under mu. A reply accepted before cancellation wins even if the
// waiting goroutine observes both channels ready. Never reuse a slot's result.
func (d *desktop) finishView(state harness.ViewState, err error) {
	p := d.pending
	p.state, p.err = state, err
	d.pending = nil
	d.state.Command = nil
	close(p.done)
}

func (d *desktop) cancelView(err error) {
	if d.pending.permit {
		err = fmt.Errorf("view permit issued, outcome unknown: %w", err)
	}
	d.finishView(harness.ViewState{}, fmt.Errorf("desktop view: %w", err))
}

// PermitView is the one-shot authorization point, not confirmation that
// the WebView has updated. The bridge may still delay or lose its reply.
func (t *Terminal) PermitView(id uint64) bool {
	d := t.desktop
	d.mu.Lock()
	defer d.mu.Unlock()
	p, cmd := d.pending, d.state.Command
	if p == nil || cmd.ID != id || p.permit || cmd.Request == (harness.ViewRequest{}) ||
		p.session != d.session || !p.session.control || p.expired() != nil {
		return false
	}
	p.permit = true
	return true
}

func (t *Terminal) ViewApplied(id uint64, state harness.ViewState, message string) {
	d := t.desktop
	d.mu.Lock()
	defer d.mu.Unlock()
	p, cmd := d.pending, d.state.Command
	if p == nil || cmd.ID != id {
		return
	}
	if err := p.expired(); err != nil {
		d.cancelView(err)
		return
	}
	var err error
	if message != "" {
		err = errors.New(message)
	} else if !p.permit && cmd.Request != (harness.ViewRequest{}) {
		err = errors.New("missing view permit")
	}
	d.finishView(state, err)
}

func (t *Terminal) LinkConfig(sessionID, connectionID, sourceID uint64) *transport.Config {
	return t.core.ConfigurationForPoll(sessionID, connectionID, sourceID)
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
	d.revokeViews()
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
	return d.listen(dir, o, harness.Listen)
}

// Called under gate after the previous listener is closed. Listen may accept
// clients before it returns, so publish the authorization before starting it.
func (d *desktop) listen(dir string, o harness.Options, start func(string, harness.Options) (*harness.Local, error)) (harness.Status, error) {
	session := &viewSession{desktop: d, control: !o.ReadOnly}
	o.View = session.view
	d.mu.Lock()
	d.session = session
	d.mu.Unlock()

	l, err := start(dir, o)
	d.mu.Lock()
	defer d.mu.Unlock()
	if err != nil {
		d.revokeViews()
		return harness.Status{}, err
	}
	d.local = l
	return l.Status(), nil
}

// Caller holds mu. Invalidate callbacks before waiting for transport closure.
func (d *desktop) revokeViews() {
	d.session = nil
	if d.pending != nil {
		d.cancelView(context.Canceled)
	}
}
