package engine

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/Liccsu/wirepeek/internal/transport"
)

func feed(t *testing.T, e *Engine, b []byte) *Frame {
	t.Helper()
	e.input <- packet{data: b}
	if err := e.command(func(*worker) {}); err != nil {
		t.Fatal(err)
	}
	return e.Poll(0).Frame
}

func TestIncrementalFramesRecoverAfterPauseClearAndLag(t *testing.T) {
	e := New()
	defer e.Close()
	base := feed(t, e, []byte("first\nunfinished"))
	if len(base.Lines) != 1 || base.Partial != "unfinished" {
		t.Fatal(base)
	}
	feed(t, e, []byte(" line\nHardFault\n"))
	f := e.Update(base.Version, 1, base.Epoch, false).Frame
	if !f.Delta || len(f.Lines) != 2 || f.Lines[0].Text != "unfinished line" || f.Lines[1].Trigger != 1 {
		t.Fatal(f)
	}
	feed(t, e, []byte(strings.Repeat("stack\n", 30)))
	paused := e.Update(f.Version, 3, f.Epoch, true).Frame
	if paused.Lines != nil || !paused.Captures[0].Complete || paused.Stats.Lines != 33 || paused.LastID != 33 {
		t.Fatal(paused)
	}
	feed(t, e, []byte(strings.Repeat("warn\n", 600)))
	recover := e.Update(paused.Version, 3, paused.Epoch, false).Frame
	if recover.Delta || len(recover.Lines) != 400 || recover.FirstID != 234 {
		t.Fatal(recover.FirstID)
	}
	if err := e.Highlights([]string{"warn"}); err != nil {
		t.Fatal(err)
	}
	refresh := e.Update(recover.Version, 633, recover.Epoch, false).Frame
	if refresh.Delta || !refresh.Lines[0].Highlight || recover.Lines[0].Highlight {
		t.Fatal("highlight invalidation mutated a published frame")
	}
	feed(t, e, []byte("discard"))
	if err := e.Clear(); err != nil {
		t.Fatal(err)
	}
	after := feed(t, e, []byte("new\n"))
	if after.LastID != 634 || after.Partial != "" || len(after.Lines) != 1 || after.Lines[0].Text != "new" || len(after.Captures) != 1 {
		t.Fatal(after)
	}
}

func TestLineAndTriggerUseReadTime(t *testing.T) {
	e := New()
	defer e.Close()
	first := time.Date(2026, 1, 1, 12, 0, 1, 123456000, time.UTC)
	last := first.Add(time.Second)
	e.input <- packet{data: []byte("boot\nHard"), received: first}
	e.input <- packet{data: []byte("Fault\nstack\n"), received: last}
	if err := e.command(func(*worker) {}); err != nil {
		t.Fatal(err)
	}
	c, err := e.Capture(1)
	if err != nil || c.TriggeredAt != last.Format(time.RFC3339Nano) || len(c.Lines) != 3 ||
		c.Lines[0].Time != "12:00:01.123" || c.Lines[1].Time != "12:00:02.123" || c.Lines[2].Time != c.Lines[1].Time {
		t.Fatalf("receive clock lost: %+v %v", c, err)
	}
}

func TestSearchAnchorsWholeRingAndByteBoundaries(t *testing.T) {
	e := New()
	defer e.Close()
	var data bytes.Buffer
	for i := 1; i <= 1050; i++ {
		fmt.Fprintf(&data, "sensor=%04d\n", i)
	}
	feed(t, e, data.Bytes())
	query := func(q Query) Page {
		t.Helper()
		p, err := e.Search(q)
		if err != nil {
			t.Fatal(err)
		}
		return p
	}
	p := query(Query{Text: "SENSOR="})
	if p.Count != 1050 || p.Offset != 650 || p.Lines[0].ID != 651 {
		t.Fatal(p.Count, p.Offset)
	}
	feed(t, e, []byte("sensor=1051\n"))
	prev := query(Query{Text: "sensor=", Before: 651, Until: p.Until})
	next := query(Query{Text: "sensor=", After: prev.Lines[len(prev.Lines)-1].ID, Until: p.Until})
	if next.Count != 1050 || next.Lines[399].ID != 1050 || prev.Offset != 250 {
		t.Fatal("unstable paging")
	}
	if query(Query{Text: "SENSOR", Case: true}).Count != 0 {
		t.Fatal("case-sensitive search")
	}
	if query(Query{Regex: true, Text: "^sensor=000[1-9]$"}).Count != 9 {
		t.Fatal("regex count")
	}
	if _, err := e.Search(Query{Regex: true, Text: "["}); err == nil {
		t.Fatal("invalid regex accepted")
	}
	if query(Query{Hex: true, Text: "73 65 6E"}).Count != 1051 || query(Query{Hex: true, Text: "36 56 E7"}).Count != 0 {
		t.Fatal("nibble alignment")
	}
	feed(t, e, bytes.Repeat([]byte(strings.Repeat("x", 4095)+"\n"), 150))
	around := query(Query{Around: 1135})
	found := false
	size := 0
	for _, l := range around.Lines {
		size += len(l.Text) + len(l.Hex)
		found = found || l.ID == 1135
	}
	if !found || size > 256<<10 {
		t.Fatalf("lost anchor or exceeded page budget: %t %d", found, size)
	}
}

