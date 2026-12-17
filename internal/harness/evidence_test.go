package harness

import (
	"strings"
	"testing"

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
