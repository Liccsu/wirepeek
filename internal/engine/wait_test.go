package engine

import (
	"context"
	"errors"
	"io"
	"strings"
	"testing"
	"time"
)

func TestWaitForLogSplitPartialAndExpired(t *testing.T) {
	e := New()
	defer e.Close()
	feed(t, e, []byte("old OK\nOK> "))
	c, err := e.Mark()
	if err != nil || c.Line != 1 || c.PartialBytes != 4 {
		t.Fatal(c, err)
	}
	feed(t, e, []byte("new \xe4\xb8"))
	ctx, stop := context.WithTimeout(t.Context(), 45*time.Millisecond)
	defer stop()
	if _, err := e.WaitForLog(ctx, Query{Text: "OK"}, &c, false); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("accepted stale prompt: %v", err)
	}
	feed(t, e, []byte("\xad"))
	ctx, stop = context.WithTimeout(t.Context(), 2*time.Second)
	defer stop()
	m, err := e.WaitForLog(ctx, Query{Text: "^new 中$", Regex: true}, &c, false)
	if err != nil || !m.Partial || m.Line.Text != "OK> new 中" || m.Cursor.PartialBytes != 11 {
		t.Fatal(m, err)
	}
	feed(t, e, []byte(" done\n"))
	next, err := e.WaitForLog(ctx, Query{Text: "done"}, &m.Cursor, true)
	if err != nil || next.Partial || next.Line.ID != 2 || next.Cursor.Line != 2 {
		t.Fatal(next, err)
	}
	if err := e.Clear(); err != nil {
		t.Fatal(err)
	}
	feed(t, e, []byte("OK\n"))
	if _, err := e.WaitForLog(ctx, Query{Text: "OK"}, &c, false); err == nil || !strings.Contains(err.Error(), "CURSOR_EXPIRED") {
		t.Fatalf("clear accepted stale cursor: %v", err)
	}
	c, err = e.Mark()
	if err != nil {
		t.Fatal(err)
	}
	feed(t, e, []byte(strings.Repeat("OK\n", 10004)))
	if _, err := e.WaitForLog(ctx, Query{Text: "OK"}, &c, false); err == nil || !strings.Contains(err.Error(), "CURSOR_EXPIRED") {
		t.Fatalf("ring eviction not reported: %v", err)
	}
}

func TestNoBinaryMatchAcrossSessionOrPartialRune(t *testing.T) {
	e := New()
	defer e.Close()
	feed(t, e, []byte("old\n"))
	e.input <- packet{boundary: "new", meta: map[string]string{"transport": "tcp-client", "endpoint": "test"}}
	feed(t, e, []byte("X> "))
	c, err := e.Mark()
	if err != nil {
		t.Fatal(err)
	}
	feed(t, e, []byte("\xe4\xb8"))
	for _, tc := range []struct {
		q    Query
		from *Cursor
	}{
		{Query{Text: "0a58", Hex: true}, nil},
		{Query{Text: "�"}, &c},
	} {
		ctx, stop := context.WithTimeout(t.Context(), 25*time.Millisecond)
		_, err := e.WaitForLog(ctx, tc.q, tc.from, false)
		stop()
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("false match for %s: %v", tc.q.Text, err)
		}
	}
}

func TestExchangeReservesTXUntilReplyOrDisconnect(t *testing.T) {
	l := listen(t)
	e := New()
	defer e.Close()
	if err := e.Open(config(l.Addr().String()), false); err != nil {
		t.Fatal(err)
	}
	peer, err := l.Accept()
	if err != nil {
		t.Fatal(err)
	}
	defer peer.Close()
	if err := peer.SetDeadline(time.Now().Add(3 * time.Second)); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "connect", func() bool { return e.Poll(0).Status.State == "CONNECTED" })
	results := make(chan error, 1)
	ctx, cancel := context.WithTimeout(t.Context(), 4*time.Second)
	defer cancel()
	for i := 0; i < 2; i++ {
		go func() {
			_, _, err := e.SendAndWait(ctx, "?", "ascii", "raw", Query{Text: "OK"}, false)
			results <- err
		}()
		var b [1]byte
		if _, err := io.ReadFull(peer, b[:]); err != nil || b[0] != '?' {
			t.Fatal(b, err)
		}
		if err := e.Send("extra", "ascii", "raw"); err == nil || !strings.Contains(err.Error(), "TX_BUSY") {
			t.Fatalf("interleaved send: %v", err)
		}
		if i == 0 {
			write(t, peer, []byte("OK\n"))
			if err := <-results; err != nil {
				t.Fatal(err)
			}
		} else {
			e.Disconnect()
			if err := <-results; err == nil || !strings.Contains(err.Error(), "DISCONNECTED: manual disconnect") {
				t.Fatalf("did not end exchange: %v", err)
			}
		}
	}
}

