package main

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Liccsu/wirepeek/internal/stream"
)

func TestTargetEvidence(t *testing.T) {
	const fields = "DEVICE_ID=abcd1234 GNU_BUILD_ID=6162636465666768"
	file, image := inputs(t, 0x1000, "", "HardFault", fields)
	rx := filepath.Join(filepath.Dir(file), "rx.raw")
	for _, test := range []struct {
		name, labels, want string
		before, after      int
		timed              bool
	}{
		{"no pc", fields, "consistent", 100, 30, false},
		{"silent timed", fields, "consistent", 1, 0, true},
		{"missing device", "GNU_BUILD_ID=6162636465666768", "insufficient", 100, 30, false},
		{"missing build", "DEVICE_ID=abcd1234", "insufficient", 100, 30, false},
		{"two devices", fields + " DEVICE_ID=abcd1234", "insufficient", 100, 30, false},
		{"two builds", fields + " GNU_BUILD_ID=0000000000000011", "insufficient", 100, 30, false},
		{"same build twice", fields + " GNU_BUILD_ID=6162636465666768", "insufficient", 100, 30, false},
		{"split ID", "DEVICE_ID=abcd 1234 GNU_BUILD_ID=6162636465666768", "insufficient", 100, 30, false},
		{"unicode ID", "DEVICE_ID=abcd１２３４ GNU_BUILD_ID=6162636465666768", "insufficient", 100, 30, false},
		{"prefix missing", fields, "insufficient", 100, 30, false},
		{"at duration", fields, "consistent", 1, 1, true},
		{"long before", fields, "insufficient", 1, 1, true},
		{"long after", fields, "insufficient", 1, 1, true},
		{"delta exceeds span", fields, "insufficient", 1, 0, true},
		{"delta overflow", fields, "insufficient", 1, 2, true},
		{"rounded delta", fields, "consistent", 1, 2, true},
		{"impossible rounding", fields, "insufficient", 1, 2, true},
		{"capacity", fields, "consistent", 256, 128, true},
		{"over history", fields, "insufficient", 256, 128, true},
		{"over postlude", fields, "insufficient", 256, 128, true},
		{"short history", fields, "insufficient", 99, 30, false},
		{"short tail", fields, "insufficient", 100, 29, false},
		{"gap", fields, "insufficient", 100, 30, false},
		{"boundary", fields, "insufficient", 100, 30, false},
		{"timed cutoff", fields, "insufficient", 1, 0, true},
		{"missing clock", fields, "insufficient", 1, 0, true},
		{"continued", fields, "insufficient", 100, 30, false},
		{"unterminated", fields, "insufficient", 100, 30, false},
		{"extra raw", fields, "conflict", 100, 30, false},
		{"missing raw byte", fields, "conflict", 100, 30, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			c := stream.Capture{Rule: "HardFault", ID: 1, TriggerID: uint64(test.before + 1),
				Before: test.before, After: test.after, Complete: test.timed || test.after == 30, Timed: test.timed}
			if test.timed {
				c.TriggeredAt = "2026-12-21T12:00:00Z"
				c.BeforeMS = new(int64)
				if c.After > 0 {
					c.AfterMS = new(int64)
				}
			}
			var raw []byte
			for i := 0; i <= c.Before+c.After; i++ {
				text := "ok\n"
				if c.Before == 256 {
					// 2692 text + 5386 hex + 2 stamp + 112 overhead = 8192.
					text = strings.Repeat("a", 2692) + "\n"
				}
				if i == c.Before {
					text = "HardFault " + test.labels + "\n"
				}
				continued := test.name == "continued" && i == c.Before-1
				if continued || test.name == "unterminated" && i == c.Before+c.After {
					text = text[:len(text)-1]
				}
				raw = append(raw, text...)
				c.Lines = append(c.Lines, stream.MakeLineAt(uint64(i+1), []byte(text), continued, ""))
			}
			c.Lines[c.Before].Trigger = c.ID
			if c.Before == 256 {
				for i := range c.Lines {
					c.Lines[i].Time = "ts"
				}
			}
			switch test.name {
			case "over history":
				c.Lines[0].Time += "x"
			case "over postlude":
				c.Lines[c.Before+1].Time += "x"
			case "prefix missing":
				c.Metadata = map[string]string{"trigger_prefix_missing": "true"}
			case "at duration":
				*c.BeforeMS, *c.AfterMS = 2000, 999
			case "long before":
				*c.BeforeMS = 2001
			case "long after":
				*c.AfterMS = 1000
			case "delta exceeds span":
				c.Lines[1].HasDelta, c.Lines[1].DeltaMS = true, 2001
			case "delta overflow", "rounded delta", "impossible rounding":
				c.Lines[2].HasDelta, c.Lines[3].HasDelta = true, true
				c.Lines[3].DeltaMS = 1
				*c.AfterMS = 2
				if test.name == "delta overflow" {
					c.Lines[2].DeltaMS = ^uint32(0)
				}
				if test.name == "impossible rounding" {
					*c.AfterMS = 3
				}
			case "gap":
				c.Lines[3].Gap = 1
			case "boundary":
				c.Lines[17].Session = "other"
			case "timed cutoff":
				c.BeforeReason = "byte limit"
			case "missing clock":
				c.TriggeredAt = ""
			case "extra raw":
				raw = append(raw, '\n')
			case "missing raw byte":
				raw = raw[:len(raw)-1]
			}
			data, err := json.Marshal(c)
			if err != nil || os.WriteFile(file, data, 0600) != nil || os.WriteFile(rx, raw, 0600) != nil {
				t.Fatal("fixture")
			}
			var out bytes.Buffer
			err = run(t.Context(), []string{"check-target", "-device-id", "ABCD1234", "--", file, rx, image}, &out)
			var r targetReport
			if json.Unmarshal(out.Bytes(), &r) != nil || r.Outcome != test.want || (err == nil) != (test.want == "consistent") {
				t.Fatal(out.String(), err)
			}
		})
	}
}

func TestTargetRejectsInvalidInput(t *testing.T) {
	file, image := inputs(t, 0x1000, "", "HardFault", "")
	rx := filepath.Join(filepath.Dir(file), "rx.raw")
	f, err := os.Create(rx)
	if err != nil || f.Truncate(16<<20+1) != nil || f.Close() != nil {
		t.Fatal("fixture")
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	var out bytes.Buffer
	args := []string{"check-target", "-device-id", "abcd1234", "--", file, rx, image}
	if run(ctx, args, &out) == nil || run(t.Context(), args, &out) == nil || out.Len() != 0 {
		t.Fatal("cancelled or oversized")
	}
	if err := os.WriteFile(rx, []byte("test"), 0600); err != nil {
		t.Fatal(err)
	}
	if run(t.Context(), append([]string{"check-target", "-device-id", "01020304"}, args[1:]...), &out) == nil || out.Len() != 0 {
		t.Fatal("duplicate device")
	}
	for _, id := range []string{"", "00000000", "abcdefg", "ABCD1234 ", "abcd12345", "zzzzzzzz", "abcd１２３４", "abcd 1234"} {
		args[2] = id
		if run(t.Context(), args, &out) == nil || out.Len() != 0 {
			t.Fatal(id)
		}
	}
}
