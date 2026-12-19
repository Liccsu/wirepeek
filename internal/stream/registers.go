package stream

import (
	"regexp"
	"strings"
)

// RegisterHint is a textual observation, not a validated register or symbol.
type RegisterHint struct {
	CortexM4 *CortexM4Status `json:"cortexM4,omitempty"`
	LineID   uint64          `json:"lineId"`
	Name     string          `json:"name"`
	Value    string          `json:"value"`
}

var registerAssignment = regexp.MustCompile(`(?i)\b(PC|LR|CFSR|BFAR)[ \t]*[:=][ \t]*(0x[0-9a-f]{1,8})\b`)

// WithRegisterHints runs on the detail reader, outside the ingest worker.
// Examine the trigger and at most 30 following segments, even in timed captures.
func (c Capture) WithRegisterHints() Capture {
	c.RegisterHints = nil
	c.MoreRegisters = false
	if c.Before < 0 || c.Before >= len(c.Lines) || c.Lines[c.Before].ID != c.TriggerID {
		return c
	}
	const limit = 16
	for i := c.Before; i < min(len(c.Lines), c.Before+31); i++ {
		line := c.Lines[i]
		if i > c.Before && (line.Gap != 0 || line.Session != "") {
			break
		}
		fromPrevious := (i == c.Before && c.triggerContinued) || (i > 0 && c.Lines[i-1].Continued)
		// At most two matches can touch artificial segment edges.
		for _, m := range registerAssignment.FindAllStringSubmatchIndex(line.Text, limit+3) {
			if (line.Continued && m[1] == len(line.Text)) || (m[0] == 0 && fromPrevious) {
				continue
			}
			if len(c.RegisterHints) == limit {
				c.MoreRegisters = true
				return c
			}
			hint := RegisterHint{LineID: line.ID, Name: strings.ToUpper(line.Text[m[2]:m[3]]), Value: line.Text[m[4]:m[5]]}
			if hint.Name == "CFSR" {
				hint.CortexM4 = cortexM4Status(hint.Value)
			}
			c.RegisterHints = append(c.RegisterHints, hint)
		}
	}
	return c
}
