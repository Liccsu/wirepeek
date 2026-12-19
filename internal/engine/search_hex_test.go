package engine

import (
	"bytes"
	"slices"
	"strings"
	"testing"

	"github.com/Liccsu/wirepeek/internal/stream"
)

func searchHexTestPage(t *testing.T, e *Engine, q Query) Page {
	t.Helper()
	p, err := e.Search(q)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func TestHexSearchAcrossLines(t *testing.T) {
	e := New()
	defer e.Close()
	feed(t, e, []byte("skip\n!A\r\n\nB?\nskip\n"))
	q := Query{Hex: true, Text: "41 0d 0A 0A 42"}
	p := searchHexTestPage(t, e, q)
	want := []span{{1, 4}, {0, 1}, {0, 1}}
	if p.Count != 3 || len(p.Lines) != 3 || len(p.Marks) != 3 {
		t.Fatalf("expected three matching rows: %+v", p)
	}
	for i, mark := range want {
		if p.Lines[i].ID != uint64(i+2) || !slices.Equal(p.Marks[i], []span{mark}) {
			t.Fatalf("row %d: id=%d marks=%v", i, p.Lines[i].ID, p.Marks[i])
		}
	}
	raw, err := e.SearchLogs(q)
	if err != nil || raw.Marks != nil || raw.Count != p.Count || !slices.Equal(raw.Lines, p.Lines) {
		t.Fatalf("API search differs from desktop: %+v %v", raw, err)
	}
	for _, textQuery := range []Query{{Text: "A\n\nB"}, {Text: "(?s)A.*B", Regex: true}} {
		if got := searchHexTestPage(t, e, textQuery).Count; got != 0 {
			t.Fatalf("text crossed rows: %d", got)
		}
	}
	q.Until = 3
	if got := searchHexTestPage(t, e, q).Count; got != 0 {
		t.Fatalf("lookahead crossed Until: %d", got)
	}
}

func TestHexSearchForcedSplitAndByteAlignment(t *testing.T) {
	e := New()
	defer e.Close()
	data := append(bytes.Repeat([]byte{'x'}, stream.MaxLineBytes-1), 0xab, 0xcd, 0xef, '\n')
	feed(t, e, data)
	p := searchHexTestPage(t, e, Query{Hex: true, Text: "AB CD"})
	if p.Count != 2 || !p.Lines[0].Continued || !slices.Equal(p.Marks[0], []span{{stream.MaxLineBytes - 1, stream.MaxLineBytes}}) || !slices.Equal(p.Marks[1], []span{{0, 1}}) {
		t.Fatal("incorrect forced split", p.Count, p.Marks)
	}
	if p := searchHexTestPage(t, e, Query{Hex: true, Text: "BC DE"}); p.Count != 0 {
		t.Fatal("accepted unaligned nibbles")
	}
	if _, err := e.Search(Query{Hex: true, Text: "AB C"}); err == nil {
		t.Fatal("accepted incomplete byte")
	}
}

func TestHexSearchHonorsBreaks(t *testing.T) {
	for _, tc := range []struct {
		name string
		cut  packet
	}{
		{"session", packet{boundary: "new connection", meta: map[string]string{"transport": "serial", "endpoint": "test"}}},
		{"gap", packet{gap: 13}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := New()
			defer e.Close()
			feed(t, e, []byte("A\n"))
			e.input <- tc.cut
			feed(t, e, []byte("B\nA\nB\n"))
			p := searchHexTestPage(t, e, Query{Hex: true, Text: "41 0a 42"})
			if p.Count != 2 || p.Lines[0].ID != 3 || p.Lines[1].ID != 4 {
				t.Fatalf("false positive across %s: %+v", tc.name, p)
			}
		})
	}
}

func TestHexSearchPaginationAndOverlaps(t *testing.T) {
	e := New()
	defer e.Close()
	feed(t, e, bytes.Repeat([]byte{'\n'}, 401))
	q := Query{Hex: true, Text: "0a0a"}
	p := searchHexTestPage(t, e, q)
	if p.Count != 401 || p.Offset != 1 || len(p.Lines) != 400 || p.Lines[0].ID != 2 {
		t.Fatal("last page", p.Count, p.Offset, len(p.Lines))
	}
	for i, marks := range p.Marks {
		if !slices.Equal(marks, []span{{0, 1}}) {
			t.Fatalf("overlap on row %d: %v", i, marks)
		}
	}
	q.Before, q.Until = p.Lines[0].ID, p.Until
	feed(t, e, []byte("\n"))
	prev := searchHexTestPage(t, e, q)
	if prev.Count != 401 || len(prev.Lines) != 1 || prev.Lines[0].ID != 1 || !slices.Equal(prev.Marks[0], []span{{0, 1}}) {
		t.Fatal("split hit missing from previous page", prev)
	}
	q.Before, q.After = 0, 1
	next := searchHexTestPage(t, e, q)
	if next.Count != 401 || !slices.Equal(next.Lines, p.Lines) {
		t.Fatal("unstable cursor")
	}
	q.Text = strings.Repeat("0a", 256)
	if p := searchHexTestPage(t, e, q); p.Count != 401 {
		t.Fatalf("long match touched %d rows", p.Count)
	}
}

func TestHexSearchMergeAndLimitMarks(t *testing.T) {
	e := New()
	defer e.Close()
	feed(t, e, []byte("AAA\n"+strings.Repeat("AB", 50)+"\n"))
	p := searchHexTestPage(t, e, Query{Hex: true, Text: "41 41"})
	if p.Count != 1 || !slices.Equal(p.Marks[0], []span{{0, 3}}) {
		t.Fatal("overlapping ranges must render once", p.Marks)
	}
	p = searchHexTestPage(t, e, Query{Hex: true, Text: "41"})
	if p.Count != 2 || len(p.Marks[1]) != 16 {
		t.Fatal("unbounded marks", p.Marks)
	}
}

func BenchmarkHexSearchCrossLine(b *testing.B) {
	e := New()
	defer e.Close()
	data := bytes.Repeat([]byte("0123456789abcdef0123456789abcAB\n"), 10000)
	e.input <- packet{data: data}
	if err := e.command(func(*worker) {}); err != nil {
		b.Fatal(err)
	}
	b.SetBytes(int64(len(data)))
	b.ReportAllocs()
	for b.Loop() {
		p, err := e.Search(Query{Hex: true, Text: "41 42 0A 30"})
		if err != nil || p.Count != 10000 || len(p.Lines) != 400 {
			b.Fatal(err, p.Count, len(p.Lines))
		}
	}
}

func TestSearchPlotPrefixes(t *testing.T) {
	e := New()
	defer e.Close()
	feed(t, e, []byte("temp=2\n"+strings.Repeat("x", stream.MaxLineBytes)+"temp=99\nhidden\ntemp=4\n"))
	for _, q := range []Query{{Text: "temp"}, {Hex: true, Text: "74656d70"}} {
		p := searchHexTestPage(t, e, q)
		if len(p.Lines) != 3 || !slices.Equal(p.FragmentIDs, []uint64{3}) {
			t.Fatal(p.FragmentIDs)
		}
		raw, err := e.SearchLogs(q)
		if err != nil || len(raw.FragmentIDs) != 0 {
			t.Fatal(raw, err)
		}
	}
}
