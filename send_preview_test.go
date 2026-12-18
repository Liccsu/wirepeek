package main

import (
	"fmt"
	"strings"
	"testing"

	"github.com/Liccsu/wirepeek/internal/stream"
)

func TestSendPreviewUsesWireEncoder(t *testing.T) {
	// No engine or connected device is needed for a preview.
	term := new(Terminal)
	for _, tc := range []struct{ data, mode, ending, want string }{
		{"status", "ascii", "crlf", "73 74 61 74 75 73 0D 0A"},
		{"中", "ascii", "lf", "E4 B8 AD 0A"},
		{"00\u0085ff 41", "hex", "raw", "00 FF 41"},
		{"", "ascii", "crlf", "0D 0A"},
		{"FF", "hex", "lf", "FF 0A"},
	} {
		p, err := term.PreviewSend(tc.data, tc.mode, tc.ending)
		b, wireErr := stream.Encode(tc.data, tc.mode, tc.ending)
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
