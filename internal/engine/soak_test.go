//go:build soak

package engine

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Liccsu/wirepeek/internal/transport"
)

// A minute at the payload rate of 921600 baud 8N1. TCP supplies the byte
// stream, so this checks the engine and recorder independently of UART drivers.
func TestSustainedCapture(t *testing.T) {
	// Run both independent minute-long streams under the existing CI timeout,
	// even on a runner with -parallel=1. Join both Run calls before returning.
	var runs sync.WaitGroup
	runs.Go(func() { t.Run("timed", TestSustainedTimedCapture) })
	t.Run("rows", func(t *testing.T) { sustainedCapture(t, false) })
	runs.Wait()
}

func TestSustainedTimedCapture(t *testing.T) { sustainedCapture(t, true) }

func sustainedCapture(t *testing.T, timed bool) {
	const batches = soakBatches
	const batchSize = soakBytes
	const stride = soakStride
	const rows = batchSize / stride
	const triggerBatch = soakTrigger
	open := transport.Open
	var timing *soakTiming
	if timed {
		timing = new(soakTiming)
		open = timing.open
		defer timing.report(t)
	}
	e := NewWithOpen(open)
	defer e.Close()
	l := listen(t)
	path := filepath.Join(t.TempDir(), "trace.raw")
	if err := e.StartRecording(path); err != nil {
		t.Fatal(err)
	}
	cfg := config(l.Addr().String())
	cfg.TimedCapture = timed
	if err := e.Connect(cfg); err != nil {
		t.Fatal(err)
	}
	if err := l.(*net.TCPListener).SetDeadline(time.Now().Add(5 * time.Second)); err != nil {
		t.Fatal(err)
	}
	conn, err := l.Accept()
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	waitFor(t, "connected", func() bool { return e.Poll(0).Status.State == "CONNECTED" })
	mark, err := e.Mark()
	if err != nil {
		t.Fatal(err)
	}
	var monitor *soakMonitor
	if timed {
		monitor = newSoakMonitor(t, e)
	}
	ctx, cancel := context.WithCancel(t.Context())
	var waiter sync.WaitGroup
	defer func() {
		cancel()
		waiter.Wait()
	}()
	match := make(chan error, 1)
	waiter.Go(func() {
		hit, err := e.WaitForLog(ctx, Query{Text: `^HardFault PC=0x08001234`, Regex: true}, &mark, true)
		if err == nil && hit.Line.ID != triggerBatch*rows+1 {
			err = fmt.Errorf("waiter matched %d", hit.Line.ID)
		}
		match <- err
	})
	if err := conn.SetWriteDeadline(time.Now().Add(80 * time.Second)); err != nil {
		t.Fatal(err)
	}
	expected := sha256.New()
	start := time.Now()
	plan := func(i int) time.Time { return start.Add(time.Duration(i+1) * 100 * time.Millisecond) }
	if timed {
		for i := range timing.plan {
			timing.plan[i] = plan(i)
		}
	}
	var cursor, version, epoch uint64
	var batch bytes.Buffer
	batch.Grow(batchSize)
	makeBatch := func(i int) []byte {
		batch.Reset()
		for j := 0; j < rows; j++ {
			if i == triggerBatch && j == 0 {
				fmt.Fprintf(&batch, "%-31s\n", "HardFault PC=0x08001234")
			} else {
				fmt.Fprintf(&batch, "[info] sample=%06d  V=3.30   \n", i*rows+j)
			}
		}
		if batch.Len() != batchSize {
			t.Fatalf("batch size %d", batch.Len())
		}
		return batch.Bytes()
	}
	for i := 0; i < batches; i++ {
		data := makeBatch(i)
		time.Sleep(time.Until(plan(i)))
		send := func() {
			if timed {
				timing.begin[i] = time.Now()
			}
			write(t, conn, data)
			if timed {
				timing.done[i] = time.Now()
			}
		}
		if monitor != nil && i > triggerBatch && i%5 == 0 {
			monitor.sample(t, triggerBatch*rows+1, send)
		} else {
			send()
		}
		write(t, expected, data)
		// No UI frame consumer for twenty seconds, including the trigger.
		if i >= 200 && i < 400 {
			continue
		}
		v := e.Update(version, cursor, epoch, false)
		if v.Status.Error != "" || v.Recording.Error != "" {
			t.Fatal(v.Status, v.Recording)
		}
		if f := v.Frame; f != nil {
			if f.Stats.DroppedBytes != 0 || f.Stats.Memory > 16<<20 || len(f.Lines) > 400 {
				t.Fatal(f.Stats)
			}
			epoch, version = f.Epoch, f.Version
			if len(f.Lines) > 0 {
				cursor = f.Lines[len(f.Lines)-1].ID
			}
		}
	}
	if monitor != nil {
		if monitor.retained == 0 || monitor.expired == 0 || monitor.retained+monitor.expired != 59 {
			t.Fatal("missing sampling phase", monitor.retained, monitor.expired)
		}
		t.Logf("concurrent freezes: retained=%d evicted=%d", monitor.retained, monitor.expired)
	}
	if err := conn.(*net.TCPConn).CloseWrite(); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "final frame", func() bool {
		v := e.Poll(0)
		return v.Status.State == "DISCONNECTED" && strings.Contains(v.Status.Error, "EOF") &&
			len(v.Frame.Lines) > 0 && v.Frame.Lines[len(v.Frame.Lines)-1].ID == batches*rows
	})
	e.StopRecording()
	select {
	case err := <-match:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(4 * time.Second):
		t.Fatal("log waiter did not finish after EOF")
	}
	v := e.Poll(0)
	s := v.Frame.Stats
	if s.RX != batches*batchSize || s.DroppedBytes != 0 || s.Lines != 10000 || s.Evicted != batches*rows-10000 ||
		v.Recording.Bytes != s.RX || v.Recording.Dropped != 0 || v.Recording.Error != "" {
		t.Fatal(s, v.Recording)
	}
	c, err := e.Capture(1)
	if err != nil || !c.Complete || c.TriggerID != triggerBatch*rows+1 || c.Timed != timed {
		t.Fatal(c.TriggerID, c.Before, c.After, c.Reason, err)
	}
	if timed {
		if c.BeforeReason != "" || c.Before < rows || c.After < rows-1 || len(c.Lines) != c.Before+1+c.After || c.Lines[c.Before].ID != c.TriggerID {
			t.Fatal(c.Before, c.After, c.BeforeReason)
		}
		t.Logf("timed before=%d after=%d", c.Before, c.After)
	} else if c.Before != 100 || c.After != 30 {
		t.Fatal(c.TriggerID, c.Before, c.After, err)
	}
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	actual := sha256.New()
	reader := io.TeeReader(f, actual)
	var got [batchSize]byte
	for i := range batches {
		if _, err := io.ReadFull(reader, got[:]); err != nil || !bytes.Equal(got[:], makeBatch(i)) {
			t.Errorf("RAW differs at batch %d: %v", i, err)
			break
		}
	}
	if n, err := reader.Read(got[:1]); n != 0 || err != io.EOF {
		t.Error("unexpected RAW suffix", n, err)
	}
	if err = f.Close(); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(actual.Sum(nil), expected.Sum(nil)) {
		t.Fatal("recorder mismatch")
	}
	t.Logf("elapsed=%s rx=%d dropped=%d evicted=%d ring=%d trigger=%d sha256=%x", time.Since(start), s.RX, s.DroppedBytes, s.Evicted, s.Memory, c.TriggerID, actual.Sum(nil))
}

