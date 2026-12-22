// Package stream contains bounded, single-owner byte framing and crash capture.
package stream

import (
	"bytes"
	"encoding/hex"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

const MaxLineBytes = 4096

type Line struct {
	ID        uint64    `json:"id"`
	Time      string    `json:"time"`
	Text      string    `json:"text"`
	Hex       string    `json:"hex"`
	Level     string    `json:"level"`
	Continued bool      `json:"continued"`
	Highlight bool      `json:"highlight"`
	Codec     TextCodec `json:"-"`                  // Retained lines can belong to an earlier session.
	HasDelta  bool      `json:"hasDelta,omitempty"` // Zero milliseconds is valid only with HasDelta.
	DeltaMS   uint32    `json:"deltaMs,omitempty"`
	Trigger   uint64    `json:"trigger,omitempty"`
	Gap       uint64    `json:"gap,omitempty"`
	Session   string    `json:"session,omitempty"`
}

// Ring is owned by the ingest worker. UI readers only see immutable frames.
type Ring struct {
	items                        []Line
	head, count, bytes, maxBytes int
	Evicted                      uint64
}

func NewRing(lines, bytes int) *Ring {
	if lines < 1 || bytes < MaxLineBytes*3 {
		panic("invalid ring capacity")
	}
	return &Ring{items: make([]Line, lines), maxBytes: bytes}
}
func cost(l Line) int      { return len(l.Text) + len(l.Hex) + len(l.Time) + len(l.Session) + 112 }
func (r *Ring) Add(l Line) { r.add(l) }

// add returns the slot for companion data, or -1 for a rejected line.
func (r *Ring) add(l Line) int {
	n := cost(l)
	if n > r.maxBytes {
		r.Evicted++
		return -1
	}
	for r.count > 0 && (r.count == len(r.items) || r.bytes+n > r.maxBytes) {
		r.pop()
		r.Evicted++
	}
	slot := (r.head + r.count) % len(r.items)
	r.items[slot] = l
	r.count++
	r.bytes += n
	return slot
}
func (r *Ring) pop() {
	r.bytes -= cost(r.items[r.head])
	r.items[r.head] = Line{}
	r.head = (r.head + 1) % len(r.items)
	r.count--
}
func (r *Ring) Tail(n int) []Line {
	n = min(n, r.count)
	return r.Slice(r.count-n, r.count)
}

// Slice copies only the requested line headers, oldest first. The reader
// owns the copy and can filter it after the ingest worker resumes.
func (r *Ring) Slice(start, end int) []Line {
	lines := make([]Line, end-start)
	for i := range lines {
		lines[i] = r.items[(r.head+start+i)%len(r.items)]
	}
	return lines
}
func (r *Ring) Len() int   { return r.count }
func (r *Ring) Bytes() int { return r.bytes }
func (r *Ring) Before(id uint64, n int) []Line {
	end := r.count
	for end > 0 && r.items[(r.head+end-1)%len(r.items)].ID >= id {
		end--
	}
	start := max(0, end-n)
	out := make([]Line, end-start)
	for i := range out {
		out[i] = r.items[(r.head+start+i)%len(r.items)]
	}
	return out
}

// Framer keeps partial characters until LF, disconnect, or a bounded split.
// Raw bytes are always preserved in Hex, including CR and LF.
type Framer struct {
	// Configure before feeding the first byte. Flush before changing codecs.
	Codec   TextCodec
	pending []byte
}

func (f *Framer) Feed(b []byte, emit func([]byte, bool)) {
	for len(b) != 0 {
		n := min(len(b), MaxLineBytes-len(f.pending))
		if end := bytes.IndexByte(b[:n], '\n'); end >= 0 {
			if len(f.pending) == 0 {
				emit(b[:end+1], false)
			} else {
				f.pending = append(f.pending, b[:end+1]...)
				emit(f.pending, false)
				f.pending = f.pending[:0]
			}
			b = b[end+1:]
			continue
		}
		f.pending = append(f.pending, b[:n]...)
		b = b[n:]
		if len(f.pending) == MaxLineBytes {
			cut := f.Codec.completePrefix(f.pending)
			emit(f.pending[:cut], true)
			f.pending = append(f.pending[:0], f.pending[cut:]...)
		}
	}
}

// Only defer the trailing bytes of a possible UTF-8 rune. Invalid data still
// has a visible replacement character and remains intact in the hex view.
func completePrefix(b []byte) int {
	for i := len(b) - 1; i >= max(0, len(b)-3); i-- {
		if utf8.RuneStart(b[i]) {
			if !utf8.FullRune(b[i:]) {
				return i
			}
			break
		}
	}
	return len(b)
}
func (f *Framer) Flush(emit func([]byte, bool)) {
	if len(f.pending) > 0 {
		emit(f.pending, false)
		f.pending = f.pending[:0]
	}
}
func (f *Framer) Preview() string    { return f.Codec.PreviewText(f.pending) }
func (f *Framer) PreviewHex() string { return hex.EncodeToString(f.pending) }
func (f *Framer) PendingBytes() int  { return len(f.pending) }

// PreviewText defers incomplete UTF-8 at the end of a live byte stream.
func PreviewText(b []byte) string { return TextCodec{}.PreviewText(b) }
func display(b []byte) string {
	s := string(bytes.TrimSuffix(bytes.TrimSuffix(b, []byte{'\n'}), []byte{'\r'}))
	return strings.Map(func(r rune) rune {
		if r < 32 && r != '\t' {
			return '·'
		}
		if r == 127 {
			return '·'
		}
		return r
	}, s)
}
func MakeLine(id uint64, b []byte, continued bool) Line {
	return MakeLineAt(id, b, continued, time.Now().Format("15:04:05.000"))
}

// MakeLineAt accepts a timestamp shared by all lines of a received chunk.
// A raw file has no capture clock and supplies an empty stamp.
func MakeLineAt(id uint64, b []byte, continued bool, stamp string) Line {
	return TextCodec{}.MakeLineAt(id, b, continued, stamp)
}

func (c TextCodec) MakeLineAt(id uint64, b []byte, continued bool, stamp string) Line {
	decoded, _ := c.decode(b, true)
	text := display(decoded)
	lower := strings.ToLower(text)
	level := "info"
	switch {
	case strings.Contains(lower, "error"), strings.Contains(lower, "fail"), strings.Contains(lower, "fatal"), strings.Contains(lower, "fault"), strings.Contains(lower, "panic"):
		level = "error"
	case strings.Contains(lower, "warn"):
		level = "warn"
	case strings.Contains(lower, "debug"):
		level = "debug"
	}
	return Line{ID: id, Codec: c, Time: stamp, Text: text, Hex: hex.EncodeToString(b), Level: level, Continued: continued}
}

// ValidSendMode includes the original "ascii" API spelling for UTF-8.
func ValidSendMode(mode string) bool {
	return mode == "ascii" || mode == "hex" || mode == "gbk" || mode == "gb18030"
}

func Encode(text, mode, ending string) ([]byte, error) {
	return TextCodec{}.encode(text, mode, ending)
}

func (c TextCodec) encode(text, mode, ending string) ([]byte, error) {
	if len(text) > 65536 {
		return nil, fmt.Errorf("send exceeds 64 KiB")
	}
	var b []byte
	switch mode {
	case "gbk", "gb18030":
		c, _ = NewTextCodec(mode)
		fallthrough
	case "ascii":
		if c.kind == 0 {
			b = []byte(text)
		} else {
			var err error
			b, err = c.EncodeText(text)
			if err != nil {
				return nil, err
			}
		}
	case "hex":
		clean := strings.Map(func(r rune) rune {
			if unicode.IsSpace(r) {
				return -1
			}
			return r
		}, text)
		var err error
		b, err = hex.DecodeString(clean)
		if err != nil {
			return nil, fmt.Errorf("HEX: %w", err)
		}
	default:
		return nil, fmt.Errorf("unknown send mode %q", mode)
	}
	switch ending {
	case "raw":
	case "lf":
		b = append(b, '\n')
	case "crlf":
		b = append(b, '\r', '\n')
	default:
		return nil, fmt.Errorf("unknown line ending %q", ending)
	}
	if len(b) == 0 {
		return nil, fmt.Errorf("send is empty")
	}
	return b, nil
}

type Rule struct {
	Name    string `json:"name"`
	Pattern string `json:"pattern"`
}

var DefaultRules = []Rule{{"HardFault", `(?i)HardFault`}, {"Kernel panic", `(?i)Kernel panic`}, {"assert failed", `(?i)assert(?:ion)?[ _]failed`}, {"Guru Meditation", `(?i)Guru Meditation`}, {"Watchdog", `(?i)Watchdog`}}

type compiledRule struct {
	Rule
	re      *regexp.Regexp
	builtin bool
}
type Capture struct {
	RegisterHints []RegisterHint    `json:"registerHints,omitempty"`
	MoreRegisters bool              `json:"moreRegisters,omitempty"`
	ID            uint64            `json:"id"`
	Rule          string            `json:"rule"`
	TriggeredAt   string            `json:"triggeredAt"`
	TriggerID     uint64            `json:"triggerId"`
	Lines         []Line            `json:"lines"`
	Before        int               `json:"before"`
	After         int               `json:"after"`
	Complete      bool              `json:"complete"`
	Reason        string            `json:"reason"`
	Metadata      map[string]string `json:"metadata"`
	BeforeMS      *int64            `json:"beforeMs,omitempty"`
	AfterMS       *int64            `json:"afterMs,omitempty"`

	Timed        bool   `json:"timed,omitempty"`
	BeforeReason string `json:"beforeReason,omitempty"`

	triggerContinued                 bool // Previous fragment may already have expired from a timed window.
	afterBytes                       int
	firstRead, triggerRead, lastRead time.Time
}

const historyLines = 100

// Detector limits simultaneous windows to 4 and retained captures to 16.
type Detector struct {
	rules      []compiledRule
	builtins   bool
	tail       string
	continued  bool // Physical framing is independent of keyword overlap and history expiry.
	previous   *Ring
	readTimes  []time.Time
	timed      *timedHistory
	active     []*Capture
	completed  []Capture
	next       uint64
	Suppressed uint64
}

func NewDetector(rules []Rule) (*Detector, error) {
	d := &Detector{readTimes: make([]time.Time, historyLines), previous: NewRing(historyLines, 2<<20), builtins: slices.Equal(rules, DefaultRules)}
	if len(rules) > 32 {
		return nil, fmt.Errorf("at most 32 trigger rules")
	}
	for _, r := range rules {
		if r.Name == "" || len(r.Name) > 64 || r.Pattern == "" || len(r.Pattern) > 512 {
			return nil, fmt.Errorf("trigger needs a name and 1..512 byte regex")
		}
		re, err := regexp.Compile(r.Pattern)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", r.Name, err)
		}
		d.rules = append(d.rules, compiledRule{r, re, slices.Contains(DefaultRules, r)})
	}
	return d, nil
}
func (d *Detector) Add(l Line, meta map[string]string) uint64 {
	return d.AddAt(l, meta, time.Time{})
}
func (d *Detector) AddAt(l Line, meta map[string]string, received time.Time) uint64 {
	if d.timed != nil {
		d.prepareTime(received)
	}
	// Only one capture can start per line, so at most one reaches its
	// 30th following line here. Release its slot before testing this
	// line's trigger, but finish the line before sharing it via save.
	var closing *Capture
	active := d.active[:0]
	for _, c := range d.active {
		if d.timed != nil {
			if c.After == timedAfterLines {
				c.Reason = "line limit"
			} else if c.afterBytes+cost(l) > timedAfterBytes {
				c.Reason = "byte limit"
			}
			if c.Reason != "" {
				d.save(*c)
				continue
			}
			c.afterBytes += cost(l)
		}
		c.Lines = append(c.Lines, l)
		c.lastRead = received
		c.After++
		if d.timed == nil && c.After == 30 {
			c.Complete = true
			closing = c
		} else {
			active = append(active, c)
		}
	}
	clear(d.active[len(active):])
	d.active = active
	if name := d.match(l.Text); name != "" {
		// The default Watchdog rule also matches routine feed messages.
		// Keep repeats in the open window without taking another slot.
		repeatedWatchdog := d.builtins && name == "Watchdog" && slices.ContainsFunc(d.active, func(c *Capture) bool {
			return c.Rule == name
		})
		if len(d.active) == 4 || repeatedWatchdog {
			d.Suppressed++
		} else {
			d.next++
			l.Trigger = d.next
			// Every surviving window just appended this line. Expired
			// and over-budget windows have already been removed.
			for _, c := range d.active {
				c.Lines[len(c.Lines)-1].Trigger = l.Trigger
			}
			before, reason := d.history(received)
			// A raw file has no receive clock. Import time belongs in metadata only.
			var triggeredAt string
			if !received.IsZero() {
				triggeredAt = received.Format(time.RFC3339Nano)
			}
			c := &Capture{
				ID: d.next, Rule: name, TriggeredAt: triggeredAt, TriggerID: l.ID,
				Timed: d.timed != nil, BeforeReason: reason, triggerContinued: d.continued,
				Before: len(before), Lines: append(before, l), Metadata: meta, triggerRead: received,
			}
			if c.Before > 0 {
				c.firstRead = d.readTimes[d.previous.head]
			}
			if c.Timed && received.IsZero() {
				c.Reason = "missing clock"
				d.save(*c)
			} else {
				d.active = append(d.active, c)
			}
		}
	}
	if closing != nil {
		closing.Lines[len(closing.Lines)-1].Trigger = l.Trigger
		d.save(*closing)
	}
	d.continued = l.Continued
	d.tail = ""
	// display strips a trailing CR. It must still separate words at a split.
	if l.Continued && !strings.HasSuffix(l.Hex, "0d") {
		d.tail = l.Text[max(0, len(l.Text)-triggerOverlap):]
	}
	d.remember(l, received)
	return l.Trigger
}

