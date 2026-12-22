package main

import (
	"context"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"github.com/Liccsu/wirepeek/internal/engine"
	"github.com/Liccsu/wirepeek/internal/firmware"
	"github.com/Liccsu/wirepeek/internal/harness"
	"github.com/Liccsu/wirepeek/internal/stream"
	"github.com/Liccsu/wirepeek/internal/transport"
	"github.com/Liccsu/wirepeek/internal/workspace"
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/transfer"
)

//go:embed all:frontend
var frontend embed.FS

//go:embed examples/uart-fault.txt
var exampleLog []byte

//go:embed mygo.json
var appManifest []byte

type Terminal struct {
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

type Startup struct {
	Revision uint64             `json:"revision"`
	Settings workspace.Settings `json:"settings"`
	Defaults []stream.Rule      `json:"defaults"`
	Bundled  bool               `json:"bundled"`
	OS       string             `json:"os"`
	Warning  string             `json:"warning"`
}

func (t *Terminal) Startup() Startup {
	t.prefsMu.Lock()
	defer t.prefsMu.Unlock()
	data := Startup{
		Defaults: stream.DefaultRules, OS: runtime.GOOS,
		Bundled: runtime.GOOS == "windows" && runtime.GOARCH == "amd64" && os.Getenv("WIREPEEK_OPENOCD") == "",
	}
	if t.loadErr != nil {
		data.Warning = t.loadErr.Error()
	}
	data.Settings = t.settings
	data.Revision = t.revision.Load()
	return data
}

func (t *Terminal) apply(s workspace.Settings) error {
	if !slices.Equal(t.settings.Rules, s.Rules) {
		if err := t.core.Rules(s.Rules); err != nil {
			return err
		}
	}
	if !slices.Equal(t.settings.Highlights, s.Highlights) {
		if err := t.core.Highlights(s.Patterns()); err != nil {
			return err
		}
	}
	t.settings = s
	return nil
}

func (t *Terminal) SaveSettings(s workspace.Settings, revision uint64) (uint64, error) {
	err := t.edit(func(next *workspace.Settings) error {
		if revision != t.revision.Load() {
			return fmt.Errorf("设置已被其他客户端更新，请重试。")
		}
		if err := checkProfileBindings(next.Profiles, s.Profiles, transport.PortDetails); err != nil {
			return err
		}
		*next = s
		return nil
	})
	return revision + 1, err
}

// Recheck changed profiles against the displayed key, without requiring
// disconnected adapters to be present for unrelated settings edits.
func checkProfileBindings(old, next []workspace.Profile, scan func() ([]transport.PortInfo, error)) error {
	var ports []transport.PortInfo
	for _, profile := range next {
		c := profile.Config
		unchanged := false
		for _, prior := range old {
			if prior.Name != profile.Name {
				continue
			}
			prev := prior.Config
			unchanged = prev == c
			if len(prior.Commands) > 0 && (prev.Kind != c.Kind || prev.Address != c.Address || prev.RTT != c.RTT ||
				prev.SerialBinding != c.SerialBinding || prev.SerialBinding == "" && prev.Port != c.Port) {
				return fmt.Errorf("此方案含收藏命令，请为不同设备另存方案")
			}
			if prev.SerialBinding != "" && prev.SerialBinding != c.SerialBinding {
				return transport.ErrSerialIdentity
			}
		}
		if c.SerialBinding == "" || unchanged {
			continue
		}
		if ports == nil {
			var err error
			ports, err = scan()
			if err != nil {
				return transport.ErrSerialIdentity
			}
		}
		if err := transport.CheckSerialBinding(c.Port, string(c.SerialBinding), ports); err != nil {
			return err
		}
	}
	return nil
}

func (t *Terminal) edit(change func(*workspace.Settings) error) error {
	t.prefsMu.Lock()
	defer t.prefsMu.Unlock()
	if t.loadErr != nil {
		return t.loadErr
	}
	s := t.settings
	if err := change(&s); err != nil {
		return err
	}
	if t.path != "" {
		if err := workspace.Save(t.path, s); err != nil {
			return err
		}
	} else if err := s.Validate(); err != nil {
		return err
	}
	changedTheme := t.settings.Theme != s.Theme
	if err := t.apply(s); err != nil {
		return err
	}
	t.revision.Add(1)
	if changedTheme && t.desktop != nil {
		mygo.Theme.SetSource(mygo.ThemeSource(s.Theme))
	}
	return nil
}

func (t *Terminal) Connect(c transport.Config) error    { return t.core.OpenDesktop(c) }
func (t *Terminal) ReleaseSerial(port, at string) error { return t.core.ReleaseSerial(port, at) }
func (t *Terminal) ResumeSerial(c transport.Config, at string) error {
	return t.core.ResumeSerial(c, at)
}
func (t *Terminal) Disconnect(sessionID uint64) error { return t.core.DisconnectSession(sessionID) }
func (t *Terminal) Reconnect(id uint64, enabled bool) error {
	return t.core.SetLinkReconnect(id, enabled)
}
func (t *Terminal) Poll(version, cursor, epoch uint64, paused bool) DesktopFrame {
	f := DesktopFrame{View: t.core.Update(version, cursor, epoch, paused), Revision: t.revision.Load()}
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
func (t *Terminal) Send(connectionID uint64, text, mode, ending string) error {
	return t.core.SendOnConnection(connectionID, text, mode, ending, nil)
}
func (t *Terminal) Signals(connectionID uint64, dtr, rts bool) error {
	return t.core.SetSignalsOnConnection(connectionID, dtr, rts)
}
func (t *Terminal) Clear(sessionID, connectionID, sourceID uint64) (engine.ClearBoundary, error) {
	return t.core.ClearForPoll(sessionID, connectionID, sourceID)
}
func (t *Terminal) Search(q engine.Query) (engine.Page, error) { return t.core.Search(q) }

// desktopCapture adds optional device hints only to the detail view.
// The evidence file and MCP keep their existing schema.
type desktopCapture struct {
	stream.Capture
	DeviceID   string `json:"triggerDeviceId,omitempty"`
	DeviceTime string `json:"triggerDeviceTime,omitempty"`
}

func (t *Terminal) Capture(id uint64) (desktopCapture, error) {
	c, err := t.core.Capture(id)
	return desktopCapture{Capture: c, DeviceID: c.TriggerDeviceID(), DeviceTime: c.TriggerDeviceTime()}, err
}

type SendPreview struct {
	Bytes int    `json:"bytes"`
	Hex   string `json:"hex"`
}

// SendLength returns the encoded size before CRC without formatting a large HEX preview.
func (t *Terminal) SendLength(text, mode, ending string) (int, error) {
	b, err := stream.Encode(text, mode, ending)
	return len(b), err
}

// PreviewSend uses the wire encoder without acquiring a link or writing.
func (t *Terminal) PreviewSend(text, mode, ending string) (SendPreview, error) {
	return previewBytes(text, mode, ending, nil)
}

func (t *Terminal) PreviewSendCRC(text, mode, ending string, crc stream.CRC16Modbus) (SendPreview, error) {
	return previewBytes(text, mode, ending, &crc)
}

func (t *Terminal) SendCRC(connectionID uint64, text, mode, ending string, crc stream.CRC16Modbus) error {
	return t.core.SendOnConnection(connectionID, text, mode, ending, &crc)
}

func previewBytes(text, mode, ending string, crc *stream.CRC16Modbus) (SendPreview, error) {
	b, err := stream.EncodeWithCRC(text, mode, ending, crc)
	if err != nil {
		return SendPreview{}, err
	}
	return SendPreview{Bytes: len(b), Hex: fmt.Sprintf("% X", b)}, nil
}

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

func (t *Terminal) OpenExample() error { return t.core.ImportExample(exampleLog) }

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
func (t *Terminal) Export(ctx context.Context, id uint64) (string, error) {
	return t.saveCapture(ctx, id, func() (string, error) {
		return mygo.Dialog.Save(mygo.SaveDialogOptions{Parent: mygo.CallerWindow(ctx), DefaultPath: fmt.Sprintf("wirepeek-capture-%d.json", id)})
	})
}

func (t *Terminal) saveCapture(ctx context.Context, id uint64, choose func() (string, error)) (string, error) {
	c, err := t.core.Capture(id)
	if err != nil {
		return "", err
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}
	path, err := choose()
	if err != nil || path == "" {
		return "", err
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}
	return writeDesktopExport(ctx, path, func() ([]byte, error) { return json.MarshalIndent(c, "", "  ") })
}

func writeDesktopExport(ctx context.Context, path string, encode func() ([]byte, error)) (string, error) {
	if engine.IsRecordingIndexPath(path) {
		return "", fmt.Errorf("请勿使用分界索引扩展名 .wpidx 导出 JSON")
	}
	commit, err := engine.PrepareExport(ctx, path)
	if err == nil {
		data, encodeErr := encode()
		if encodeErr != nil {
			return "", encodeErr
		}
		err = workspace.WriteFileWithRename(path, data, commit)
	}
	if errors.Is(err, engine.ErrExportRecording) || errors.Is(err, engine.ErrExportChanged) || ctx.Err() != nil && errors.Is(err, ctx.Err()) {
		return "", err
	}
	return path, err
}

func main() {
	if len(os.Args) > 1 && os.Args[1] == "mcp" {
		if err := runMCP(os.Args[2:]); err != nil {
			log.Fatal(err)
		}
		return
	}
	flags, err := desktopFlags(os.Args[1:])
	if err != nil {
		log.Fatal(err)
	}
	web, err := fs.Sub(frontend, "frontend")
	if err != nil {
		log.Fatal(err)
	}
	icon, err := frontend.ReadFile("frontend/icon.png")
	if err != nil {
		log.Fatal(err)
	}
	core := engine.New()
	defer core.Close()
	mygo.App.SetName("wirepeek")
	mygo.SetFrontend(web)
	t := &Terminal{core: core, settings: workspace.Default(), desktop: &desktop{root: flags.root}}
	defer t.channels.Close()
	defer func() {
		if _, err := t.SetMCPMode(harness.Off); err != nil {
			log.Printf("MCP: %v", err)
		}
	}()
	mygo.Bind(t)
	mygo.App.OnQuit(func() { t.channels.Close(); core.Close() })
	mygo.App.WhenReady(func() {
		dir, err := mygo.App.Path(mygo.PathUserData)
		if err == nil {
			t.path = filepath.Join(dir, "workspace.json")
			var s workspace.Settings
			if s, err = workspace.Load(t.path); err == nil {
				err = t.apply(s)
			}
		}
		if err != nil {
			t.loadErr = fmt.Errorf("无法加载设置，请检查 %s 后重启。%w", t.path, err)
		}
		mygo.Theme.SetSource(mygo.ThemeSource(t.settings.Theme))
		if flags.mode != harness.Off {
			if _, err := t.SetMCPMode(flags.mode); err != nil {
				t.desktop.report(err)
				log.Printf("MCP: %v", err)
			}
		}
		area := mygo.Screen.PrimaryDisplay().WorkArea
		width, height := 1440, 900
		if area.Width > 0 && area.Height > 0 {
			width, height = min(width, area.Width), min(height, area.Height)
		}
		win := mygo.NewWindow(mygo.WindowOptions{
			Title: "wirepeek", URL: "/", Width: width, Height: height,
			MinWidth: min(width, 900), MinHeight: min(height, 600),
			BackgroundColor: "light-dark(#fdfdfe, #191a1d)",
			StateKey:        "workbench",
			TitleBarStyle:   mygo.TitleBarHidden, TitleBarHeight: 52,
		})
		if runtime.GOOS == "darwin" {
			err = mygo.App.Dock.SetIcon(icon)
		} else {
			err = win.SetIcon(icon)
		}
		if err != nil {
			log.Printf("加载窗口图标失败 %v", err)
		}
		win.OnFileDrop(t.onFileDrop)
	})
	if err := mygo.App.Run(); err != nil {
		log.Fatal(err)
	}
}
