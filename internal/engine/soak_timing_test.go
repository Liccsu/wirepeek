package engine

import (
	"testing"
	"time"
)

const (
	soakBytes   = 9216
	soakBatches = 600
	soakTrigger = soakBatches / 2
	soakStride  = 32
)

// One writer per array. Inspect them together only after Engine.Close
// joins the reader. No logging, locking or payload copies in Read.
type soakTiming struct {
	plan, begin, done, read [soakBatches]time.Time
	bytes                   int
	trigger, overflow       time.Time
}

func (s *soakTiming) observe(n int, at time.Time) {
	prev := s.bytes
	s.bytes += n
	// TCP may split a batch or complete several in a single Read.
	for i := prev / soakBytes; i < s.bytes/soakBytes && i < len(s.read); i++ {
		s.read[i] = at
	}
	const triggerEnd = soakTrigger*soakBytes + soakStride
	// The first row beyond the post-trigger cap would trip the line
	// limit if its LF arrives inside the one-second window.
	const overflowEnd = triggerEnd + 4097*soakStride
	if prev < triggerEnd && s.bytes >= triggerEnd {
		s.trigger = at
	}
	if prev < overflowEnd && s.bytes >= overflowEnd {
		s.overflow = at
	}
}

func TestSoakReadTiming(t *testing.T) {
	var trace soakTiming
	base := time.Now()
	// Finish one batch and leave the trigger one byte short of its LF.
	trace.observe(soakTrigger*soakBytes+soakStride-1, base)
	if trace.read[soakTrigger-1] != base || !trace.trigger.IsZero() {
		t.Fatal("partial trigger counted")
	}
	// One read can finish the trigger and multiple batches.
	next := base.Add(time.Millisecond)
	trace.observe(2*soakBytes-soakStride+1, next)
	if trace.trigger != next || trace.read[soakTrigger] != next || trace.read[soakTrigger+1] != next || !trace.read[soakTrigger+2].IsZero() {
		t.Fatal("coalesced read lost or overcounted")
	}
	end := next.Add(time.Millisecond)
	trace.observe((1+4097)*soakStride-2*soakBytes-1, end)
	if !trace.overflow.IsZero() {
		t.Fatal("partial overflow line counted")
	}
	last := end.Add(time.Millisecond)
	trace.observe(1, last)
	trace.observe(soakBatches*soakBytes-trace.bytes, last.Add(time.Millisecond))
	if trace.trigger != next || trace.overflow != last || trace.read[soakBatches-1] != last.Add(time.Millisecond) {
		t.Fatal("wrong first crossing or last batch")
	}
}
