package stream

import (
	"maps"
	"slices"
	"time"
)

type CaptureSummary struct {
	ID           uint64 `json:"id"`
	Rule         string `json:"rule"`
	At           string `json:"at"`
	Complete     bool   `json:"complete"`
	Before       int    `json:"before"`
	After        int    `json:"after"`
	Reason       string `json:"reason"`
	TriggerID    uint64 `json:"triggerId"`
	Timed        bool   `json:"timed,omitempty"`
	BeforeReason string `json:"beforeReason,omitempty"`
}

func (c *Capture) summary() CaptureSummary {
	return CaptureSummary{c.ID, c.Rule, c.TriggeredAt, c.Complete, c.Before, c.After, c.Reason, c.TriggerID, c.Timed, c.BeforeReason}
}

// Summaries snapshots only metadata, without copying in-progress evidence on
// every UI tick or poll. The high-water mark survives clears and eviction.
func (d *Detector) Summaries() ([]CaptureSummary, uint64) {
	out := make([]CaptureSummary, 0, len(d.completed)+len(d.active))
	for i := range d.completed {
		out = append(out, d.completed[i].summary())
	}
	for _, c := range d.active {
		out = append(out, c.summary())
	}
	return out, d.next
}

// Materialize optional values only on detail reads. A zero span is valid
// when several lines arrived in the same read. Never parse display clocks.
func readSpan(start, end time.Time) *int64 {
	if start.IsZero() || end.IsZero() || end.Before(start) {
		return nil
	}
	ms := end.Sub(start).Milliseconds()
	return &ms
}

func (c Capture) withSpans() Capture {
	// Clearing an unterminated first line can leave TriggerID == 1. Preserve
	// the missing prefix on export without mutating shared session metadata.
	if c.triggerContinued && c.Before == 0 {
		meta := make(map[string]string, len(c.Metadata)+1)
		maps.Copy(meta, c.Metadata)
		meta["trigger_prefix_missing"] = "true"
		c.Metadata = meta
	}
	c.BeforeMS = readSpan(c.firstRead, c.triggerRead)
	c.AfterMS = readSpan(c.triggerRead, c.lastRead)
	return c
}

// Capture returns a read-only snapshot. Only active windows can still grow.
func (d *Detector) Capture(id uint64) (Capture, bool) {
	for _, c := range d.active {
		if c.ID == id {
			cp := *c
			cp.Lines = slices.Clone(c.Lines)
			return cp.withSpans(), true
		}
	}
	for _, c := range d.completed {
		if c.ID == id {
			return c.withSpans(), true
		}
	}
	return Capture{}, false
}
