package main

import (
	"bytes"
	"context"
	"encoding/json"
	"encoding/json/jsontext"
	jsonv2 "encoding/json/v2"
	"errors"
	"flag"
	"io"
	"path/filepath"
	"reflect"
	"regexp"
	"strconv"
	"strings"

	"github.com/Liccsu/wirepeek/internal/selectedfile"
)

var errGroupReport = errors.New("请选择不超过 64 KiB 的完整分组报告 JSON 普通文件")
var digestPattern = regexp.MustCompile(`^[0-9a-f]{64}$`)

// Bound arrays before decoding structs. No group output contains a null,
// a context window, or an array larger than the number of possible pairs.
func checkReportShape(ctx context.Context, data []byte) error {
	d := jsontext.NewDecoder(bytes.NewReader(data))
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		t, err := d.ReadToken()
		if err != nil || t.Kind() == 'n' {
			return errGroupReport
		}
		level := d.StackDepth()
		if level == 0 {
			return nil // Unmarshal below checks the entire document.
		}
		if level > 4 {
			return errGroupReport
		}
		kind, n := d.StackIndex(level)
		if kind == '[' && n > maxCases*(maxCases-1)/2 || kind == '{' && n > 20 {
			return errGroupReport
		}
	}
}

// Verify the report's internal structure, then retain only ordered digests.
// Even a consistent report cannot authenticate the descriptions or reviews.
func groupKeys(ctx context.Context, path string) ([]reviewKey, error) {
	if !strings.EqualFold(filepath.Ext(path), ".json") {
		return nil, errGroupReport
	}
	data, err := selectedfile.Read(ctx, path, 2, 64<<10, errGroupReport)
	if err != nil {
		return nil, err
	}
	if err := checkReportShape(ctx, data); err != nil {
		return nil, err
	}
	var r groupReport
	if jsonv2.Unmarshal(data, &r, jsonv2.RejectUnknownMembers(true)) != nil ||
		len(r.Cases) < 2 || len(r.Cases) > maxCases || r.Reviews == nil || r.Applied != nil && len(r.Reviews) == 0 {
		return nil, errGroupReport
	}
	seen := make(map[string]bool)
	var keys []reviewKey
	for _, o := range r.Cases {
		if !digestPattern.MatchString(o.Snapshot) || !digestPattern.MatchString(o.Firmware) || seen[o.Snapshot] ||
			o.History != nil || o.Trigger == 0 || o.Status == "" || o.Build == "" {
			return nil, errGroupReport
		}
		seen[o.Snapshot] = true
		keys = append(keys, reviewKey{o.Snapshot, o.Firmware})
	}
	reviewed := make(map[[2]int]bool)
	for _, entry := range r.Reviews {
		a, b := entry.Before, entry.After
		pair := [2]int{a, b}
		if a < 1 || a >= b || b > len(keys) || reviewed[pair] || !validChoice(entry.Decision) {
			return nil, errGroupReport
		}
		reviewed[pair] = true
	}
	expected := groupReport{Cases: r.Cases, Reviews: r.Reviews}
	expected.classify()
	expected.resolveReviews(r.Applied != nil)
	if !reflect.DeepEqual(expected, r) {
		return nil, errGroupReport
	}
	return keys, ctx.Err()
}

func runLookup(ctx context.Context, args []string, out io.Writer) error {
	usage := errors.New("用法 faultdiff lookup -report group.json -context 1..100 -- 1 a.json a.elf 3 c.json c.elf（编号须递增）")
	flags := flag.NewFlagSet("faultdiff lookup", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	options := make(map[string]string)
	for _, name := range []string{"report", "context"} {
		flags.Func(name, "", func(s string) error {
			if s == "" || options[name] != "" {
				return usage
			}
			options[name] = s
			return nil
		})
	}
	if flags.Parse(args) != nil || flags.NArg() != 6 || options["report"] == "" {
		return usage
	}
	number := func(s string) int {
		n, err := strconv.ParseUint(s, 10, 8)
		if err != nil {
			return 0
		}
		return int(n)
	}
	a, b, limit := number(flags.Arg(0)), number(flags.Arg(3)), number(options["context"])
	if a == 0 || a >= b || b > maxCases || limit < 1 || limit > 100 {
		return usage
	}
	keys, err := groupKeys(ctx, options["report"])
	if err != nil {
		return err
	}
	if b > len(keys) {
		return usage
	}
	x, y := flags.Arg(2), flags.Arg(5)
	result, err := compare(ctx, flags.Arg(1), x, flags.Arg(4), y, limit)
	if err != nil {
		return err
	}
	if err := result.Before.ensureFingerprint(ctx, x); err != nil {
		return err
	}
	if err := result.After.ensureFingerprint(ctx, y); err != nil {
		return err
	}
	actual := result.record("")
	if actual.Before != keys[a-1] || actual.After != keys[b-1] {
		return errors.New("文件指纹或顺序与分组报告编号不符")
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	return json.NewEncoder(out).Encode(struct {
		BeforeCase int        `json:"beforeCase"`
		AfterCase  int        `json:"afterCase"`
		Comparison comparison `json:"comparison"`
	}{a, b, result})
}
