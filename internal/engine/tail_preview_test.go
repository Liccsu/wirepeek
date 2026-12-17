package engine

import (
	"testing"

	"github.com/Liccsu/wirepeek/internal/stream"
)

func TestPreviewDoesNotCommitOrDuplicateTrigger(t *testing.T) {
	for _, end := range []string{"lf", "disconnect"} {
		t.Run(end, func(t *testing.T) {
			e := New()
			defer e.Close()
			f := feed(t, e, []byte("HardFault PC=abc"))
			if f.PartialRule != "HardFault" || len(f.Captures) != 0 {
				t.Fatal(f.PartialRule, f.Captures)
			}
			if p := e.Update(0, 0, 0, true).Frame; p.PartialRule != "" {
				t.Fatal("preview escaped pause")
			}
			if end == "lf" {
				feed(t, e, []byte("\n"))
			}
			e.input <- packet{boundary: "EOF"}
			index, err := e.CaptureIndex()
			if err != nil || index.LastID != 1 || len(index.Captures) != 1 || index.Suppressed != 0 {
				t.Fatal(index, err)
			}
			if e.Snapshot().PartialRule != "" {
				t.Fatal("stale tail preview")
			}
		})
	}
}

func TestTailPreviewCanBeRetracted(t *testing.T) {
	e := New()
	defer e.Close()
	if err := e.Rules([]stream.Rule{{Name: "Check", Pattern: "^FAIL$"}}); err != nil {
		t.Fatal(err)
	}
	if f := feed(t, e, []byte("FAIL")); f.PartialRule != "Check" {
		t.Fatal(f.PartialRule)
	}
	if f := feed(t, e, []byte("SAFE")); f.PartialRule != "" {
		t.Fatal(f.PartialRule)
	}
	if f := feed(t, e, []byte("\n")); len(f.Captures) != 0 {
		t.Fatal(f.Captures)
	}
}
