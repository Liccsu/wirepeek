package main

import (
	"context"
	"fmt"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/Liccsu/wirepeek/internal/engine"
	"github.com/Liccsu/wirepeek/internal/transport"
)

type desktopSignalsLog struct {
	net.Conn
	calls []string
	fail  string
}

func (l *desktopSignalsLog) set(line string, value bool) error {
	l.calls = append(l.calls, fmt.Sprintf("%s=%t", line, value))
	if l.fail == line {
		return fmt.Errorf("mock %s", line)
	}
	return nil
}
func (l *desktopSignalsLog) SetDTR(v bool) error { return l.set("DTR", v) }
func (l *desktopSignalsLog) SetRTS(v bool) error { return l.set("RTS", v) }

func TestDesktopSignalsReplacedLink(t *testing.T) {
	a, first := net.Pipe()
	b, second := net.Pipe()
	defer first.Close()
	defer second.Close()
	old, next := &desktopSignalsLog{Conn: a}, &desktopSignalsLog{Conn: b}
	links := []*desktopSignalsLog{old, next}
	term := &Terminal{core: engine.NewWithOpen(func(context.Context, transport.Config, func(transport.Status)) (transport.Link, error) {
		l := links[0]
		links = links[1:]
		return l, nil
	})}
	defer term.core.Close()
	open := func() uint64 {
		t.Helper()
		if err := term.Connect(transport.Config{Kind: "serial", Port: "UART", Baud: 115200, DataBits: 8, Parity: "none", StopBits: "1", ReconnectMS: 500}); err != nil {
			t.Fatal(err)
		}
		deadline := time.Now().Add(3 * time.Second)
		for time.Now().Before(deadline) {
			if id := term.Poll(0, 0, 0, false).ConnectionID; id != 0 {
				return id
			}
			time.Sleep(time.Millisecond)
		}
		t.Fatal("no connected session")
		return 0
	}
	prev := open()
	if err := term.Disconnect(term.Poll(0, 0, 0, false).SessionID); err != nil {
		t.Fatal(err)
	}
	current := open()
	if current == prev {
		t.Fatal("reused connection ID")
	}

	apply := func(id uint64) error { return term.Signals(id, true, false) }
	for _, id := range []uint64{prev, 0} {
		if apply(id) == nil {
			t.Errorf("accepted selection %d", id)
		}
	}
	if len(old.calls) != 0 || len(next.calls) != 0 {
		t.Fatal(old.calls, next.calls)
	}
	if err := apply(current); err != nil || fmt.Sprint(next.calls) != "[DTR=true RTS=false]" {
		t.Fatal(err, next.calls)
	}
	for _, tc := range []struct{ line, want string }{{"DTR", "[DTR=true]"}, {"RTS", "[DTR=true RTS=false]"}} {
		next.calls = nil
		next.fail = tc.line
		if err := apply(current); err == nil || !strings.Contains(err.Error(), "mock "+tc.line) || (tc.line == "RTS" && !strings.Contains(err.Error(), "DTR 已更新")) || fmt.Sprint(next.calls) != tc.want {
			t.Fatal(err, next.calls)
		}
	}
}
