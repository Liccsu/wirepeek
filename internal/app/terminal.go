package app

import (
	"context"
	"fmt"
	"sync"
	"sync/atomic"
	"time"

	"github.com/Liccsu/wirepeek/internal/engine"
	"github.com/Liccsu/wirepeek/internal/firmware"
	"github.com/Liccsu/wirepeek/internal/transport"
	"github.com/Liccsu/wirepeek/internal/workspace"
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/transfer"
)

type Terminal struct {
	updates      desktopUpdates
	assets       Assets
	archive      timelineArchive
	channels     channelMonitor
	rawSearch    rawSearchState
	snapshotBusy atomic.Bool
	firmwareBusy atomic.Bool
	annotations  *annotationSummary // protected by firmwareBusy
	sources      []firmware.Match   // protected by firmwareBusy, never part of exported annotations
	symbols      firmware.Cache
	core         *engine.Engine
	desktop      *desktop
	prefsMu      sync.Mutex
	revision     atomic.Uint64
	path         string
	settings     workspace.Settings
	loadErr      error
	dropMu       sync.Mutex
	dropped      string
}

func (t *Terminal) Connect(c transport.Config) error {
	if c.Kind != "serial" {
		return t.core.OpenDesktop(c)
	}
	return t.channels.openPrimary(c.Port, func() error { return t.core.OpenDesktop(c) })
}
func (t *Terminal) ReleaseSerial(port, at string) error {
	t.channels.serialMu.Lock()
	defer t.channels.serialMu.Unlock()
	return t.core.ReleaseSerial(port, at)
}
func (t *Terminal) ResumeSerial(c transport.Config, at string) error {
	return t.channels.openPrimary(c.Port, func() error { return t.core.ResumeSerial(c, at) })
}
func (t *Terminal) Disconnect(sessionID uint64) error { return t.core.DisconnectSession(sessionID) }
func (t *Terminal) Reconnect(id uint64, enabled bool) error {
	return t.core.SetLinkReconnect(id, enabled)
}
func (t *Terminal) Poll(version, cursor, epoch uint64, paused bool) DesktopFrame {
	f := DesktopFrame{View: t.core.Update(version, cursor, epoch, paused), Revision: t.revision.Load()}
	f.JLinkRetryRemembered = t.core.DesktopJLinkRetry(&f.Status)
	f.LocalSession = f.Status.LocalSession
	f.SourceID = f.Status.SourceID
	f.SessionID, f.ConnectionID = f.Status.SessionID, f.Status.ConnectionID
	f.LiveReconnect = t.core.LiveReconnect(f.ConnectionID)
	if t.desktop != nil {
		f.Remote = t.desktop.poll()
	}
	return f
}
func (t *Terminal) Ports() ([]string, error)                   { return transport.Ports() }
func (t *Terminal) PortDetails() ([]transport.PortInfo, error) { return transport.PortDetails() }
func (t *Terminal) Signals(connectionID uint64, dtr, rts bool) error {
	return t.core.SetSignalsOnConnection(connectionID, dtr, rts)
}
func (t *Terminal) Clear(sessionID, connectionID, sourceID uint64) (engine.ClearBoundary, error) {
	return t.core.ClearForPoll(sessionID, connectionID, sourceID)
}
func (t *Terminal) Search(q engine.Query) (engine.Page, error) { return t.core.Search(q) }

func (t *Terminal) Copy(text string) error {
	return mygo.Clipboard.Write(transfer.TextData(text))
}

func (t *Terminal) Record(ctx context.Context) (string, error) {
	path, err := mygo.Dialog.Save(mygo.SaveDialogOptions{Parent: mygo.CallerWindow(ctx), Title: "录制接收字节", DefaultPath: time.Now().Format("wirepeek-20060102-150405.raw")})
	if err != nil || path == "" {
		return "", err
	}
	return path, t.core.StartRecording(path)
}
func (t *Terminal) StopRecording(id uint64) error { return t.core.StopRecordingByID(id) }

func (t *Terminal) onFileDrop(event *mygo.FileDropEvent) {
	t.dropMu.Lock()
	defer t.dropMu.Unlock()
	t.dropped = ""
	if len(event.Paths) == 1 {
		t.dropped = event.Paths[0]
	}
}

// Only accept a path supplied by the native drop event. The web page cannot
// turn this binding into a general file reader.
func (t *Terminal) OpenDropped(path, encoding string) error {
	t.dropMu.Lock()
	if path == "" || path != t.dropped {
		t.dropMu.Unlock()
		return fmt.Errorf("文件选择已失效，请重新拖入")
	}
	t.dropped = ""
	t.dropMu.Unlock()
	return t.core.ImportEncoded(path, encoding)
}

func (t *Terminal) OpenExample() error { return t.core.ImportExample(t.assets.Example) }

func (t *Terminal) OpenLog(ctx context.Context, encoding string) (bool, error) {
	paths, err := mygo.Dialog.Open(mygo.OpenDialogOptions{Parent: mygo.CallerWindow(ctx), Title: "打开原始日志"})
	if err != nil || len(paths) == 0 {
		return false, err
	}
	if err := t.core.ImportEncoded(paths[0], encoding); err != nil {
		return false, err
	}
	return true, nil
}
