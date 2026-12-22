package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Liccsu/wirepeek/internal/engine"
	"github.com/Liccsu/wirepeek/internal/stream"
	"github.com/Liccsu/wirepeek/internal/transport"
	"github.com/Liccsu/wirepeek/internal/workspace"
)

func waitTerminal(t *testing.T, wrap func(net.Conn) transport.Link) (*Terminal, net.Conn) {
	t.Helper()
	local, peer := net.Pipe()
	term := &Terminal{core: engine.NewWithOpen(func(context.Context, transport.Config, func(transport.Status)) (transport.Link, error) {
		return wrap(local), nil
	})}
	t.Cleanup(func() { peer.Close(); term.core.Close() })
	deadline := time.Now().Add(5 * time.Second)
	if err := peer.SetDeadline(deadline); err != nil {
		t.Fatal(err)
	}
	if err := local.SetWriteDeadline(deadline); err != nil {
		t.Fatal(err)
	}
	if err := term.Connect(transport.Config{Kind: "tcp-client", Address: "127.0.0.1:1234", ReconnectMS: 500}); err != nil {
		t.Fatal(err)
	}
	for term.core.Poll(0).Status.State != "CONNECTED" {
		if time.Now().After(deadline) {
			t.Fatal("connection timeout")
		}
		time.Sleep(time.Millisecond)
	}
	return term, peer
}

func TestDesktopExchangeFreshCRCAndTimeout(t *testing.T) {
	term, peer := waitTerminal(t, func(c net.Conn) transport.Link { return c })
	if _, err := peer.Write([]byte("READY\nREADY")); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(time.Second)
	for {
		mark, err := term.core.Mark()
		if err != nil || time.Now().After(deadline) {
			t.Fatal(mark, err)
		}
		if mark.Line == 1 && mark.PartialBytes == 5 {
			break
		}
		time.Sleep(time.Millisecond)
	}
	req := ExchangeRequest{ConnectionID: term.Poll(0, 0, 0, false).ConnectionID, Command: workspace.Command{Data: "01 03 00 00 00 0A", Mode: "hex", Ending: "raw", CRC: &stream.CRC16Modbus{Order: "little"}}, Expect: engine.Query{Text: "^READY$", Regex: true}, CompleteOnly: true, TimeoutMS: 1000}
	results := make(chan ExchangeResult, 1)
	for i := 0; i < 2; i++ {
		trial := req
		if i == 1 {
			trial.TimeoutMS = 100
		}
		go func() { results <- term.Exchange(trial) }()
		var frame [8]byte
		if _, err := io.ReadFull(peer, frame[:]); err != nil || fmt.Sprintf("% X", frame) != "01 03 00 00 00 0A C5 CD" {
			t.Fatal(frame, err)
		}
		if i == 0 {
			if _, err := peer.Write([]byte("\nREADY\r\n")); err != nil {
				t.Fatal(err)
			}
		}
		out := <-results
		if out.Sent.Bytes != 8 || out.ElapsedMS < 0 {
			t.Fatal(out)
		}
		if i == 0 && (out.Error != "" || out.Match == nil || out.Match.Line.ID != 3 || out.Match.Line.Text != "READY" || out.Sent.Cursor.PartialBytes != 5) {
			t.Fatal(out)
		}
		if i == 1 && (!out.Timeout || out.Match != nil || out.ElapsedMS < 90 || out.Error == "") {
			t.Fatal(out)
		}
	}
	for _, ms := range []int{-1, 0, 120001, 1000} {
		req.TimeoutMS = ms
		if ms == 1000 {
			req.Expect.Text = "["
		}
		if out := term.Exchange(req); out.Error == "" || out.Sent.Bytes != 0 {
			t.Fatal(out)
		}
	}
	if err := peer.SetReadDeadline(time.Now().Add(20 * time.Millisecond)); err != nil {
		t.Fatal(err)
	}
	if n, err := peer.Read(make([]byte, 1)); n != 0 || !errors.Is(err, os.ErrDeadlineExceeded) {
		t.Fatal(n, err)
	}
}

type partialExchangeLink struct {
	net.Conn
	calls atomic.Int32
}

func (l *partialExchangeLink) Write([]byte) (int, error) {
	l.calls.Add(1)
	return 2, io.ErrUnexpectedEOF
}
func TestDesktopExchangePartialNoRetry(t *testing.T) {
	link := new(partialExchangeLink)
	term, _ := waitTerminal(t, func(c net.Conn) transport.Link { link.Conn = c; return link })
	out := term.Exchange(ExchangeRequest{ConnectionID: term.Poll(0, 0, 0, false).ConnectionID, Command: workspace.Command{Data: "status", Mode: "ascii", Ending: "crlf"}, Expect: engine.Query{Text: "READY"}, TimeoutMS: 500})
	if out.Sent.Bytes != 2 || out.Match != nil || !strings.Contains(out.Error, "send") || link.calls.Load() != 1 {
		t.Fatal(out, link.calls.Load())
	}
}

