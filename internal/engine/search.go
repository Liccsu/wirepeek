package engine

import (
	"bytes"
	"fmt"
	"regexp"
	"sort"
	"strings"
	"unicode/utf16"

	"github.com/Liccsu/wirepeek/internal/stream"
)

// Line IDs, rather than offsets into a moving ring, anchor each page.
type Query struct {
	Exclude bool   `json:"exclude,omitempty"`
	Text    string `json:"text"`
	Regex   bool   `json:"regex"`
	Case    bool   `json:"case"`
	Hex     bool   `json:"hex"`
	Before  uint64 `json:"before"`
	After   uint64 `json:"after"`
	Around  uint64 `json:"around"`
	Until   uint64 `json:"until"`
}

type Page struct {
	FragmentIDs []uint64      `json:"fragmentIds,omitempty"`
	Lines       []stream.Line `json:"lines"`
	Marks       [][]span      `json:"marks,omitempty"`
	Count       int           `json:"count"`
	Offset      int           `json:"offset"`
	Until       uint64        `json:"until"`
	Oldest      uint64        `json:"oldest"`
	Scanned     int           `json:"scanned"`
	Evicted     uint64        `json:"evicted"`
}

// A span uses UTF-16 indices in displayed text or byte indices in raw data.
type span [2]int

const (
	maxQueryBytes = 512
	maxRowMarks   = 16
)

type lineMatcher struct {
	re  *regexp.Regexp
	hex string
}

// ValidateSearch rejects invalid desktop requests before changing the current view.
func ValidateSearch(q Query) error {
	if q.Text == "" {
		return fmt.Errorf("non-empty match text required")
	}
	_, err := matcher(q)
	return err
}

func matcher(q Query) (lineMatcher, error) {
	if q.Exclude && (q.Text == "" || q.Hex) {
		return lineMatcher{}, fmt.Errorf("排除仅适用于非空文本或正则表达式，不支持 HEX")
	}
	if len(q.Text) > maxQueryBytes {
		return lineMatcher{}, fmt.Errorf("搜索条件最多 %d 字节", maxQueryBytes)
	}
	if q.Text == "" {
		return lineMatcher{}, nil
	}
	if q.Hex {
		if q.Regex {
			return lineMatcher{}, fmt.Errorf("Hex 仅支持完整字节")
		}
		b, err := stream.Encode(q.Text, "hex", "raw")
		if err != nil {
			return lineMatcher{}, err
		}
		return lineMatcher{hex: fmt.Sprintf("%x", b)}, nil
	}
	pattern := q.Text
	if !q.Regex {
		pattern = regexp.QuoteMeta(pattern)
	}
	if !q.Case {
		pattern = "(?i)" + pattern
	}
	re, err := regexp.Compile(pattern)
	return lineMatcher{re: re}, err
}

func (m lineMatcher) hexIndex(s string, start int) int {
	for start+len(m.hex) <= len(s) {
		j := strings.Index(s[start:], m.hex)
		if j < 0 {
			break
		}
		start += j
		if start%2 == 0 {
			return start
		}
		start++
	}
	return -1
}

func (m lineMatcher) accepts(l stream.Line) bool {
	return m.re == nil || m.re.MatchString(l.Text)
}

// A match can extend at most its width minus one byte on either side.
// Neither side can match on its own. Keep the original neighbours until
// pagination is done, even if the rest of a hit lies on another page.
func hexWindow(buf []byte, lines []stream.Line, i, digits int) ([]byte, int) {
	edge := digits - 2 // two hex digits per byte
	left := edge
	for j := i; j > 0 && left > 0; j-- {
		if lines[j].Gap != 0 || lines[j].Session != "" {
			break
		}
		prev := lines[j-1].Hex
		count := min(left, len(prev))
		copy(buf[left-count:left], prev[len(prev)-count:])
		left -= count
	}
	window := append(buf[left:edge], lines[i].Hex...)
	right := edge
	for _, next := range lines[i+1:] {
		if right == 0 || next.Gap != 0 || next.Session != "" {
			break
		}
		count := min(right, len(next.Hex))
		window = append(window, next.Hex[:count]...)
		right -= count
	}
	return window, edge - left
}

// Search encoded bytes directly. An odd digit offset straddles two bytes.
func hexRow(buf, needle []byte, lines []stream.Line, i int, mark bool) (bool, []span) {
	window, prefix := hexWindow(buf, lines, i, len(needle))
	size := len(lines[i].Hex)
	var out []span
	for pos := 0; len(out) < maxRowMarks; {
		at := bytes.Index(window[pos:], needle)
		if at < 0 {
			break
		}
		at += pos
		if at%2 != 0 {
			pos = at + 1
			continue
		}
		if !mark {
			return true, nil
		}
		start := max(at-prefix, 0) / 2
		end := min(at+len(needle)-prefix, size) / 2
		if last := len(out) - 1; last >= 0 && start < out[last][1] {
			out[last][1] = end
		} else {
			out = append(out, span{start, end})
		}
		if end == size/2 {
			break
		}
		pos = at + 2
	}
	return len(out) > 0, out
}