func TestSearchMarksStayAlignedWithVisibleTextAndRawBytes(t *testing.T) {
	e := New()
	defer e.Close()
	feed(t, e, []byte("📡温度 ADC adc\n"+strings.Repeat("x", 256)+"\n"))
	feed(t, e, []byte{0xfa, 0xba, 0xab, 0xab, '\n'})
	for _, tc := range []struct {
		q    Query
		want []span
	}{
		{Query{Text: "adc"}, []span{{5, 8}, {9, 12}}},
		{Query{Text: "温度 [A-Z]+", Case: true, Regex: true}, []span{{2, 8}}},
		{Query{Text: "ab", Hex: true}, []span{{2, 3}, {3, 4}}},
	} {
		p, err := e.Search(tc.q)
		if err != nil || len(p.Marks) != 1 || !slices.Equal(p.Marks[0], tc.want) {
			t.Fatalf("%v: marks=%v err=%v", tc.q, p.Marks, err)
		}
	}
	p, err := e.Search(Query{Text: "x"})
	if err != nil || len(p.Marks) != 1 || len(p.Marks[0]) != 16 {
		t.Fatal("unbounded marks", err)
	}
}

func TestOfflineLogCaptureBoundedAndNoFalseRX(t *testing.T) {
	e := New()
	defer e.Close()
	path := filepath.Join(t.TempDir(), "设备.raw")
	payload := []byte(strings.Repeat("line\n", 11000) + "HardFault PC=123\n" + strings.Repeat("after\n", 30) + "Watchdog\n尾部")
	if err := os.WriteFile(path, payload, 0600); err != nil {
		t.Fatal(err)
	}
	if err := e.Import(path); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "offline log", func() bool { return e.Poll(0).Status.State == "DISCONNECTED" })
	v := e.Poll(0)
	if v.Status.Error != "" || v.Status.FileRead != int64(len(payload)) || v.Frame.Stats.RX != 0 || v.Frame.Stats.Lines != 10000 || v.Frame.Stats.DroppedBytes != 0 {
		t.Fatal(v.Status, v.Frame.Stats)
	}
	c, err := e.Capture(1)
	if err != nil || !c.Complete || len(c.Lines) != 131 || c.Metadata["endpoint"] != "设备.raw" || c.Lines[0].Time != "" {
		t.Fatal(c.Metadata, err)
	}
	if c.TriggeredAt != "" || len(v.Frame.Captures) != 2 || v.Frame.Captures[0].At != "" || v.Frame.Captures[1].At != "" {
		t.Fatal("unexpected file trigger time", c.TriggeredAt, v.Frame.Captures)
	}
	imported := c.Metadata["imported_at"]
	if _, err := time.Parse(time.RFC3339Nano, imported); err != nil {
		t.Fatal(err)
	}
	c, err = e.Capture(2)
	if err != nil || c.TriggeredAt != "" || c.Metadata["imported_at"] != imported || c.Complete || c.Reason != "文件结束" || c.Lines[len(c.Lines)-1].Text != "尾部" {
		t.Fatal(c.Reason, err)
	}
}

func TestCancelRetryWhileDisconnected(t *testing.T) {
	e := NewWithOpen(func(context.Context, transport.Config, func(transport.Status)) (transport.Link, error) {
		return nil, syscall.ECONNREFUSED
	})
	defer e.Close()
	c := config("127.0.0.1:1")
	c.Reconnect = true
	c.ReconnectMS = 60000
	if err := e.Connect(c); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "scheduled retry", func() bool { return e.Poll(0).Status.RetryAt > 0 })
	v := e.Poll(0)
	if v.Status.State != "DISCONNECTED" || !strings.Contains(v.Status.Error, "ECONNREFUSED") {
		t.Fatal(v.Status)
	}
	start := time.Now()
	e.Disconnect()
	if time.Since(start) > time.Second || e.Poll(0).Status.RetryAt != 0 {
		t.Fatal("retry not cancelled")
	}
}

