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