func TestDesktopExchangeRejectsReplacedLink(t *testing.T) {
	a, first := net.Pipe()
	b, second := net.Pipe()
	defer first.Close()
	defer second.Close()
	links := []net.Conn{a, b}
	term := &Terminal{core: engine.NewWithOpen(func(context.Context, transport.Config, func(transport.Status)) (transport.Link, error) {
		c := links[0]
		links = links[1:]
		return c, nil
	})}
	defer term.core.Close()
	open := func() uint64 {
		t.Helper()
		if err := term.Connect(transport.Config{Kind: "tcp-client", Address: "127.0.0.1:1234", ReconnectMS: 500}); err != nil {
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
	old := open()
	if err := term.Disconnect(term.Poll(0, 0, 0, false).SessionID); err != nil {
		t.Fatal(err)
	}
	if open() == old {
		t.Fatal("reused connection ID")
	}
	if err := b.SetWriteDeadline(time.Now().Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	for _, id := range []uint64{old, 0} {
		out := term.Exchange(ExchangeRequest{ConnectionID: id, Command: workspace.Command{Data: "erase", Mode: "ascii", Ending: "lf"}, Expect: engine.Query{Text: "OK"}, TimeoutMS: 100})
		if out.Error == "" || out.Sent.Bytes != 0 {
			t.Fatal(out)
		}
	}
	if err := second.SetReadDeadline(time.Now().Add(20 * time.Millisecond)); err != nil {
		t.Fatal(err)
	}
	if n, err := second.Read(make([]byte, 1)); n != 0 || !errors.Is(err, os.ErrDeadlineExceeded) {
		t.Fatal(n, err)
	}
}

type shortExchangeLink struct {
	net.Conn
	cancel context.CancelFunc
	writes []string
}

func (l *shortExchangeLink) Write(b []byte) (int, error) {
	l.writes = append(l.writes, string(b))
	if len(l.writes) == 1 {
		if l.cancel != nil {
			l.cancel()
		}
		return 2, nil
	}
	return len(b), nil
}

func TestExchangeChecksCancellationBetweenWrites(t *testing.T) {
	for _, stop := range []bool{true, false} {
		ctx, cancel := context.WithCancel(t.Context())
		link := new(shortExchangeLink)
		if stop {
			link.cancel = cancel
		}
		term, _ := waitTerminal(t, func(c net.Conn) transport.Link { link.Conn = c; return link })
		r, err := term.core.SendMarked(ctx, "status", "ascii", "crlf")
		cancel()
		if stop {
			if !errors.Is(err, context.Canceled) || r.Bytes != 2 || len(link.writes) != 1 {
				t.Fatal(r, err, link.writes)
			}
		} else if err != nil || r.Bytes != 8 || len(link.writes) != 2 || link.writes[1] != "atus\r\n" {
			t.Fatal(r, err, link.writes)
		}
	}
}

func TestDesktopExchangeTimeoutEvidence(t *testing.T) {
	term, peer := waitTerminal(t, func(c net.Conn) transport.Link { return c })
	req := ExchangeRequest{ConnectionID: term.Poll(0, 0, 0, false).ConnectionID, Command: workspace.Command{Data: "?", Mode: "ascii", Ending: "raw"}, Expect: engine.Query{Text: "READY"}, TimeoutMS: 150}
	result := make(chan ExchangeResult, 1)
	go func() { result <- term.Exchange(req) }()
	var buf [1]byte
	if _, err := io.ReadFull(peer, buf[:]); err != nil {
		t.Fatal(err)
	}
	if _, err := peer.Write([]byte("HardFault\nWAIT")); err != nil {
		t.Fatal(err)
	}
	out := <-result
	if !out.Timeout || out.Failure == nil || len(out.Failure.Recent) != 2 || out.Failure.Triggered != 1 || out.Failure.Recent[1].Text != "WAIT" {
		t.Fatal(out, out.Failure)
	}
	req.Expect.Text = ""
	if out := term.Exchange(req); out.Failure != nil || out.Sent.Bytes != 0 {
		t.Fatal(out)
	}
}

func TestValidateExchangeDoesNotSend(t *testing.T) {
	term := new(Terminal)
	req := ExchangeRequest{ConnectionID: 42, TimeoutMS: 1000, Expect: engine.Query{Text: "^OK$", Regex: true}}
	if err := term.ValidateExchange(req); err != nil {
		t.Fatal(err)
	}
	for _, q := range []engine.Query{{}, {Text: "OK", Exclude: true}, {Text: "[", Regex: true}, {Hex: true, Text: "ZZ"}, {Text: strings.Repeat("x", 513)}} {
		req.Expect = q
		if err := term.ValidateExchange(req); err == nil {
			t.Fatal(q)
		}
	}
	req.Expect = engine.Query{Text: "OK"}
	req.TimeoutMS = 0
	if err := term.ValidateExchange(req); err == nil {
		t.Fatal("invalid timeout")
	}
}