func TestRTTHaltPreservesWindowAndResetSeparatesBoots(t *testing.T) {
	reader, writer := net.Pipe()
	defer writer.Close()
	ready := make(chan func(transport.Status), 1)
	e := NewWithOpen(func(_ context.Context, _ transport.Config, report func(transport.Status)) (transport.Link, error) {
		ready <- report
		return reader, nil
	})
	defer e.Close()
	c := config("127.0.0.1:19021")
	c.Kind, c.RTT.Backend = "rtt", transport.RTTBackendSocket
	if err := e.Connect(c); err != nil {
		t.Fatal(err)
	}
	report := <-ready
	write(t, writer, []byte("boot1\nHardFault\npartial"))
	waitFor(t, "active RTT window", func() bool { return e.Poll(0).Frame.Partial == "partial" })
	report(transport.Status{Target: "Target halted"})
	if state := e.Poll(0).Status; state.Target != "Target halted" || state.State != "CONNECTED" {
		t.Fatal(state)
	}
	if c, err := e.Capture(1); err != nil || c.Reason != "" || c.After != 0 {
		t.Fatal(c, err)
	}
	report(transport.Status{Target: "Target reset", TargetReset: true})
	waitFor(t, "truncate before new output", func() bool {
		c, err := e.Capture(1)
		return err == nil && c.Reason == "Target reset" && c.After == 1 && c.Lines[2].Text == "partial"
	})
	write(t, writer, []byte("boot2\nWatchdog\n"))
	waitFor(t, "new boot trigger", func() bool { return len(e.Poll(0).Frame.Captures) == 2 })
	next, err := e.Capture(2)
	if err != nil || next.Before != 1 || next.Lines[0].Text != "boot2" || !strings.Contains(next.Lines[0].Session, "目标复位") {
		t.Fatal(next, err)
	}
}

func TestPeerAddressAndImportGuard(t *testing.T) {
	l := listen(t)
	e := New()
	defer e.Close()
	if err := e.Connect(config(l.Addr().String())); err != nil {
		t.Fatal(err)
	}
	c, err := l.Accept()
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	waitFor(t, "peer metadata", func() bool { return e.Poll(0).Status.Peer == l.Addr().String() })
	path := filepath.Join(t.TempDir(), "fixture.log")
	if err := os.WriteFile(path, []byte("offline\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := e.Import(path); err == nil {
		t.Fatal("import interrupted live connection")
	}
	if err := e.ImportExample([]byte("example\n")); err == nil {
		t.Fatal("embedded example interrupted live connection")
	}
	if _, err := io.WriteString(c, "live\n"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "live after import refusal", func() bool { return e.Poll(0).Frame.Stats.Lines == 1 })
	if err := c.(*net.TCPConn).CloseWrite(); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "half close", func() bool { return e.Poll(0).Status.State == "DISCONNECTED" })
	if err := e.ImportExample([]byte("example\n")); err == nil || !strings.Contains(err.Error(), "保留当前缓冲区") {
		t.Fatalf("expected example refusal after disconnect, got %v", err)
	}
	if frame := e.Poll(0).Frame; len(frame.Lines) != 1 || frame.Lines[0].Text != "live" {
		t.Fatal("example replaced the received data")
	}
}

func TestExamplePreservesUnpublishedPartialBytes(t *testing.T) {
	e := New()
	defer e.Close()
	e.input <- packet{data: []byte{0xe4, 0xb8}}
	if err := e.ImportExample([]byte("example\n")); err == nil {
		t.Fatal("example replaced a partial UTF-8 sequence")
	}
	if err := e.Clear(); err != nil {
		t.Fatal(err)
	}
	if err := e.ImportExample([]byte("example\n")); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "example after clear", func() bool {
		frame := e.Poll(0).Frame
		return len(frame.Lines) == 1 && frame.Lines[0].Text == "example"
	})
}

func TestTCPResetClosesActiveWindow(t *testing.T) {
	l := listen(t)
	if err := l.(*net.TCPListener).SetDeadline(time.Now().Add(5 * time.Second)); err != nil {
		t.Fatal(err)
	}
	e := New()
	defer e.Close()
	if err := e.Connect(config(l.Addr().String())); err != nil {
		t.Fatal(err)
	}
	peer, err := l.Accept()
	if err != nil {
		t.Fatal(err)
	}
	defer peer.Close()
	write(t, peer, []byte("HardFault\nframe\n"))
	waitFor(t, "fault before RST", func() bool {
		c, err := e.Capture(1)
		return err == nil && c.After == 1
	})
	if err := peer.(*net.TCPConn).SetLinger(0); err != nil {
		t.Fatal(err)
	}
	if err := peer.Close(); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "TCP reset", func() bool {
		c, err := e.Capture(1)
		return err == nil && c.Reason != "" && e.Poll(0).Status.State == "DISCONNECTED"
	})
	status := e.Poll(0).Status
	c, err := e.Capture(1)
	if err != nil || c.Complete || c.Reason != status.Error || !strings.Contains(status.Error, "ECONNRESET") {
		t.Fatalf("RST lost: %+v reason=%q err=%v", status, c.Reason, err)
	}
}

