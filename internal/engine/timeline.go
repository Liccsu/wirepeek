package engine

import (
	"errors"
	"slices"
	"sort"
	"time"

	"github.com/Liccsu/wirepeek/internal/stream"
)

// A timeline is a read-only sampling of independent receivers, not an
// atomic cut. Row and capture IDs are local to the channel, even on ties.
type Timeline struct {
	Channels []TimelineChannel
	Order    []TimelineRef
}

type TimelineRef struct {
	Channel int
	Row     int
}

// TimelineWindow is present only for triggered v2 samples. Omitted counts
// earlier retained rows. After counts later retained rows. GapAfter is the
// gap on the first excluded successor, not pending loss at the live tail.
type TimelineWindow struct {
	Relation  string
	After     int
	GapAfter  uint64
	Uncertain bool // No reliable host-clock alignment. Used the latest tail.
}

type timelinePoint struct {
	lane int
	id   uint64
	at   time.Time
}

type TimelineChannel struct {
	Window *TimelineWindow `json:",omitempty"`
	Lines  []stream.Line
	// Host read completion for each line. Zero means unknown, including
	// file input. Never substitute a device, import or presentation clock.
	Received        []time.Time
	ClockRegression bool
	Omitted         int
	Evicted         uint64
	// PendingGap has reached the worker but has no following line yet.
	// DroppedBytes is the separate cumulative producer counter, including
	// losses not yet seen by the worker. Do not sum these values.
	PendingGap   uint64
	DroppedBytes uint64
}

// ReadTimeline takes at most four independent tails in caller order. Only
// bounded header copies run on each worker. No two engine locks overlap.
func ReadTimeline(inputs ...*Engine) (Timeline, error) {
	return readTimeline(nil, inputs...)
}

func readTimeline(point *timelinePoint, inputs ...*Engine) (Timeline, error) {
	if len(inputs) == 0 || len(inputs) > 4 {
		return Timeline{}, errors.New("timeline requires one to four channels")
	}
	for i, e := range inputs {
		if e == nil || slices.Contains(inputs[:i], e) {
			return Timeline{}, errors.New("invalid or repeated channel")
		}
	}
	out := Timeline{Channels: make([]TimelineChannel, len(inputs))}
	// Sample the trigger source first. A wall-clock reversal on that
	// receiver makes time alignment ambiguous even for well-timed peers.
	first := 0
	var at time.Time
	if point != nil {
		first, at = point.lane, point.at
	}
	for offset := range inputs {
		i := (first + offset) % len(inputs)
		e, c := inputs[i], &out.Channels[i]
		err := e.dispatch(func(w *worker) {
			pivot := w.ring.Len() - 1
			if point != nil {
				c.Window = &TimelineWindow{Uncertain: at.IsZero() || w.ordered < w.ring.Len()}
				if !c.Window.Uncertain && pivot >= 0 {
					oldest := w.seq - uint64(pivot)
					switch {
					case i != first:
						pivot = w.nearestRow(at)
					case point.id >= oldest && point.id <= w.seq:
						pivot = int(point.id - oldest)
					case w.readTimes[oldest%logCapacity].Round(0).Before(at):
						// The inversion itself can already have left the ring.
						c.Window.Uncertain = true
					default:
						pivot = 0
					}
				}
			}
			w.sampleWindow(c, pivot)
			c.Evicted = w.ring.Evicted
			c.PendingGap = w.nextGap
			c.DroppedBytes = e.dropped.Load()
		}, true)
		if err != nil {
			return Timeline{}, err
		}
		if point != nil && i == first && c.Window.Uncertain {
			at = time.Time{}
		}
	}
	out.OrderByReceiveTime()
	if point != nil {
		for _, c := range out.Channels {
			c.Window.Relation = c.TimeRelation(point.at)
		}
	}
	return out, nil
}

