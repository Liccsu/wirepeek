package engine

import (
	"encoding/hex"

	"github.com/Liccsu/wirepeek/internal/stream"
)

const recentLimit = 4

type exchangeGuard struct {
	id     uint64
	before CaptureIndex
}

// ExchangeFailure covers the interval from the pre-write mark to the
// failure snapshot. It makes no claim that the request caused a fault.
type ExchangeFailure struct {
	Recent      []ReplySegment   `json:"recent,omitempty"`
	Captures    []CaptureSummary `json:"captures,omitempty"`
	Triggered   uint64           `json:"triggered"`
	Suppressed  uint64           `json:"suppressed"`
	Truncated   bool             `json:"truncated"`
	Unavailable bool             `json:"unavailable"`
}

type ReplySegment struct {
	ID      uint64 `json:"id"`
	Text    string `json:"text"`
	Hex     string `json:"hex"`
	Partial bool   `json:"partial"`
}

func (e *Engine) exchangeFailure(start CaptureIndex) *ExchangeFailure {
	f := &ExchangeFailure{}
	var lines []stream.Line
	var partial uint64
	var offset int
	c := start.Cursor
	err := e.dispatch(func(w *worker) {
		if c.Generation != w.generation || c.Line > w.seq || e.dropped.Load() != start.DroppedBytes {
			f.Unavailable = true
			return
		}
		summaries, last := w.detector.Summaries()
		f.Triggered = last - start.LastID
		f.Suppressed = w.detector.Suppressed - start.Suppressed
		for _, s := range summaries {
			if s.ID > start.LastID {
				f.Captures = append(f.Captures, s)
			}
		}
		// One extra header accounts for a marked character prefix moved to the
		// following segment by the framer. Decode outside the ingest worker.
		count := min(w.seq-c.Line, uint64(w.ring.Len()), recentLimit+1)
		f.Truncated = count < w.seq-c.Line
		if !f.Truncated {
			offset = c.PartialBytes
		}
		lines = w.ring.Slice(w.ring.Len()-int(count), w.ring.Len())
		if w.framer.PendingBytes() > 0 {
			partial = w.seq + 1
			lines = append(lines, stream.Line{ID: partial, Codec: w.framer.Codec, Hex: w.framer.PreviewHex()})
		}
	}, true)
	if err != nil || f.Unavailable {
		return &ExchangeFailure{Unavailable: true}
	}
	for _, line := range lines {
		b, err := hex.DecodeString(line.Hex)
		if err != nil {
			return &ExchangeFailure{Unavailable: true}
		}
		if offset >= len(b) {
			offset -= len(b)
			continue
		}
		pending := line.ID == partial
		body := line.Codec.TextAfterMark(b, offset, pending)
		segment := ReplySegment{ID: line.ID, Hex: line.Hex[2*offset:], Partial: pending}
		switch {
		case pending:
			segment.Text = line.Codec.PreviewText(body)
		case offset == 0:
			segment.Text = line.Text
		default:
			segment.Text = line.Codec.MakeLineAt(line.ID, body, line.Continued, line.Time).Text
		}
		f.Recent = append(f.Recent, segment)
		offset = 0
	}
	if len(f.Recent) > recentLimit {
		f.Truncated = true
		f.Recent = f.Recent[len(f.Recent)-recentLimit:]
	}
	return f
}
