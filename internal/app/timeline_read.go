package app

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"time"

	"github.com/Liccsu/wirepeek/internal/selectedfile"
	"github.com/Liccsu/wirepeek/internal/timeline"
	"github.com/egoist/mygo"
)

// Only the native picker supplies a path. Never reuse an imported archive ID
// for exporting or releasing the live desktop snapshot.
func (t *Terminal) OpenTimeline(ctx context.Context) (*timeline.DesktopTimeline, error) {
	return t.openTimeline(ctx, func() (string, error) {
		paths, err := mygo.Dialog.Open(mygo.OpenDialogOptions{Parent: mygo.CallerWindow(ctx), Title: "只读打开联合记录", Filters: []mygo.FileFilter{{Name: "WirePeek JSON", Extensions: []string{"json", "JSON"}}}})
		if err != nil {
			return "", errors.New("无法打开联合记录选择框")
		}
		if len(paths) == 0 {
			return "", nil
		}
		return paths[0], nil
	})
}

func (t *Terminal) openTimeline(ctx context.Context, choose func() (string, error)) (*timeline.DesktopTimeline, error) {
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
	bad := errors.New("请选择不超过 8 MiB 的联合 JSON 普通文件，不支持链接")
	if !strings.EqualFold(filepath.Ext(path), ".json") {
		return nil, bad
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	data, err := selectedfile.Read(ctx, path, 2, timeline.MaxFileSize, bad)
	if err != nil {
		return nil, err
	}
	return timeline.Decode(ctx, data)
}
