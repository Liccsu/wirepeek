package main

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"slices"
	"strings"
	"unicode"

	"github.com/Liccsu/wirepeek/internal/stream"
)

type event struct {
	ID      uint64 `json:"lineId"`
	Level   string `json:"level"`
	Preview string `json:"preview"`
	Digest  string `json:"sha256"`
}
type history struct {
	Scanned int     `json:"scanned"`
	Stop    string  `json:"stop"`
	Events  []event `json:"events"`
}
type eventDiff struct {
	BeforeOnly []uint64 `json:"beforeOnly"`
	AfterOnly  []uint64 `json:"afterOnly"`
	Order      string   `json:"sharedOrder"`
}

func preview(text string) string {
	runes := []rune(text)
	if len(runes) > 96 {
		runes = append(runes[:96], '…')
	}
	return strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || unicode.In(r, unicode.Cf, unicode.Zl, unicode.Zp) {
			return '·'
		}
		return r
	}, string(runes))
}

// DecodeSnapshot already checked byte integrity, line order and encoding.
// Walk back only over complete, contiguous evidence from the same session.
func historyOf(c stream.Capture, limit int) *history {
	h := &history{Stop: "snapshot_start", Events: []event{}}
	trigger := c.Lines[c.Before]
	switch {
	case trigger.Gap != 0:
		h.Stop = "gap"
	case trigger.Session != "":
		h.Stop = "session"
	case c.Metadata["trigger_prefix_missing"] == "true":
		h.Stop = "fragment"
	}
	if h.Stop != "snapshot_start" {
		return h
	}
	for i := c.Before - 1; i >= 0; i-- {
		l := c.Lines[i]
		switch {
		case h.Scanned >= limit:
			h.Stop = "limit"
		case l.Gap != 0:
			h.Stop = "gap"
		case l.Continued || i > 0 && c.Lines[i-1].Continued:
			h.Stop = "fragment"
		case i == 0 && l.ID > 1 && l.Session == "":
			h.Stop = "unknown_prefix"
		}
		if h.Stop != "snapshot_start" {
			break
		}
		h.Scanned++
		raw, _ := hex.DecodeString(l.Hex)
		level := l.Codec.MakeLineAt(l.ID, raw, false, l.Time).Level
		if level == "warn" || level == "error" {
			h.Events = append(h.Events, event{l.ID, level, preview(l.Text), fmt.Sprintf("%x", sha256.Sum256(raw))})
		}
		if l.Session != "" {
			h.Stop = "session"
			break
		}
	}
	slices.Reverse(h.Events)
	return h
}

// Match occurrences from the trigger backwards. Unequal repetition counts
// leave several possible alignments, so do not assert a definite reordering.
func diffEvents(a, b *history) *eventDiff {
	d := &eventDiff{BeforeOnly: []uint64{}, AfterOnly: []uint64{}, Order: "insufficient"}
	counts := func(h *history) map[string]int {
		m := map[string]int{}
		for _, e := range h.Events {
			m[e.Digest]++
		}
		return m
	}
	left, right := counts(a), counts(b)
	common := 0
	for key, n := range left {
		if right[key] != 0 {
			common++
			if n != right[key] {
				d.Order = "ambiguous"
			}
		}
	}
	match := func(h *history, other map[string]int, only *[]uint64) []string {
		var shared []string
		for _, e := range slices.Backward(h.Events) {
			if other[e.Digest] > 0 {
				other[e.Digest]--
				shared = append(shared, e.Digest)
			} else {
				*only = append(*only, e.ID)
			}
		}
		slices.Reverse(*only)
		return shared
	}
	before := match(a, right, &d.BeforeOnly)
	after := match(b, left, &d.AfterOnly)
	if d.Order != "ambiguous" && common >= 2 {
		d.Order = "different"
		if slices.Equal(before, after) {
			d.Order = "same"
		}
	}
	return d
}
