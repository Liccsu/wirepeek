package main

import (
	"context"
	"encoding/json"
	"io"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/Liccsu/wirepeek/internal/engine"
	"github.com/Liccsu/wirepeek/internal/stream"
)

func TestDesktopChannelMonitor(t *testing.T) {
	app := Terminal{core: engine.New()}
	defer app.core.Close()
	defer app.channels.Close()
	for _, v := range [][3]string{{"serial", "COM1", ""}, {"tcp-server", "127.0.0.1:1", ""}, {"openocd", "127.0.0.1:1", ""}, {"tcp", "foo", ""}, {"rtt", "localhost:0", ""}, {"tcp", "127.0.0.1:1", "bad"}, {"tcp", strings.Repeat("x", 300) + ":1", ""}} {
		if id, err := app.AddChannel(v[0], v[1], v[2]); err == nil || id != 0 {
			t.Fatal(v, id, err)
		}
	}
	if _, err := app.RemoveChannel(0); len(app.ChannelList()) != 0 || err == nil {
		t.Fatal("invalid channel")
	}
	for _, kind := range []string{"tcp", "rtt"} {
		l, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		defer l.Close()
		if err = l.(*net.TCPListener).SetDeadline(time.Now().Add(5 * time.Second)); err != nil {
			t.Fatal(err)
		}
		addr := l.Addr().String()
		id, err := app.AddChannel(kind, addr, "gbk")
		if err != nil || id == 0 {
			t.Fatal(id, err)
		}
		c, err := l.Accept()
		if err != nil {
			t.Fatal(err)
		}
		defer c.Close()
		if _, err = io.WriteString(c, "\xd6\xd0\nHardFault\npartial"); err != nil {
			t.Fatal(err)
		}
		list := app.ChannelList()
		if len(list) != 1 || list[0].ID != id || list[0].Address != addr || list[0].Kind != kind {
			t.Fatal(list)
		}
		list[0].Address = "mutated"
		if app.ChannelList()[0].Address != addr {
			t.Fatal("shared list")
		}
		deadline := time.Now().Add(3 * time.Second)
		for {
			pair, err := app.PollChannels(id, 0, 0)
			if err != nil || pair.ID != id || pair.Primary.Frame.Stats.RX != 0 || pair.Secondary == nil {
				t.Fatal(pair, err)
			}
			f := pair.Secondary.Frame
			if len(f.Lines) == 2 {
				if f.Lines[0].Text != "中" || f.Lines[0].Hex != "d6d00a" || f.Partial != "partial" || f.Lines[1].Trigger == 0 {
					t.Fatal(f)
				}
				same, err := app.PollChannels(id, pair.Primary.Frame.Version, f.Version)
				if err != nil || same.Secondary.Frame != nil {
					t.Fatal(same, err)
				}
				link := same.Secondary.ConnectionID
				if link == 0 {
					t.Fatal("missing target")
				}
				send := func(tab, gen uint64, data string) error {
					return app.SendChannel(context.Background(), tab, gen, data, "gbk", "crlf")
				}
				if send(id, 0, "a") == nil || send(0, link, "b") == nil || send(id, link+1, "c") == nil || send(id, link, strings.Repeat("x", 4097)) == nil {
					t.Fatal("unsafe target or size")
				}
				if err = send(id, link, "中"); err != nil {
					t.Fatal(err)
				}
				c.SetReadDeadline(time.Now().Add(3 * time.Second))
				var buf [4]byte
				if _, err = io.ReadFull(c, buf[:]); err != nil || string(buf[:]) != "\xd6\xd0\r\n" {
					t.Fatal(buf, err)
				}
				break
			}
			if time.Now().After(deadline) {
				t.Fatal("no frame")
			}
			time.Sleep(10 * time.Millisecond)
		}
		if _, err := app.RemoveChannel(id); err != nil {
			t.Fatal(err)
		}
		if app.SendChannel(context.Background(), id, 1, "x", "ascii", "raw") == nil {
			t.Fatal("removed channel")
		}
		if _, err := app.PollChannels(id, 0, 0); err == nil {
			t.Fatal("retired tab")
		}
		if len(app.ChannelList()) != 0 {
			t.Fatal("leaked tab")
		}
	}
	if pair, err := app.PollChannels(0, 0, 0); err != nil || pair.Secondary != nil || pair.Primary.Frame.Stats.TX != 0 {
		t.Fatal(pair, err)
	}
	app.channels.Close()
	if _, err := app.AddChannel("tcp", "127.0.0.1:1234", ""); err == nil {
		t.Fatal("opened during shutdown")
	}
}

