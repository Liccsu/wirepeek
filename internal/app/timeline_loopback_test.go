package app

import (
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Liccsu/wirepeek/internal/engine"
	"github.com/Liccsu/wirepeek/internal/timeline"
	"github.com/Liccsu/wirepeek/internal/transport"
)

// Exercise the desktop path through real local sockets. Only the native
// picker is replaced. The file must reflect the freeze, not later events.
func roundTripJointFile(t *testing.T, app *Terminal, frozen timeline.DesktopTimeline) *timeline.DesktopTimeline {
	t.Helper()
	path := filepath.Join(t.TempDir(), "joint.json")
	pick := func() (string, error) { return path, nil }
	want, err := json.Marshal(frozen)
	if err != nil {
		t.Fatal(err)
	}
	if saved, err := app.saveTimeline(t.Context(), frozen.ID, pick); err != nil || saved != path {
		t.Fatal(saved, err)
	}
	data, err := os.ReadFile(path)
	if err != nil || !bytes.Equal(data, want) {
		t.Fatal("export changed frozen evidence", err)
	}
	got, err := app.openTimeline(t.Context(), pick)
	if err != nil || got == nil || got.ID != 0 {
		t.Fatal("not a read-only timeline", err)
	}
	frozen.ID = 0
	want, err = json.Marshal(frozen)
	if err != nil {
		t.Fatal(err)
	}
	again, err := json.Marshal(got)
	if err != nil || !bytes.Equal(again, want) {
		t.Fatal("round trip changed channel data or clocks", err)
	}
	return got
}

func jointOpener(t *testing.T, app *Terminal) func(string) (uint64, net.Conn) {
	t.Helper()
	listener, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { listener.Close() })
	addr := listener.Addr().String()
	return func(kind string) (uint64, net.Conn) {
		t.Helper()
		var id uint64
		var err error
		if kind == "primary" {
			err = app.Connect(transport.Config{Kind: "tcp-client", Address: addr, ReconnectMS: 500})
		} else {
			id, err = app.AddChannel(kind, addr, "utf-8")
		}
		if err != nil {
			t.Fatal(err)
		}
		deadline := time.Now().Add(5 * time.Second)
		if err := listener.SetDeadline(deadline); err != nil {
			t.Fatal(err)
		}
		peer, err := listener.Accept()
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { peer.Close() })
		return id, peer
	}
}

