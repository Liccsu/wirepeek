package engine

import (
	"strings"
	"testing"
)

func TestExcludeFilter(t *testing.T) {
	e := New()
	defer e.Close()
	feed(t, e, []byte(strings.Repeat("debug\nOK\nDEBUG\n", 405)+"pending"))
	q := Query{Text: "^debug$", Regex: true, Exclude: true}
	p, err := e.Search(q)
	if err != nil || len(p.Lines) != 400 || p.Count != 405 || p.Offset != 5 || p.Scanned != 1215 || len(p.Marks) != 0 {
		t.Fatal(err, p.Count, p.Offset, p.Scanned, len(p.Marks))
	}
	for _, l := range p.Lines {
		if l.Text != "OK" || l.Hex != "4f4b0a" {
			t.Fatal(l)
		}
	}
	q.Until = p.Until
	q.Before = p.Lines[0].ID
	feed(t, e, []byte("\nNEXT\n"))
	prev, err := e.Search(q)
	if err != nil || prev.Count != 405 || len(prev.Lines) != 5 || prev.Lines[0].ID != 2 {
		t.Fatal(err, prev.Count)
	}
	q.Before = 0
	q.Case = true
	hits, err := e.Search(q)
	if err != nil || hits.Count != 810 {
		t.Fatal(err, hits.Count)
	}
	if err := ValidateMatch(q); err == nil {
		t.Fatal("exclusion is not a reply assertion")
	}
	for _, bad := range []Query{{Exclude: true}, {Exclude: true, Hex: true, Text: "FF"}, {Exclude: true, Regex: true, Text: "["}} {
		if _, err := e.Search(bad); err == nil {
			t.Fatal(bad)
		}
	}
}
