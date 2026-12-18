package harness

import (
	"encoding/hex"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Liccsu/wirepeek/internal/engine"
	"github.com/Liccsu/wirepeek/internal/stream"
)

func TestEvidencePreservesFaultWhenContextIsLong(t *testing.T) {
	c := stream.Capture{Rule: "HardFault", TriggerID: 101, Complete: true, Before: 100, After: 30}
	for i := 1; i <= 131; i++ {
		line := strings.Repeat("x", 4095)
		if i == 101 {
			line = "HardFault PC=0x12345678"
		}
		if i == 102 {
			line = "CFSR=0x81"
		}
		c.Lines = append(c.Lines, stream.Line{ID: uint64(i), Text: line})
	}
	got, err := formatEvidence(c)
	if err != nil || len(got) > 128<<10 || !strings.Contains(got, "PC=0x12345678") || !strings.Contains(got, "CFSR=0x81") || !strings.Contains(got, "lines omitted") {
		t.Fatalf("truncated evidence lost trigger: %d %v", len(got), err)
	}
}

func TestTimedEvidenceReportsCoverage(t *testing.T) {
	zero := int64(0)
	c := stream.Capture{Rule: "HardFault", TriggerID: 2, Complete: true, Timed: true, BeforeReason: "byte limit", Before: 1, BeforeMS: &zero,
		Lines: []stream.Line{{ID: 1, Text: "boot"}, {ID: 2, Text: "HardFault"}}}
	got, err := formatEvidence(c)
	if err != nil || !strings.Contains(got, "timed=true beforeReason=\"byte limit\" beforeMs=0 afterMs=unknown") {
		t.Fatal(got, err)
	}
	c.Timed = false
	got, err = formatEvidence(c)
	if err != nil || strings.Contains(got, "timed=") {
		t.Fatal(got, err)
	}
}

func TestTimedEvidenceFullExport(t *testing.T) {
	l := listen(t)
	o := options(t)
	o.Engine = engine.NewTimed()
	t.Cleanup(o.Engine.Close)
	f := start(t, o)
	f.call("connect", fields{"kind": "tcp-client", "address": l.Addr().String()})
	conn := accept(t, l)
	// One extra line before the window, including invalid UTF-8 in retained rows.
	data := "discard\n" + strings.Repeat("\xff\n", 8192) + "HardFault\n" + strings.Repeat("x\n", 4096)
	if _, err := io.WriteString(conn, data); err != nil {
		t.Fatal(err)
	}
	hit := f.call("wait_for_capture", nil)
	if hit["complete"] != true || hit["beforeReason"] != "line limit" || hit["after"] != float64(4096) {
		t.Fatal(hit)
	}
	ev := f.call("get_evidence", fields{"id": 1})["evidence"].(string)
	if len(ev) > 128<<10 || !strings.Contains(ev, "HardFault\n") || !strings.Contains(ev, "earlier lines omitted") || !strings.Contains(ev, "later lines omitted") {
		t.Fatal("trigger or omission missing", len(ev))
	}
	last := f.call("get_capture", fields{"id": 1, "offset": 12288, "includeHex": true})
	if last["total"] != float64(12289) || last["nextOffset"] != last["total"] || last["more"] != false {
		t.Fatal(last)
	}
	f.call("export_capture", fields{"id": 1, "name": "full.json"})
	b, err := os.ReadFile(filepath.Join(o.Root, "full.json"))
	if err != nil {
		t.Fatal(err)
	}
	var c stream.Capture
	if err := json.Unmarshal(b, &c); err != nil {
		t.Fatal(err)
	}
	if len(c.Lines) != 12289 || !c.Timed || !c.Complete || c.Before != 8192 || c.After != 4096 || c.BeforeReason != "line limit" || c.Lines[c.Before].ID != c.TriggerID {
		t.Fatal(c.Before, c.After, c.BeforeReason)
	}
	var raw strings.Builder
	for i, line := range c.Lines {
		if line.ID != uint64(i+2) {
			t.Fatal(i, line.ID)
		}
		raw.WriteString(line.Hex)
	}
	if raw.String() != hex.EncodeToString([]byte(strings.TrimPrefix(data, "discard\n"))) {
		t.Fatal("exported bytes differ")
	}
}

func TestEvidenceRejectsMissingOrOversizedTrigger(t *testing.T) {
	for _, c := range []stream.Capture{
		{TriggerID: 2, Lines: []stream.Line{{ID: 1}}},
		{TriggerID: 1, Before: 1, Lines: []stream.Line{{ID: 1}}},
		{TriggerID: 1, Lines: []stream.Line{{ID: 1, Text: strings.Repeat("x", 128<<10)}}},
	} {
		if got, err := formatEvidence(c); err == nil || got != "" {
			t.Fatal("invalid trigger accepted")
		}
	}
}
