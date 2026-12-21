package main

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/Liccsu/wirepeek/internal/engine"
	"github.com/Liccsu/wirepeek/internal/transport"
	"github.com/egoist/mygo"
)

type channelInfo struct {
	ID       uint64 `json:"id"`
	Kind     string `json:"kind"`
	Address  string `json:"address"`
	Encoding string `json:"encoding"`
}

type channelMonitor struct {
	mu     sync.Mutex
	picker sync.Mutex
	list   []channelInfo
	extra  engine.ExtraChannels
}

func (m *channelMonitor) Close() {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.extra.Close()
	m.list = nil
}

// AddChannel accepts only explicit outbound sockets. No listeners, tools,
// probes, automatic retries, file paths or saved connection settings.
func (t *Terminal) AddChannel(kind, address, encoding string) (uint64, error) {
	if len(address) > 260 || len(encoding) > 16 || strings.IndexFunc(address, func(r rune) bool { return unicode.IsSpace(r) || unicode.IsControl(r) || unicode.Is(unicode.Cf, r) }) >= 0 {
		return 0, errors.New("请检查主机、端口与接收编码")
	}
	cfg := transport.Config{Address: address, ReceiveEncoding: encoding, ReconnectMS: 1500}
	switch kind {
	case "tcp":
		cfg.Kind = "tcp-client"
	case "rtt":
		cfg.Kind = "rtt"
		cfg.RTT.Backend = transport.RTTBackendSocket
	default:
		return 0, errors.New("请选择 TCP 客户端或已有 RTT 服务")
	}
	m := &t.channels
	m.mu.Lock()
	defer m.mu.Unlock()
	id, err := m.extra.Open(cfg)
	if err != nil {
		return 0, err
	}
	m.list = append(m.list, channelInfo{ID: id, Kind: kind, Address: address, Encoding: encoding})
	return id, nil
}

func (t *Terminal) ChannelList() []channelInfo {
	m := &t.channels
	m.mu.Lock()
	defer m.mu.Unlock()
	return slices.Clone(m.list)
}

func (t *Terminal) RemoveChannel(id uint64) (engine.ChannelRecording, error) {
	finish, err := t.channels.detach(id)
	if err != nil {
		return engine.ChannelRecording{}, err
	}
	return finish(), nil
}

// Publish the same membership to ChannelList and the engine before
// waiting for a socket, RAW file or index to close.
func (m *channelMonitor) detach(id uint64) (func() engine.ChannelRecording, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	finish, err := m.extra.BeginRemove(id)
	if err != nil {
		return nil, err
	}
	m.list = slices.DeleteFunc(m.list, func(ch channelInfo) bool { return ch.ID == id })
	return finish, nil
}

func (t *Terminal) RecordChannel(ctx context.Context, id, connection, previous uint64) (engine.ChannelRecording, error) {
	target := engine.ChannelTarget{Channel: id, Connection: connection}
	return t.recordChannel(ctx, target, previous, func() (string, error) {
		return mygo.Dialog.Save(mygo.SaveDialogOptions{
			Parent:      mygo.CallerWindow(ctx),
			Title:       fmt.Sprintf("录制附加通道 #%d 的接收字节", id),
			DefaultPath: fmt.Sprintf("wirepeek-channel-%d-%s.raw", id, time.Now().Format("20060102-150405")),
		})
	})
}

func (t *Terminal) recordChannel(ctx context.Context, target engine.ChannelTarget, previous uint64, choose func() (string, error)) (engine.ChannelRecording, error) {
	m := &t.channels
	if !m.picker.TryLock() {
		return engine.ChannelRecording{}, errors.New("附加通道录制选择尚未结束")
	}
	defer m.picker.Unlock()
	if err := m.extra.CheckRecording(target, previous); err != nil {
		return engine.ChannelRecording{}, err
	}
	if err := ctx.Err(); err != nil {
		return engine.ChannelRecording{}, err
	}
	path, err := choose()
	if err != nil || path == "" {
		return engine.ChannelRecording{}, err
	}
	return m.extra.StartRecording(ctx, target, previous, path)
}

