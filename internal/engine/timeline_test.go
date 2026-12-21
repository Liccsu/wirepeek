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

func TestTriggerWindowBounds(t *testing.T) {
	source, peer := New(), New()
	defer source.Close()
	defer peer.Close()
	at := time.Date(2026, 12, 21, 1, 2, 3, 123, time.UTC)
	// Tie hundreds of lines at one timestamp. The trigger ID, not the
	// first timestamp match, must remain in the source window.
	source.input <- packet{data: []byte(strings.Repeat("x\n", 500) + "HardFault\n" + strings.Repeat("y\n", 500)), received: at}
	peer.input <- packet{data: bytes.Repeat([]byte("p\n"), 600), received: at.Add(-time.Nanosecond)}
	peer.input <- packet{data: bytes.Repeat([]byte("q\n"), 600), received: at.Add(time.Nanosecond), gap: 8}
	point := &timelinePoint{lane: 1, id: 501, at: at}
	read := func() TimelineChannel {
		t.Helper()
		sample, err := readTimeline(point, peer, source)
		if err != nil {
			t.Fatal(err)
		}
		c := sample.Channels[1]
		if c.Omitted != 300 || c.Window.After != 301 || c.Window.Relation != "equal" ||
			len(c.Lines) != 400 || c.Lines[200].ID != 501 || c.Lines[200].Trigger != 1 {
			t.Fatal("source pivot", c.Omitted, c.Window)
		}
		return sample.Channels[0]
	}
	p := read()
	if p.Omitted != 399 || p.Window.After != 401 || p.Window.Relation != "boundary" ||
		p.Lines[201].Gap != 8 || p.Lines[200].Hex != "700a" || p.Lines[201].Hex != "710a" {
		t.Fatal("gap and equidistant tie", p.Omitted, p.Window)
	}
	if err := peer.Clear(); err != nil {
		t.Fatal(err)
	}
	if p = read(); p.Window.Relation != "empty" || len(p.Lines) != 0 {
		t.Fatal("empty", p.Window)
	}
	large := bytes.Repeat([]byte(strings.Repeat("x", 4095)+"\n"), 50)
	peer.input <- packet{data: large, received: at.Add(-time.Nanosecond)}
	if p = read(); p.Window.Relation != "earlier" || p.Window.After != 0 || len(p.Lines) != 21 {
		t.Fatal("earlier", p.Window)
	}
	peer.input <- packet{data: large, received: at.Add(time.Nanosecond)}
	if p = read(); p.Window.Relation != "between" || p.Omitted != 39 || p.Window.After != 40 ||
		len(p.Lines) != 21 || p.Lines[10].ID != 1250 || p.Lines[11].ID != 1251 {
		t.Fatal("byte cap", p.Omitted, len(p.Lines), p.Window)
	}
	peer.input <- packet{data: bytes.Repeat([]byte("z\n"), logCapacity), received: at.Add(time.Second)}
	if p = read(); p.Window.Relation != "later" || p.Omitted != 0 || p.Evicted != 100 || p.Window.After != 9600 {
		t.Fatal("wrapped ring", p.Omitted, p.Evicted, p.Window)
	}
}

func TestTriggerWindowFallback(t *testing.T) {
	at := time.Date(2026, 12, 21, 1, 2, 3, 123, time.UTC)
	for _, mode := range []string{"unknown", "rollback", "expired rollback"} {
		t.Run(mode, func(t *testing.T) {
			source, peer := New(), New()
			defer source.Close()
			defer peer.Close()
			source.input <- packet{data: []byte("HardFault\n"), received: at}
			peer.input <- packet{data: bytes.Repeat([]byte("p\n"), 500), received: at}
			switch mode {
			case "unknown":
				peer.input <- packet{data: []byte("untimed\n")}
			case "rollback":
				peer.input <- packet{data: bytes.Repeat([]byte("q\n"), 500), received: at.Add(-time.Nanosecond)}
			case "expired rollback":
				source.input <- packet{data: bytes.Repeat([]byte("s\n"), logCapacity), received: at.Add(-time.Nanosecond)}
			}
			sample, err := readTimeline(&timelinePoint{lane: 1, id: 1, at: at}, peer, source)
			if err != nil {
				t.Fatal(err)
			}
			c := sample.Channels[0]
			if !c.Window.Uncertain || c.Window.Relation != "unknown" || c.Window.After != 0 || len(c.Lines) != 400 {
				t.Fatal(c.Window)
			}
			if mode == "expired rollback" {
				if !sample.Channels[1].Window.Uncertain || len(sample.Order) != 0 {
					t.Fatal("ordered despite an expired source clock inversion")
				}
			} else if len(sample.Order) != 1 || sample.Order[0].Channel != 1 {
				t.Fatal("uncertain peer contaminated source ordering")
			}
		})
	}
}
