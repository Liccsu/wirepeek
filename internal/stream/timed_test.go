package stream

import (
	"strings"
	"testing"
	"time"
)

func TestTimedWindowLoad(t *testing.T) {
	for _, width := range []int{32, 512} {
		d, err := NewTimedDetector(DefaultRules)
		if err != nil {
			t.Fatal(err)
		}
		base := time.Unix(123, 0)
		line := MakeLineAt(0, []byte(strings.Repeat("a", width-1)+"\n"), false, "12:34:56.000")
		for i := -6000; i <= 2880; i++ {
			l := line
			l.ID = uint64(6001 + i)
			if i == 0 {
				l = MakeLineAt(l.ID, []byte("HardFault\n"), false, "12:34:58.000")
			}
			d.AddAt(l, nil, base.Add(time.Duration(i)*time.Second/2880))
		}
		c, ok := d.Capture(1)
		if !ok || c.Lines[c.Before].ID != 6001 || len(c.Lines) != c.Before+c.After+1 {
			t.Fatal("lost trigger")
		}
		if width == 32 {
			if c.Before != 5760 || c.After != 2879 || !c.Complete || c.BeforeReason != "" || c.Reason != "" {
				t.Fatal(c.Before, c.After, c.BeforeReason, c.Reason)
			}
		} else if c.Before != (2<<20)/cost(line) || c.After != (1<<20)/cost(line) || c.Complete || c.BeforeReason != "byte limit" || c.Reason != "byte limit" {
			t.Fatal(c.Before, c.After, c.BeforeReason, c.Reason)
		}
		for i, l := range c.Lines {
			if l.ID != 6001-uint64(c.Before)+uint64(i) || (l.ID != 6001 && l.Hex != line.Hex) {
				t.Fatal("evidence changed", i)
			}
		}
	}
}

func TestTimedWindowBoundaries(t *testing.T) {
	base := time.Unix(123, 0)
	fault := MakeLineAt(1, []byte("HardFault"), false, "")
	log := MakeLineAt(2, []byte("log"), false, "")
	for _, reason := range []string{"disconnect", "INGEST_GAP: 4 bytes", "Target reset"} {
		d, _ := NewTimedDetector(DefaultRules)
		d.AddAt(fault, nil, base)
		d.AddAt(log, nil, base)
		d.Boundary(reason)
		d.AddAt(fault, nil, base)
		d.Advance(base.Add(time.Second - time.Nanosecond))
		a, _ := d.Capture(1)
		b, _ := d.Capture(2)
		if a.Reason != reason || a.Complete || a.After != 1 || b.Before != 0 || b.BeforeReason != "short history" || b.Complete {
			t.Fatal(a, b)
		}
		d.Advance(base.Add(time.Second))
		b, _ = d.Capture(2)
		if !b.Complete || b.After != 0 || b.AfterMS != nil {
			t.Fatal(b)
		}
	}
}

func TestTimedClockLoss(t *testing.T) {
	d, _ := NewTimedDetector(DefaultRules)
	base := time.Unix(123, 0)
	fault := MakeLineAt(1, []byte("HardFault"), false, "")
	d.AddAt(fault, nil, base)
	d.Add(fault, nil)
	d.AddAt(fault, nil, base)
	d.AddAt(fault, nil, base.Add(-time.Second))
	for i, c := range d.Captures() {
		if c.Before != 0 || c.After != 0 || c.Complete || (i < 2 && c.Reason != "missing clock") || (i == 2 && c.Reason != "clock regression") {
			t.Fatal(i, c)
		}
	}
	if len(d.Captures()) != 4 {
		t.Fatal("lost fault")
	}
}

func TestTimedBurst(t *testing.T) {
	d, _ := NewTimedDetector(DefaultRules)
	at := time.Unix(123, 0)
	log := MakeLineAt(1, []byte("x"), false, "")
	fault := MakeLineAt(2, []byte("HardFault"), false, "")
	for range 8193 {
		d.AddAt(log, nil, at)
	}
	for range 5 {
		d.AddAt(fault, nil, at)
	}
	for range 4097 {
		d.AddAt(log, nil, at)
	}
	if d.Suppressed != 1 || len(d.Captures()) != 4 {
		t.Fatal("active limit")
	}
	for _, c := range d.Captures() {
		if c.Before != 8192 || c.After != 4096 || c.BeforeReason != "line limit" || c.Reason != "line limit" || c.Complete {
			t.Fatal(c.Before, c.After, c.BeforeReason, c.Reason)
		}
	}
}

func TestTimedContinuationClockChange(t *testing.T) {
	known := time.Unix(1, 0)
	for _, first := range []time.Time{{}, known} {
		for _, second := range []time.Time{{}, known} {
			d, _ := NewTimedDetector(DefaultRules)
			d.AddAt(MakeLineAt(1, []byte("Hard"), true, ""), nil, first)
			id := d.AddAt(MakeLineAt(2, []byte("Fault"), false, ""), nil, second)
			if (id != 0) != first.Equal(second) {
				t.Fatal(first, second, id)
			}
		}
	}
}

func TestTimedEvictionExpires(t *testing.T) {
	d, _ := NewTimedDetector(DefaultRules)
	at := time.Unix(1, 0)
	for range 8193 {
		d.AddAt(MakeLineAt(1, []byte("x"), false, ""), nil, at)
	}
	fault := MakeLineAt(2, []byte("HardFault"), false, "")
	d.AddAt(fault, nil, at)
	d.Advance(at.Add(time.Second))
	d.AddAt(fault, nil, at.Add(2*time.Second+time.Nanosecond))
	cs, last := d.Summaries()
	if last != 2 || len(cs) != 2 || !cs[0].Timed || cs[0].BeforeReason != "line limit" || !cs[1].Timed || cs[1].Before != 0 || cs[1].BeforeReason != "" {
		t.Fatal(cs)
	}
}

func TestTimedModeChangePreservesRulesAndHistory(t *testing.T) {
	d, err := NewDetector([]Rule{{Name: "custom", Pattern: "^Oops$"}})
	if err != nil {
		t.Fatal(err)
	}
	at := time.Unix(1, 0)
	add := func(id uint64, text string) uint64 { return d.AddAt(MakeLineAt(id, []byte(text), false, ""), nil, at) }
	add(1, "before")
	add(2, "Oops")
	d.SetTimed(true)
	if add(3, "Oops") != 2 {
		t.Fatal("trigger ID or custom rule lost")
	}
	d.SetTimed(true)
	add(4, "after")
	d.SetTimed(false)
	if add(5, "Oops") != 3 {
		t.Fatal("lost next ID")
	}
	cs := d.Captures()
	if len(cs) != 3 || cs[0].Before != 1 || cs[0].Timed || cs[0].Reason != "capture mode changed" ||
		!cs[1].Timed || cs[1].Before != 0 || cs[1].After != 1 || cs[1].Reason != "capture mode changed" ||
		cs[2].Before != 0 || cs[2].Timed {
		t.Fatal(cs)
	}
}