// The peer brackets the primary trigger. Flood its tail after observing
// the trigger so that manual and triggered samples must be different.
type soakMonitor struct {
	group             ExtraChannels
	primary, peer     *Engine
	conn              net.Conn
	id                uint64
	retained, expired int
	first             *TimelineTrigger
}

func newSoakMonitor(t *testing.T, primary *Engine) *soakMonitor {
	t.Helper()
	m := &soakMonitor{primary: primary}
	l := listen(t)
	t.Cleanup(m.group.Close)
	id, err := m.group.Open(config(l.Addr().String()))
	if err != nil {
		t.Fatal(err)
	}
	m.id = id
	m.peer, err = m.group.lookup(id)
	if err != nil {
		t.Fatal(err)
	}
	if err := l.(*net.TCPListener).SetDeadline(time.Now().Add(5 * time.Second)); err != nil {
		t.Fatal(err)
	}
	m.conn, err = l.Accept()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { m.conn.Close() })
	m.send(t, "before\n", 1)
	return m
}

func (m *soakMonitor) send(t *testing.T, data string, last uint64) {
	t.Helper()
	if err := m.conn.SetWriteDeadline(time.Now().Add(5 * time.Second)); err != nil {
		t.Fatal(err)
	}
	write(t, m.conn, []byte(data))
	waitFor(t, "peer marker", func() bool {
		mark, err := m.peer.Mark()
		return err == nil && mark.Line == last
	})
}

