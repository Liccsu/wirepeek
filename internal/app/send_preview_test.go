package app

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/Liccsu/wirepeek/internal/engine"
	"github.com/Liccsu/wirepeek/internal/stream"
	"github.com/Liccsu/wirepeek/internal/transport"
)

func TestSendPreviewUsesWireEncoder(t *testing.T) {
	// No engine or connected device is needed for a preview.
	term := new(Terminal)
	for _, tc := range []struct{ data, mode, ending, want string }{
		{"{\n  \"n\": 1\n}", "ascii", "raw", "7B 0A 20 20 22 6E 22 3A 20 31 0A 7D"},
		{"中\n文", "gbk", "crlf", "D6 D0 0A CE C4 0D 0A"},
		{"status", "ascii", "crlf", "73 74 61 74 75 73 0D 0A"},
		{"中文", "gbk", "crlf", "D6 D0 CE C4 0D 0A"},
		{"🧪", "gb18030", "raw", "95 30 E2 38"},
		{"中", "ascii", "lf", "E4 B8 AD 0A"},
		{"00\u0085ff 41", "hex", "raw", "00 FF 41"},
		{"", "ascii", "crlf", "0D 0A"},
		{"FF", "hex", "lf", "FF 0A"},
	} {
		p, err := term.PreviewSend(tc.data, tc.mode, tc.ending)
		b, wireErr := stream.Encode(tc.data, tc.mode, tc.ending)
		n, sizeErr := term.SendLength(tc.data, tc.mode, tc.ending)
		if sizeErr != nil || n != p.Bytes {
			t.Fatal(tc, n, sizeErr)
		}
		if err != nil || wireErr != nil || p.Hex != tc.want || p.Bytes != len(b) || p.Hex != fmt.Sprintf("% X", b) {
			t.Fatal(tc, p, err, wireErr)
		}
	}
	limit := strings.Repeat("X", 65536)
	p, err := term.PreviewSend(limit, "ascii", "crlf")
	if err != nil || p.Bytes != 65538 || len(p.Hex) != 3*p.Bytes-1 || !strings.HasSuffix(p.Hex, "58 0D 0A") {
		t.Fatal(p.Bytes, err)
	}
	for _, data := range []string{"", "a", "\ufeffFF", "xx", limit + "0"} {
		if _, err := term.PreviewSend(data, "hex", "raw"); err == nil {
			t.Fatal("invalid input accepted")
		}
	}
}

