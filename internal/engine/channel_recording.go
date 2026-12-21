package engine

import (
	"context"
	"errors"
	"path/filepath"
	"strings"

	"github.com/Liccsu/wirepeek/internal/transport"
)

// ChannelRecording is desktop-only. IDs are unique across the whole group.
// Inactive writers may still be draining accepted data or finishing an index.
type ChannelRecording struct {
	Recording
	ID       uint64 `json:"id"`
	Finished bool   `json:"finished"`
}

func channelRecording(r *recorder) ChannelRecording {
	if r == nil {
		return ChannelRecording{}
	}
	v := ChannelRecording{ID: r.channelRecordID}
	select {
	case <-r.done:
		v.Finished = true
	default:
	}
	v.Recording = r.status()
	return v
}

// Recordings samples at most three atomic pointers. Only the selected
// channel exposes a path, counters or an error message to the desktop.
func (g *ExtraChannels) Recordings(selected uint64) (ChannelRecording, map[uint64]string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	var current ChannelRecording
	states := make(map[uint64]string)
	for id, slot := range g.slots {
		if slot.closing {
			continue
		}
		r := channelRecording(slot.engine.record.Load())
		switch {
		case id == selected:
			current = r
		case r.Error != "" || r.Dropped != 0:
			states[id] = "error"
		case r.Active:
			states[id] = "active"
		case r.ID != 0 && !r.Finished:
			states[id] = "draining"
		}
	}
	return current, states
}

var errRecordingChanged = errors.New("连接或录制已变化，请重新核对所选通道")

// Check once before the native dialog, again before creating a file and
// finally at publication. No filesystem access while holding either lock.
func (g *ExtraChannels) CheckRecording(target ChannelTarget, previous uint64) error {
	return g.installRecording(target, previous, nil)
}

func (g *ExtraChannels) installRecording(target ChannelTarget, previous uint64, r *recorder) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	s := g.slots[target.Channel]
	if g.closed || s == nil || s.closing {
		return errChannel
	}
	e := s.engine
	e.linkMu.Lock()
	defer e.linkMu.Unlock()
	link := e.link
	if link == nil || target.Connection == 0 || link.id != target.Connection || link.config.Reconnect ||
		e.status.Load().ConnectionID != target.Connection || link.failure.Load() != nil {
		return errRecordingChanged
	}
	cfg := link.config
	if cfg.Kind != "tcp-client" && !(cfg.Kind == "rtt" && cfg.RTT.Backend == transport.RTTBackendSocket) {
		return errChannel
	}
	old := channelRecording(e.record.Load())
	if old.ID != previous || (old.ID != 0 && !old.Finished) || old.Active || g.nextRec >= 1<<53-1 {
		return errRecordingChanged
	}
	if r != nil {
		g.nextRec++
		r.channelRecordID = g.nextRec
		e.record.Store(r)
	}
	return nil
}

func (g *ExtraChannels) StartRecording(ctx context.Context, target ChannelTarget, previous uint64, path string) (ChannelRecording, error) {
	e, err := g.lookup(target.Channel)
	if err != nil {
		return ChannelRecording{}, err
	}
	// Serialize only this engine's setup and shutdown, never the read loop.
	e.control.Lock()
	defer e.control.Unlock()
	if err := g.CheckRecording(target, previous); err != nil {
		return ChannelRecording{}, err
	}
	if err := ctx.Err(); err != nil {
		return ChannelRecording{}, err
	}
	// A RAW must not occupy the reserved index name of another file.
	// Win32 can also treat trailing dots and spaces as insignificant.
	if strings.HasSuffix(strings.ToLower(strings.TrimRight(filepath.Base(path), " .")), indexSuffix) {
		return ChannelRecording{}, errors.New("请勿使用分界索引扩展名 .wpidx 录制原始字节")
	}
	r, err := newRecorder(path)
	if err != nil {
		return ChannelRecording{}, err
	}
	if err = ctx.Err(); err == nil {
		err = g.installRecording(target, previous, r)
	}
	if err != nil {
		// Do not unlink a path that may already have been replaced.
		r.close()
		return ChannelRecording{}, errors.Join(err, errors.New("未开始录制，所选位置可能已创建空文件"))
	}
	return channelRecording(r), nil
}

// A disconnect never removes the right to close the specific writer.
// A late stop only holds the original pointer, even if a new start wins.
func (g *ExtraChannels) StopRecording(id, generation uint64) (ChannelRecording, error) {
	e, err := g.lookup(id)
	if err != nil {
		return ChannelRecording{}, err
	}
	r := e.record.Load()
	if r == nil || generation == 0 || generation != r.channelRecordID {
		return ChannelRecording{}, errRecordingChanged
	}
	r.close()
	return channelRecording(r), nil
}