// The longest built-in is "assertion_failed". Allow for Unicode case folds.
const triggerOverlap = len("assertion_failed") * utf8.UTFMax

// Preview reports a possible trigger in a pending fragment without consuming it.
func (d *Detector) Preview(text string) string {
	if text == "" {
		return ""
	}
	return d.match(text)
}

// Most device logs are ASCII and do not contain any trigger. Reject them
// before running five RE2 searches. Non-ASCII case folding stays with RE2.
func possibleBuiltin(text string) bool {
	if len(text) != utf8.RuneCountInString(text) {
		return true
	}
	s := strings.ToLower(text)
	return strings.Contains(s, "hardfault") || strings.Contains(s, "panic") ||
		strings.Contains(s, "assert") || strings.Contains(s, "guru") || strings.Contains(s, "watchdog")
}

func (d *Detector) match(text string) string {
	var overlap string
	if d.tail != "" && text != "" {
		overlap = d.tail + text[:min(len(text), triggerOverlap)]
	}
	if d.builtins && !possibleBuiltin(text) && (overlap == "" || !possibleBuiltin(overlap)) {
		return ""
	}
	for _, r := range d.rules {
		if r.re.MatchString(text) {
			return r.Name
		}
		// Only count matches that cross the split. Custom regexes, including
		// anchors, keep their existing per-fragment semantics.
		if r.builtin && overlap != "" {
			for _, loc := range r.re.FindAllStringIndex(overlap, -1) {
				if loc[0] < len(d.tail) && loc[1] > len(d.tail) {
					return r.Name
				}
			}
		}
	}
	return ""
}
func (d *Detector) save(c Capture) {
	if len(d.completed) == 16 {
		copy(d.completed, d.completed[1:])
		d.completed = d.completed[:15]
	}
	d.completed = append(d.completed, c)
}

