package harness

import (
	"context"
	"fmt"
	"sort"

	"github.com/Liccsu/wirepeek/internal/engine"
	"github.com/Liccsu/wirepeek/internal/stream"
)

const pageBudget = 128 << 10

type PageOptions struct {
	After      uint64 `json:"after,omitempty" jsonschema:"IDs strictly after this line, oldest first"`
	Before     uint64 `json:"before,omitempty" jsonschema:"IDs strictly before this line"`
	Around     uint64 `json:"around,omitempty" jsonschema:"Center the page on this exact line ID"`
	Until      uint64 `json:"until,omitempty" jsonschema:"Keep this upper line ID from a previous page"`
	Limit      int    `json:"limit,omitempty" jsonschema:"1..200, default 50"`
	IncludeHex bool   `json:"includeHex,omitempty" jsonschema:"Include raw bytes as hex"`
}

// SearchPattern keeps inverse filters out of wait and write assertions.
type SearchPattern struct {
	Pattern
	Exclude bool `json:"exclude,omitempty" jsonschema:"Keep lines NOT matching the text or regex. Incompatible with hex."`
}

func (s SearchPattern) query() engine.Query {
	q := s.Pattern.query()
	q.Exclude = s.Exclude
	return q
}

type searchInput struct {
	SearchPattern
	PageOptions
}

// Keep the cursor or anchor in view even if every line is close to 4 KiB.
// Only text and raw bytes count towards the page budget.
func page(lines []stream.Line, pivot, limit int, raw bool) ([]stream.Line, int) {
	if len(lines) == 0 {
		return []stream.Line{}, 0
	}
	cost := func(l stream.Line) int {
		if raw {
			return len(l.Text) + len(l.Hex)
		}
		return len(l.Text)
	}
	left, right := pivot, pivot+1
	budget := pageBudget - cost(lines[pivot])
	for right-left < limit && (left > 0 || right < len(lines)) {
		if left > 0 && (right == len(lines) || pivot-left < right-pivot) {
			budget -= cost(lines[left-1])
			if budget < 0 {
				break
			}
			left--
		} else {
			budget -= cost(lines[right])
			if budget < 0 {
				break
			}
			right++
		}
	}
	out := append([]stream.Line{}, lines[left:right]...)
	if !raw {
		for i := range out {
			out[i].Hex = ""
		}
	}
	return out, left
}

func (s *service) read(p PageOptions, q engine.Query) (any, error) {
	if p.Limit == 0 {
		p.Limit = 50
	}
	if p.Limit < 1 || p.Limit > 200 {
		return nil, fmt.Errorf("limit must be 1..200")
	}
	if (p.After != 0 && p.Before != 0) || (p.Around != 0 && (p.After != 0 || p.Before != 0)) {
		return nil, fmt.Errorf("choose one of after, before, around")
	}
	q.Before, q.After, q.Around, q.Until = p.Before, p.After, p.Around, p.Until
	found, err := s.Engine.SearchLogs(q)
	if err != nil {
		return nil, err
	}
	if p.After > 0 && found.Oldest > 0 && p.After < found.Oldest-1 {
		return nil, fmt.Errorf("CURSOR_EXPIRED: oldest retained line is %d", found.Oldest)
	}
	pivot := len(found.Lines) - 1
	if p.After != 0 {
		pivot = 0
	}
	if p.Around != 0 {
		pivot = sort.Search(len(found.Lines), func(i int) bool { return found.Lines[i].ID >= p.Around })
	}
	lines, skip := page(found.Lines, pivot, p.Limit, p.IncludeHex || q.Hex)
	found.Lines = lines
	found.Offset += skip
	return found, nil
}

type captureInput struct {
	ID         uint64 `json:"id" jsonschema:"Capture ID from list_captures"`
	IncludeHex bool   `json:"includeHex,omitempty"`
	Offset     int    `json:"offset,omitempty" jsonschema:"Zero-based offset within the capture"`
	Limit      int    `json:"limit,omitempty" jsonschema:"1..131, default 131"`
}
type awaitCapture struct {
	AfterID         uint64 `json:"afterId,omitempty" jsonschema:"Only match a higher capture ID, e.g. lastId from list_captures"`
	Rule            string `json:"rule,omitempty" jsonschema:"Exact rule name. Omit for any trigger."`
	OnTrigger       bool   `json:"onTrigger,omitempty" jsonschema:"Return immediately on trigger instead of waiting for completion or truncation"`
	RequireComplete bool   `json:"requireComplete,omitempty" jsonschema:"Require exactly 100 lines before and 30 after the fault"`
	TimeoutMS       int    `json:"timeoutMs,omitempty"`
}

