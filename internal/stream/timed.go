package stream

import "time"

const (
	timedHistoryLines = 8192
	timedHistoryBytes = 2 << 20
	timedAfterLines   = 4096
	timedAfterBytes   = 1 << 20
)

// Only the ingest owner may advance this clock. A watermark means all
// fragments with earlier receive times have already been processed.
type timedHistory struct {
	start, watermark, evicted time.Time
	reason                    string
}

func NewTimedDetector(rules []Rule) (*Detector, error) {
	d, err := NewDetector(rules)
	if err != nil {
		return nil, err
	}
	d.SetTimed(true)
	return d, nil
}

func (d *Detector) Timed() bool { return d.timed != nil }

// SetTimed changes only the history used by future triggers. Retained
// captures, rules and ID sequence survive a change of connection profile.
func (d *Detector) SetTimed(enabled bool) {
	if enabled == d.Timed() {
		return
	}
	d.Boundary("capture mode changed")
	size := historyLines
	d.timed = nil
	if enabled {
		size = timedHistoryLines
		d.timed = &timedHistory{}
	}
	d.previous = NewRing(size, timedHistoryBytes)
	d.readTimes = make([]time.Time, size)
}

// Advance also closes silent windows. Never pass a wall-clock tick that
// can overtake queued input. The right endpoint is exclusive.
func (d *Detector) Advance(at time.Time) {
	if d.timed == nil || at.IsZero() {
		return
	}
	if at.Before(d.timed.watermark) {
		d.endWindows("clock regression")
	}
	if d.timed.start.IsZero() {
		// Never join a clockless continuation to the first live fragment.
		d.tail = ""
		d.timed.start = at
	}
	d.timed.watermark = at
	d.Expire(at, "")
}

// Expire closes elapsed windows without moving the receive clock. An
// unfinished line may still be flushed at its original timestamp on EOF.
func (d *Detector) Expire(at time.Time, reason string) bool {
	if d.timed == nil {
		return false
	}
	n := len(d.active)
	active := d.active[:0]
	for _, c := range d.active {
		if at.Sub(c.triggerRead) >= time.Second {
			c.Reason = reason
			c.Complete = reason == ""
			d.save(*c)
		} else {
			active = append(active, c)
		}
	}
	clear(d.active[len(active):])
	d.active = active
	return len(active) != n
}

func (d *Detector) prepareTime(at time.Time) {
	if at.IsZero() {
		if !d.timed.watermark.IsZero() {
			d.endWindows("missing clock")
		}
		return
	}
	d.Advance(at)
	r := d.previous
	for r.count > 0 && at.Sub(d.readTimes[r.head]) > 2*time.Second {
		r.pop()
	}
}

// Drop expired entries before enforcing capacity, so unrelated old
// evictions do not mark a later sparse window incomplete.
func (d *Detector) remember(l Line, at time.Time) {
	r := d.previous
	if d.timed != nil {
		if at.IsZero() {
			return
		}
		for r.count > 0 && (r.count == len(r.items) || r.bytes+cost(l) > r.maxBytes) {
			d.timed.evicted = d.readTimes[r.head]
			d.timed.reason = "byte limit"
			if r.count == len(r.items) {
				d.timed.reason = "line limit"
			}
			r.pop()
		}
		if cost(l) > r.maxBytes {
			d.timed.evicted = at
			d.timed.reason = "byte limit"
			return
		}
	}
	if slot := r.add(l); slot >= 0 {
		d.readTimes[slot] = at
	}
}

func (d *Detector) history(at time.Time) ([]Line, string) {
	r := d.previous
	if d.timed == nil {
		return r.Tail(historyLines), ""
	}
	if at.IsZero() {
		return nil, "missing clock"
	}
	reason := ""
	if !d.timed.evicted.IsZero() && at.Sub(d.timed.evicted) <= 2*time.Second {
		reason = d.timed.reason
	} else if at.Sub(d.timed.start) < 2*time.Second {
		reason = "short history"
	}
	return r.Tail(r.count), reason
}
