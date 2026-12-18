package engine

import (
	"context"
	"encoding/hex"
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/Liccsu/wirepeek/internal/stream"
)

// Cursor identifies consumed lines plus the byte offset in the next line.
// A command following an old prompt must not match that prompt as its reply.
type Cursor struct {
	Line         uint64 `json:"line"`
	PartialBytes int    `json:"partialBytes"`
	Generation   uint64 `json:"generation"`
}

type Receipt struct {
	Bytes  int    `json:"bytes"`
	Cursor Cursor `json:"cursor"`
}

type Match struct {
	Line    stream.Line `json:"line"`
	Partial bool        `json:"partial"`
	Cursor  Cursor      `json:"cursor"`
	// MatchedHex includes the requested bytes even across LF boundaries.
	MatchedHex string `json:"matchedHex,omitempty"`
}

func (e *Engine) Mark() (Cursor, error) {
	var c Cursor
	err := e.dispatch(func(w *worker) {
		c = Cursor{w.seq, w.framer.PendingBytes(), w.generation}
	}, true)
	return c, err
}

// SendMarked serializes the mark with other writers, before the first Write.
// A fast reply may be in the ring by the time this returns.
func (e *Engine) SendMarked(ctx context.Context, data, mode, ending string) (Receipt, error) {
	var r Receipt
	err := e.send(ctx, data, mode, ending, nil, &r)
	return r, err
}

// SendAndWait holds the same non-blocking writer reservation as a desktop
// send. RX, disconnect and queries remain available during the assertion.
func (e *Engine) SendAndWait(ctx context.Context, data, mode, ending string, q Query, completeOnly bool) (Receipt, Match, error) {
	sent, reply, _, err := e.SendAndWaitCRC(ctx, data, mode, ending, nil, q, completeOnly, 0)
	return sent, reply, err
}

// SendAndWaitCRC shares the cursor and writer reservation with SendAndWait.
// A nil option leaves the encoded frame unchanged.
func (e *Engine) SendAndWaitCRC(ctx context.Context, data, mode, ending string, crc *stream.CRC16Modbus, q Query, completeOnly bool, expectedID uint64) (Receipt, Match, *ExchangeFailure, error) {
	var r Receipt
	m, err := matchPattern(q)
	if err != nil {
		return r, Match{}, nil, err
	}
	if !e.writeMu.TryLock() {
		return r, Match{}, nil, fmt.Errorf("TX_BUSY: write or exchange in progress")
	}
	defer e.writeMu.Unlock()
	var guard *exchangeGuard
	if expectedID != 0 {
		guard = &exchangeGuard{id: expectedID}
	}
	var reply Match
	err = e.sendLocked(ctx, data, mode, ending, crc, &r, guard)
	if err == nil {
		reply, err = e.waitForLog(ctx, m, &r.Cursor, completeOnly)
	}
	var failure *ExchangeFailure
	if guard != nil && r.Bytes > 0 {
		if expectedID != e.lastLinkID.Load() {
			if err == nil {
				err = fmt.Errorf("连接已变化，无法确认回复")
			}
			return r, Match{}, &ExchangeFailure{Unavailable: true}, err
		}
		if err != nil {
			failure = e.exchangeFailure(guard.before)
		}
	}
	return r, reply, failure, err
}

type scanBatch struct {
	linkEnd string
	lines   []stream.Line
	partial stream.Line
	more    bool
	changed <-chan struct{}
}

// scan copies at most 128 line headers per command. Neither a waiting
// consumer nor a slow regex ever occupies the ingest worker.
func (e *Engine) scan(c *Cursor, first, partial bool) (scanBatch, error) {
	var batch scanBatch
	var invalid error
	err := e.dispatch(func(w *worker) {
		base := w.seq - uint64(w.ring.Len())
		if first {
			c.Line, c.Generation = base, w.generation
		}
		if c.Generation != w.generation || c.Line < base || c.Line > w.seq {
			invalid = fmt.Errorf("CURSOR_EXPIRED: generation %d, retained after %d through %d", w.generation, base, w.seq)
			return
		}
		start := int(c.Line - base)
		end := min(start+128, w.ring.Len())
		batch.lines = w.ring.Slice(start, end)
		batch.more = end < w.ring.Len()
		if batch.more {
			return
		}
		if w.changed == nil {
			w.changed = make(chan struct{})
		}
		batch.changed = w.changed
		batch.linkEnd = w.linkEnd
		if partial && w.framer.PendingBytes() > 0 {
			batch.partial = stream.Line{ID: w.seq + 1, Text: w.framer.Preview(), Hex: w.framer.PreviewHex(),
				Session: w.nextSession, Gap: w.nextGap}
		}
	}, true)
	if err != nil {
		return batch, err
	}
	return batch, invalid
}

// ValidateMatch lets callers reject invalid assertions before sending bytes.
func ValidateMatch(q Query) error {
	_, err := matchPattern(q)
	return err
}

func matchPattern(q Query) (lineMatcher, error) {
	if q.Text == "" {
		return lineMatcher{}, fmt.Errorf("non-empty match text required")
	}
	return matcher(q)
}

