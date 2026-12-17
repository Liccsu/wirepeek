package stream

import (
	"bytes"
	"encoding/hex"
	"strings"
	"testing"
)

func TestWatchdogWindowLeavesRoomForHardFault(t *testing.T) {
	d, err := NewDetector(DefaultRules)
	if err != nil {
		t.Fatal(err)
	}
	for i := uint64(1); i <= 4; i++ {
		d.Add(MakeLine(i, []byte("watchdog feed ok\n"), false), nil)
	}
	d.Add(MakeLine(5, []byte("HardFault\n"), false), nil)
	cs := d.Captures()
	if len(cs) != 2 || cs[0].Rule != "Watchdog" || cs[1].Rule != "HardFault" || d.Suppressed != 3 {
		t.Fatalf("unexpected windows %+v, suppressed %d", cs, d.Suppressed)
	}
	d.Boundary("disconnect")
	if id := d.Add(MakeLine(6, []byte("watchdog\n"), false), nil); id != 3 {
		t.Fatal(id)
	}
}

func TestIndependentWatchdogRulesKeepSeparateWindows(t *testing.T) {
	d, err := NewDetector([]Rule{{Name: "Watchdog", Pattern: "heartbeat"}})
	if err != nil {
		t.Fatal(err)
	}
	for id := uint64(1); id <= 5; id++ {
		d.Add(MakeLine(id, []byte("heartbeat"), false), nil)
	}
	if len(d.Captures()) != 4 || d.Suppressed != 1 {
		t.Fatal(d.Suppressed, len(d.Captures()))
	}
}

func TestCrashWindowBoundsAndCopies(t *testing.T) {
	d, err := NewDetector(DefaultRules)
	if err != nil {
		t.Fatal(err)
	}
	for i := uint64(1); i <= 120; i++ {
		d.Add(MakeLine(i, []byte("ok"), false), nil)
	}
	d.Add(MakeLine(121, []byte("kernel panic"), false), nil)
	initial, ok := d.Capture(1)
	if !ok || initial.Before != 100 || initial.TriggerID != 121 || initial.Lines[0].ID != 21 {
		t.Fatal(initial)
	}
	for i := uint64(122); i <= 155; i++ {
		d.Add(MakeLine(i, []byte("ok"), false), nil)
	}
	final, ok := d.Capture(1)
	if !ok || !final.Complete || final.After != 30 || len(final.Lines) != 131 || len(initial.Lines) != 101 {
		t.Fatal(final.After, final.Complete, len(initial.Lines))
	}
	for i := uint64(156); i < 178; i++ {
		d.Add(MakeLine(i, []byte("HardFault"), false), nil)
		d.Boundary("EOF")
	}
	if _, ok := d.Capture(1); ok || len(d.Captures()) != 16 {
		t.Fatal("completed history exceeded limit")
	}
}

func TestBinaryStreamRoundTripByChunkSize(t *testing.T) {
	data := append([]byte(strings.Repeat("a", MaxLineBytes-1)), []byte("中\r\n\x00\xff\nlast")...)
	for _, size := range []int{1, 3, 4095, 4096, 8192} {
		var f Framer
		var out []byte
		emit := func(raw []byte, continued bool) {
			if len(raw) > MaxLineBytes {
				t.Fatal("oversized fragment")
			}
			line := MakeLineAt(1, raw, continued, "")
			b, err := hex.DecodeString(line.Hex)
			if err != nil || line.Time != "" {
				t.Fatal(err, line)
			}
			out = append(out, b...)
		}
		for start := 0; start < len(data); start += size {
			f.Feed(data[start:min(start+size, len(data))], emit)
		}
		if f.Preview() != "last" {
			t.Fatal(f.Preview())
		}
		f.Flush(emit)
		if !bytes.Equal(data, out) || f.PendingBytes() != 0 {
			t.Fatal(size)
		}
	}
}

func TestBoundedRingAndWireEncoding(t *testing.T) {
	r := NewRing(3, 64<<10)
	for i := uint64(1); i <= 10; i++ {
		r.Add(MakeLine(i, []byte("line\n"), false))
	}
	if r.Evicted != 7 || r.Len() != 3 || r.Tail(3)[0].ID != 8 || r.Before(10, 1)[0].ID != 9 {
		t.Fatal(r)
	}
	for _, tc := range []struct{ text, mode, end, want string }{
		{"中", "ascii", "crlf", "中\r\n"},
		{"00 FF", "hex", "raw", "\x00\xff"},
		{"aA", "hex", "lf", "\xaa\n"},
	} {
		got, err := Encode(tc.text, tc.mode, tc.end)
		if err != nil || string(got) != tc.want {
			t.Fatal(tc, got, err)
		}
	}
	for _, bad := range []string{"", "0", "GG", strings.Repeat("00", 32769)} {
		if _, err := Encode(bad, "hex", "raw"); err == nil {
			t.Fatal("invalid hex accepted")
		}
	}
}
