package main

import (
	"io"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/Liccsu/wirepeek/internal/engine"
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
	if len(app.ChannelList()) != 0 || app.RemoveChannel(0) == nil {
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
				break
			}
			if time.Now().After(deadline) {
				t.Fatal("no frame")
			}
			time.Sleep(10 * time.Millisecond)
		}
		if err := app.RemoveChannel(id); err != nil {
			t.Fatal(err)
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
