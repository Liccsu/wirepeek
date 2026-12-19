package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/Liccsu/wirepeek/internal/firmware"
	"github.com/Liccsu/wirepeek/internal/stream"
	"github.com/Liccsu/wirepeek/internal/workspace"
	"github.com/egoist/mygo"
)

// Deliberately separate schema: never serialize a capture or a resolver result.
type annotationSummary struct {
	digest         string
	Schema         string          `json:"schema"`
	CaptureID      uint64          `json:"captureId"`
	TriggerID      uint64          `json:"triggerId"`
	Comparison     string          `json:"buildIdComparison"`
	TargetVerified bool            `json:"targetVerified"`
	Rows           []annotationRow `json:"rows"`
}
type annotationRow struct {
	LineID     uint64  `json:"lineId"`
	Register   string  `json:"register"`
	Status     string  `json:"status"`
	Offset     *uint32 `json:"offset,omitempty"`
	SourceLine uint32  `json:"sourceLine,omitempty"`
}

func redact(c stream.Capture, r firmware.Result) *annotationSummary {
	if r.SHA256 == "" || len(r.Matches) == 0 || len(r.Matches) > 16 {
		return nil
	}
	summary := &annotationSummary{digest: r.SHA256, Schema: "wirepeek.location-summary.v1", CaptureID: c.ID, TriggerID: c.TriggerID, Comparison: "unknown"}
	if r.BuildID != "" && r.TriggerBuildID != "" {
		if r.BuildID != r.TriggerBuildID {
			return nil
		}
		summary.Comparison = "equal"
	}
	for _, hint := range c.RegisterHints {
		if hint.Name != "PC" && hint.Name != "LR" {
			continue
		}
		i := len(summary.Rows)
		if i >= len(r.Matches) {
			return nil
		}
		m := r.Matches[i]
		row := annotationRow{LineID: hint.LineID, Register: hint.Name, Status: m.Status}
		switch m.Status {
		case "matched":
			offset := m.Offset
			row.Offset = &offset
			if _, line, ok := strings.Cut(m.Source, ":"); ok {
				if n, err := strconv.ParseUint(line, 10, 32); err == nil {
					row.SourceLine = uint32(n)
				}
			}
		case "unknown", "ambiguous":
		default:
			return nil
		}
		summary.Rows = append(summary.Rows, row)
	}
	if len(summary.Rows) != len(r.Matches) {
		return nil
	}
	return summary
}

// ExportAnnotations accepts a selection key only. The native dialog supplies
// the destination, and the backend holds the last resolved summary.
func (t *Terminal) ExportAnnotations(ctx context.Context, id uint64, digest string) (string, error) {
	return t.saveAnnotations(ctx, id, digest, func() (string, error) {
		return mygo.Dialog.Save(mygo.SaveDialogOptions{Parent: mygo.CallerWindow(ctx), DefaultPath: fmt.Sprintf("wirepeek-location-summary-%d.json", id)})
	})
}

func (t *Terminal) saveAnnotations(ctx context.Context, id uint64, digest string, choose func() (string, error)) (string, error) {
	if !t.firmwareBusy.CompareAndSwap(false, true) {
		return "", errors.New("固件操作尚未结束")
	}
	defer t.firmwareBusy.Store(false)
	a := t.annotations
	if a == nil || a.CaptureID != id || a.digest != digest {
		return "", errors.New("定位结果已变更，请重新选择固件")
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}
	path, err := choose()
	if path == "" || err != nil {
		return "", err
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}
	b, err := json.MarshalIndent(a, "", "  ")
	if err != nil {
		return "", err
	}
	return path, workspace.WriteFile(path, b)
}
