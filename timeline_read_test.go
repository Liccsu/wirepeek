package main

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Liccsu/wirepeek/internal/engine"
	"github.com/Liccsu/wirepeek/internal/stream"
)

func exportedTimeline() desktopTimeline {
	at := time.Date(2026, 12, 19, 8, 0, 1, 122, time.UTC)
	l := stream.MakeLineAt(2, []byte("HardFault\n"), false, at.Format("15:04:05.000"))
	l.Trigger = 1
	return desktopTimeline{ID: 7, Schema: "wirepeek.timeline.v1", Tabs: []channelInfo{{ID: 5, Kind: "tcp", Address: "localhost:1234", Encoding: "utf-8"}},
		Trigger: &engine.TimelineTrigger{Channel: 5, Rule: "HardFault", At: at.Format(time.RFC3339Nano), Line: l, InTail: true},
		Sample: engine.Timeline{Channels: []engine.TimelineChannel{
			{Lines: []stream.Line{stream.MakeLineAt(1, []byte("offline\n"), false, "")}, Received: []time.Time{{}}},
			{Lines: []stream.Line{l}, Received: []time.Time{at}, Omitted: 1},
		}, Order: []engine.TimelineRef{{Channel: 1, Row: 0}}}}
}

func TestReadTimelineIsolation(t *testing.T) {
	var app Terminal
	src := exportedTimeline()
	frozen, err := app.archive.freeze(src)
	if err != nil {
		t.Fatal(err)
	}
	data, _ := json.MarshalIndent(src, "", "  ")
	path := filepath.Join(t.TempDir(), "trace.JSON")
	if err = os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
	got, err := app.openTimeline(t.Context(), func() (string, error) { return path, nil })
	if err != nil || got == nil || got.ID != 0 || got.Sample.Channels[1].Lines[0].Hex != "486172644661756c740a" {
		t.Fatal(got, err)
	}
	if _, err = app.archive.lookup(frozen.ID); err != nil {
		t.Fatal(err)
	}
	if got, err = app.openTimeline(t.Context(), func() (string, error) { return "", nil }); err != nil || got != nil {
		t.Fatal(got, err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err = app.openTimeline(ctx, func() (string, error) { t.Fatal("picker on cancel"); return path, nil }); err == nil {
		t.Fatal("canceled")
	}
	if _, err = app.openTimeline(t.Context(), func() (string, error) { return path + ".txt", nil }); err == nil || strings.Contains(err.Error(), path) {
		t.Fatal("path")
	}
}

func TestTimelineRejectsCorruptEvidence(t *testing.T) {
	for i, change := range []func(*desktopTimeline){
		func(s *desktopTimeline) { s.Schema = "v2" },
		func(s *desktopTimeline) { s.Tabs[0].ID = 0 },
		func(s *desktopTimeline) { s.Tabs[0].Kind = "openocd" },
		func(s *desktopTimeline) { s.Sample.Channels[0].Lines[0].Text = "forged" },
		func(s *desktopTimeline) { s.Sample.Channels[0].Lines[0].Hex = "ff" },
		func(s *desktopTimeline) { s.Sample.Channels[1].Received = nil },
		func(s *desktopTimeline) { s.Sample.Channels[1].ClockRegression = true },
		func(s *desktopTimeline) { s.Sample.Order[0].Channel = 0 },
		func(s *desktopTimeline) { s.Sample.Order[0].Row = -1 },
		func(s *desktopTimeline) { s.Trigger.InTail = false },
		func(s *desktopTimeline) { s.Trigger.Channel = 1 },
		func(s *desktopTimeline) { s.Trigger.Line.ID = 9 },
		func(s *desktopTimeline) { s.Trigger.At = "invalid" },
		func(s *desktopTimeline) { s.Sample.Channels[0].Lines[0].DeltaMS = 1 },
		func(s *desktopTimeline) { s.Sample.Channels[0].Lines[0].HasDelta = true },
		func(s *desktopTimeline) {
			s.Sample.Channels[0].Lines[0] = stream.MakeLineAt(1, []byte("bogus"), true, "")
		},
		func(s *desktopTimeline) { s.Sample.Channels[1].Omitted = int(^uint(0) >> 1) },
		func(s *desktopTimeline) { s.Tabs[0].Encoding = "mixed" },
	} {
		s := exportedTimeline()
		change(&s)
		b, _ := json.Marshal(s)
		if _, err := decodeTimeline(t.Context(), b); err == nil {
			t.Fatalf("accepted %d", i)
		}
	}
	b, _ := json.Marshal(exportedTimeline())
	for _, bad := range [][]byte{append([]byte(`{"id":7,`), b[1:]...), bytes.Replace(b, []byte(`"Evicted":0,`), nil, 1), append(b, '0'), []byte(`{"tabs":[` + strings.Repeat("null,", 5000) + "null]}")} {
		if _, err := decodeTimeline(t.Context(), bad); err == nil {
			t.Fatal("bad shape")
		}
	}
}

func assertTimelineRoundTrip(t *testing.T, snap desktopTimeline) {
	t.Helper()
	b, err := json.Marshal(snap)
	if err != nil {
		t.Fatal(err)
	}
	got, err := decodeTimeline(t.Context(), b)
	if err != nil {
		t.Fatal(err)
	}
	if got.ID != 0 {
		t.Fatal("live archive ID")
	}
	got.ID = snap.ID
	again, err := json.Marshal(got)
	if err != nil || !bytes.Equal(b, again) {
		t.Fatal("changed evidence", err)
	}
}

func TestReadTimelineRegression(t *testing.T) {
	s := exportedTimeline()
	c := &s.Sample.Channels[1]
	before := c.Received[0].Add(-time.Second)
	c.Received = append(c.Received, before)
	c.Lines = append(c.Lines, stream.MakeLineAt(3, []byte("温度 <10>\n"), false, before.Format("15:04:05.000")))
	c.ClockRegression = true
	s.Sample.Order = nil
	assertTimelineRoundTrip(t, s)
	if _, err := decodeTimeline(t.Context(), make([]byte, maxTimelineFile+1)); err == nil {
		t.Fatal("oversized file")
	}
}

func TestReadTimelineUnicodeLabels(t *testing.T) {
	s := exportedTimeline()
	s.Trigger.Rule = "👩\u200d💻异常"
	s.Sample.Channels[0].Lines[0].Session = "tcp · \u200d设备"
	assertTimelineRoundTrip(t, s)
}

func TestTimelineRejectsFutureTrigger(t *testing.T) {
	s := exportedTimeline()
	s.Trigger.Line.ID = 3
	s.Trigger.InTail = false
	s.Sample.Channels[1].Lines[0].Trigger = 0
	b, _ := json.Marshal(s)
	if _, err := decodeTimeline(t.Context(), b); err == nil {
		t.Fatal("trigger after sample")
	}
}

func TestTimelineTriggerPreviousBoundary(t *testing.T) {
	s := exportedTimeline()
	previous := stream.MakeLineAt(1, []byte(strings.Repeat("x", 4092)+"Hard"), true, "08:00:00.000")
	s.Trigger.Previous = &previous
	s.Trigger.Line = stream.MakeLineAt(2, []byte("Fault\n"), false, s.Trigger.Line.Time)
	s.Trigger.Line.Trigger = 1
	s.Sample.Channels[1].Lines[0] = s.Trigger.Line
	// A boundary before "Hard" still allows "Hard" + "Fault" in the
	// same session. A boundary between those fragments does not.
	previous.Session = "connected"
	assertTimelineRoundTrip(t, s)
	previous.Session, previous.Gap = "", 7
	src := &s.Sample.Channels[1]
	src.DroppedBytes = 6
	rejectJointTimeline(t, &s, s.ID) // Previous is outside the sample.
	src.DroppedBytes = 7
	assertTimelineRoundTrip(t, s)
	previous.Gap = 0
	s.Trigger.Line.Gap = 7
	s.Sample.Channels[1].Lines[0] = s.Trigger.Line
	rejectJointTimeline(t, &s, s.ID)
	s.Trigger.Line.Gap = 0
	s.Sample.Channels[1].Lines[0] = s.Trigger.Line
	previous = stream.MakeLineAt(1, []byte("Hard"), true, "08:00:00.000")
	rejectJointTimeline(t, &s, s.ID)
}

func TestTimelineGapFragment(t *testing.T) {
	s := exportedTimeline()
	c := &s.Sample.Channels[0]
	c.Lines[0] = stream.MakeLineAt(1, []byte("Hard"), true, "")
	c.DroppedBytes = 7
	// A cumulative drop counter alone does not locate the loss.
	rejectJointTimeline(t, &s, s.ID)
	c.PendingGap = 7
	assertTimelineRoundTrip(t, s)
	c.Lines = append(c.Lines, stream.MakeLineAt(2, []byte("Fault\n"), false, ""))
	c.Received = append(c.Received, time.Time{})
	rejectJointTimeline(t, &s, s.ID) // Pending loss belongs after row 2.
	c.PendingGap = 0
	c.Lines[1].Gap = 7
	assertTimelineRoundTrip(t, s)
	c.Lines[0].Trigger = 1
	rejectJointTimeline(t, &s, s.ID)
	c.Lines[0] = stream.MakeLineAt(1, []byte("Hard\n"), true, "")
	rejectJointTimeline(t, &s, s.ID)
}

func TestTriggerWindowRead(t *testing.T) {
	s := exportedTimeline()
	s.Schema = timelineV2
	src, peer := &s.Sample.Channels[1], &s.Sample.Channels[0]
	src.Omitted = 0 // ID 2 can be first after a clear.
	src.Window = &engine.TimelineWindow{Relation: "equal"}
	peer.Window = &engine.TimelineWindow{Uncertain: true, Relation: "unknown"}
	assertTimelineRoundTrip(t, s)
	src.Window.After = 1
	rejectJointTimeline(t, &s, s.ID) // room for another row
	src.Window.After = 0
	src.Evicted = 2
	rejectJointTimeline(t, &s, s.ID)
	src.Evicted = 0
	src.Window.Relation = "earlier"
	rejectJointTimeline(t, &s, s.ID)
	src.Window.Relation = "equal"
	s.Schema = timelineV1
	rejectJointTimeline(t, &s, s.ID)
	s.Schema = timelineV2

	// A short continued fragment is legal at an interior cut only if
	// the first excluded row carries a gap. PendingGap is at the tail.
	at := src.Received[0]
	*peer = engine.TimelineChannel{Window: &engine.TimelineWindow{Relation: "equal", After: 1, GapAfter: 8}, DroppedBytes: 15, PendingGap: 7}
	for i := range 400 {
		peer.Lines = append(peer.Lines, stream.MakeLineAt(uint64(i+1), []byte("x\n"), false, src.Lines[0].Time))
		peer.Received = append(peer.Received, at)
	}
	peer.Lines[399] = stream.MakeLineAt(400, []byte("part"), true, src.Lines[0].Time)
	s.Sample.OrderByReceiveTime()
	assertTimelineRoundTrip(t, s)
	peer.DroppedBytes = 14
	rejectJointTimeline(t, &s, s.ID) // GapAfter and PendingGap are separate.
	peer.DroppedBytes = 15
	peer.Window.GapAfter = 0
	rejectJointTimeline(t, &s, s.ID)
	peer.Window.GapAfter = 8
	peer.Window.After = 0
	rejectJointTimeline(t, &s, s.ID)
	peer.Window.After = 1
	peer.Omitted = 1
	rejectJointTimeline(t, &s, s.ID) // row 1 cannot have any omitted predecessor
	peer.Omitted = 0

	// Source ID 2 has expired. Later IDs with earlier clocks cannot
	// represent a trusted window, even when internally monotonic.
	s.Trigger.InTail = false
	src.Lines[0] = stream.MakeLineAt(3, []byte("after\n"), false, src.Lines[0].Time)
	src.Received[0] = at.Add(-time.Nanosecond)
	src.Window.Relation = "earlier"
	s.Sample.OrderByReceiveTime()
	rejectJointTimeline(t, &s, s.ID)
	src.Received[0] = at.Add(time.Nanosecond)
	src.Window.Relation = "later"
	s.Sample.OrderByReceiveTime()
	assertTimelineRoundTrip(t, s)
}

func TestReadTimelinePrefixCounts(t *testing.T) {
	for _, tc := range []struct {
		name           string
		first, evicted uint64
		omitted        int
	}{
		{"evicted", 1, 1, 0},
		{"omitted", 1, 0, 1},
		{"combined", 2, 1, 1},
		{"zero ID", 0, 0, 0},
		{"negative", 1, 0, -1},
		{"overflow", 1, ^uint64(0), 1},
		{"limit", safeInt, safeInt - 1, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := exportedTimeline()
			c := &s.Sample.Channels[0]
			c.Lines[0].ID, c.Evicted, c.Omitted = tc.first, tc.evicted, tc.omitted
			rejectJointTimeline(t, &s, s.ID)
		})
	}
	s := exportedTimeline()
	s.Trigger = nil // Manual v1 exports have the same prefix counts.
	c := &s.Sample.Channels[0]
	c.Lines[0].ID, c.Evicted, c.Omitted = 4, 1, 2
	assertTimelineRoundTrip(t, s)
	c.Lines[0].ID = 10 // Clearing the ring does not reset the line sequence.
	assertTimelineRoundTrip(t, s)
	c.Lines[0].ID, c.Evicted, c.Omitted = safeInt, safeInt-10000, 9999
	assertTimelineRoundTrip(t, s)
	c.Lines, c.Received, c.Evicted = nil, nil, 0
	rejectJointTimeline(t, &s, s.ID)
	c.Omitted = 0
	assertTimelineRoundTrip(t, s)
}

func TestReadTimelineDropCounts(t *testing.T) {
	t.Run("manual", func(t *testing.T) {
		s := exportedTimeline()
		s.Trigger = nil
		c := &s.Sample.Channels[0]
		c.Lines[0].Gap = 2
		c.Lines = append(c.Lines, stream.MakeLineAt(2, []byte("later\n"), false, ""))
		c.Lines[1].Gap = 3
		c.Received = append(c.Received, time.Time{})
		c.PendingGap = 5
		c.DroppedBytes = 10
		assertTimelineRoundTrip(t, s)
		c.DroppedBytes = safeInt // Some losses can be outside this sample.
		assertTimelineRoundTrip(t, s)
		c.DroppedBytes = 9
		s.Sample.Channels[1].DroppedBytes = 1 // Cannot cover another lane.
		rejectJointTimeline(t, &s, s.ID)
	})
	t.Run("empty", func(t *testing.T) {
		s := exportedTimeline()
		c := &s.Sample.Channels[0]
		c.Lines, c.Received = nil, nil
		c.PendingGap = 1
		rejectJointTimeline(t, &s, s.ID)
		c.DroppedBytes = 1
		assertTimelineRoundTrip(t, s)
	})
	t.Run("trigger", func(t *testing.T) {
		s := exportedTimeline()
		c := &s.Sample.Channels[1]
		s.Trigger.Line.Gap = 4
		c.Lines[0] = s.Trigger.Line
		c.DroppedBytes = 4
		assertTimelineRoundTrip(t, s) // The same row appears twice.
		s.Trigger.InTail = false
		c.Lines[0] = stream.MakeLineAt(3, []byte("later\n"), false, s.Trigger.Line.Time)
		c.Lines[0].Gap = 3
		c.DroppedBytes = 7
		assertTimelineRoundTrip(t, s)
		c.DroppedBytes--
		rejectJointTimeline(t, &s, s.ID)
	})
	t.Run("visible previous", func(t *testing.T) {
		s := exportedTimeline()
		c := &s.Sample.Channels[1]
		previous := stream.MakeLineAt(1, []byte(strings.Repeat("x", 4092)+"Hard"), true, s.Trigger.Line.Time)
		previous.Gap = 7
		s.Trigger.Previous = &previous
		s.Trigger.Line = stream.MakeLineAt(2, []byte("Fault\n"), false, s.Trigger.Line.Time)
		s.Trigger.Line.Trigger = 1
		c.Lines = []stream.Line{previous, s.Trigger.Line}
		c.Received = append(c.Received, c.Received[0])
		c.Omitted, c.DroppedBytes = 0, 7
		s.Sample.OrderByReceiveTime()
		assertTimelineRoundTrip(t, s)
	})
	t.Run("cleared", func(t *testing.T) {
		s := exportedTimeline()
		c := &s.Sample.Channels[1]
		s.Trigger.InTail = false
		s.Trigger.Line.Gap = safeInt
		c.Lines, c.Received, c.Omitted = nil, nil, 0
		s.Sample.Order = nil
		c.DroppedBytes = safeInt
		assertTimelineRoundTrip(t, s)
		c.PendingGap = 1
		rejectJointTimeline(t, &s, s.ID)
	})
}

func TestReadTimelineTriggerSequence(t *testing.T) {
	for _, tc := range []struct {
		name  string
		first uint64
		ids   []uint64
		valid bool
	}{
		{"id", 1, []uint64{2}, false},
		{"same ID on different lanes", 1, []uint64{1}, true},
		{"leading zero", 1, []uint64{0, 2}, false},
		{"duplicate", 4, []uint64{2, 0, 2}, false},
		{"reverse", 4, []uint64{2, 0, 1}, false},
		{"jump", 4, []uint64{2, 0, 4}, false},
		{"cleared", 4, []uint64{2, 0, 3}, true},
		{"limit", safeInt - 2, []uint64{safeInt - 2, safeInt - 1, safeInt}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := exportedTimeline()
			s.Trigger = nil
			c := &s.Sample.Channels[0]
			c.Lines = nil
			c.Received = nil
			for i, id := range tc.ids {
				l := stream.MakeLineAt(tc.first+uint64(i), []byte("HardFault\n"), false, "")
				l.Trigger = id
				c.Lines = append(c.Lines, l)
				c.Received = append(c.Received, time.Time{})
			}
			if tc.valid {
				assertTimelineRoundTrip(t, s)
			} else {
				rejectJointTimeline(t, &s, s.ID)
			}
		})
	}
}

