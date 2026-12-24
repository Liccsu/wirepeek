package engine

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Liccsu/wirepeek/internal/transport"
)

func TestExtraChannelIsolation(t *testing.T) {
	var g ExtraChannels
	defer g.Close()
	primary := New()
	defer primary.Close()
	feed(t, primary, []byte("main\n"))
	open := func() (ChannelTarget, net.Conn) {
		t.Helper()
		l := listen(t)
		if err := l.(*net.TCPListener).SetDeadline(time.Now().Add(4 * time.Second)); err != nil {
			t.Fatal(err)
		}
		id, err := g.Open(config(l.Addr().String()))
		if err != nil {
			t.Fatal(err)
		}
		c, err := l.Accept()
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { c.Close() })
		var target ChannelTarget
		waitFor(t, "connected", func() bool {
			v, err := g.Poll(id, 0)
			target = ChannelTarget{Channel: id, Connection: v.Status.ConnectionID}
			return err == nil && target.Connection != 0
		})
		return target, c
	}
	a, ca := open()
	b, cb := open()
	if a.Channel == b.Channel || a.Connection != b.Connection {
		t.Fatal(a, b)
	}
	for i, c := range []net.Conn{ca, cb} {
		if _, err := io.WriteString(c, []string{"alpha\n", "beta\n"}[i]); err != nil {
			t.Fatal(err)
		}
	}
	waitFor(t, "all receivers", func() bool {
		j, err := g.Timeline(primary, b.Channel, a.Channel)
		return err == nil && len(j.Order) == 2 && j.Channels[0].Lines[0].Text == "main" && j.Channels[1].Lines[0].Text == "beta" && j.Channels[2].Lines[0].Text == "alpha"
	})
	send := func(target ChannelTarget, text string) error {
		return g.Send(t.Context(), target, text, "ascii", "raw")
	}
	for _, bad := range []ChannelTarget{{}, {a.Channel, 0}, {a.Channel, a.Connection + 1}} {
		if send(bad, "X") == nil {
			t.Fatal("accepted invalid target", bad)
		}
	}
	if err := g.Remove(a.Channel); err != nil {
		t.Fatal(err)
	}
	next, cn := open()
	if next.Channel == a.Channel || send(a, "X") == nil || g.Remove(a.Channel) == nil {
		t.Fatal("retired target reused")
	}
	if _, err := g.Poll(a.Channel, 0); err == nil {
		t.Fatal("stale poll")
	}
	if _, err := g.Timeline(primary, b.Channel, a.Channel); err == nil {
		t.Fatal("stale timeline")
	}
	for target, c := range map[ChannelTarget]net.Conn{b: cb, next: cn} {
		if err := send(target, "K"); err != nil {
			t.Fatal(err)
		}
		if err := c.SetReadDeadline(time.Now().Add(time.Second)); err != nil {
			t.Fatal(err)
		}
		var data [1]byte
		if _, err := io.ReadFull(c, data[:]); err != nil || data[0] != 'K' {
			t.Fatal(data, err)
		}
	}
	g.Close()
	if send(b, "X") == nil {
		t.Fatal("closed group")
	}
	if _, err := g.Open(config("127.0.0.1:1")); err == nil {
		t.Fatal("reopened group")
	}
	if f := feed(t, primary, []byte("still here\n")); len(f.Lines) != 2 || f.Stats.TX != 0 {
		t.Fatal(f.Stats)
	}
}

func TestExtraChannelCapacity(t *testing.T) {
	var g ExtraChannels
	defer g.Close()
	l := listen(t)
	cfg := config(l.Addr().String())
	ids := make(chan uint64, 16)
	var wg sync.WaitGroup
	for range 16 {
		wg.Go(func() {
			if id, err := g.Open(cfg); err == nil {
				ids <- id
			}
		})
	}
	wg.Wait()
	close(ids)
	if len(ids) != 3 {
		t.Fatal(len(ids))
	}
	for id := range ids {
		wg.Go(func() { _, _ = g.Poll(id, 0); _ = g.Remove(id) })
	}
	wg.Go(g.Close)
	wg.Go(g.Close)
	wg.Wait()
}

