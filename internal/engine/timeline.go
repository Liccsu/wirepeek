package engine

import (
	"errors"
	"slices"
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

type TimelineChannel struct {
	Lines []stream.Line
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
	if len(inputs) == 0 || len(inputs) > 4 {
		return Timeline{}, errors.New("timeline requires one to four channels")
	}
	for i, e := range inputs {
		if e == nil || slices.Contains(inputs[:i], e) {
			return Timeline{}, errors.New("invalid or repeated channel")
		}
	}
	out := Timeline{Channels: make([]TimelineChannel, len(inputs))}
	for i, e := range inputs {
		c := &out.Channels[i]
		err := e.dispatch(func(w *worker) {
			tail := w.ring.Tail(400)
			c.Lines = boundLines(tail, 256<<10)
			// Release the strings outside the visible text and HEX budget.
			clear(tail[:len(tail)-len(c.Lines)])
			c.Omitted = w.ring.Len() - len(c.Lines)
			c.Evicted = w.ring.Evicted
			c.PendingGap = w.nextGap
			c.DroppedBytes = e.dropped.Load()
			c.Received = make([]time.Time, len(c.Lines))
			for j, l := range c.Lines {
				// Untimed reads intentionally do not write the circular timestamp
				// array. A slot can still hold a previous generation's time.
				if l.Time != "" && w.seq-l.ID < logCapacity {
					c.Received[j] = w.readTimes[l.ID%logCapacity]
				}
			}
		}, true)
		if err != nil {
			return Timeline{}, err
		}
	}
	out.OrderByReceiveTime()
	return out, nil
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
			out.Order = append(out.Order, TimelineRef{Channel: i, Row: j})
		}
	}
	at := func(ref TimelineRef) time.Time { return out.Channels[ref.Channel].Received[ref.Row] }
	// Stable ties show simultaneous observations in input/line order.
	slices.SortStableFunc(out.Order, func(a, b TimelineRef) int { return at(a).Compare(at(b)) })
}
