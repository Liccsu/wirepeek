package engine

import (
	"context"
	"encoding/hex"
	"strings"
	"testing"
	"time"

	"github.com/Liccsu/wirepeek/internal/stream"
)

func TestReceiveEncodingCursor(t *testing.T) {
	for _, v := range []struct{ name, raw, display string }{
		{"gbk", "\xd6\xd0", "中"}, {"gb18030", "\x95\x30\xe2\x38", "🧪"},
	} {
		for i := 1; i < len(v.raw); i++ {
			for _, split := range []bool{false, true} {
				e := New()
				e.input <- packet{boundary: "new connection", meta: map[string]string{"transport": "tcp-client", "receive_encoding": v.name}}
				prefix := "OLD"
				if split {
					prefix = strings.Repeat("x", stream.MaxLineBytes-i-1)
				}
				frame := feed(t, e, []byte(prefix+v.raw[:i]))
				if frame.Partial != prefix {
					t.Fatalf("%s %d partial len %d", v.name, i, len(frame.Partial))
				}
				start, err := e.CaptureIndex()
				if err != nil {
					t.Fatal(err)
				}
				feed(t, e, []byte(v.raw[i:]+"READY"+v.raw))
				ctx, cancel := context.WithTimeout(t.Context(), time.Second)
				q := Query{Text: "^READY" + v.display + "$", Regex: true}
				hit, err := e.WaitForLog(ctx, q, &start.Cursor, false)
				if err != nil || !hit.Partial {
					t.Fatal(v.name, i, split, err)
				}
				f := e.exchangeFailure(start)
				var text, raw string
				for _, seg := range f.Recent {
					text += seg.Text
					raw += seg.Hex
				}
				if text != "READY"+v.display || raw != hex.EncodeToString([]byte(v.raw[i:]+"READY"+v.raw)) {
					t.Fatal(f)
				}
				feed(t, e, []byte("\r\n"))
				hit, err = e.WaitForLog(ctx, q, &start.Cursor, true)
				if err != nil || hit.Partial || !strings.HasSuffix(hit.Line.Text, "READY"+v.display) {
					t.Fatal(v.name, i, split, err)
				}
				if _, err = e.WaitForLog(ctx, Query{Text: hex.EncodeToString([]byte(v.raw[i:] + "R")), Hex: true}, &start.Cursor, true); err != nil {
					t.Fatal(err)
				}
				cancel()
				e.Close()
			}
		}
	}
}

func TestReceiveEncodingBoundary(t *testing.T) {
	e := New()
	defer e.Close()
	e.input <- packet{boundary: "new connection", meta: map[string]string{"transport": "serial", "receive_encoding": "gbk"}}
	if err := e.Clear(); err != nil {
		t.Fatal(err)
	}
	feed(t, e, []byte("\xd6\xd0"))
	e.input <- packet{boundary: "new connection", meta: map[string]string{"transport": "serial"}}
	feed(t, e, []byte("中\n"))
	p, err := e.Search(Query{Text: "中"})
	if err != nil || len(p.Lines) != 2 || p.Lines[0].Hex != "d6d0" || p.Lines[1].Hex != "e4b8ad0a" {
		t.Fatal(p, err)
	}
}

func TestReceiveEncodingRetainedCursor(t *testing.T) {
	e := New()
	defer e.Close()
	e.input <- packet{boundary: "old connection", meta: map[string]string{"transport": "serial", "receive_encoding": "gbk"}}
	feed(t, e, []byte("\x81\x40\xd6\xd0\n"))
	e.input <- packet{boundary: "new connection", meta: map[string]string{"transport": "serial"}}
	feed(t, e, []byte("next\n"))
	ctx, cancel := context.WithTimeout(t.Context(), 300*time.Millisecond)
	defer cancel()
	start, err := e.WaitForLog(ctx, Query{Text: "81", Hex: true}, nil, true)
	if err != nil {
		t.Fatal(err)
	}
	// The trail byte looks like '@'. Neither it nor the new session's
	// UTF-8 default should alter the suffix of a retained GBK line.
	if _, err = e.WaitForLog(ctx, Query{Text: "^中$", Regex: true}, &start.Cursor, true); err != nil {
		t.Fatal(err)
	}
}