func (m *soakMonitor) sample(t *testing.T, trigger uint64, send func()) {
	t.Helper()
	if m.first == nil {
		waitFor(t, "trigger beyond manual tail", func() bool {
			mark, err := m.primary.Mark()
			return err == nil && mark.Line >= trigger+400
		})
		m.send(t, "after\n"+strings.Repeat("z\n", 720), 722)
	}
	var manual, joint Timeline
	var event *TimelineTrigger
	var manualErr, jointErr error
	var reads sync.WaitGroup
	reads.Go(func() { manual, manualErr = m.group.Timeline(m.primary, m.id) })
	reads.Go(func() { joint, event, jointErr = m.group.TriggeredTimeline(m.primary, 0, 1, m.id) })
	defer reads.Wait() // Also join if the loopback write fails.
	send()
	reads.Wait()
	if manualErr != nil || jointErr != nil || event == nil || len(manual.Channels) != 2 || len(joint.Channels) != 2 {
		t.Fatal("timeline read", manualErr, jointErr)
	}
	for _, sample := range []Timeline{manual, joint} {
		if len(sample.Order) != 800 {
			t.Fatal("missing ordered rows", len(sample.Order))
		}
		for _, lane := range sample.Channels {
			if len(lane.Lines) != 400 || lane.DroppedBytes != 0 || lane.PendingGap != 0 {
				t.Fatal("unexpected timeline loss", len(lane.Lines), lane.DroppedBytes, lane.PendingGap)
			}
			for i, l := range lane.Lines {
				if l.ID != lane.Evicted+uint64(lane.Omitted+i+1) || l.Gap != 0 {
					t.Fatal("non-contiguous timeline", l.ID)
				}
			}
		}
	}
	tail, recent := manual.Channels[0], manual.Channels[1]
	source, peer := joint.Channels[0], joint.Channels[1]
	if tail.Window != nil || tail.Omitted != logCapacity-400 || tail.Lines[0].ID <= trigger ||
		recent.Window != nil || recent.Lines[0].ID != 323 || peer.Window == nil || peer.Window.After != 322 ||
		peer.Window.Relation != "between" && peer.Window.Relation != "equal" ||
		peer.Lines[0].Hex != "6265666f72650a" || peer.Lines[1].Hex != "61667465720a" {
		t.Fatal("wrong manual tail or peer context")
	}
	want := hex.EncodeToString([]byte(fmt.Sprintf("%-31s\n", "HardFault PC=0x08001234")))
	if event.Channel != 0 || event.Line.ID != trigger || event.Line.Trigger != 1 || event.Line.Hex != want ||
		event.At == "" || source.Window == nil || source.Window.Uncertain ||
		source.Omitted+len(source.Lines)+source.Window.After != logCapacity {
		t.Fatal("wrong trigger or window", event, source.Window)
	}
	if m.first == nil {
		m.first = event
	}
	if event.Line != m.first.Line || event.At != m.first.At || event.InTail != (source.Evicted < trigger) {
		t.Fatal("trigger changed or crossed the wrong boundary")
	}
	if event.InTail {
		index := trigger - source.Lines[0].ID
		if index >= uint64(len(source.Lines)) || source.Lines[index] != event.Line ||
			source.Received[index].Format(time.RFC3339Nano) != event.At || source.Window.Relation != "equal" {
			t.Fatal("retained trigger missing")
		}
		m.retained++
	} else {
		if source.Omitted != 0 || source.Lines[0].ID <= trigger ||
			source.Window.Relation != "later" && source.Window.Relation != "equal" {
			t.Fatal("expired trigger displaced the oldest retained row")
		}
		m.expired++
	}
}

// Observe the real TCP Read just before the engine timestamps its result.
type soakLink struct {
	net.Conn
	timing *soakTiming
}

func (s *soakTiming) open(ctx context.Context, c transport.Config, status func(transport.Status)) (transport.Link, error) {
	link, err := transport.Open(ctx, c, status)
	if err != nil {
		return nil, err
	}
	conn, ok := link.(net.Conn)
	if !ok {
		link.Close()
		return nil, fmt.Errorf("expected TCP connection, got %T", link)
	}
	return &soakLink{conn, s}, nil
}

func (l *soakLink) Read(p []byte) (int, error) {
	n, err := l.Conn.Read(p)
	if n > 0 {
		l.timing.observe(n, time.Now())
	}
	return n, err
}

func (s *soakTiming) report(t *testing.T) {
	if !t.Failed() {
		if s.bytes != soakBatches*soakBytes || s.trigger.IsZero() || s.overflow.IsZero() {
			t.Errorf("incomplete read timing: bytes=%d", s.bytes)
		}
		for i := range s.plan {
			if s.plan[i].IsZero() || s.begin[i].IsZero() || s.done[i].IsZero() || s.read[i].IsZero() {
				t.Errorf("incomplete timing for batch %d", i)
				break
			}
		}
	}
	delta := func(a, b time.Time) string {
		if a.IsZero() || b.IsZero() {
			return "missing"
		}
		return a.Sub(b).String()
	}
	t.Logf("trigger LF: write-start minus plan=%s read minus write-end=%s read span to post-row 4097=%s",
		delta(s.begin[soakTrigger], s.plan[soakTrigger]), delta(s.trigger, s.done[soakTrigger]), delta(s.overflow, s.trigger))
	if !t.Failed() {
		return
	}
	// The read can be observed before the sender resumes after Write.
	origin := s.plan[soakTrigger]
	for i := soakTrigger - 20; i <= soakTrigger+15; i++ {
		t.Logf("batch=%d relative to trigger plan: plan=%s write-start=%s write-end=%s batch-end-read=%s",
			i, delta(s.plan[i], origin), delta(s.begin[i], origin), delta(s.done[i], origin), delta(s.read[i], origin))
	}
}
