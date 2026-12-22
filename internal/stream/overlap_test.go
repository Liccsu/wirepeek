package stream

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func TestOverlapLastLine(t *testing.T) {
	d, _ := NewDetector(DefaultRules)
	// The fifth fault is suppressed. Line 31 closes capture 1 and can
	// open a new capture even though all four slots were occupied.
	var want []Line
	for i := 1; i <= 61; i++ {
		text := "x\n"
		if i <= 5 || i == 31 {
			text = "HardFault\n"
		}
		l := MakeLineAt(uint64(i), []byte(text), false, "")
		l.Trigger = d.Add(l, nil)
		want = append(want, l)
	}
	if d.Suppressed != 1 || want[4].Trigger != 0 || want[30].Trigger != 5 {
		t.Fatal(d.Suppressed, want[4], want[30])
	}
	for id := uint64(1); id <= 5; id++ {
		c, ok := d.Capture(id)
		if !ok || !c.Complete || c.After != 30 || c.Lines[c.Before].Trigger != id {
			t.Fatal(id, c.After)
		}
		for i, l := range c.Lines {
			if l != want[i] {
				t.Errorf("capture %d line %d: trigger %d, want %d", id, l.ID, l.Trigger, want[i].Trigger)
			}
		}
	}
}

func TestOverlapWatchdog(t *testing.T) {
	d, _ := NewDetector(DefaultRules)
	for i := 1; i <= 31; i++ {
		l := MakeLineAt(uint64(i), []byte("Watchdog\n"), false, "")
		d.Add(l, nil)
	}
	c, _ := d.Capture(1)
	if d.Suppressed != 29 || c.Lines[29].Trigger != 0 || c.Lines[30].Trigger != 2 {
		t.Fatal(d.Suppressed, c.Lines[29], c.Lines[30])
	}
	// Old exports may omit a later trigger in the same window.
	c.Lines = append([]Line(nil), c.Lines...)
	for _, marker := range []uint64{2, 0} {
		c.Lines[30].Trigger = marker
		data, err := json.Marshal(c)
		if err != nil {
			t.Fatal(err)
		}
		got, err := DecodeSnapshot(t.Context(), data)
		if err != nil || got.Lines[30].Trigger != marker {
			t.Fatal(marker, err)
		}
	}
}

func TestOverlapTimed(t *testing.T) {
	for _, reason := range []string{"line limit", "byte limit", ""} {
		name := reason
		if name == "" {
			name = "expired"
		}
		t.Run(name, func(t *testing.T) {
			d, _ := NewTimedDetector(DefaultRules)
			now := time.Unix(123, 0)
			fault := MakeLineAt(1, []byte("HardFault\n"), false, "")
			d.AddAt(fault, nil, now)
			filler := MakeLineAt(0, []byte("x\n"), false, "")
			count := timedAfterLines - 1
			next := fault
			switch reason {
			case "byte limit":
				filler = MakeLineAt(0, []byte(strings.Repeat("x", 4095)+"\n"), false, "")
				next = MakeLineAt(0, []byte("HardFault"+strings.Repeat("x", 4086)+"\n"), false, "")
				count = (timedAfterBytes - cost(fault)) / cost(filler)
			case "":
				count = 0
			}
			for i := 0; i < count; i++ {
				filler.ID = uint64(i + 2)
				d.AddAt(filler, nil, now)
			}
			now = now.Add(time.Millisecond)
			fault.ID = uint64(count + 2)
			d.AddAt(fault, nil, now)
			if reason == "" {
				now = now.Add(999 * time.Millisecond)
			}
			next.ID = fault.ID + 1
			d.AddAt(next, nil, now)
			first, _ := d.Capture(1)
			second, _ := d.Capture(2)
			last := first.Lines[len(first.Lines)-1]
			if first.Reason != reason || first.Complete != (reason == "") || last.ID != fault.ID || last.Trigger != 2 {
				t.Errorf("first: %q complete=%v last=%d trigger=%d", first.Reason, first.Complete, last.ID, last.Trigger)
			}
			if second.After != 1 || second.Lines[second.Before+1].Trigger != 3 {
				t.Error("missing trigger 3 in second window")
			}
		})
	}
}
