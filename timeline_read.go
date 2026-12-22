package main

import (
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"encoding/json/jsontext"
	jsonv2 "encoding/json/v2"
	"errors"
	"io"
	"net"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/Liccsu/wirepeek/internal/selectedfile"
	"github.com/Liccsu/wirepeek/internal/stream"
	"github.com/egoist/mygo"
)

const maxTimelineFile = 8 << 20
const safeInt = 1<<53 - 1

var errTimelineFile = errors.New("联合记录格式无效或证据不一致，请选择 WirePeek 导出的完整联合 JSON")

// Only the native picker supplies a path. Never reuse an imported archive ID
// for exporting or releasing the live desktop snapshot.
func (t *Terminal) OpenTimeline(ctx context.Context) (*desktopTimeline, error) {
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

func (t *Terminal) openTimeline(ctx context.Context, choose func() (string, error)) (*desktopTimeline, error) {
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
	data, err := selectedfile.Read(ctx, path, 2, maxTimelineFile, bad)
	if err != nil {
		return nil, err
	}
	return decodeTimeline(ctx, data)
}

// Limit allocation before decoding typed slices. Four lanes with 400 rows
// each can contribute at most 1600 order references in total.
func timelineShape(ctx context.Context, b []byte) error {
	d := jsontext.NewDecoder(bytes.NewReader(b))
	if d.PeekKind() != '{' {
		return errTimelineFile
	}
	for n := 0; n < 90000; n++ {
		if n%256 == 0 && ctx.Err() != nil {
			return ctx.Err()
		}
		if _, err := d.ReadToken(); err != nil {
			return errTimelineFile
		}
		depth := d.StackDepth()
		if depth == 0 {
			if _, err := d.ReadToken(); err == io.EOF {
				return nil
			}
			return errTimelineFile
		}
		if depth > 6 {
			return errTimelineFile
		}
		kind, count := d.StackIndex(depth)
		if kind == '{' && count > 64 || kind == '[' && (count > 1600 || depth > 3 && count > 400) {
			return errTimelineFile
		}
	}
	return errTimelineFile
}

func decodeTimeline(ctx context.Context, b []byte) (*desktopTimeline, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if len(b) > maxTimelineFile {
		return nil, errTimelineFile
	}
	if err := timelineShape(ctx, b); err != nil {
		return nil, err
	}
	var f desktopTimeline
	if jsonv2.Unmarshal(b, &f, jsonv2.RejectUnknownMembers(true)) != nil || f.ID == 0 || f.ID > safeInt || len(f.Tabs) < 1 || len(f.Tabs) > 3 || len(f.Sample.Channels) != len(f.Tabs)+1 {
		return nil, errTimelineFile
	}
	if f.Schema != timelineV1 && (f.Schema != timelineV2 || f.Trigger == nil) {
		return nil, errTimelineFile
	}
	// Check field presence, casing and types against the actual writer.
	// Reorder objects without rounding integer evidence through float64.
	raw := jsontext.Value(bytes.Clone(b))
	out, err := json.Marshal(f)
	encoded := jsontext.Value(out)
	if err != nil || raw.Format(jsontext.ReorderRawObjects(true)) != nil || encoded.Format(jsontext.ReorderRawObjects(true)) != nil || !bytes.Equal(raw, encoded) {
		return nil, errTimelineFile
	}
	if err = f.validateTimeline(ctx); err != nil {
		return nil, err
	}
	f.ID = 0
	return &f, ctx.Err()
}

func safeLabel(s string, limit int) bool {
	return len(s) <= limit && strings.IndexFunc(s, func(r rune) bool { return unicode.IsControl(r) || unicode.In(r, unicode.Cf, unicode.Zl, unicode.Zp) }) < 0
}

func validTimelineLine(l stream.Line, enc string, gapAfter bool) bool {
	if l.ID == 0 || l.ID > safeInt || l.Trigger > l.ID || l.Gap > safeInt || len(l.Session) > 4096 || len(l.Hex) == 0 || len(l.Hex) > stream.MaxLineBytes*2 {
		return false
	}
	if !l.HasDelta && l.DeltaMS != 0 || l.HasDelta && (l.Time == "" || l.Gap != 0 || l.Session != "") {
		return false
	}
	if l.Time != "" {
		at, err := time.Parse("15:04:05.000", l.Time)
		if err != nil || at.Format("15:04:05.000") != l.Time {
			return false
		}
	}
	raw, err := hex.DecodeString(l.Hex)
	// On loss the worker flushes a short, non-triggering fragment before
	// marking the next row (or pending tail). Never accept it as a prefix.
	shortFlush := gapAfter && l.Trigger == 0
	if err != nil || bytes.IndexByte(raw[:len(raw)-1], '\n') >= 0 ||
		l.Continued && (raw[len(raw)-1] == '\n' || len(raw) < stream.MaxLineBytes-3 && !shortFlush) {
		return false
	}
	// v1 has no per-line primary codec. Its retained sessions can differ.
	codecs := []string{enc}
	if enc == "mixed" {
		codecs = []string{"utf-8", "gbk", "gb18030"}
	}
	for _, name := range codecs {
		codec, err := stream.NewTextCodec(name)
		if err != nil {
			continue
		}
		decoded := codec.MakeLineAt(l.ID, raw, l.Continued, l.Time)
		if decoded.Text == l.Text && decoded.Level == l.Level && decoded.Hex == l.Hex {
			return true
		}
	}
	return false
}

func (f *desktopTimeline) validateTimeline(ctx context.Context) error {
	lanes := f.Sample.Channels
	encodings := []string{"mixed"}
	var prev uint64
	for _, tab := range f.Tabs {
		host, port, err := net.SplitHostPort(tab.Address)
		n, e := strconv.Atoi(port)
		if err != nil || e != nil || host == "" || strings.HasPrefix(port, "+") || strings.IndexFunc(host, unicode.IsSpace) >= 0 || n < 1 || n > 65535 || !safeLabel(tab.Address, 260) || tab.ID <= prev || tab.ID > safeInt || tab.Kind != "tcp" && tab.Kind != "rtt" {
			return errTimelineFile
		}
		if _, err := stream.NewTextCodec(tab.Encoding); err != nil {
			return errTimelineFile
		}
		encodings = append(encodings, tab.Encoding)
		prev = tab.ID
	}
	var regression [4]bool
	// At most 400 rows, two cuts and two trigger fragments per lane.
	// Each gap is checked against safeInt before addition, so uint64 fits.
	var gaps [4]uint64
	for i, c := range lanes {
		regression[i] = c.ClockRegression
		if len(c.Lines) != len(c.Received) || len(c.Lines) > 400 || c.Omitted < 0 || c.Omitted > 10000-len(c.Lines) || c.Evicted > safeInt || c.DroppedBytes > safeInt || c.PendingGap > safeInt {
			return errTimelineFile
		}
		if (c.Window != nil) != (f.Schema == timelineV2) {
			return errTimelineFile
		}
		// Both formats count omitted rows in the ring separately from
		// evictions. Clearing the ring keeps the sequence, so the first
		// ID may be larger than the minimum implied by those counts.
		if len(c.Lines) == 0 && c.Omitted != 0 ||
			len(c.Lines) > 0 && c.Lines[0].ID <= c.Evicted+uint64(c.Omitted) {
			return errTimelineFile
		}
		gaps[i] = c.PendingGap
		endGap := c.PendingGap
		if win := c.Window; win != nil {
			if win.After < 0 || win.After > 10000-len(c.Lines)-c.Omitted ||
				win.GapAfter > safeInt || win.After == 0 && win.GapAfter != 0 ||
				win.Uncertain && win.After != 0 || !win.Uncertain && c.ClockRegression ||
				len(c.Lines) == 0 && win.After != 0 {
				return errTimelineFile
			}
			if len(c.Lines) > 0 && c.Lines[len(c.Lines)-1].ID > safeInt-uint64(win.After) {
				return errTimelineFile
			}
			if win.After > 0 {
				// PendingGap belongs at the live tail, not at this cut.
				endGap = win.GapAfter
				gaps[i] += win.GapAfter
			}
		}
		budget := 256 << 10
		var lastTrigger uint64
		for j, l := range c.Lines {
			if err := ctx.Err(); err != nil {
				return err
			}
			budget -= len(l.Text) + len(l.Hex)
			gapAfter := j+1 == len(c.Lines) && endGap != 0 || j+1 < len(c.Lines) && c.Lines[j+1].Gap != 0
			if budget < 0 || j > 0 && l.ID != c.Lines[j-1].ID+1 || !validTimelineLine(l, encodings[i], gapAfter) {
				return errTimelineFile
			}
			// Each row can consume at most one capture ID. A zero
			// marker consumes none, even at a session or loss boundary.
			if l.Trigger != 0 {
				if lastTrigger == 0 && l.Trigger > c.Lines[0].ID ||
					lastTrigger != 0 && l.Trigger != lastTrigger+1 {
					return errTimelineFile
				}
				lastTrigger = l.Trigger
			}
			gaps[i] += l.Gap
			at := c.Received[j]
			if at.IsZero() && c.Window != nil && !c.Window.Uncertain {
				return errTimelineFile
			}
			if at.IsZero() != (l.Time == "") || !at.IsZero() && l.Time != at.Format("15:04:05.000") {
				return errTimelineFile
			}
		}
		// The producer also counts losses outside the sampled window
		// and losses that have not yet reached the worker.
		if gaps[i] > c.DroppedBytes {
			return errTimelineFile
		}
		// Each source byte yields at most three UTF-8 bytes plus two HEX
		// digits. A short window with room for any successor cannot be cut.
		if c.Window != nil && len(c.Lines) < 400 && budget >= 5*stream.MaxLineBytes &&
			(c.Omitted != 0 || c.Window.After != 0) {
			return errTimelineFile
		}
	}
	order := f.Sample.Order
	f.Sample.OrderByReceiveTime()
	if !slices.Equal(order, f.Sample.Order) {
		return errTimelineFile
	}
	for i, c := range lanes {
		// Compare the derived clock flags as well as reference order.
		if c.ClockRegression != regression[i] {
			return errTimelineFile
		}
	}
	f.Sample.Order = order // Preserve the original null vs empty representation.
	tr := f.Trigger
	if tr == nil {
		return nil
	}
	lane := 0
	if tr.Channel != 0 {
		lane = 1 + slices.IndexFunc(f.Tabs, func(c channelInfo) bool { return c.ID == tr.Channel })
		if lane == 0 {
			return errTimelineFile
		}
	}
	if tr.Rule == "" || len(tr.Rule) > 64 || tr.Line.Trigger == 0 || !validTimelineLine(tr.Line, encodings[lane], false) {
		return errTimelineFile
	}
	var at time.Time
	if tr.At != "" {
		var err error
		at, err = time.Parse(time.RFC3339Nano, tr.At)
		if err != nil || at.IsZero() || at.Format("15:04:05.000") != tr.Line.Time {
			return errTimelineFile
		}
	} else if tr.Line.Time != "" {
		return errTimelineFile
	}
	if f.Schema == timelineV2 {
		for _, c := range lanes {
			win := c.Window
			if (at.IsZero() || lanes[lane].Window.Uncertain) && !win.Uncertain ||
				win.Relation != c.TimeRelation(at) ||
				win.Relation == "earlier" && win.After != 0 ||
				win.Relation == "later" && c.Omitted != 0 {
				return errTimelineFile
			}
		}
	}
	// Consecutive row IDs survive reconnects and drops, but the detector
	// never carries a keyword prefix across either kind of boundary.
	if p := tr.Previous; p != nil && (tr.Line.Session != "" || tr.Line.Gap != 0 ||
		!p.Continued || p.ID+1 != tr.Line.ID || !validTimelineLine(*p, encodings[lane], false)) {
		return errTimelineFile
	}
	if p := tr.Previous; p != nil {
		if p.Trigger != 0 && p.Trigger+1 != tr.Line.Trigger ||
			p.Trigger == 0 && tr.Line.Trigger == tr.Line.ID {
			return errTimelineFile
		}
	}
	found := false
	var firstTrigger uint64
	for j, l := range lanes[lane].Lines {
		if firstTrigger == 0 {
			firstTrigger = l.Trigger
		}
		if l.Trigger == tr.Line.Trigger && l.ID != tr.Line.ID {
			return errTimelineFile
		}
		if l.ID == tr.Line.ID {
			if l != tr.Line || !lanes[lane].Received[j].Equal(at) {
				return errTimelineFile
			}
			found = true
		}
		if p := tr.Previous; p != nil && l.ID == p.ID && l != *p {
			return errTimelineFile
		}
	}
	// The trigger was captured before the tail was sampled. If no longer
	// visible it must predate every retained row of that channel.
	tail := lanes[lane].Lines
	if found != tr.InTail || !found && len(tail) > 0 && tr.Line.ID >= tail[0].ID {
		return errTimelineFile
	}
	// The trigger and its predecessor are also saved independently.
	// Only rows preceding the sample contribute an additional gap.
	if !found {
		// Only unobserved rows between the old trigger and the sample
		// can account for skipped IDs before the first visible trigger.
		if firstTrigger != 0 && (firstTrigger <= tr.Line.Trigger ||
			firstTrigger-tr.Line.Trigger > tail[0].ID-tr.Line.ID) {
			return errTimelineFile
		}
		gaps[lane] += tr.Line.Gap
	}
	if p := tr.Previous; p != nil && (len(tail) == 0 || p.ID < tail[0].ID) {
		gaps[lane] += p.Gap
	}
	if gaps[lane] > lanes[lane].DroppedBytes {
		return errTimelineFile
	}
	if f.Schema == timelineV2 && !found && len(tail) > 0 && !lanes[lane].Window.Uncertain {
		// A retained source trigger must be the pivot. An expired trigger
		// predates the entire retained ring and we sample its first rows.
		if lanes[lane].Omitted != 0 || lanes[lane].Received[0].Before(at) {
			return errTimelineFile
		}
	}
	return nil
}
