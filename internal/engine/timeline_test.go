package engine

import (
	"bytes"
	"io"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestJointTimeline(t *testing.T) {
	a, b, c := New(), New(), New()
	defer a.Close()
	defer b.Close()
	defer c.Close()
	start := time.Date(2026, 12, 19, 23, 59, 59, 999999998, time.UTC)
	a.input <- packet{boundary: "new connection", meta: map[string]string{"transport": "serial"}}
	a.input <- packet{data: []byte("HardFault\nA2\n"), received: start}
	b.input <- packet{boundary: "new connection", meta: map[string]string{"transport": "rtt"}}
	b.input <- packet{data: []byte("B1\n"), received: start}
	b.input <- packet{data: []byte("B2\n"), received: start.Add(time.Nanosecond), reset: 1}
	a.input <- packet{data: []byte("A3\n"), received: start.Add(2 * time.Nanosecond), gap: 8}
	c.input <- packet{data: []byte("DEVICE_TIME=2026-01-01T00:00:00Z\n")}
	j, err := ReadTimeline(a, b, c)
	want := []TimelineRef{{0, 0}, {0, 1}, {1, 0}, {1, 1}, {0, 2}}
	if err != nil || !slices.Equal(j.Order, want) || len(j.Channels) != 3 {
		t.Fatal(j.Order, err)
	}
	x, y, z := j.Channels[0], j.Channels[1], j.Channels[2]
	if x.Lines[0].ID != 1 || y.Lines[0].ID != 1 || x.Lines[0].Trigger != 1 || x.Lines[0].Hex != "486172644661756c740a" || x.Lines[2].Gap != 8 || y.Lines[1].Session == "" || y.Lines[1].HasDelta {
		t.Fatal(x, y)
	}
	if !x.Received[2].Equal(start.Add(2*time.Nanosecond)) || y.Received[0].Equal(y.Received[1]) || !z.Received[0].IsZero() || z.Lines[0].Text == "" {
		t.Fatal(x, y, z)
	}
	x.Lines[0].Text = "edit"
	if c, err := a.Capture(1); err != nil || c.Lines[0].Text != "HardFault" {
		t.Fatal(c, err)
	}
	b.input <- packet{data: []byte("backwards\n"), received: start.Add(-time.Second)}
	j, err = ReadTimeline(a, b)
	if err != nil || !j.Channels[1].ClockRegression || len(j.Channels[1].Lines) != 3 || len(j.Order) != 3 || j.Order[2].Channel != 0 {
		t.Fatal(j, err)
	}
}

func TestTimelineBoundsAndStaleSlots(t *testing.T) {
	a, b := New(), New()
	defer a.Close()
	defer b.Close()
	a.input <- packet{data: []byte("host\n"), received: time.Now()}
	if err := a.Clear(); err != nil {
		t.Fatal(err)
	}
	a.input <- packet{data: bytes.Repeat([]byte("x\n"), logCapacity+5)}
	b.input <- packet{data: bytes.Repeat([]byte(strings.Repeat("x", 4095)+"\n"), 200), received: time.Now()}
	j, err := ReadTimeline(a, b)
	if err != nil {
		t.Fatal(err)
	}
	x, y := j.Channels[0], j.Channels[1]
	if len(x.Lines) != 400 || x.Omitted != 9600 || x.Evicted != 5 || x.Lines[0].ID != 9607 || len(y.Lines) != 21 || y.Omitted != 179 || len(j.Order) != 21 || !x.Received[394].IsZero() {
		t.Fatal(len(x.Lines), x.Omitted, len(y.Lines), y.Omitted, len(j.Order))
	}
	b.Close()
	for _, args := range [][]*Engine{nil, {nil, a}, {a, a}, {a, b}, {a, a, a, a, a}} {
		if snapshot, err := ReadTimeline(args...); err == nil || len(snapshot.Channels) != 0 {
			t.Fatal("invalid or partial timeline")
		}
	}
}

func TestTimelineLoopback(t *testing.T) {
	var inputs []*Engine
	for _, word := range []string{"one", "two"} {
		l := listen(t)
		e := New()
		defer e.Close()
		inputs = append(inputs, e)
		if err := e.Connect(config(l.Addr().String())); err != nil {
			t.Fatal(err)
		}
		c, err := l.Accept()
		if err != nil {
			t.Fatal(err)
		}
		defer c.Close()
		if _, err := io.WriteString(c, word+"\n"); err != nil {
			t.Fatal(err)
		}
		waitFor(t, "channel "+word, func() bool { return e.Poll(0).Frame.Stats.Lines == 1 })
	}
	j, err := ReadTimeline(inputs...)
	if err != nil || len(j.Order) != 2 || j.Channels[0].Lines[0].Text != "one" || j.Channels[1].Lines[0].Text != "two" || j.Order[0].Channel != 0 {
		t.Fatal(j, err)
	}
}

func TestTimelineClockAndLoss(t *testing.T) {
	e := New()
	defer e.Close()
	now := time.Now()
	e.input <- packet{data: []byte("first\n"), received: now}
	e.input <- packet{data: []byte("back\n"), received: now.Add(-time.Second)}
	e.input <- packet{data: []byte("later\nagain\n"), received: now.Add(time.Second)}
	e.dropped.Store(10) // Includes loss not yet delivered by the producer.
	e.input <- packet{gap: 4}
	j, err := ReadTimeline(e)
	if err != nil || len(j.Order) != 0 || j.Channels[0].PendingGap != 4 || j.Channels[0].DroppedBytes != 10 {
		t.Fatal(j, err)
	}
	for _, stamp := range j.Channels[0].Received {
		if stamp != stamp.Round(0) {
			t.Fatal("mixed clock domains")
		}
	}
}
