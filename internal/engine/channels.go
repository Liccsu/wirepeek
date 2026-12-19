package engine

import (
	"context"
	"errors"
	"runtime"
	"sync"

	"github.com/Liccsu/wirepeek/internal/transport"
)

// ExtraChannels owns at most three secondary receivers. The primary is
// deliberately outside this namespace. There is no active-tab fallback.
type ExtraChannels struct {
	mu     sync.Mutex
	next   uint64
	closed bool
	slots  map[uint64]*channelSlot
}

type channelSlot struct {
	engine  *Engine
	closing bool
}

// ChannelTarget pins both a receiver and its current peer. Link numbers
// are local to an engine and commonly equal on different channels.
type ChannelTarget struct {
	Channel    uint64
	Connection uint64
}

var errChannel = errors.New("通道不存在或正在关闭")

// Open is asynchronous like Engine.Open. A failed dial remains inspectable
// until Remove. Never reuse an ID, including after a tab closes.
func (g *ExtraChannels) Open(cfg transport.Config) (uint64, error) {
	return g.open(cfg, transport.Open)
}

func (g *ExtraChannels) open(cfg transport.Config, open transport.OpenFunc) (uint64, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.closed {
		return 0, errChannel
	}
	if len(g.slots) >= 3 || g.next >= 1<<53-1 {
		return 0, errors.New("不能再添加通道")
	}
	// The Unix serial backend does not serialize Write against descriptor
	// close and reuse. Do not introduce a second serial target until writes
	// can be safely canceled. The Windows backend gates overlapped I/O.
	if cfg.Kind == "serial" && runtime.GOOS != "windows" {
		return 0, errors.New("当前平台暂不支持附加串口通道，请使用主通道")
	}
	if err := cfg.Validate(); err != nil {
		return 0, err
	}
	e := NewWithOpen(open)
	if err := e.Open(cfg, false); err != nil {
		e.Close()
		return 0, err
	}
	if g.slots == nil {
		g.slots = make(map[uint64]*channelSlot)
	}
	g.next++
	g.slots[g.next] = &channelSlot{engine: e}
	return g.next, nil
}

func (g *ExtraChannels) lookup(id uint64) (*Engine, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	s := g.slots[id]
	if g.closed || s == nil || s.closing {
		return nil, errChannel
	}
	return s.engine, nil
}

func (g *ExtraChannels) Poll(id, version uint64) (View, error) {
	e, err := g.lookup(id)
	if err != nil {
		return View{}, err
	}
	return e.Poll(version), nil
}

func (g *ExtraChannels) Send(ctx context.Context, target ChannelTarget, text, mode, ending string) error {
	e, err := g.lookup(target.Channel)
	if err != nil {
		return err
	}
	if target.Connection == 0 {
		return errors.New("请选择已连接的通道")
	}
	if !e.writeMu.TryLock() {
		return errors.New("TX_BUSY: write or exchange in progress")
	}
	defer e.writeMu.Unlock()
	return e.sendLocked(ctx, text, mode, ending, nil, nil, &exchangeGuard{id: target.Connection})
}

// Timeline returns the primary first, followed by the requested channels
// in exactly the specified order. It cannot modify the primary.
func (g *ExtraChannels) Timeline(primary *Engine, ids ...uint64) (Timeline, error) {
	if len(ids) == 0 || len(ids) > 3 {
		return Timeline{}, errChannel
	}
	receivers := []*Engine{primary}
	for _, id := range ids {
		e, err := g.lookup(id)
		if err != nil {
			return Timeline{}, err
		}
		receivers = append(receivers, e)
	}
	return ReadTimeline(receivers...)
}

// Retiring engines count towards the cap until Close has finished.
// Never hold the group mutex across I/O or a wait for another engine.
func (g *ExtraChannels) Remove(id uint64) error {
	g.mu.Lock()
	s := g.slots[id]
	if g.closed || s == nil || s.closing {
		g.mu.Unlock()
		return errChannel
	}
	s.closing = true
	g.mu.Unlock()
	s.engine.Close()
	g.mu.Lock()
	delete(g.slots, id)
	g.mu.Unlock()
	return nil
}

func (g *ExtraChannels) Close() {
	g.mu.Lock()
	g.closed = true
	var engines []*Engine
	for _, s := range g.slots {
		engines = append(engines, s.engine)
	}
	g.mu.Unlock()
	for _, e := range engines {
		e.Close()
	}
	g.mu.Lock()
	g.slots = nil
	g.mu.Unlock()
}