func (s *service) logs() {
	tool(s, "get_log_stats", "Read published counters (spanMs covers the last spanLines contiguous host-timed rows when at least two), tail line ID, pending decoded text, provisional partialRule and partialHex (including incomplete bytes).", read, func(_ context.Context, _ empty) (any, error) {
		f := s.Engine.Snapshot()
		var tail uint64
		if len(f.Lines) > 0 {
			tail = f.Lines[len(f.Lines)-1].ID
		}
		return fields{"stats": f.Stats, "lastId": tail, "partial": f.Partial, "partialHex": f.PartialHex, "partialRule": f.PartialRule, "version": f.Version}, nil
	})
	tool(s, "read_logs", "Read retained lines in order. Default is the tail. Page with before, after or around, and keep until fixed. See get_log_stats for partial bytes.", read, func(_ context.Context, in PageOptions) (any, error) {
		return s.read(in, engine.Query{})
	})
	tool(s, "search_logs", "Search retained lines by literal, regex or byte-aligned hex. Returns result line count (retained nonmatches when exclude=true), page offset, lines, upper ID, scanned lines and buffer evictions. Evicted lines are not searched.", read, func(_ context.Context, in searchInput) (any, error) {
		if in.Text == "" {
			return nil, fmt.Errorf("empty search: use read_logs")
		}
		return s.read(in.PageOptions, in.query())
	})
	tool(s, "clear_logs", "Discard the live ring and partial bytes. Retain previous captures. Active windows are truncated.", control, func(_ context.Context, _ empty) (any, error) {
		if err := s.Engine.Clear(); err != nil {
			return nil, err
		}
		s.changed(Reset)
		return s.status(s.current()), nil
	})
	tool(s, "list_captures", "Read active and retained windows with an ordered RX cursor, lastId, suppressed and droppedBytes. Save lastId before a test to exclude old faults.", read, func(_ context.Context, _ empty) (any, error) {
		return s.Engine.CaptureIndex()
	})
	tool(s, "get_capture", "Read one crash window, line IDs, metadata and truncation reason. If more is true continue from nextOffset.", read, func(_ context.Context, in captureInput) (any, error) {
		c, err := s.Engine.Capture(in.ID)
		if err != nil {
			return nil, err
		}
		if in.Limit == 0 {
			in.Limit = 131
		}
		total := len(c.Lines)
		if in.Offset < 0 || in.Offset >= total || in.Limit < 1 || in.Limit > 131 {
			return nil, fmt.Errorf("offset out of range or limit outside 1..131")
		}
		c.Lines, _ = page(c.Lines[in.Offset:], 0, in.Limit, in.IncludeHex)
		next := in.Offset + len(c.Lines)
		return fields{"capture": c, "total": total, "nextOffset": next, "more": next < total}, nil
	})
	tool(s, "get_evidence", "Read local fault evidence with link metadata, line numbers and trigger context. Limited to 128 KiB.", read, func(_ context.Context, in struct {
		ID uint64 `json:"id"`
	}) (any, error) {
		c, err := s.Engine.Capture(in.ID)
		if err != nil {
			return nil, err
		}
		evidence, err := formatEvidence(c)
		return fields{"id": c.ID, "evidence": evidence}, err
	})
	tool(s, "wait_for_capture", "Wait for the first matching new fault or a retained one. Returns a capture summary. Check complete and reason.", read, func(ctx context.Context, in awaitCapture) (any, error) {
		if in.OnTrigger && in.RequireComplete {
			return nil, fmt.Errorf("onTrigger and requireComplete are mutually exclusive")
		}
		ctx, cancel, err := withTimeout(ctx, in.TimeoutMS, 5000)
		if err != nil {
			return nil, err
		}
		defer cancel()
		return s.wait(ctx, func(_ engine.View) (any, bool, error) {
			index, err := s.Engine.CaptureIndex()
			if err != nil {
				return nil, false, err
			}
			for _, c := range index.Captures {
				if c.ID <= in.AfterID || in.Rule != "" && c.Rule != in.Rule {
					continue
				}
				if !in.OnTrigger && !c.Complete && c.Reason == "" {
					return nil, false, nil
				}
				if in.RequireComplete && c.Timed {
					return nil, false, fmt.Errorf("CAPTURE_TRUNCATED: #%d timed window cannot verify strict line counts", c.ID)
				}
				if in.RequireComplete && (!c.Complete || c.Before != 100 || c.After != 30) {
					return nil, false, fmt.Errorf("CAPTURE_TRUNCATED: #%d before=%d/100 after=%d/30 %s", c.ID, c.Before, c.After, c.Reason)
				}
				return c, true, nil
			}
			return nil, false, nil
		})
	})
}
