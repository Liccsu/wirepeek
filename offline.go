package main

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"time"

	"github.com/Liccsu/wirepeek/internal/selectedfile"
	"github.com/Liccsu/wirepeek/internal/stream"
	"github.com/egoist/mygo"
)

// OpenSnapshot has no path argument and never consults the live engine.
func (t *Terminal) OpenSnapshot(ctx context.Context) (*desktopCapture, error) {
	return t.openSnapshot(ctx, func() (string, error) {
		paths, err := mygo.Dialog.Open(mygo.OpenDialogOptions{
			Parent: mygo.CallerWindow(ctx), Title: "只读打开故障快照",
			Filters: []mygo.FileFilter{{Name: "WirePeek JSON", Extensions: []string{"json", "JSON"}}},
		})
		if err != nil {
			return "", errors.New("无法打开快照选择框")
		}
		if len(paths) == 0 {
			return "", nil
		}
		return paths[0], nil
	})
}

func (t *Terminal) openSnapshot(ctx context.Context, choose func() (string, error)) (*desktopCapture, error) {
	if !t.snapshotBusy.CompareAndSwap(false, true) {
		return nil, errors.New("正在读取快照")
	}
	defer t.snapshotBusy.Store(false)
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	path, err := choose()
	if err != nil || path == "" {
		return nil, err
	}
	invalid := errors.New("请选择不超过 16 MiB 的 JSON 普通文件，不支持链接")
	if !strings.EqualFold(filepath.Ext(path), ".json") {
		return nil, invalid
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	b, err := selectedfile.Read(ctx, path, 2, stream.MaxSnapshotBytes, invalid)
	if err != nil {
		return nil, err
	}
	c, err := stream.DecodeSnapshot(ctx, b)
	if err != nil {
		return nil, err
	}
	return &desktopCapture{Capture: c, DeviceTime: c.TriggerDeviceTime()}, nil
}
