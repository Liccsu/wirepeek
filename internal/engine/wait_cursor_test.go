package engine

import (
	"context"
	"encoding/hex"
	"strings"
	"testing"
	"time"

	"github.com/Liccsu/wirepeek/internal/stream"
)

func TestWaitCursorUTF8Split(t *testing.T) {
	for _, tc := range []struct {
		char                  string
		beforeMark, beforeCut int
	}{
		{"é", 0, 1}, // Whole rune moves to the second segment.
		{"é", 1, 2}, // Rune ends exactly at the cut.
		{"中", 1, 2},
		{"🧪", 1, 3},
		{"🧪", 2, 3},
	} {
		t.Run(tc.char, func(t *testing.T) {
			e := New()
			defer e.Close()
			ctx, stop := context.WithTimeout(t.Context(), time.Second)
			defer stop()
			pad := strings.Repeat("a", stream.MaxLineBytes-tc.beforeCut)
			feed(t, e, []byte(pad+tc.char[:tc.beforeMark]))
			c, err := e.Mark()
			if err != nil {
				t.Fatal(err)
			}
			feed(t, e, []byte(tc.char[tc.beforeMark:]+"READY"))
			expected := "READY"
			if tc.beforeMark == 0 {
				expected = tc.char + expected
			}
			text := Query{Text: "^" + expected + "$", Regex: true}
			m, err := e.WaitForLog(ctx, text, &c, false)
			if err != nil || !m.Partial || m.Line.ID != 2 {
				t.Fatalf("live text: line=%d partial=%t err=%v", m.Line.ID, m.Partial, err)
			}
			feed(t, e, []byte("\n"))
			m, err = e.WaitForLog(ctx, text, &c, true)
			if err != nil || m.Partial || m.Cursor.Line != 2 {
				t.Fatalf("complete text: cursor=%+v err=%v", m.Cursor, err)
			}
			// Hex must retain every continuation byte received after Mark.
			tail := hex.EncodeToString([]byte(tc.char[tc.beforeMark:] + "R"))
			m, err = e.WaitForLog(ctx, Query{Hex: true, Text: tail}, &c, true)
			if err != nil || m.MatchedHex != tail {
				t.Fatalf("hex tail=%q err=%v", m.MatchedHex, err)
			}
			_, err = e.WaitForLog(ctx, Query{Hex: true, Text: "454144590A"}, &m.Cursor, true)
			if err != nil {
				t.Fatalf("remaining bytes: %v", err)
			}
		})
	}
}

func TestWaitCursorFinishingOldRuneIsNotEmptyReply(t *testing.T) {
	e := New()
	defer e.Close()
	feed(t, e, []byte(strings.Repeat("a", stream.MaxLineBytes-2)+"\xc3"))
	c, err := e.Mark()
	if err != nil {
		t.Fatal(err)
	}
	feed(t, e, []byte("\xa9READY\n\n"))
	ctx, stop := context.WithTimeout(t.Context(), time.Second)
	defer stop()
	m, err := e.WaitForLog(ctx, Query{Regex: true, Text: "^$"}, &c, true)
	if err != nil || m.Line.ID != 3 {
		t.Fatalf("empty reply: line=%d err=%v", m.Line.ID, err)
	}
}

func TestWaitCursorDoesNotReplayMovedBytes(t *testing.T) {
	e := New()
	defer e.Close()
	feed(t, e, []byte(strings.Repeat("a", stream.MaxLineBytes-2)+"\xe4"))
	c, err := e.Mark()
	if err != nil {
		t.Fatal(err)
	}
	feed(t, e, []byte("\xb8\xadREADY\n中\n"))
	ctx, stop := context.WithTimeout(t.Context(), time.Second)
	defer stop()
	for _, q := range []Query{{Text: "中"}, {Text: "e4b8ad", Hex: true}} {
		m, err := e.WaitForLog(ctx, q, &c, true)
		if err != nil || m.Line.ID != 3 {
			t.Fatalf("replayed a pre-mark byte for %q: line=%d err=%v", q.Text, m.Line.ID, err)
		}
	}
}

func TestWaitCursorRejectsInvalidOffsetsAndOldSession(t *testing.T) {
	e := New()
	defer e.Close()
	ctx, stop := context.WithTimeout(t.Context(), time.Second)
	defer stop()
	feed(t, e, []byte("x\nREADY\n"))
	for n, want := range map[int]string{-1: "invalid partial byte offset", 3: "CURSOR_EXPIRED", stream.MaxLineBytes: "invalid partial byte offset"} {
		_, err := e.WaitForLog(ctx, Query{Text: "READY"}, &Cursor{PartialBytes: n}, true)
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Fatalf("invalid offset %d: %v", n, err)
		}
	}
	feed(t, e, []byte(strings.Repeat("a", stream.MaxLineBytes-2)+"\xe4"))
	c, err := e.Mark()
	if err != nil {
		t.Fatal(err)
	}
	feed(t, e, []byte("\xb8\xadREADY\n"))
	e.input <- packet{boundary: "new connection", meta: map[string]string{"transport": "tcp-client"}}
	feed(t, e, []byte("READY\n"))
	if _, err = e.WaitForLog(ctx, Query{Text: "READY"}, &c, false); err == nil || !strings.Contains(err.Error(), "CURSOR_EXPIRED") {
		t.Fatalf("old generation: %v", err)
	}
}

func TestWaitRejectsReplyScannedAfterCancellation(t *testing.T) {
	e := New()
	defer e.Close()
	entered := make(chan struct{})
	release := make(chan struct{})
	e.input <- packet{command: func(*worker) {
		close(entered)
		<-release
	}}
	<-entered
	defer func() {
		select {
		case <-release:
		default:
			close(release)
		}
	}()
	e.input <- packet{data: []byte("READY\n")}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	result := make(chan error, 1)
	go func() {
		_, err := e.WaitForLog(ctx, Query{Text: "READY"}, nil, true)
		result <- err
	}()
	waitFor(t, "reply and scan queued", func() bool { return len(e.input) == 2 })
	cancel()
	close(release)
	if err := <-result; err != context.Canceled {
		t.Fatalf("late match returned %v", err)
	}
}