func waitForJoint(t *testing.T, label string, ready func() bool) {
	t.Helper()
	until := time.Now().Add(5 * time.Second)
	for !ready() {
		if time.Now().After(until) {
			t.Fatal("timeout", label)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func TestJointLoopbackReconnect(t *testing.T) {
	app := Terminal{core: engine.New()}
	defer app.core.Close()
	defer app.channels.Close()
	open := jointOpener(t, &app)
	write := func(peer net.Conn, text string) {
		t.Helper()
		if err := peer.SetWriteDeadline(time.Now().Add(5 * time.Second)); err != nil {
			t.Fatal(err)
		}
		if n, err := io.WriteString(peer, text); err != nil || n != len(text) {
			t.Fatal(n, err)
		}
	}
	mark := func(source uint64) uint64 {
		t.Helper()
		id, err := app.ChannelTriggerMark(source)
		if err != nil {
			t.Fatal(err)
		}
		return id
	}
	freeze := func(source, capture uint64) timeline.DesktopTimeline {
		t.Helper()
		f, err := app.TriggerTimeline(source, capture)
		if err != nil || f.Trigger == nil || f.Trigger.Channel != source || f.Trigger.Line.Trigger != capture ||
			!f.Trigger.InTail || f.Trigger.Rule != "HardFault" || f.Trigger.At == "" {
			t.Fatal(f.Trigger, err)
		}
		return f
	}

	_, primary := open("primary")
	a, tcp := open("tcp")
	b, rtt := open("rtt")
	if a == b || mark(0) != 0 || mark(a) != 0 || mark(b) != 0 {
		t.Fatal("unexpected initial marks")
	}
	raw := []string{"HardFault MAIN\r\n", "HardFault TCP\n", "HardFault RTT\n"}
	for i, peer := range []net.Conn{primary, tcp, rtt} {
		write(peer, raw[i])
	}
	waitForJoint(t, "three first captures", func() bool { return mark(0) == 1 && mark(a) == 1 && mark(b) == 1 })
	frozen := freeze(b, 1)
	if len(frozen.Sample.Channels) != 3 || len(frozen.Sample.Order) != 3 || frozen.Tabs[0].ID != a || frozen.Tabs[1].ID != b {
		t.Fatal("missing channel or timestamp", frozen.Tabs, frozen.Sample.Order)
	}
	for i, lane := range frozen.Sample.Channels {
		if len(lane.Lines) != 1 || lane.Lines[0].ID != 1 || lane.Lines[0].Trigger != 1 ||
			lane.Lines[0].Hex != hex.EncodeToString([]byte(raw[i])) || lane.Received[0].IsZero() {
			t.Fatal(i, lane)
		}
	}
	if frozen.Trigger.Line != frozen.Sample.Channels[2].Lines[0] {
		t.Fatal("wrong trigger on equal row and capture IDs")
	}

	// Retire the first tab. The RTT lane moves and a fresh TCP peer gets
	// the same address and local IDs, but must never inherit the old tab.
	connection := func(id uint64) uint64 {
		t.Helper()
		pair, err := app.PollChannels(id, 0, 0)
		if err != nil || pair.Secondary == nil || pair.Secondary.ConnectionID == 0 {
			t.Fatal("missing connection", id, err)
		}
		return pair.Secondary.ConnectionID
	}
	link := connection(a)
	if _, err := app.RemoveChannel(a); err != nil {
		t.Fatal(err)
	}
	next, replacement := open("tcp")
	if next <= b || mark(next) != 0 {
		t.Fatal("reused tab")
	}
	write(replacement, "HardFault replacement\n")
	waitForJoint(t, "replacement", func() bool { return mark(next) == 1 })
	if _, err := app.TriggerTimeline(a, 1); err == nil {
		t.Fatal("late request resolved to replacement")
	}
	if connection(next) != link {
		t.Fatal("test requires the same connection number on both tabs")
	}
	send := func(id uint64, command string) error {
		return app.SendChannel(context.Background(), id, link, command, "ascii", "lf")
	}
	if send(a, "OLD") == nil {
		t.Fatal("retired tab accepted a write")
	}
	if err := send(next, "NEW"); err != nil {
		t.Fatal(err)
	}
	if send(a, "OLD") == nil {
		t.Fatal("late confirmation reached a replacement")
	}
	old := roundTripJointFile(t, &app, frozen)
	old.Trigger.Channel = a
	rejectJointTimeline(t, old, frozen.ID)
	moved := freeze(b, 1)
	if moved.Tabs[0].ID != b || moved.Tabs[1].ID != next || moved.Trigger.Line != frozen.Trigger.Line ||
		moved.Sample.Channels[2].Lines[0].Text != "HardFault replacement" {
		t.Fatal("trigger followed lane position")
	}
	roundTripJointFile(t, &app, moved)

	// End the old primary on an exact continuation boundary. The next
	// session must own its trigger without borrowing that old fragment.
	write(primary, strings.Repeat("x", 4092)+"Hard")
	waitForJoint(t, "continued row", func() bool {
		cursor, err := app.core.Mark()
		return err == nil && cursor.Line == 2 && cursor.PartialBytes == 0
	})
	if err := primary.Close(); err != nil {
		t.Fatal(err)
	}
	waitForJoint(t, "primary EOF", func() bool { return app.core.Poll(0).Status.State == "DISCONNECTED" })
	_, resumed := open("primary")
	write(resumed, "HardFault resumed\n")
	waitForJoint(t, "second primary capture", func() bool { return mark(0) == 2 })
	second := freeze(0, 2)
	read := roundTripJointFile(t, &app, second)
	lines := read.Sample.Channels[0].Lines
	if len(lines) != 3 || !lines[1].Continued || lines[2].Session == "" || lines[2].HasDelta ||
		read.Trigger.Previous != nil || read.Trigger.Line != lines[2] || mark(b) != 1 || mark(next) != 1 {
		t.Fatal("reconnect lost the session boundary")
	}
	read.Trigger.Previous = &lines[1]
	rejectJointTimeline(t, read, second.ID)

	// Delay dispatch until over 400 new rows have arrived on another lane.
	// Its first row is still in the ring but no longer in the manual tail.
	write(replacement, "after\n"+strings.Repeat("z\n", 719)+"done\n")
	waitForJoint(t, "peer burst", func() bool {
		p, err := app.PollChannels(next, 0, 0)
		return err == nil && p.Secondary.Frame != nil && p.Secondary.Frame.LastID == 722
	})
	manual, err := app.ChannelTimeline()
	if err != nil || manual.Schema != "wirepeek.timeline.v1" {
		t.Fatal(manual.Schema, err)
	}
	tail := roundTripJointFile(t, &app, manual).Sample.Channels[2]
	if tail.Evicted != 0 || tail.Omitted != 322 || tail.Lines[0].ID != 323 {
		t.Fatal("expected a bounded manual tail")
	}
	delayed := freeze(0, 2)
	near := roundTripJointFile(t, &app, delayed).Sample.Channels[2]
	if len(near.Lines) != 400 || near.Lines[0] != moved.Sample.Channels[2].Lines[0] ||
		near.Lines[1].Hex != "61667465720a" || !near.Received[0].Equal(moved.Sample.Channels[2].Received[0]) {
		t.Fatal("lost peer context despite zero ring evictions")
	}
	if _, err := app.RemoveChannel(next); err != nil {
		t.Fatal(err)
	}
	if err := replacement.SetReadDeadline(time.Now().Add(5 * time.Second)); err != nil {
		t.Fatal(err)
	}
	const want = "NEW\n"
	got, err := io.ReadAll(io.LimitReader(replacement, int64(len(want)+1)))
	if err != nil || string(got) != want {
		t.Fatalf("replacement received %q, want %q followed by EOF: %v", got, want, err)
	}
}

func rejectJointTimeline(t *testing.T, f *timeline.DesktopTimeline, id uint64) {
	t.Helper()
	f.ID = id
	data, err := json.Marshal(f)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = timeline.Decode(t.Context(), data); err == nil {
		t.Fatal("accepted conflicting trigger evidence")
	}
}
