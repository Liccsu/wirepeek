package main

import (
	"context"
	"encoding/json/v2"
	"errors"
	"os"
	"path/filepath"
	"strings"

	"github.com/Liccsu/wirepeek/internal/firmware"
	"github.com/Liccsu/wirepeek/internal/selectedfile"
)

// Keep a manual choice independent of the current automatic suggestion.
// No log strings, source paths, device IDs, function names or executable code.
type reviewKey struct {
	Snapshot string `json:"snapshotSha256"`
	Firmware string `json:"firmwareSha256"`
}
type review struct {
	Schema   string    `json:"schema"`
	Before   reviewKey `json:"before"`
	After    reviewKey `json:"after"`
	Decision string    `json:"decision"`
}

func (r *comparison) record(choice string) review {
	return review{Schema: "wirepeek.fault-review.v1", Before: reviewKey{r.Before.Snapshot, r.Before.Firmware},
		After: reviewKey{r.After.Snapshot, r.After.Firmware}, Decision: choice}
}

var errReview = errors.New("复核记录无效、文件指纹或比较顺序发生变化")
var errSave = errors.New("无法新建复核记录，请选择未占用的 JSON 文件名")

func validChoice(choice string) bool { return choice == "same" || choice == "separate" }

func (r *comparison) applyReview(ctx context.Context, choice, load, save, beforeImage, afterImage string) error {
	if load != "" || save != "" {
		// A missing trigger PC skips symbol resolution. A persistent decision
		// still needs both exact firmware files, even when no symbol was read.
		for _, input := range []struct {
			obs  *observation
			path string
		}{{&r.Before, beforeImage}, {&r.After, afterImage}} {
			if input.obs.Firmware == "" {
				digest, err := firmware.FileSHA256(ctx, input.path)
				if err != nil {
					return err
				}
				input.obs.Firmware = digest
			}
		}
	}
	if load != "" {
		if choice != "" || save != "" || !strings.EqualFold(filepath.Ext(load), ".json") {
			return errReview
		}
		data, err := selectedfile.Read(ctx, load, 2, 4096, errReview)
		if err != nil {
			return err
		}
		var prior review
		if json.Unmarshal(data, &prior, json.RejectUnknownMembers(true)) != nil || !validChoice(prior.Decision) || prior != r.record(prior.Decision) {
			return errReview
		}
		r.Decision = prior.Decision
		return nil
	}
	if choice == "" && save == "" {
		return nil
	}
	if !validChoice(choice) {
		return errors.New("请用 -decision same 或 -decision separate 指定人工决定")
	}
	r.Decision = choice
	if save == "" {
		return nil
	}
	if !strings.EqualFold(filepath.Ext(save), ".json") || strings.Contains(filepath.Base(save), ":") {
		return errSave
	}
	data, err := json.Marshal(r.record(choice))
	if err != nil {
		return err
	}
	if err = ctx.Err(); err != nil {
		return err
	}
	dir, err := os.OpenRoot(filepath.Dir(save))
	if err != nil {
		return errSave
	}
	defer dir.Close()
	f, err := dir.OpenFile(filepath.Base(save), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return errSave
	}
	_, writeErr := f.Write(data)
	if closeErr := f.Close(); writeErr != nil || closeErr != nil {
		return errSave
	}
	return nil
}