func TestExtraChannelReconnect(t *testing.T) {
	var g ExtraChannels
	defer g.Close()
	l := listen(t)
	cfg := config(l.Addr().String())
	cfg.Reconnect = true
	id, err := g.Open(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if err := l.(*net.TCPListener).SetDeadline(time.Now().Add(5 * time.Second)); err != nil {
		t.Fatal(err)
	}
	peer, err := l.Accept()
	if err != nil {
		t.Fatal(err)
	}
	waitLink := func(previous uint64) ChannelTarget {
		var target ChannelTarget
		waitFor(t, "fresh peer", func() bool {
			v, err := g.Poll(id, 0)
			target = ChannelTarget{Channel: id, Connection: v.Status.ConnectionID}
			return err == nil && target.Connection > previous
		})
		return target
	}
	old := waitLink(0)
	if err := peer.Close(); err != nil {
		t.Fatal(err)
	}
	next, err := l.Accept()
	if err != nil {
		t.Fatal(err)
	}
	defer next.Close()
	current := waitLink(old.Connection)
	send := func(target ChannelTarget, text string) error {
		return g.Send(t.Context(), target, text, "ascii", "raw")
	}
	if send(old, "X") == nil {
		t.Fatal("old peer accepted")
	}
	if err := send(current, "K"); err != nil {
		t.Fatal(err)
	}
	if err := next.SetReadDeadline(time.Now().Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	var data [1]byte
	if _, err := io.ReadFull(next, data[:]); err != nil || data[0] != 'K' {
		t.Fatal(data, err)
	}
}

func TestExtraSerialGuard(t *testing.T) {
	var g ExtraChannels
	defer g.Close()
	port, peer := net.Pipe()
	defer peer.Close()
	defer port.Close()
	open := func(context.Context, transport.Config, func(transport.Status)) (transport.Link, error) {
		return port, nil
	}
	cfg := flashConfig()
	cfg.Port = "wirepeek-mock-only"
	cfg.Reconnect = false
	id, err := g.open(cfg, open)
	if runtime.GOOS != "windows" && runtime.GOOS != "linux" {
		if id != 0 || err == nil || len(g.slots) != 0 {
			t.Fatal("unprotected secondary serial open", id, err)
		}
		return
	}
	if id == 0 || err != nil {
		t.Fatal(id, err)
	}
	waitFor(t, "mock serial", func() bool { v, err := g.Poll(id, 0); return err == nil && v.Status.State == "CONNECTED" })
}

func TestJointTriggerEvidence(t *testing.T) {
	primary := New()
	defer primary.Close()
	g := ExtraChannels{slots: map[uint64]*channelSlot{1: {engine: New()}}}
	defer g.Close()
	feed(t, primary, []byte(strings.Repeat("x", 4092)+"HardFault\n"+strings.Repeat("ok\n", 500)))
	_, tr, err := g.TriggeredTimeline(primary, 0, 1, 1)
	if err != nil || tr.InTail || tr.Line.Text != "Fault" {
		t.Fatal(tr, err)
	}
	data, err := json.Marshal(tr)
	if err != nil || !bytes.Contains(data, []byte("48617264")) {
		t.Fatal("missing split Hard prefix", string(data), err)
	}
	feed(t, primary, []byte("pending"))
	if err = primary.Clear(); err != nil {
		t.Fatal(err)
	}
	feed(t, primary, []byte("HardFault\n"))
	_, tr, err = g.TriggeredTimeline(primary, 0, 2, 1)
	if err != nil {
		t.Fatal(err)
	}
	data, err = json.Marshal(tr)
	if err != nil || !bytes.Contains(data, []byte(`"prefixMissing":true`)) {
		t.Fatal("undisclosed gap", string(data), err)
	}
	for range 20 {
		feed(t, primary, []byte("HardFault\n"+strings.Repeat("ok\n", 500)))
	}
	if _, tr, err = g.TriggeredTimeline(primary, 0, 1, 1); err == nil || tr != nil {
		t.Fatal("expired trigger substituted", tr, err)
	}
}
