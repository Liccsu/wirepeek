package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/Liccsu/wirepeek/internal/engine"
	"github.com/Liccsu/wirepeek/internal/stream"
	"github.com/Liccsu/wirepeek/internal/workspace"
	"github.com/egoist/mygo"
)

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