// TimeRelation describes observed host timestamps, not continuous capture.
// Keep nanoseconds. Two observations on opposite sides of a loss or session
// change must not be described as a single uninterrupted interval.
func (c TimelineChannel) TimeRelation(at time.Time) string {
	if len(c.Received) == 0 {
		return "empty"
	}
	if c.Window.Uncertain || at.IsZero() {
		return "unknown"
	}
	if c.Received[0].After(at) {
		return "later"
	}
	for i, stamp := range c.Received {
		if stamp.Equal(at) {
			return "equal"
		}
		if stamp.After(at) {
			if c.Lines[i].Gap != 0 || c.Lines[i].Session != "" {
				return "boundary"
			}
			return "between"
		}
	}
	return "earlier"
}

// Only called for a non-empty, fully timed, ordered ring. On equal
// timestamps use the first exact match. On equal distances prefer earlier.
func (w *worker) nearestRow(at time.Time) int {
	n := w.ring.Len()
	first := w.seq - uint64(n) + 1
	stamp := func(i int) time.Time {
		return w.readTimes[(first+uint64(i))%logCapacity].Round(0)
	}
	i := sort.Search(n, func(i int) bool { return !stamp(i).Before(at) })
	if i > 0 && (i == n || at.Sub(stamp(i-1)) <= stamp(i).Sub(at)) {
		return i - 1
	}
	return i
}

// Reserve the pivot and expand on either side, never skipping an interior
// row to make the byte budget fit. A last-row pivot preserves manual tails.
func (w *worker) sampleWindow(c *TimelineChannel, pivot int) {
	n := w.ring.Len()
	start := min(max(0, pivot-200), max(0, n-400))
	rows := w.ring.Slice(start, min(n, start+401)) // One lookahead for GapAfter.
	limit := min(len(rows), 400)
	mid := max(0, pivot-start)
	lo, hi, budget := mid, mid, 256<<10
	for lo > 0 || hi < limit {
		left := lo > 0 && (hi == limit || mid-lo < hi-mid)
		index := hi
		if left {
			index = lo - 1
		}
		budget -= len(rows[index].Text) + len(rows[index].Hex)
		if budget < 0 {
			break
		}
		if left {
			lo--
		} else {
			hi++
		}
	}
	c.Lines = rows[lo:hi:hi]
	c.Omitted = start + lo
	if c.Window != nil {
		c.Window.After = n - start - hi
		if hi < len(rows) {
			c.Window.GapAfter = rows[hi].Gap
		}
	}
	clear(rows[:lo])
	clear(rows[hi:])
	c.Received = make([]time.Time, len(c.Lines))
	for j, l := range c.Lines {
		// Untimed rows can reuse a slot with an older generation's stamp.
		if l.Time != "" && w.seq-l.ID < logCapacity {
			c.Received[j] = w.readTimes[l.ID%logCapacity]
		}
	}
}

// OrderByReceiveTime rebuilds all derived ordering metadata from the host
// clocks alone. Offline readers must not trust indices supplied by a file.
func (out *Timeline) OrderByReceiveTime() {
	out.Order = nil
	for i := range out.Channels {
		c := &out.Channels[i]
		c.ClockRegression = false
		var last time.Time
		first := len(out.Order)
		for j, t := range c.Received {
			if t.IsZero() {
				continue
			}
			// Use the same comparison domain even if a timestamp lacks a
			// monotonic component. Never reorder a channel after a clock jump.
			t = t.Round(0)
			c.Received[j] = t
			if c.ClockRegression {
				continue
			}
			if !last.IsZero() && t.Before(last) {
				c.ClockRegression = true
				out.Order = out.Order[:first]
				continue
			}
			last = t
			if c.Window == nil || !c.Window.Uncertain {
				out.Order = append(out.Order, TimelineRef{Channel: i, Row: j})
			}
		}
	}
	at := func(ref TimelineRef) time.Time { return out.Channels[ref.Channel].Received[ref.Row] }
	// Stable ties show simultaneous observations in input/line order.
	slices.SortStableFunc(out.Order, func(a, b TimelineRef) int { return at(a).Compare(at(b)) })
}