func TestWaitBinaryAcrossLFAndScanBatches(t *testing.T) {
	e := New()
	defer e.Close()
	feed(t, e, []byte(strings.Repeat("test\n", 127)+"\x00\xff\n\r\n\x01"))
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer cancel()
	match, err := e.WaitForLog(ctx, Query{Hex: true, Text: "00 ff 0A 0D 0A 01"}, nil, false)
	if err != nil || !match.Partial || match.Line.ID != 130 || match.MatchedHex != "00ff0a0d0a01" {
		t.Fatal(match, err)
	}
	c, err := e.Mark()
	if err != nil {
		t.Fatal(err)
	}
	e.input <- packet{gap: 4, data: []byte("new\n")}
	if _, err := e.WaitForLog(ctx, Query{Text: "new"}, &c, false); err == nil || !strings.Contains(err.Error(), "CURSOR_EXPIRED") {
		t.Fatal(err)
	}
	if _, err := e.WaitForLog(ctx, Query{Text: "[", Regex: true}, nil, false); err == nil {
		t.Fatal("invalid regex accepted")
	}
	cancel()
	if _, err := e.WaitForLog(ctx, Query{Text: "test"}, nil, false); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}

func TestWaitBinaryCursorLeavesCoalescedReplies(t *testing.T) {
	e := New()
	defer e.Close()
	feed(t, e, []byte{1, 2, 3, 4, 10, 5, 6, 7, 8})
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer cancel()
	var cursor *Cursor
	for _, tc := range []struct {
		hex    string
		line   uint64
		offset int
	}{
		{"0102", 0, 2}, {"03040A05", 1, 1}, {"0607", 1, 3}, {"08", 1, 4},
	} {
		m, err := e.WaitForLog(ctx, Query{Text: tc.hex, Hex: true}, cursor, false)
		if err != nil || m.Cursor.Line != tc.line || m.Cursor.PartialBytes != tc.offset {
			t.Fatalf("%s cursor=%+v err=%v", tc.hex, m.Cursor, err)
		}
		cursor = &m.Cursor
	}
}

func TestSendMarkedAndExclusiveConnect(t *testing.T) {
	l := listen(t)
	e := New()
	defer e.Close()
	cfg := config(l.Addr().String())
	if err := e.Open(cfg, false); err != nil {
		t.Fatal(err)
	}
	peer, err := l.Accept()
	if err != nil {
		t.Fatal(err)
	}
	defer peer.Close()
	if err := peer.SetDeadline(time.Now().Add(4 * time.Second)); err != nil {
		t.Fatal(err)
	}
	write(t, peer, []byte("ready\n> "))
	waitFor(t, "prompt", func() bool { return e.Poll(0).Frame.Partial == "> " })
	if err := e.Open(cfg, false); err == nil || !strings.Contains(err.Error(), "LINK_BUSY") {
		t.Fatalf("allowed takeover: %v", err)
	}
	revoked, revoke := context.WithCancel(t.Context())
	revoke()
	if n, err := e.SendMarked(revoked, "cancelled", "ascii", "lf"); !errors.Is(err, context.Canceled) || n.Bytes != 0 {
		t.Fatal("cancelled request reached write", n, err)
	}
	r, err := e.SendMarked(t.Context(), "ping", "ascii", "crlf")
	if err != nil || r.Bytes != 6 || r.Cursor.PartialBytes != 2 || r.Cursor.Line != 1 {
		t.Fatal(r, err)
	}
	b := make([]byte, 6)
	if _, err := io.ReadFull(peer, b); err != nil || string(b) != "ping\r\n" {
		t.Fatal(string(b), err)
	}
	write(t, peer, []byte("ready\nextra"))
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer cancel()
	m, err := e.WaitForLog(ctx, Query{Text: "^ready$", Regex: true}, &r.Cursor, true)
	if err != nil || m.Line.ID != 2 {
		t.Fatal(m, err)
	}
	if err := e.SetReconnect(true); err != nil {
		t.Fatal(err)
	}
	if got, ok := e.Configuration(); !ok || !got.Reconnect {
		t.Fatal(got, ok)
	}
	e.Disconnect()
	if f := e.Poll(0).Frame; len(f.Lines) != 3 || f.Lines[2].Text != "extra" {
		t.Fatal(f)
	}
	if err := e.Open(cfg, false); err != nil {
		t.Fatal(err)
	}
	second, err := l.Accept()
	if err != nil {
		t.Fatal(err)
	}
	defer second.Close()
	waitFor(t, "next link", func() bool { return e.Poll(0).Status.State == "CONNECTED" })
	if _, err := e.WaitForLog(ctx, Query{Text: "ready"}, &r.Cursor, true); err == nil || !strings.Contains(err.Error(), "CURSOR_EXPIRED") {
		t.Fatalf("new session accepted old cursor: %v", err)
	}
}