func TestLiveRetryToggleAndSessionBoundary(t *testing.T) {
	l := listen(t)
	if err := l.(*net.TCPListener).SetDeadline(time.Now().Add(5 * time.Second)); err != nil {
		t.Fatal(err)
	}
	e := New()
	defer e.Close()
	if err := e.SetReconnect(true); err == nil {
		t.Fatal("accepted retry change on stale session")
	}
	if err := e.Connect(config(l.Addr().String())); err != nil {
		t.Fatal(err)
	}
	for i := range 2 {
		client, err := l.Accept()
		if err != nil {
			t.Fatal(err)
		}
		waitFor(t, "live connection", func() bool { return e.Poll(0).Status.State == "CONNECTED" })
		if err := e.SetReconnect(i == 0); err != nil {
			t.Fatal(err)
		}
		write(t, client, []byte("HardFault\n"))
		waitFor(t, "separate trigger", func() bool { return len(e.Poll(0).Frame.Captures) == i+1 })
		if err := client.Close(); err != nil {
			t.Fatal(err)
		}
	}
	waitFor(t, "retry off", func() bool {
		s := e.Poll(0).Status
		return s.State == "DISCONNECTED" && s.RetryAt == 0 && strings.Contains(s.Error, "EOF")
	})
	c, err := e.Capture(2)
	if err != nil || c.Before != 0 || !strings.Contains(c.Lines[0].Session, l.Addr().String()) {
		t.Fatalf("cross-session capture: %+v %v", c, err)
	}
}

func TestAdjacentReadIntervals(t *testing.T) {
	e := New()
	defer e.Close()
	first := time.Date(2026, 12, 18, 23, 59, 59, 990000000, time.UTC)
	later := first.Add(25 * time.Millisecond)
	e.input <- packet{boundary: "start", meta: map[string]string{"transport": "rtt"}}
	e.input <- packet{data: []byte("start\nHard"), received: first}
	e.input <- packet{data: []byte("Fault\nstack\n"), received: later}
	e.input <- packet{data: []byte("after gap\n"), received: later, gap: 9}
	e.input <- packet{data: []byte("after reset\n"), received: later, reset: 1}
	e.input <- packet{boundary: "new", meta: map[string]string{"transport": "serial"}}
	e.input <- packet{data: []byte("next\n"), received: later}
	e.input <- packet{data: []byte("backwards\n"), received: first}
	lines := feed(t, e, []byte("file\nfile\n")).Lines
	if len(lines) != 9 {
		t.Fatal(lines)
	}
	// A split line takes the host time of the read that finished it. Lines
	// from that same read share the timestamp. Untimed input stays untimed.
	if lines[0].Time != "23:59:59.990" || lines[1].Time != "00:00:00.015" ||
		lines[2].Time != lines[1].Time || lines[7].Time != "" || lines[8].Time != "" {
		t.Fatalf("unexpected host timestamps: %+v", lines)
	}
	for i, l := range lines {
		if l.HasDelta != (i == 1 || i == 2) || (i == 1 && l.DeltaMS != 25) || (i == 2 && l.DeltaMS != 0) {
			t.Fatal(i, l)
		}
	}
	c, err := e.Capture(1)
	if err != nil || len(c.Lines) < 2 || !c.Lines[1].HasDelta || c.Lines[1].DeltaMS != 25 {
		t.Fatal(c, err)
	}
	page, err := e.Search(Query{Text: "HardFault"})
	if err != nil || len(page.Lines) != 1 || page.Lines[0].DeltaMS != 25 {
		t.Fatal(page, err)
	}
	e.input <- packet{data: []byte("before clear\n"), received: first}
	if err := e.Clear(); err != nil {
		t.Fatal(err)
	}
	e.input <- packet{data: []byte("after clear\n"), received: later}
	if got := feed(t, e, nil).Lines; len(got) != 1 || got[0].HasDelta {
		t.Fatal(got)
	}
}

func TestReadIntervalLimit(t *testing.T) {
	const maxMS = 1<<32 - 1
	w := worker{received: time.Unix(1, 0)}
	w.line(nil, false)
	w.received = w.received.Add(maxMS * time.Millisecond)
	if l := w.line(nil, false); !l.HasDelta || l.DeltaMS != maxMS {
		t.Fatal(l)
	}
	w.received = w.received.Add((maxMS + 1) * time.Millisecond)
	if l := w.line(nil, false); l.HasDelta {
		t.Fatal("wrapped interval", l)
	}
}