func TestDesktopTimeline(t *testing.T) {
	app := Terminal{core: engine.New()}
	defer app.core.Close()
	defer app.channels.Close()
	if _, err := app.ChannelTimeline(); err == nil {
		t.Fatal("need an extra channel")
	}
	if err := app.core.ImportExample([]byte("without host clock\n")); err != nil {
		t.Fatal(err)
	}
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	if err = l.(*net.TCPListener).SetDeadline(time.Now().Add(6 * time.Second)); err != nil {
		t.Fatal(err)
	}
	var ids []uint64
	for _, kind := range []string{"tcp", "rtt", "tcp"} {
		id, err := app.AddChannel(kind, l.Addr().String(), "utf-8")
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, id)
		c, err := l.Accept()
		if err != nil {
			t.Fatal(err)
		}
		defer c.Close()
		if _, err = io.WriteString(c, kind+"\n"); err != nil {
			t.Fatal(err)
		}
	}
	if _, err = app.RemoveChannel(ids[1]); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(4 * time.Second)
	for {
		snap, err := app.ChannelTimeline()
		if err != nil {
			t.Fatal(err)
		}
		if len(snap.Tabs) != 2 || snap.Tabs[0].ID != ids[0] || snap.Tabs[1].ID != ids[2] || len(snap.Sample.Channels) != 3 {
			t.Fatal(snap)
		}
		lanes := snap.Sample.Channels
		if len(snap.Sample.Order) == 2 && len(lanes[0].Lines) == 1 {
			if !lanes[0].Received[0].IsZero() || lanes[0].Lines[0].Text != "without host clock" {
				t.Fatal(lanes[0])
			}
			for _, ref := range snap.Sample.Order {
				if ref.Channel == 0 || lanes[ref.Channel].Lines[ref.Row].Hex != "7463700a" {
					t.Fatal(snap)
				}
			}
			assertTimelineRoundTrip(t, snap)
			snap.Tabs[0].ID = 0
			if app.ChannelList()[0].ID != ids[0] {
				t.Fatal("shared labels")
			}
			return
		}
		if time.Now().After(deadline) {
			t.Fatal(snap)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestDesktopTimelineJSON(t *testing.T) {
	snap := desktopTimeline{
		Tabs: []channelInfo{{ID: 8, Kind: "tcp", Address: "localhost:42"}},
		Sample: engine.Timeline{Channels: []engine.TimelineChannel{
			{Lines: []stream.Line{{ID: 5, Hex: "ff"}}, Received: []time.Time{{}}, PendingGap: 3, DroppedBytes: 4},
			{},
		}},
	}
	b, err := json.Marshal(snap)
	if err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{`"tabs":[{"id":8`, `"sample":{"Channels":[`, `"Lines":[{"id":5`, `"hex":"ff"`, `"Received":["0001-01-01T00:00:00Z"]`, `"PendingGap":3`, `"DroppedBytes":4`, `"Lines":null`, `"Order":null`} {
		if !strings.Contains(string(b), key) {
			t.Fatalf("missing %s in %s", key, b)
		}
	}
}

func TestJointTrigger(t *testing.T) {
	app := Terminal{core: engine.New()}
	defer app.core.Close()
	defer app.channels.Close()
	if _, err := app.ChannelTriggerMark(55); err == nil {
		t.Fatal("unknown")
	}
	if err := app.core.ImportExample([]byte("HardFault\n")); err != nil {
		t.Fatal(err)
	}
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	if err = l.(*net.TCPListener).SetDeadline(time.Now().Add(6 * time.Second)); err != nil {
		t.Fatal(err)
	}
	id, err := app.AddChannel("tcp", l.Addr().String(), "utf-8")
	if err != nil {
		t.Fatal(err)
	}
	c, err := l.Accept()
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	if mark, err := app.ChannelTriggerMark(id); err != nil || mark != 0 {
		t.Fatal(mark, err)
	}
	if _, err = io.WriteString(c, "HardFault!\n"+strings.Repeat("ok\n", 500)); err != nil {
		t.Fatal(err)
	}
	until := time.Now().Add(4 * time.Second)
	for {
		pair, err := app.PollChannels(id, 0, 0)
		if err != nil {
			t.Fatal(err)
		}
		if pair.Secondary.Frame.LastID == 501 && pair.Primary.Frame.LastID == 1 {
			break
		}
		if time.Now().After(until) {
			t.Fatal("missing frames")
		}
		time.Sleep(10 * time.Millisecond)
	}
	for _, ch := range []uint64{0, id} {
		mark, err := app.ChannelTriggerMark(ch)
		if err != nil || mark != 1 {
			t.Fatal(mark, err)
		}
		if _, err = app.TriggerTimeline(ch, 2); err == nil {
			t.Fatal("nonexistent capture")
		}
		snap, err := app.TriggerTimeline(ch, mark)
		if err != nil {
			t.Fatal(err)
		}
		assertTimelineRoundTrip(t, snap)
		tr := snap.Trigger
		if tr == nil || tr.Channel != ch || tr.Line.Trigger != 1 || tr.Line.ID != 1 || tr.Rule != "HardFault" {
			t.Fatal(tr)
		}
		if ch == 0 {
			if tr.At != "" || tr.Line.Text != "HardFault" || !tr.InTail {
				t.Fatal(tr)
			}
		} else {
			lane := snap.Sample.Channels[1]
			if tr.At == "" || tr.Line.Hex != "486172644661756c74210a" || !tr.InTail ||
				snap.Schema != timelineV2 || lane.Window.After != 101 || lane.Lines[0] != tr.Line {
				t.Fatal(tr, lane.Window)
			}
		}
	}
	if _, err = app.RemoveChannel(id); err != nil {
		t.Fatal(err)
	}
	if _, err = app.TriggerTimeline(id, 1); err == nil {
		t.Fatal("retired channel")
	}
}
