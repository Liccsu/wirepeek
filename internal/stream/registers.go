package stream

import (
	"regexp"
	"strconv"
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

// TriggerBuildID accepts only an explicit token on the complete trigger line.
// Do not borrow IDs from boot messages, adjacent faults or previous sessions.
func (c Capture) TriggerBuildID() string {
	return c.triggerHexID("GNU_BUILD_ID=", 16)
}

// TriggerDeviceID reports log evidence only. A probe, USB adapter or network
// endpoint cannot establish the identity of the board that generated a line.
func (c Capture) TriggerDeviceID() string {
	return c.triggerHexID("DEVICE_ID=", 8)
}

func (c Capture) completeTriggerText() string {
	if c.Before < 0 || c.Before >= len(c.Lines) || c.triggerContinued {
		return ""
	}
	l := c.Lines[c.Before]
	if l.ID != c.TriggerID || l.Gap != 0 || l.Continued || !strings.HasSuffix(l.Hex, "0a") ||
		c.Before > 0 && c.Lines[c.Before-1].Continued {
		return ""
	}
	return l.Text
}

func (c Capture) triggerHexID(prefix string, minimum int) string {
	var id string
	for field := range strings.FieldsSeq(c.completeTriggerText()) {
		raw, ok := strings.CutPrefix(field, prefix)
		if !ok {
			continue
		}
		if id != "" || len(raw) < minimum || len(raw) > 128 || len(raw)%2 != 0 || strings.Trim(raw, "0") == "" {
			return ""
		}
		for _, ch := range raw {
			if !(ch >= '0' && ch <= '9' || ch >= 'a' && ch <= 'f' || ch >= 'A' && ch <= 'F') {
				return ""
			}
		}
		id = strings.ToLower(raw)
	}
	return id
}

var pcLabel = regexp.MustCompile(`(?i)\bPC[ \t]*[:=]`)

// TriggerPC requires one complete PC assignment on the physical trigger line.
// Later lines can describe a different fault. LR is not a substitute for PC.
func (c Capture) TriggerPC() (uint32, bool) {
	text := c.completeTriggerText()
	if len(pcLabel.FindAllStringIndex(text, 2)) != 1 {
		return 0, false
	}
	for _, m := range registerAssignment.FindAllStringSubmatchIndex(text, -1) {
		if !strings.EqualFold(text[m[2]:m[3]], "PC") {
			continue
		}
		if m[0] > 0 && !strings.ContainsAny(text[m[0]-1:m[0]], " \t,;([{") ||
			m[1] < len(text) && !strings.ContainsAny(text[m[1]:m[1]+1], " \t,;)]}") {
			return 0, false
		}
		value, err := strconv.ParseUint(text[m[4]+2:m[5]], 16, 32)
		return uint32(value), err == nil
	}
	return 0, false
}