func (t *Terminal) StopChannelRecording(id, generation uint64) (engine.ChannelRecording, error) {
	return t.channels.extra.StopRecording(id, generation)
}

type monitorPane struct {
	Recording    engine.ChannelRecording `json:"recording"`
	ConnectionID uint64                  `json:"connectionId,omitempty"`
	Status       transport.Status        `json:"status"`
	Frame        *engine.Frame           `json:"frame"`
}

type channelPair struct {
	ID              uint64            `json:"id"`
	Primary         monitorPane       `json:"primary"`
	Secondary       *monitorPane      `json:"secondary,omitempty"`
	RecordingStates map[uint64]string `json:"recordingStates,omitempty"`
}

// Only read published frames. Never change the primary's view, pause state,
// connection, recorder or MCP permissions when selecting a tab.
func (t *Terminal) PollChannels(id, mainVersion, otherVersion uint64) (channelPair, error) {
	var pair channelPair
	recording, states := t.channels.extra.Recordings(id)
	pair.RecordingStates = states
	if id != 0 {
		v, err := t.channels.extra.Poll(id, otherVersion)
		if err != nil {
			return channelPair{}, err
		}
		pair.Secondary = &monitorPane{ConnectionID: v.Status.ConnectionID, Status: v.Status, Frame: v.Frame, Recording: recording}
	}
	v := t.core.Poll(mainVersion)
	pair.Primary = monitorPane{Status: v.Status, Frame: v.Frame}
	pair.ID = id
	return pair, nil
}

// SendChannel only addresses the explicitly selected secondary connection.
// The engine rechecks its identity under the write reservation.
func (t *Terminal) SendChannel(ctx context.Context, id, connection uint64, text, mode, ending string) error {
	if len(text) == 0 || len(text) > 4096 {
		return errors.New("请输入 1 至 4096 字节的发送内容")
	}
	return t.channels.extra.Send(ctx, engine.ChannelTarget{Channel: id, Connection: connection}, text, mode, ending)
}

type desktopTimeline struct {
	Trigger *engine.TimelineTrigger `json:"trigger,omitempty"`
	Schema  string                  `json:"schema"`
	ID      uint64                  `json:"id"`
	Tabs    []channelInfo           `json:"tabs"`
	Sample  engine.Timeline         `json:"sample"`
}

// ChannelTimeline freezes only the display. Tab IDs are never reused. A
// concurrent removal may fail the read, but cannot relabel another lane.
func (t *Terminal) ChannelTimeline() (desktopTimeline, error) {
	return t.freezeChannels(0, 0)
}

func (t *Terminal) ChannelTriggerMark(id uint64) (uint64, error) {
	return t.channels.extra.TriggerMark(t.core, id)
}

func (t *Terminal) TriggerTimeline(id, capture uint64) (desktopTimeline, error) {
	if capture == 0 {
		return desktopTimeline{}, errors.New("触发编号无效")
	}
	return t.freezeChannels(id, capture)
}

func (t *Terminal) freezeChannels(source, capture uint64) (desktopTimeline, error) {
	tabs := t.ChannelList()
	if len(tabs) == 0 {
		return desktopTimeline{}, errors.New("请先添加附加通道")
	}
	ids := make([]uint64, len(tabs))
	for i, ch := range tabs {
		ids[i] = ch.ID
	}
	var snapshot desktopTimeline
	snapshot.Tabs = tabs
	var err error
	if capture != 0 {
		snapshot.Sample, snapshot.Trigger, err = t.channels.extra.TriggeredTimeline(t.core, source, capture, ids...)
	} else {
		snapshot.Sample, err = t.channels.extra.Timeline(t.core, ids...)
	}
	if err != nil {
		return desktopTimeline{}, err
	}
	return t.archive.freeze(snapshot)
}
