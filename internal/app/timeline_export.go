package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"

	"github.com/Liccsu/wirepeek/internal/timeline"
	"github.com/egoist/mygo"
)

// Hold one immutable copy, including the original HEX and exact host clocks.
// Neither paths nor replacement evidence are accepted from the WebView.
type timelineArchive struct {
	saving atomic.Bool
	mu     sync.Mutex
	id     uint64
	data   []byte
}

func (a *timelineArchive) freeze(f timeline.DesktopTimeline) (timeline.DesktopTimeline, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	f.ID, f.Schema = a.id+1, timeline.SchemaV1
	if f.Trigger != nil {
		f.Schema = timeline.SchemaV2
	}
	data, err := json.Marshal(f)
	if err != nil {
		return timeline.DesktopTimeline{}, err
	}
	a.id, a.data = f.ID, data
	return f, nil
}

func (t *Terminal) ReleaseTimeline(id uint64) {
	a := &t.archive
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.id == id {
		a.data = nil
	}
}

func (a *timelineArchive) lookup(id uint64) ([]byte, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.data == nil || id != a.id {
		return nil, errors.New("时间线已关闭或更新，请重新冻结")
	}
	return a.data, nil
}

func (t *Terminal) ExportTimeline(ctx context.Context, id uint64) (string, error) {
	return t.saveTimeline(ctx, id, func() (string, error) {
		return mygo.Dialog.Save(mygo.SaveDialogOptions{Parent: mygo.CallerWindow(ctx), DefaultPath: fmt.Sprintf("wirepeek-timeline-%d.json", id)})
	})
}

func (t *Terminal) saveTimeline(ctx context.Context, id uint64, choose func() (string, error)) (string, error) {
	a := &t.archive
	if !a.saving.CompareAndSwap(false, true) {
		return "", errors.New("时间线导出尚未结束")
	}
	defer a.saving.Store(false)
	if _, err := a.lookup(id); err != nil {
		return "", err
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}
	path, err := choose()
	if path == "" || err != nil {
		return "", err
	}
	if err = ctx.Err(); err != nil {
		return "", err
	}
	if _, err = writeDesktopExport(ctx, path, func() ([]byte, error) { return a.lookup(id) }); err != nil {
		return "", err
	}
	return path, nil
}
