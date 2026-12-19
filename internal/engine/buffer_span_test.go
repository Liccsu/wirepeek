package engine

import (
	"strings"
	"testing"
	"time"
)

func TestBufferSpan(t *testing.T) {
	e := New()
	defer e.Close()
	at := time.Date(2026, 12, 18, 23, 59, 59, 900000000, time.UTC)
	check := func(want int, ms int64) {
		t.Helper()
		if err := e.command(func(*worker) {}); err != nil {
			t.Fatal(err)
		}
		f := e.Update(0, 0, 0, true).Frame
		if f.Stats.SpanLines != want || f.Stats.SpanMS != ms || f.Lines != nil {
			t.Fatal(f.Stats, want, ms)
		}
	}
	e.input <- packet{data: []byte("a\nb\n"), received: at}
	check(2, 0)
	for i := 1; i <= 3; i++ {
		e.input <- packet{data: []byte("next\n"), received: at.Add(time.Duration(i) * 600 * time.Microsecond)}
	}
	check(5, 1)
	e.input <- packet{data: []byte(strings.Repeat("x\n", 9999)), received: at.Add(time.Second)}
	check(10000, 998)
	e.input <- packet{data: []byte("after loss\n"), gap: 4, received: at.Add(2 * time.Second)}
	check(1, 0)
	e.input <- packet{data: []byte("ok\n"), received: at.Add(3 * time.Second)}
	check(2, 1000)
	e.input <- packet{boundary: "reconnect", meta: map[string]string{"transport": "rtt"}}
	e.input <- packet{data: []byte("new\n"), received: at.Add(4 * time.Second)}
	check(1, 0)
	e.input <- packet{data: []byte("reset\n"), reset: 1, received: at.Add(5 * time.Second)}
	check(1, 0)
	e.input <- packet{data: []byte("earlier\n"), reset: 1, received: at}
	check(1, 0)
	if err := e.Clear(); err != nil {
		t.Fatal(err)
	}
	check(0, 0)
	e.input <- packet{data: []byte("from file\nno clock\n")}
	check(0, 0)
}

func TestBufferSpanByteEviction(t *testing.T) {
	e := New()
	defer e.Close()
	at := time.Now()
	for i := 0; i < 1500; i++ {
		e.input <- packet{data: []byte(strings.Repeat("a", 4094) + "\n"), received: at.Add(time.Duration(i) * time.Millisecond)}
	}
	if err := e.command(func(*worker) {}); err != nil {
		t.Fatal(err)
	}
	s := e.Snapshot().Stats
	if s.Evicted == 0 || s.SpanLines != s.Lines || s.SpanMS != int64(s.Lines-1) {
		t.Fatal(s)
	}
}
