package engine

import (
	"encoding/hex"
	"strings"
	"testing"

	"github.com/Liccsu/wirepeek/internal/stream"
)

func TestExchangeFailureScope(t *testing.T) {
	e := New()
	defer e.Close()
	feed(t, e, []byte("HardFault\nsecret> "))
	start, err := e.CaptureIndex()
	if err != nil || start.LastID != 1 {
		t.Fatal(start, err)
	}
	if f := e.exchangeFailure(start); f.Unavailable || len(f.Recent) != 0 || f.Triggered != 0 {
		t.Fatal(f)
	}
	feed(t, e, []byte("reply\r\nHardFault\n\x00\xff"))
	f := e.exchangeFailure(start)
	if f.Unavailable || f.Truncated || len(f.Recent) != 3 || f.Recent[0].Text != "reply" || f.Recent[0].Hex != "7265706c790d0a" || !f.Recent[2].Partial || f.Recent[2].Hex != "00ff" || f.Triggered != 1 || len(f.Captures) != 1 || f.Captures[0].ID != 2 {
		t.Fatal(f)
	}
	if err := e.Clear(); err != nil {
		t.Fatal(err)
	}
	feed(t, e, []byte("unrelated\n"))
	if stale := e.exchangeFailure(start); !stale.Unavailable || len(stale.Recent) != 0 || len(stale.Captures) != 0 {
		t.Fatal(stale)
	}
}

func TestExchangeFailureBoundedAndSplit(t *testing.T) {
	e := New()
	defer e.Close()
	feed(t, e, []byte(strings.Repeat("a", stream.MaxLineBytes-2)+"\xe4"))
	start, err := e.CaptureIndex()
	if err != nil {
		t.Fatal(err)
	}
	feed(t, e, []byte("\xb8\xadOK\n"))
	f := e.exchangeFailure(start)
	if len(f.Recent) != 1 || f.Recent[0].Hex != hex.EncodeToString([]byte("\xb8\xadOK\n")) || f.Recent[0].Text != "OK" {
		t.Fatal(f)
	}
	feed(t, e, []byte(strings.Repeat("HardFault\n", 9)+"tail"))
	f = e.exchangeFailure(start)
	if !f.Truncated || len(f.Recent) != 4 || f.Recent[3].Text != "tail" || f.Triggered != 4 || f.Suppressed != 5 {
		t.Fatal(f)
	}
}

func TestExchangeFailureFinalFragmentAndGap(t *testing.T) {
	e := New()
	defer e.Close()
	start, err := e.CaptureIndex()
	if err != nil {
		t.Fatal(err)
	}
	feed(t, e, []byte{0xe4})
	if f := e.exchangeFailure(start); len(f.Recent) != 1 || !f.Recent[0].Partial || f.Recent[0].Text != "" || f.Recent[0].Hex != "e4" {
		t.Fatal(f)
	}
	e.input <- packet{boundary: "disconnect"}
	if f := e.exchangeFailure(start); len(f.Recent) != 1 || f.Recent[0].Partial || f.Recent[0].Text != "�" || f.Recent[0].Hex != "e4" {
		t.Fatal(f)
	}
	e.input <- packet{gap: 12, data: []byte("other\n")}
	if f := e.exchangeFailure(start); !f.Unavailable || len(f.Recent) > 0 {
		t.Fatal(f)
	}
}

func TestExchangeFailureEvictionKeepsTotals(t *testing.T) {
	e := New()
	defer e.Close()
	start, err := e.CaptureIndex()
	if err != nil {
		t.Fatal(err)
	}
	feed(t, e, []byte(strings.Repeat("HardFault\n"+strings.Repeat("ok\n", 30), 25)+strings.Repeat("ok\n", 10030)))
	f := e.exchangeFailure(start)
	if f.Triggered != 25 || len(f.Captures) != 16 || f.Captures[0].ID != 10 || len(f.Recent) != recentLimit || !f.Truncated {
		t.Fatal(f)
	}
}