// ClearHistory drops display history, not the fact that the next physical
// line may already have started. Never carry matching text across a clear.
func (d *Detector) ClearHistory(discardedPrefix bool) {
	d.continued = d.continued || discardedPrefix
	d.endWindows("日志已清空")
}

func (d *Detector) Boundary(reason string) {
	d.continued = false
	d.endWindows(reason)
}

// Changing rules or clocks ends windows without flushing the framer.
func (d *Detector) endWindows(reason string) {
	d.tail = ""
	for _, c := range d.active {
		c.Reason = reason
		d.save(*c)
	}
	d.active = nil
	if d.timed != nil {
		*d.timed = timedHistory{}
		clear(d.previous.items)
		d.previous.count, d.previous.bytes, d.previous.head = 0, 0, 0
	} else {
		d.previous = NewRing(historyLines, 2<<20)
	}
}
func (d *Detector) SetRules(rules []Rule) error {
	next, err := NewDetector(rules)
	if err != nil {
		return err
	}
	d.ReplaceRules(next)
	return nil
}

func (d *Detector) ReplaceRules(next *Detector) {
	d.endWindows("trigger rules changed")
	d.rules = next.rules
	d.builtins = next.builtins
}
func (d *Detector) Captures() []Capture {
	out := append([]Capture{}, d.completed...)
	for _, c := range d.active {
		cp := *c
		cp.Lines = append([]Line{}, c.Lines...)
		out = append(out, cp)
	}
	for i := range out {
		out[i] = out[i].withSpans()
	}
	return out
}
