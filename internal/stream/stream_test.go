package stream

import (
	"bytes"
	"encoding/hex"
	"strings"
	"testing"
	"unicode/utf8"
)

func TestPartialRuneAndInvalidByteVisibility(t *testing.T) {
	var f Framer
	var lines []Line
	emit := func(b []byte, continued bool) {
		lines = append(lines, MakeLine(uint64(len(lines))+1, b, continued))
	}
	f.Feed([]byte("a\xe4"), emit)
	if f.Preview() != "a" || f.PreviewHex() != "61e4" {
		t.Fatal(f.Preview(), f.PreviewHex())
	}
	f.Feed([]byte("\xb8"), emit)
	f.Feed([]byte("\xad\r\n\xff\x7f\x00\t\n"), emit)
	if len(lines) != 2 || lines[0].Text != "a中" || lines[0].Hex != "61e4b8ad0d0a" ||
		lines[1].Text != "\ufffd··\t" || lines[1].Hex != "ff7f00090a" {
		t.Fatal(lines)
	}
}

func TestByteBudgetEvictsBeforeCountLimit(t *testing.T) {
	r := NewRing(100, 4*MaxLineBytes)
	for i := uint64(1); i <= 10; i++ {
		r.Add(MakeLine(i, bytes.Repeat([]byte{'x'}, MaxLineBytes), true))
		if r.Bytes() > 4*MaxLineBytes {
			t.Fatal(r.Bytes())
		}
	}
	if r.Len() != 1 || r.Evicted != 9 || r.Tail(1)[0].ID != 10 {
		t.Fatal(r.Len(), r.Evicted)
	}
}

func TestDefaultTriggerRulesAndReplacement(t *testing.T) {
	for _, tc := range []struct{ message, rule string }{
		{"HARDFAULT", "HardFault"}, {"Kernel panic", "Kernel panic"},
		{"ASSERTION_FAILED", "assert failed"}, {"guru meditation", "Guru Meditation"},
		{"WATCHDOG", "Watchdog"},
	} {
		d, err := NewDetector(DefaultRules)
		if err != nil {
			t.Fatal(err)
		}
		if err := d.SetRules([]Rule{{Name: "bad", Pattern: "["}}); err == nil {
			t.Fatal("invalid regexp accepted")
		}
		d.Add(MakeLine(1, []byte(tc.message), false), nil)
		if err := d.SetRules(nil); err != nil {
			t.Fatal(err)
		}
		if id := d.Add(MakeLine(2, []byte(tc.message), false), nil); id != 0 {
			t.Fatal("disabled rule matched")
		}
		c, ok := d.Capture(1)
		if !ok || c.Rule != tc.rule || c.Complete || c.Reason != "trigger rules changed" {
			t.Fatal(tc, c)
		}
	}
}

func FuzzFramerRoundTrip(f *testing.F) {
	f.Add([]byte("boot\r\n"), uint16(1))
	f.Add([]byte(strings.Repeat("a", MaxLineBytes-1)+"中🧪\n"), uint16(MaxLineBytes))
	f.Add([]byte{0xff, 0x00, '\n', 0xe4}, uint16(3))
	f.Fuzz(func(t *testing.T, input []byte, width uint16) {
		var fr Framer
		valid := utf8.Valid(input)
		pos := 0
		emit := func(raw []byte, cont bool) {
			if len(raw) == 0 || len(raw) > MaxLineBytes || (valid && !utf8.Valid(raw)) {
				t.Fatalf("bad split at offset %d, size %d", pos, len(raw))
			}
			line := MakeLineAt(1, raw, cont, "")
			b, err := hex.DecodeString(line.Hex)
			if err != nil || !bytes.HasPrefix(input[pos:], b) || len(b) != len(raw) {
				t.Fatalf("raw byte mismatch at %d", pos)
			}
			pos += len(b)
		}
		n := max(1, int(width))
		for i := 0; i < len(input); i += n {
			fr.Feed(input[i:min(i+n, len(input))], emit)
			if fr.PendingBytes() >= MaxLineBytes {
				t.Fatal("tail exceeds framing limit")
			}
		}
		fr.Flush(emit)
		if pos != len(input) || fr.PendingBytes() != 0 {
			t.Fatal(pos, len(input), fr.PendingBytes())
		}
	})
}

func BenchmarkFrameAndCapture(b *testing.B) {
	data := bytes.Repeat([]byte("[INFO] 0123456789 status=ok.\n"), 100)
	ring := NewRing(10000, 16<<20)
	d, err := NewDetector(DefaultRules)
	if err != nil {
		b.Fatal(err)
	}
	var f Framer
	var seq uint64
	emit := func(raw []byte, continued bool) {
		seq++
		line := MakeLineAt(seq, raw, continued, "12:00:00.000")
		line.Trigger = d.Add(line, nil)
		ring.Add(line)
	}
	b.SetBytes(int64(len(data)))
	b.ReportAllocs()
	for b.Loop() {
		f.Feed(data, emit)
	}
}
