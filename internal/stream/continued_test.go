package stream

import (
	"strings"
	"testing"
)

func TestBuiltinsCrossContinuedFragments(t *testing.T) {
	for _, tc := range []struct{ word, rule string }{
		{"HardFault", "HardFault"}, {"Kernel PANIC", "Kernel panic"},
		{"aſſertion_failed", "assert failed"}, {"Guru Meditation", "Guru Meditation"}, {"Watchdog", "Watchdog"},
	} {
		for cut := range tc.word {
			if cut == 0 {
				continue
			}
			d, err := NewDetector(DefaultRules)
			if err != nil {
				t.Fatal(err)
			}
			var f Framer
			var id uint64
			emit := func(b []byte, continued bool) {
				id++
				d.Add(MakeLine(id, b, continued), nil)
			}
			f.Feed([]byte(strings.Repeat("a", MaxLineBytes-cut)+tc.word), emit)
			for i := 0; i < 2; i++ {
				if name := d.Preview(f.Preview()); name != tc.rule || len(d.Captures()) != 0 {
					t.Fatalf("%q split at %d: preview=%q", tc.word, cut, name)
				}
			}
			f.Feed([]byte("\nnext\n"), emit)
			c := d.Captures()
			if len(c) != 1 || c[0].Rule != tc.rule || c[0].TriggerID != 2 || c[0].Before != 1 || c[0].After != 1 || !c[0].Lines[0].Continued {
				t.Fatalf("%q split at %d: wrong capture (count=%d)", tc.word, cut, len(c))
			}
		}
	}
}

func TestContinuedTriggerBoundaries(t *testing.T) {
	for _, tc := range []struct {
		left, right, boundary string
		continued             bool
	}{
		{"Hard", "Fault", "Target reset", true},
		{"Hard", "Fault", "INGEST_GAP", true},
		{"Hard", "Fault", "new connection", true},
		{"Hard", "Fault", "rules", true},
		{"Hard\n", "Fault", "", false},
		{"Hard\r", "Fault", "", true},
		{"HardFault", "ok", "", true},
	} {
		d, _ := NewDetector(DefaultRules)
		d.Add(MakeLine(1, []byte(tc.left), tc.continued), nil)
		switch tc.boundary {
		case "rules":
			if err := d.SetRules(DefaultRules); err != nil {
				t.Fatal(err)
			}
		case "":
		default:
			d.Boundary(tc.boundary)
		}
		if d.Preview(tc.right) != "" || d.Add(MakeLine(2, []byte(tc.right), false), nil) != 0 {
			t.Fatalf("spurious second trigger: %+v", tc)
		}
	}
}

func TestContinuedTriggerCustomRules(t *testing.T) {
	rules := append([]Rule{{"custom", "HardFault"}, {"anchored", "^ok$"}}, DefaultRules...)
	d, err := NewDetector(rules)
	if err != nil {
		t.Fatal(err)
	}
	d.Add(MakeLine(1, []byte("Hard"), true), nil)
	if d.Preview("Fault") != "HardFault" || d.Preview("ok") != "anchored" {
		t.Fatal("custom regex crossed a split or lost its anchor")
	}
	d.Add(MakeLine(2, []byte("Fault"), false), nil)
	if d.Preview("Fault") != "" {
		t.Fatal("stale overlap")
	}
	d.Add(MakeLine(3, []byte("HardFault Hard"), true), nil)
	if d.Preview("Fault") != "HardFault" {
		t.Fatal("earlier trigger hid later split match")
	}
}