// WaitForLog searches retained lines or only bytes following from. Text and
// regex match a single line. Binary matches span framing boundaries.
func (e *Engine) WaitForLog(ctx context.Context, q Query, from *Cursor, completeOnly bool) (Match, error) {
	m, err := matchPattern(q)
	if err != nil {
		return Match{}, err
	}
	return e.waitForLog(ctx, m, from, completeOnly)
}

// A mark can bisect a rune. Its trailing bytes are new for Hex, but decoding
// them alone would invent replacement characters at the start of a reply.
func textAfterMark(b []byte, offset int, partial bool) []byte {
	if offset == len(b) || utf8.RuneStart(b[offset]) {
		return b[offset:]
	}
	for i := offset - 1; i >= max(0, offset-utf8.UTFMax+1); i-- {
		if !utf8.RuneStart(b[i]) {
			continue
		}
		if partial && !utf8.FullRune(b[i:]) {
			return nil
		}
		_, size := utf8.DecodeRune(b[i:])
		return b[max(offset, i+size):]
	}
	return b[offset:]
}

func (e *Engine) waitForLog(ctx context.Context, m lineMatcher, from *Cursor, completeOnly bool) (Match, error) {
	var c Cursor
	first := from == nil
	if !first {
		c = *from
		if c.PartialBytes < 0 || c.PartialBytes >= stream.MaxLineBytes {
			return Match{}, fmt.Errorf("invalid partial byte offset")
		}
	}
	var carry string
	for {
		if err := ctx.Err(); err != nil {
			return Match{}, err
		}
		batch, err := e.scan(&c, first, !completeOnly)
		if cancelled := ctx.Err(); cancelled != nil {
			return Match{}, cancelled
		}
		if err != nil {
			return Match{}, err
		}
		first = false
		if batch.partial.Hex != "" {
			batch.lines = append(batch.lines, batch.partial)
		}
		for i, line := range batch.lines {
			partial := i == len(batch.lines)-1 && batch.partial.Hex != ""
			if line.Session != "" || line.Gap > 0 {
				carry = ""
			}
			end := len(line.Hex) / 2
			suffix := line
			if c.PartialBytes > 0 {
				// Framer may have moved up to three pending bytes past
				// the forced split since Mark. Carry only the consumed part.
				if line.Continued && end >= stream.MaxLineBytes-(utf8.UTFMax-1) && c.PartialBytes >= end {
					c.Line, c.PartialBytes = line.ID, c.PartialBytes-end
					continue
				}
				if c.PartialBytes > end {
					return Match{}, fmt.Errorf("CURSOR_EXPIRED: offset beyond line %d", line.ID)
				}
				suffix.Hex = line.Hex[c.PartialBytes*2:]
				if m.hex == "" {
					body, err := hex.DecodeString(line.Hex)
					if err != nil {
						return Match{}, err
					}
					body = textAfterMark(body, c.PartialBytes, partial)
					if !partial && len(body) == 0 {
						// The segment only finished an old rune, not an empty reply.
						c.Line, c.PartialBytes = line.ID, 0
						continue
					}
					if partial {
						suffix.Text = stream.PreviewText(body)
					} else {
						suffix.Text = stream.MakeLineAt(line.ID, body, false, line.Time).Text
					}
				}
			}
			if partial && suffix.Hex == "" {
				break
			}
			matched := false
			if m.hex != "" {
				raw := carry + suffix.Hex
				if at := m.hexIndex(raw, 0); at >= 0 {
					// The next response can share this same TCP read or log line.
					// Consume only through the last byte of this match.
					end = c.PartialBytes + (at+len(m.hex)-len(carry))/2
					matched = true
				} else if !partial {
					carry = strings.Clone(raw[max(0, len(raw)-len(m.hex)+2):])
				}
			} else if suffix.Text != "" || !partial {
				matched = m.accepts(suffix)
			}
			if matched {
				if err := ctx.Err(); err != nil {
					return Match{}, err
				}
				next := Cursor{Line: line.ID, Generation: c.Generation}
				if partial || end < len(line.Hex)/2 {
					next.Line--
					next.PartialBytes = end
				}
				return Match{Line: line, Partial: partial, Cursor: next, MatchedHex: m.hex}, nil
			}
			if !partial {
				c.Line, c.PartialBytes = line.ID, 0
			}
		}
		if batch.more {
			continue
		}
		// Look through the last bytes before reporting EOF. The peer may
		// have sent a complete reply immediately before closing the link.
		if from != nil && batch.linkEnd != "" {
			return Match{}, fmt.Errorf("DISCONNECTED: %s", batch.linkEnd)
		}
		// Subscribe during the scan so a reply cannot fall between the
		// last matching attempt and this wait. UI frames may be much slower.
		select {
		case <-ctx.Done():
			return Match{}, ctx.Err()
		case <-e.done:
			return Match{}, fmt.Errorf("engine closed")
		case <-batch.changed:
		}
	}
}