func TestReadExpiredTriggerNumber(t *testing.T) {
	s := exportedTimeline()
	c := &s.Sample.Channels[1]
	s.Trigger.InTail = false
	c.Lines[0].ID = 5
	c.Lines[0].Trigger = 4
	assertTimelineRoundTrip(t, s)
	c.Lines[0].Trigger = 5
	rejectJointTimeline(t, &s, s.ID)
	s.Trigger.Line.Trigger = 2
	c.Lines[0].Trigger = 1
	rejectJointTimeline(t, &s, s.ID)
	s.Trigger.Line.Trigger = 3 // Not possible by row 2, even with an empty tail.
	c.Lines, c.Received, c.Omitted, s.Sample.Order = nil, nil, 0, nil
	rejectJointTimeline(t, &s, s.ID)
}

func TestReadTriggerPredecessorNumber(t *testing.T) {
	s := exportedTimeline()
	c := &s.Sample.Channels[1]
	p := stream.MakeLineAt(4, []byte(strings.Repeat("x", 4092)+"Hard"), true, s.Trigger.Line.Time)
	p.Trigger = 2
	s.Trigger.Previous = &p
	s.Trigger.Line = stream.MakeLineAt(5, []byte("Fault\n"), false, s.Trigger.Line.Time)
	s.Trigger.Line.Trigger = 3
	c.Lines[0] = s.Trigger.Line
	assertTimelineRoundTrip(t, s)
	p.Trigger = 1
	rejectJointTimeline(t, &s, s.ID)
	p.Trigger = 0
	s.Trigger.Line.Trigger = 4
	c.Lines[0] = s.Trigger.Line
	assertTimelineRoundTrip(t, s)
	s.Trigger.Line.Trigger = 5
	c.Lines[0] = s.Trigger.Line
	rejectJointTimeline(t, &s, s.ID)
}

func TestReadSparseTriggerNumber(t *testing.T) {
	s := exportedTimeline()
	c := &s.Sample.Channels[1]
	s.Trigger.InTail = false
	c.Lines[0].ID = 5
	c.Lines[0].Trigger = 0
	c.Lines = append(c.Lines, stream.MakeLineAt(6, []byte("HardFault\n"), false, s.Trigger.Line.Time))
	c.Received = append(c.Received, c.Received[0])
	s.Sample.OrderByReceiveTime()
	c.Lines[1].Trigger = 4
	assertTimelineRoundTrip(t, s)
	c.Lines[1].Trigger = 5
	rejectJointTimeline(t, &s, s.ID)
}