// Only annotate displayed rows. Reuse Go's compiled expression so the
// browser never evaluates arbitrary regexes or rebuilds the whole log.
func (m lineMatcher) textMarks(l stream.Line) []span {
	var out []span
	pos, units := 0, 0
	advance := func(to int) int {
		for _, r := range l.Text[pos:to] {
			units += utf16.RuneLen(r)
		}
		pos = to
		return units
	}
	for _, loc := range m.re.FindAllStringIndex(l.Text, maxRowMarks) {
		if loc[0] != loc[1] {
			out = append(out, span{advance(loc[0]), advance(loc[1])})
		}
	}
	return out
}

func (e *Engine) Search(q Query) (Page, error) {
	return e.search(q, true)
}

// SearchLogs returns data without computing UI highlight spans.
func (e *Engine) SearchLogs(q Query) (Page, error) {
	return e.search(q, false)
}

func (e *Engine) search(q Query, decorate bool) (Page, error) {
	match, err := matcher(q)
	if err != nil {
		return Page{}, err
	}
	if !e.searching.CompareAndSwap(false, true) {
		return Page{}, fmt.Errorf("搜索仍在进行")
	}
	defer e.searching.Store(false)

	// Copy string headers only. Filtering, regex evaluation and highlighting
	// operate outside the ingest worker, even for a full 16 MiB ring.
	var all []stream.Line
	var evicted uint64
	var highlights []*regexp.Regexp
	if err := e.dispatch(func(w *worker) {
		all = w.ring.Tail(w.ring.Len())
		evicted = w.ring.Evicted
		highlights = w.highlights
		if q.Until == 0 {
			q.Until = w.seq
		}
	}, true); err != nil {
		return Page{}, err
	}
	var oldest uint64
	if len(all) > 0 {
		oldest = all[0].ID
	}
	// Freeze the searchable range before filtering. A zero match count does
	// not imply that the entire source file was still in the ring.
	scanned := sort.Search(len(all), func(i int) bool { return all[i].ID > q.Until })
	all = all[:scanned]
	// Filtering compacts all in place. Keep the original predecessor flags
	// outside the ingest worker so plots never parse a hidden continuation.
	var fragments []bool
	if decorate && len(all) > 0 {
		fragments = make([]bool, len(all))
		fragments[0] = oldest > 1
		for i := 1; i < len(all); i++ {
			fragments[i] = all[i-1].Continued
		}
	}
	hits := all[:0]
	var rows []int
	needle := []byte(match.hex)
	var buf [2*stream.MaxLineBytes + 2*maxQueryBytes]byte
	if len(needle) > 0 {
		rows = make([]int, 0, len(all))
		for i := range all {
			if found, _ := hexRow(buf[:], needle, all, i, false); found {
				rows = append(rows, i)
			}
		}
		hits = make([]stream.Line, len(rows))
		for i, row := range rows {
			hits[i] = all[row]
		}
	} else {
		for _, line := range all {
			if match.accepts(line) != q.Exclude {
				hits = append(hits, line)
			}
		}
	}
	index := func(id uint64) int {
		return sort.Search(len(hits), func(i int) bool { return hits[i].ID >= id })
	}
	start, end := 0, len(hits)
	switch {
	case q.Around != 0:
		center := index(q.Around)
		if center == len(hits) || hits[center].ID != q.Around {
			return Page{}, fmt.Errorf("第 %d 行已移出缓冲区", q.Around)
		}
		// Split the byte budget as well as the line count around the anchor.
		start = center - len(boundLines(hits[max(0, center-200):center], 128<<10))
		end = start + prefixCount(hits[start:min(len(hits), start+400)], 256<<10)
	case q.After != 0:
		start = sort.Search(len(hits), func(i int) bool { return hits[i].ID > q.After })
		end = start + prefixCount(hits[start:min(len(hits), start+400)], 256<<10)
	default:
		if q.Before != 0 {
			end = index(q.Before)
		}
		start = end - len(boundLines(hits[max(0, end-400):end], 256<<10))
	}
	lines := hits[start:end]
	page := Page{Lines: lines, Count: len(hits), Offset: start, Until: q.Until, Oldest: oldest,
		Scanned: scanned, Evicted: evicted}
	if !decorate {
		return page, nil
	}
	for _, l := range lines {
		if fragments[l.ID-oldest] {
			page.FragmentIDs = append(page.FragmentIDs, l.ID)
		}
	}
	highlight(lines, highlights)
	if q.Text != "" && !q.Exclude {
		page.Marks = make([][]span, len(lines))
		for i, line := range lines {
			if len(needle) != 0 {
				_, page.Marks[i] = hexRow(buf[:], needle, all, rows[start+i], true)
			} else {
				page.Marks[i] = match.textMarks(line)
			}
		}
	}
	return page, nil
}

func prefixCount(lines []stream.Line, budget int) int {
	for i, line := range lines {
		budget -= len(line.Text) + len(line.Hex)
		if budget < 0 {
			return i
		}
	}
	return len(lines)
}
