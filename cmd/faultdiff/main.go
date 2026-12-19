// Command faultdiff compares two explicit snapshot / firmware pairs offline.
// It never opens a device, writes back to evidence, or follows embedded paths.
package main

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/Liccsu/wirepeek/internal/firmware"
	"github.com/Liccsu/wirepeek/internal/selectedfile"
	"github.com/Liccsu/wirepeek/internal/stream"
)

type observation struct {
	Snapshot string  `json:"snapshotSha256"`
	Trigger  uint64  `json:"triggerId"`
	Rule     string  `json:"rule,omitempty"`
	Firmware string  `json:"firmwareSha256,omitempty"`
	Build    string  `json:"buildIdComparison"`
	Status   string  `json:"status"`
	Function string  `json:"function,omitempty"`
	Offset   *uint32 `json:"offset,omitempty"`
	device   string
}

type comparison struct {
	Decision   string      `json:"decision,omitempty"`
	Before     observation `json:"before"`
	After      observation `json:"after"`
	Device     string      `json:"deviceIdComparison"`
	Suggestion string      `json:"suggestion"`
}

func relation(a, b string) string {
	if a == "" || b == "" {
		return "unknown"
	}
	if a == b {
		return "equal"
	}
	return "different"
}

func inspect(ctx context.Context, file, image string) (observation, error) {
	var o observation
	invalid := errors.New("请选择不超过 16 MiB 的故障快照 JSON 普通文件")
	if !strings.EqualFold(filepath.Ext(file), ".json") {
		return o, invalid
	}
	data, err := selectedfile.Read(ctx, file, 2, stream.MaxSnapshotBytes, invalid)
	if err != nil {
		return o, err
	}
	c, err := stream.DecodeSnapshot(ctx, data)
	if err != nil {
		return o, err
	}
	o.Snapshot = fmt.Sprintf("%x", sha256.Sum256(data))
	o.Trigger = c.TriggerID
	o.device = c.TriggerDeviceID()
	o.Build = "unknown"
	// A custom label alone does not establish the exception type.
	for _, rule := range stream.DefaultRules {
		if rule.Name == c.Rule {
			if matches, _ := regexp.MatchString(rule.Pattern, c.Lines[c.Before].Text); matches {
				o.Rule = rule.Name
			}
			break
		}
	}
	if o.Rule == "" {
		o.Status = "unverified_rule"
		return o, nil
	}
	pc, ok := c.TriggerPC()
	if !ok {
		o.Status = "no_unique_trigger_pc"
		return o, nil
	}
	build := c.TriggerBuildID()
	if build == "" {
		for field := range strings.FieldsSeq(c.Lines[c.Before].Text) {
			if strings.HasPrefix(field, "GNU_BUILD_ID=") {
				o.Status = "invalid_build_id"
				return o, nil
			}
		}
	}
	var cache firmware.Cache
	result, err := cache.Load(ctx, image, []uint32{pc})
	if err != nil {
		return o, err
	}
	o.Firmware = result.SHA256
	result = result.WithTriggerID(build)
	o.Build = relation(result.TriggerBuildID, result.BuildID)
	if o.Build == "different" {
		o.Status = "build_id_conflict"
		return o, nil
	}
	match := result.Matches[0]
	o.Status = match.Status
	if match.Status == "matched" {
		o.Function = match.Name
		o.Offset = &match.Offset
	}
	return o, nil
}

func compare(ctx context.Context, a, x, b, y string) (comparison, error) {
	first, err := inspect(ctx, a, x)
	if err != nil {
		return comparison{}, fmt.Errorf("基线故障读取失败，%w", err)
	}
	next, err := inspect(ctx, b, y)
	if err != nil {
		return comparison{}, fmt.Errorf("待比较故障读取失败，%w", err)
	}
	r := comparison{Before: first, After: next, Device: relation(first.device, next.device), Suggestion: "insufficient"}
	if first.Offset != nil && next.Offset != nil {
		r.Suggestion = "different"
		if first.Rule == next.Rule && first.Function == next.Function && *first.Offset == *next.Offset {
			r.Suggestion = "candidate"
		}
	}
	return r, ctx.Err()
}

func run(ctx context.Context, args []string, out io.Writer) error {
	flags := flag.NewFlagSet("faultdiff", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	a := flags.String("before", "", "")
	x := flags.String("before-elf", "", "")
	b := flags.String("after", "", "")
	y := flags.String("after-elf", "", "")
	choice := flags.String("decision", "", "")
	save := flags.String("save-review", "", "")
	load := flags.String("review", "", "")
	if flags.Parse(args) != nil || flags.NArg() != 0 || *a == "" || *x == "" || *b == "" || *y == "" {
		return errors.New("用法 faultdiff -before a.json -before-elf a.elf -after b.json -after-elf b.elf [-decision same|separate [-save-review note.json] | -review note.json]")
	}
	result, err := compare(ctx, *a, *x, *b, *y)
	if err != nil {
		return err
	}
	if err := result.applyReview(ctx, *choice, *load, *save, *x, *y); err != nil {
		return err
	}
	return json.NewEncoder(out).Encode(result)
}

func main() {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	err := run(ctx, os.Args[1:], os.Stdout)
	cancel()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
