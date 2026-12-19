package main

import (
	"context"
	"errors"
	"strconv"
	"time"

	"github.com/Liccsu/wirepeek/internal/firmware"
	"github.com/Liccsu/wirepeek/internal/stream"
	"github.com/egoist/mygo"
)

// ResolveFirmware never accepts a file path or arbitrary addresses from JS.
func (t *Terminal) ResolveFirmware(ctx context.Context, id uint64) (*firmware.Result, error) {
	if !t.firmwareBusy.CompareAndSwap(false, true) {
		return nil, errors.New("正在解析固件")
	}
	defer t.firmwareBusy.Store(false)
	t.annotations = nil
	t.sources = nil
	c, err := t.core.Capture(id)
	if err != nil {
		return nil, err
	}
	result, err := t.chooseFirmware(ctx, c, func() (string, error) {
		paths, err := mygo.Dialog.Open(mygo.OpenDialogOptions{
			Parent: mygo.CallerWindow(ctx), Title: "选择用于核对快照的固件",
			Filters: []mygo.FileFilter{{Name: "ARM ELF / AXF", Extensions: []string{"elf", "axf", "ELF", "AXF"}}},
		})
		if err != nil || len(paths) == 0 {
			return "", err
		}
		return paths[0], nil
	})
	if err == nil && result != nil {
		t.annotations = redact(c, *result)
		if t.annotations != nil {
			t.sources = result.Matches
		}
	}
	return result, err
}
func (t *Terminal) chooseFirmware(ctx context.Context, c stream.Capture, choose func() (string, error)) (*firmware.Result, error) {
	if !c.Complete && c.Reason == "" {
		return nil, errors.New("请等待快照采集结束")
	}
	var addresses []uint32
	for _, h := range c.RegisterHints {
		if h.Name != "PC" && h.Name != "LR" {
			continue
		}
		n, err := strconv.ParseUint(h.Value, 0, 32)
		if err != nil {
			return nil, err
		}
		addresses = append(addresses, uint32(n))
	}
	if len(addresses) == 0 {
		return nil, errors.New("没有可定位的 PC 或 LR")
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	path, err := choose()
	if err != nil || path == "" {
		return nil, err
	}
	// Cooperative deadline between chunks. An OS read can take longer.
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	r, err := t.symbols.Load(ctx, path, addresses)
	if err != nil {
		return nil, err
	}
	r = r.WithTriggerID(c.TriggerBuildID())
	return &r, nil
}

// CheckSource takes only a candidate index and the selection key from the UI.
func (t *Terminal) CheckSource(ctx context.Context, id uint64, digest string, index int) (string, error) {
	return t.selectSource(ctx, id, digest, index, sourcePicker(ctx))
}

func sourcePicker(ctx context.Context) func() (string, error) {
	return func() (string, error) {
		paths, err := mygo.Dialog.Open(mygo.OpenDialogOptions{Parent: mygo.CallerWindow(ctx), Title: "选择同名源码文件核对版本（最大 4 MiB）"})
		if err != nil {
			return "", errors.New("无法选择源码文件")
		}
		if len(paths) == 0 {
			return "", nil
		}
		return paths[0], nil
	}
}

func (t *Terminal) selectSource(ctx context.Context, id uint64, digest string, index int, choose func() (string, error)) (string, error) {
	if !t.firmwareBusy.CompareAndSwap(false, true) {
		return "", errors.New("固件操作尚未结束")
	}
	defer t.firmwareBusy.Store(false)
	if err := t.validateSource(ctx, id, digest, index); err != nil {
		return "", err
	}
	path, err := choose()
	if err != nil || path == "" {
		return "", err
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	return t.sources[index].CheckSource(ctx, path)
}

// Called with firmwareBusy held.
func (t *Terminal) validateSource(ctx context.Context, id uint64, digest string, index int) error {
	a := t.annotations
	if a == nil || a.CaptureID != id || a.digest != digest || index < 0 || index >= len(t.sources) || index >= len(a.Rows) || a.Rows[index].SourceLine == 0 {
		return errors.New("定位结果已变更，请重新选择固件")
	}
	return ctx.Err()
}
