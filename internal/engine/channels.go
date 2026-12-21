package engine

import (
	"context"
	"errors"
	"runtime"
	"slices"
	"sync"
	"time"

	"github.com/Liccsu/wirepeek/internal/stream"
	"github.com/Liccsu/wirepeek/internal/transport"
)

// ExtraChannels owns at most three secondary receivers. The primary is
// deliberately outside this namespace. There is no active-tab fallback.
type ExtraChannels struct {
	mu      sync.Mutex
	next    uint64
	nextRec uint64
	closed  bool
	slots   map[uint64]*channelSlot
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
	return g.timeline(primary, nil, ids...)
}

func (g *ExtraChannels) timeline(primary *Engine, point *timelinePoint, ids ...uint64) (Timeline, error) {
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
	return readTimeline(point, receivers...)
}

// Retiring engines count towards the cap until Close has finished.
// Never hold the group mutex across I/O or a wait for another engine.
func (g *ExtraChannels) Remove(id uint64) error {
	_, err := g.RemoveWithRecording(id)
	return err
}

func (g *ExtraChannels) RemoveWithRecording(id uint64) (ChannelRecording, error) {
	finish, err := g.BeginRemove(id)
	if err != nil {
		return ChannelRecording{}, err
	}
	return finish(), nil
}

// BeginRemove retires the ID immediately so the desktop can drop its tab
// under its own lock. The caller must run finish after releasing that lock.
// The slot remains owned by the group for capacity and concurrent shutdown.
func (g *ExtraChannels) BeginRemove(id uint64) (finish func() ChannelRecording, err error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	s := g.slots[id]
	if g.closed || s == nil || s.closing {
		return nil, errChannel
	}
	s.closing = true
	return func() ChannelRecording {
		s.engine.Close()
		g.mu.Lock()
		delete(g.slots, id)
		g.mu.Unlock()
		return channelRecording(s.engine.record.Load())
	}, nil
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

// Channel zero is the primary only for these read-only queries. No engine
// pointer escapes and retired secondary IDs never resolve to the primary.
func (g *ExtraChannels) triggerSource(primary *Engine, id uint64) (*Engine, error) {
	if id == 0 && primary != nil {
		return primary, nil
	}
	return g.lookup(id)
}

// TriggerMark is ordered with received packets, even if the published frame
// still predates the last trigger.
func (g *ExtraChannels) TriggerMark(primary *Engine, id uint64) (uint64, error) {
	e, err := g.triggerSource(primary, id)
	if err != nil {
		return 0, err
	}
	index, err := e.CaptureIndex()
	return index.LastID, err
}

type TimelineTrigger struct {
	Previous      *stream.Line `json:"previous,omitempty"`
	PrefixMissing bool         `json:"prefixMissing,omitempty"`
	Channel       uint64       `json:"channel"`
	Rule          string       `json:"rule"`
	At            string       `json:"at"`
	Line          stream.Line  `json:"line"`
	InTail        bool         `json:"inTail"`
}

// TriggeredTimeline retains the exact triggering line independently of the
// live tails. A missing capture must not be replaced by a more recent one.
func (g *ExtraChannels) TriggeredTimeline(primary *Engine, source, capture uint64, ids ...uint64) (Timeline, *TimelineTrigger, error) {
	lane := 0
	if source != 0 {
		lane = slices.Index(ids, source) + 1
		if lane == 0 {
			return Timeline{}, nil, errChannel
		}
	}
	e, err := g.triggerSource(primary, source)
	if err != nil {
		return Timeline{}, nil, err
	}
	c, err := e.Capture(capture)
	if err != nil {
		return Timeline{}, nil, err
	}
	if c.Before < 0 || c.Before >= len(c.Lines) || c.Lines[c.Before].ID != c.TriggerID || c.Lines[c.Before].Trigger != capture {
		return Timeline{}, nil, errors.New("未找到对应的触发行")
	}
	point := &timelinePoint{lane: lane, id: c.TriggerID}
	if c.TriggeredAt != "" {
		point.at, err = time.Parse(time.RFC3339Nano, c.TriggeredAt)
		if err != nil {
			return Timeline{}, nil, err
		}
	}
	sample, err := g.timeline(primary, point, ids...)
	if err != nil {
		return Timeline{}, nil, err
	}
	event := &TimelineTrigger{Channel: source, Rule: c.Rule, At: c.TriggeredAt, Line: c.Lines[c.Before]}
	// Built-ins can match across one split. Keep that predecessor even if
	// it aged out of the sampled tail. Never join across a missing prefix.
	event.PrefixMissing = c.Metadata["trigger_prefix_missing"] == "true"
	if c.Before > 0 && c.Lines[c.Before-1].Continued {
		prev := c.Lines[c.Before-1]
		event.Previous = &prev
		if c.Before > 1 && c.Lines[c.Before-2].Continued {
			event.PrefixMissing = true
		}
	}
	event.InTail = slices.ContainsFunc(sample.Channels[lane].Lines, func(l stream.Line) bool { return l.ID == c.TriggerID && l.Trigger == capture })
	return sample, event, nil
}
