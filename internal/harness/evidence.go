package harness

import (
	"encoding/json"
	"fmt"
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
	if len(header) > limit/2 {
		return "", fmt.Errorf("链路元数据超出证据文本上限")
	}
	lines := make([]string, len(c.Lines))
	center := 0
	for i, l := range c.Lines {
		lines[i] = fmt.Sprintf("%d %s %s\n", l.ID, l.Time, l.Text)
		if l.ID == c.TriggerID {
			center = i
		}
	}
	left, right := center, center
	budget := limit - len(header) - 128
	for left > 0 || right < len(lines) {
		if right < len(lines) {
			if len(lines[right]) > budget {
				break
			}
			budget -= len(lines[right])
			right++
		}
		if left > 0 {
			if len(lines[left-1]) > budget {
				break
			}
			left--
			budget -= len(lines[left])
		}
	}
	var result strings.Builder
	result.WriteString(header)
	if left > 0 {
		fmt.Fprintf(&result, "[%d earlier lines omitted]\n", left)
	}
	for _, line := range lines[left:right] {
		result.WriteString(line)
	}
	if right < len(lines) {
		fmt.Fprintf(&result, "[%d later lines omitted]\n", len(lines)-right)
	}
	return result.String(), nil
}