func TestCRCPreviewMatchesWire(t *testing.T) {
	link, peer := net.Pipe()
	defer peer.Close()
	term := &Terminal{core: engine.NewWithOpen(func(context.Context, transport.Config, func(transport.Status)) (transport.Link, error) {
		return link, nil
	})}
	defer term.core.Close()
	if err := term.Connect(transport.Config{Kind: "tcp-client", Address: "127.0.0.1:1234", ReconnectMS: 1000}); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(3 * time.Second)
	for term.core.Poll(0).Status.State != "CONNECTED" {
		if time.Now().After(deadline) {
			t.Fatal("connection timeout")
		}
		time.Sleep(time.Millisecond)
	}
	if err := link.SetWriteDeadline(deadline); err != nil {
		t.Fatal(err)
	}
	if err := peer.SetDeadline(deadline); err != nil {
		t.Fatal(err)
	}
	id := term.Poll(0, 0, 0, false).ConnectionID
	block := "{\n  \"name\": \"测试\"\n}"
	for suffix, tail := range map[string]string{"raw": "", "lf": "\n", "crlf": "\r\n"} {
		want := block + tail
		done := make(chan error, 1)
		go func() { done <- term.Send(id, block, "ascii", suffix) }()
		wire := make([]byte, len(want))
		if _, err := io.ReadFull(peer, wire); err != nil {
			t.Fatal(err)
		}
		if err := <-done; err != nil || string(wire) != want {
			t.Fatalf("multiline %s: %q, %v", suffix, wire, err)
		}
	}
	end := 12
	for _, tc := range []struct {
		data, mode, ending string
		crc                stream.CRC16Modbus
		want               string
	}{
		{"中123456789", "gbk", "raw", stream.CRC16Modbus{Order: "big", Start: 2}, "D6 D0 31 32 33 34 35 36 37 38 39 4B 37"},
		{"01 03 00 00 00 0A", "hex", "raw", stream.CRC16Modbus{Order: "little"}, "01 03 00 00 00 0A C5 CD"},
		{"中123456789", "ascii", "crlf", stream.CRC16Modbus{Order: "big", Start: 3, End: &end}, "E4 B8 AD 31 32 33 34 35 36 37 38 39 0D 0A 4B 37"},
	} {
		p, err := term.PreviewSendCRC(tc.data, tc.mode, tc.ending, tc.crc)
		if err != nil || p.Hex != tc.want {
			t.Fatal(p, err)
		}
		done := make(chan error, 1)
		go func() { done <- term.SendCRC(id, tc.data, tc.mode, tc.ending, tc.crc) }()
		wire := make([]byte, p.Bytes)
		if _, err := io.ReadFull(peer, wire); err != nil {
			t.Fatal(err)
		}
		if err := <-done; err != nil || fmt.Sprintf("% X", wire) != p.Hex {
			t.Fatal(wire, p, err)
		}
	}
	if err := term.Send(id, "🧪", "gbk", "lf"); err == nil {
		t.Fatal("unsupported character sent")
	}
	for _, bad := range []stream.CRC16Modbus{{}, {Order: "little", Start: 1}, {Order: "big", End: &end}} {
		if _, err := term.PreviewSendCRC("x", "ascii", "raw", bad); err == nil {
			t.Fatal("invalid preview")
		}
		if err := term.SendCRC(id, "x", "ascii", "raw", bad); err == nil {
			t.Fatal("invalid send")
		}
	}
	if err := peer.SetReadDeadline(time.Now().Add(15 * time.Millisecond)); err != nil {
		t.Fatal(err)
	}
	if n, err := peer.Read(make([]byte, 1)); n != 0 || !errors.Is(err, os.ErrDeadlineExceeded) {
		t.Fatal(n, err)
	}
}

type desktopSendLog struct {
	net.Conn
	frames []string
}

func (l *desktopSendLog) Write(b []byte) (int, error) {
	l.frames = append(l.frames, fmt.Sprintf("% X", b))
	return len(b), nil
}

func TestDesktopSendReplacedLink(t *testing.T) {
	a, first := net.Pipe()
	b, second := net.Pipe()
	defer first.Close()
	defer second.Close()
	old, next := &desktopSendLog{Conn: a}, &desktopSendLog{Conn: b}
	links := []*desktopSendLog{old, next}
	term := &Terminal{core: engine.NewWithOpen(func(context.Context, transport.Config, func(transport.Status)) (transport.Link, error) {
		l := links[0]
		links = links[1:]
		return l, nil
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
	prev := open()
	if err := term.Disconnect(term.Poll(0, 0, 0, false).SessionID); err != nil {
		t.Fatal(err)
	}
	current := open()
	if current == prev {
		t.Fatal("reused connection ID")
	}
	crc := stream.CRC16Modbus{Order: "little"}
	plain := func(id uint64) error { return term.Send(id, "abc", "ascii", "lf") }
	checked := func(id uint64) error { return term.SendCRC(id, "01 03 00 00 00 0A", "hex", "raw", crc) }
	for _, id := range []uint64{prev, 0} {
		firstErr, secondErr := plain(id), checked(id)
		if firstErr == nil || secondErr == nil {
			t.Errorf("accepted connection %d", id)
		}
	}
	if len(old.frames) != 0 || len(next.frames) != 0 {
		t.Fatal(old.frames, next.frames)
	}
	if err := plain(current); err != nil {
		t.Fatal(err)
	}
	if err := checked(current); err != nil {
		t.Fatal(err)
	}
	if len(next.frames) != 2 || next.frames[0] != "61 62 63 0A" || next.frames[1] != "01 03 00 00 00 0A C5 CD" {
		t.Fatal(next.frames)
	}
}
