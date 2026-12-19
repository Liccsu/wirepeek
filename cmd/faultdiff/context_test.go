package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/Liccsu/wirepeek/internal/stream"
)

func window(rows ...string) stream.Capture {
	c := stream.Capture{Before: len(rows), TriggerID: uint64(len(rows) + 1)}
	for i, text := range append(rows, "HardFault PC=0x1000") {
		l := stream.MakeLineAt(uint64(i+1), []byte(text+"\n"), false, "")
		l.Level = "forged"
		c.Lines = append(c.Lines, l)
	}
	return c
}

func TestContextOrder(t *testing.T) {
	a := historyOf(window("error A", "info", "warn B", "error A", "error old"), 10)
	b := historyOf(window("error A", "error new", "error A", "warn B"), 10)
	delta := diffEvents(a, b)
	if a.Scanned != 5 || len(a.Events) != 4 || a.Events[0].Level != "error" || a.Events[1].ID != 3 || delta.Order != "different" || !slices.Equal(delta.BeforeOnly, []uint64{5}) || !slices.Equal(delta.AfterOnly, []uint64{2}) {
		t.Fatal(a, b, delta)
	}
	if diffEvents(a, a).Order != "same" {
		t.Fatal("same order")
	}
	c := historyOf(window("error A", "warn B"), 10)
	if diffEvents(a, c).Order != "ambiguous" {
		t.Fatal("unequal multiplicities")
	}
	if diffEvents(historyOf(window(), 10), c).Order != "insufficient" {
		t.Fatal("empty observation")
	}
}

func TestContextBoundaries(t *testing.T) {
	for _, tc := range []struct {
		reason string
		change func(*stream.Capture)
		count  int
	}{
		{"gap", func(c *stream.Capture) { c.Lines[2].Gap = 10 }, 0},
		{"session", func(c *stream.Capture) { c.Lines[2].Session = "new" }, 0},
		{"session", func(c *stream.Capture) { c.Lines[1].Session = "new" }, 1},
		{"fragment", func(c *stream.Capture) { c.Lines[0].Continued = true }, 0},
		{"gap", func(c *stream.Capture) { c.Lines[0].Gap = 10 }, 1},
		{"fragment", func(c *stream.Capture) { c.Metadata = map[string]string{"trigger_prefix_missing": "true"} }, 0},
		{"unknown_prefix", func(c *stream.Capture) {
			for i := range c.Lines {
				c.Lines[i].ID += 10
			}
			c.TriggerID += 10
		}, 1},
	} {
		c := window("error old", "warn B")
		tc.change(&c)
		h := historyOf(c, 10)
		if h.Stop != tc.reason || len(h.Events) != tc.count {
			t.Error(tc.reason, h)
		}
	}
	c := window("error old", "warn B")
	h := historyOf(c, 1)
	if h.Stop != "limit" || h.Scanned != 1 || len(h.Events) != 1 || h.Events[0].ID != 2 {
		t.Fatal(h)
	}
}

func TestContextOptIn(t *testing.T) {
	a, x := inputs(t, 0x1000, "PC=0x1004", "HardFault", "")
	args := []string{"-before", a, "-before-elf", x, "-after", a, "-after-elf", x}
	for _, n := range []string{"0", "1", "08", "100", "101", "-1", "0x10"} {
		var out bytes.Buffer
		err := run(t.Context(), append(args, "-context", n), &out)
		if n == "101" || n == "-1" || n == "0x10" {
			if err == nil || out.Len() > 0 {
				t.Fatal(n)
			}
			continue
		}
		if err != nil || strings.Contains(out.String(), `"events"`) != (n != "0") {
			t.Fatal(n, err, out.String())
		}
	}
}

func TestContextByteIdentity(t *testing.T) {
	var all []*history
	for _, u := range []byte{0xff, 0xfe} {
		c := window("x")
		c.Lines[0] = stream.MakeLineAt(1, append([]byte("warn "+strings.Repeat("温", 100)), u, '\n'), false, "")
		all = append(all, historyOf(c, 10))
	}
	b, _ := json.Marshal(all)
	if bytes.Contains(b, []byte(strings.Repeat("温", 100))) || len(diffEvents(all[0], all[1]).BeforeOnly) != 1 {
		t.Fatal("must compare full bytes, cap preview")
	}
}

func TestContextPreviewIsExplicitAndSeparate(t *testing.T) {
	file, image := inputs(t, 0x1000, "PC=0x1004", "HardFault", "")
	c := window("warn DEVICE_ID=1234abcd\u202e marker")
	c.ID = 1
	c.Rule = "HardFault"
	c.Lines[c.Before].Trigger = 1
	c.Lines[c.Before].Level = "error"
	payload, err := json.Marshal(c.WithRegisterHints())
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(file, payload, 0600); err != nil {
		t.Fatal(err)
	}
	args := []string{"-before", file, "-after", file, "-before-elf", image, "-after-elf", image}
	var output bytes.Buffer
	if err = run(t.Context(), args, &output); err != nil || strings.Contains(output.String(), "1234abcd") {
		t.Fatal(err, output.String())
	}
	output.Reset()
	dest := filepath.Join(t.TempDir(), "review.json")
	if err = run(t.Context(), append(args, "-context", "010", "-decision", "same", "-save-review", dest), &output); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(output.String(), "1234abcd") || strings.Contains(output.String(), "\u202e") {
		t.Fatal(output.String())
	}
	data, err := os.ReadFile(dest)
	if err != nil || bytes.Contains(data, []byte("1234abcd")) {
		t.Fatal(err)
	}
}
