package stream

import (
	"encoding/json"
	"testing"
	"time"
)

func TestCaptureSpanUsesRetainedReadTimes(t *testing.T) {
	d, err := NewDetector(DefaultRules)
	if err != nil {
		t.Fatal(err)
	}
	base := time.Date(2026, 12, 18, 23, 59, 59, 950000000, time.UTC)
	add := func(id uint64, text string, at time.Time) {
		d.AddAt(MakeLineAt(id, []byte(text), false, ""), nil, at)
	}
	for i := uint64(1); i <= 120; i++ {
		add(i, "boot", base.Add(time.Duration(i)*time.Millisecond))
	}
	trigger := base.Add(121 * time.Millisecond)
	add(121, "HardFault", trigger)
	c, ok := d.Capture(1)
	if !ok || c.Before != 100 || c.BeforeMS == nil || *c.BeforeMS != 100 || c.AfterMS != nil {
		t.Fatal("wrong retained span", c.Before, c.BeforeMS, c.AfterMS)
	}
	add(122, "same read", trigger)
	first, _ := d.Capture(1)
	add(123, "later", trigger.Add(35*time.Millisecond))
	d.Boundary("EOF")
	last, _ := d.Capture(1)
	if first.AfterMS == nil || *first.AfterMS != 0 || last.AfterMS == nil || *last.AfterMS != 35 || last.Reason != "EOF" {
		t.Fatal("active and truncated spans", first.AfterMS, last.AfterMS, last.Reason)
	}
	add(124, "HardFault", trigger.Add(time.Hour))
	next, _ := d.Capture(2)
	if next.BeforeMS != nil || next.AfterMS != nil {
		t.Fatal("clock crossed a session boundary")
	}
}

func TestCaptureSpanUnknownWithoutReadClock(t *testing.T) {
	d, err := NewDetector(DefaultRules)
	if err != nil {
		t.Fatal(err)
	}
	for i, text := range []string{"boot", "HardFault", "tail"} {
		d.Add(MakeLineAt(uint64(i+1), []byte(text), false, ""), nil)
	}
	c, ok := d.Capture(1)
	if !ok || c.BeforeMS != nil || c.AfterMS != nil {
		t.Fatal("file has no receive clock")
	}
}

func TestCaptureSpanTracksByteEviction(t *testing.T) {
	d, err := NewDetector(DefaultRules)
	if err != nil {
		t.Fatal(err)
	}
	d.previous = NewRing(historyLines, MaxLineBytes*3)
	base := time.Unix(1, 0)
	for i := uint64(1); i <= 5; i++ {
		d.AddAt(MakeLineAt(i, make([]byte, 1024), false, ""), nil, base.Add(time.Duration(i)*time.Second))
	}
	d.AddAt(MakeLineAt(6, []byte("HardFault"), false, ""), nil, base.Add(6*time.Second))
	c, ok := d.Capture(1)
	if !ok || c.Before == 0 || c.Before >= 5 || c.BeforeMS == nil || *c.BeforeMS != int64(6-c.Lines[0].ID)*1000 {
		t.Fatal("wrong clock after byte eviction", c.Before, c.BeforeMS)
	}
}

func TestFullCaptureSpanJSON(t *testing.T) {
	for _, at := range []time.Time{{}, time.Unix(1, 0)} {
		d, err := NewDetector(DefaultRules)
		if err != nil {
			t.Fatal(err)
		}
		for i := uint64(1); i <= 131; i++ {
			text := "log"
			if i == 101 {
				text = "HardFault"
			}
			d.AddAt(MakeLineAt(i, []byte(text), false, ""), nil, at)
		}
		c, ok := d.Capture(1)
		if !ok || !c.Complete || c.Before != 100 || c.After != 30 {
			t.Fatal("missing full window")
		}
		data, err := json.Marshal(c)
		if err != nil {
			t.Fatal(err)
		}
		var fields map[string]json.RawMessage
		if err := json.Unmarshal(data, &fields); err != nil {
			t.Fatal(err)
		}
		for _, key := range []string{"beforeMs", "afterMs"} {
			value, present := fields[key]
			if present == at.IsZero() || (present && string(value) != "0") {
				t.Fatal(key, at, string(value))
			}
		}
	}
}
