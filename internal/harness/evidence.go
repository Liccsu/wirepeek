package harness

import (
	"encoding/json"
	"fmt"
	"strconv"
	"strings"

	"github.com/Liccsu/wirepeek/internal/stream"
)

// Keep the trigger and nearby registers in a bounded, local MCP response.
func formatEvidence(c stream.Capture) (string, error) {
	const limit = 128 << 10
	meta, err := json.Marshal(c.Metadata)
	if err != nil {
		return "", err
	}
	header := fmt.Sprintf("trigger=%s trigger_line=%d complete=%t before=%d after=%d reason=%s\nmetadata=%s\n", c.Rule, c.TriggerID, c.Complete, c.Before, c.After, c.Reason, meta)
	if c.Timed {
		span := func(ms *int64) string {
			if ms == nil {
				return "unknown"
			}
			return strconv.FormatInt(*ms, 10)
		}
		header += fmt.Sprintf("timed=true beforeReason=%q beforeMs=%s afterMs=%s\n", c.BeforeReason, span(c.BeforeMS), span(c.AfterMS))
	}
	if len(header) > limit/2 {
		return "", fmt.Errorf("链路元数据超出证据文本上限")
	}
	// Size only the rows near the trigger. The full capture can contain
	// thousands of rows that will never fit into the evidence response.
	lines := c.Lines
	center := c.Before
	if center < 0 || center >= len(lines) || lines[center].ID != c.TriggerID {
		return "", fmt.Errorf("快照触发行与上下文不一致")
	}
	budget := limit - len(header) - 128
	fits := func(l stream.Line) bool {
		// Decimal ID, two spaces, time, text and newline.
		budget -= len(strconv.FormatUint(l.ID, 10)) + len(l.Time) + len(l.Text) + 3
		return budget >= 0
	}
	if !fits(lines[center]) {
		return "", fmt.Errorf("触发行超出证据文本上限")
	}
	left, right := center, center+1
	for left > 0 || right < len(lines) {
		if left > 0 {
			if !fits(lines[left-1]) {
				break
			}
			left--
		}
		if right < len(lines) {
			if !fits(lines[right]) {
				break
			}
			right++
		}
	}
	var result strings.Builder
	result.WriteString(header)
	if left > 0 {
		fmt.Fprintf(&result, "[%d earlier lines omitted]\n", left)
	}
	for _, line := range lines[left:right] {
		fmt.Fprintf(&result, "%d %s %s\n", line.ID, line.Time, line.Text)
	}
	if right < len(lines) {
		fmt.Fprintf(&result, "[%d later lines omitted]\n", len(lines)-right)
	}
	return result.String(), nil
}
