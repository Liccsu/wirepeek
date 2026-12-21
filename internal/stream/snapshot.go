package stream

import (
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"io"
	"reflect"
	"strings"
	"time"
)

// MaxSnapshotBytes includes indentation, escaped text, HEX and annotations.
// A timed capture retains at most 2 MiB of history and 1 MiB of postlude.
const MaxSnapshotBytes = 16 << 20
const maxWindow = timedHistoryLines + 1 + timedAfterLines
const maxExactID = 1<<53 - 1 // Desktop numbers must round-trip through JavaScript.

var errSnapshot = errors.New("快照格式无效或证据不一致，请选择 WirePeek 导出的完整快照 JSON")

// Bound collection sizes before unmarshaling: a small array of nulls can
// otherwise expand into millions of Line values. Reject duplicate keys too.
func checkShape(ctx context.Context, data []byte) error {
	d := jsontext.NewDecoder(bytes.NewReader(data))
	if d.PeekKind() != '{' {
		return errSnapshot
	}
	required := map[string]bool{"id": true, "rule": true, "triggerId": true, "lines": true, "before": true, "after": true, "complete": true, "triggeredAt": true}
	for tokens := 0; tokens < maxWindow*36+4096; tokens++ {
		if tokens%256 == 0 && ctx.Err() != nil {
			return ctx.Err()
		}
		t, e := d.ReadToken()
		if e != nil {
			return errSnapshot
		}
		level := d.StackDepth()
		if level == 0 {
			if _, err := d.ReadToken(); err == io.EOF && len(required) == 0 {
				return nil
			}
			return errSnapshot
		}
		if level > 6 {
			return errSnapshot
		}
		kind, n := d.StackIndex(level)
		if kind == '{' && n > 128 || kind == '[' && (n > maxWindow || level > 2 && n > 32) {
			return errSnapshot
		}
		if level == 1 && n%2 == 1 {
			key := t.String()
			if required[key] {
				if d.PeekKind() == 'n' {
					return errSnapshot
				}
				delete(required, key)
			}
		}
	}
	return errSnapshot
}

// DecodeSnapshot reads exported evidence in isolation. Never feed the bytes
// back into the live detector, assign new timestamps or follow metadata paths.
func DecodeSnapshot(ctx context.Context, data []byte) (Capture, error) {
	if err := ctx.Err(); err != nil {
		return Capture{}, err
	}
	if len(data) == 0 || len(data) > MaxSnapshotBytes {
		return Capture{}, errSnapshot
	}
	if err := checkShape(ctx, data); err != nil {
		return Capture{}, err
	}
	var c Capture
	if err := json.Unmarshal(data, &c, json.RejectUnknownMembers(true)); err != nil {
		return Capture{}, errSnapshot
	}
	if c.ID == 0 || c.ID > maxExactID || len(c.Rule) == 0 || len(c.Rule) > 192 || len(c.RegisterHints) > 16 ||
		c.Before < 0 || c.After < 0 || c.Before > timedHistoryLines || c.After > timedAfterLines ||
		!c.Timed && (c.Before > historyLines || c.After > 30 || c.Complete && c.After != 30) || len(c.Lines) != c.Before+1+c.After ||
		c.Complete && c.Reason != "" || c.BeforeMS != nil && *c.BeforeMS < 0 || c.AfterMS != nil && *c.AfterMS < 0 {
		return Capture{}, errSnapshot
	}
	if c.TriggeredAt != "" {
		if _, err := time.Parse(time.RFC3339Nano, c.TriggeredAt); err != nil {
			return Capture{}, errSnapshot
		}
	}
	trigger := c.Lines[c.Before]
	if trigger.ID != c.TriggerID || trigger.Trigger != c.ID {
		return Capture{}, errSnapshot
	}
	codec, err := NewTextCodec(c.Metadata["receive_encoding"])
	if err != nil {
		return Capture{}, errSnapshot
	}
	var previous uint64
	for i := range c.Lines {
		if err := ctx.Err(); err != nil {
			return Capture{}, err
		}
		l := &c.Lines[i]
		if l.ID == 0 || i > 0 && l.ID != previous+1 || l.ID > maxExactID || len(l.Hex) == 0 || len(l.Hex) > MaxLineBytes*2 {
			return Capture{}, errSnapshot
		}
		raw, e := hex.DecodeString(l.Hex)
		if e != nil || bytes.IndexByte(raw[:len(raw)-1], '\n') >= 0 || l.Continued && raw[len(raw)-1] == '\n' ||
			i < len(c.Lines)-1 && !l.Continued && raw[len(raw)-1] != '\n' {
			return Capture{}, errSnapshot
		}
		decoded, _ := codec.decode(raw, true)
		if display(decoded) != l.Text {
			return Capture{}, errSnapshot
		}
		previous = l.ID
		l.Codec = codec
	}
	if c.Metadata["trigger_prefix_missing"] == "true" {
		c.triggerContinued = true
	}
	// Older exports may lack annotations. Never synthesize missing ones.
	// The first visible row can have an expired prefix not serialized in JSON.
	if len(c.RegisterHints) != 0 || c.MoreRegisters {
		valid := func(candidate Capture) bool {
			derived := candidate.WithRegisterHints()
			if derived.MoreRegisters != c.MoreRegisters || len(derived.RegisterHints) != len(c.RegisterHints) {
				return false
			}
			for i, h := range c.RegisterHints {
				// Older files carried CFSR without the Cortex-M4 interpretation.
				if h.CortexM4 == nil {
					derived.RegisterHints[i].CortexM4 = nil
				}
			}
			return reflect.DeepEqual(derived.RegisterHints, c.RegisterHints)
		}
		if !valid(c) {
			alternate := c
			alternate.triggerContinued = true
			if c.Before != 0 || !valid(alternate) {
				return Capture{}, errSnapshot
			}
			c.triggerContinued = true
		}
	}
	// Without a predecessor the export cannot prove the trigger started
	// a physical line. Preserve stored hints but suppress derived identity.
	if c.Before == 0 && c.TriggerID > 1 {
		c.triggerContinued = true
	}
	return c, ctx.Err()
}

// CompleteSnapshotWindow checks whether a decoded snapshot could represent
// a complete, continuous detector window. It does not authenticate the data.
func (c Capture) CompleteSnapshotWindow() bool {
	if !c.Complete || c.Reason != "" || c.BeforeReason != "" || c.triggerContinued ||
		c.Before < 0 || c.After < 0 || c.Before > timedHistoryLines || c.After > timedAfterLines ||
		len(c.Lines) != c.Before+1+c.After || !strings.HasSuffix(c.Lines[len(c.Lines)-1].Hex, "0a") {
		return false
	}
	before, after := timedHistoryBytes, timedAfterBytes
	for i, line := range c.Lines {
		if line.Gap != 0 || i > 0 && line.Session != "" || !line.HasDelta && line.DeltaMS != 0 {
			return false
		}
		if i < c.Before {
			before -= cost(line)
		} else if i > c.Before && c.Timed {
			after -= cost(line)
		}
	}
	if before < 0 || after < 0 {
		return false
	}
	if !c.Timed && (c.Before != historyLines || c.After != 30) {
		return false
	}
	// A timed capture can close in silence. Nonempty sides need a host
	// span within [0, 2s] before and [0, 1s) after the trigger.
	if c.Timed && (c.TriggeredAt == "" || c.BeforeMS != nil && *c.BeforeMS > 2000 ||
		c.AfterMS != nil && *c.AfterMS >= 1000) {
		return false
	}
	return snapshotSpan(c.Lines[1:c.Before+1], c.BeforeMS, c.Timed) &&
		snapshotSpan(c.Lines[c.Before+1:], c.AfterMS, c.Timed)
}

// Each delta ends at its row. Exclude the first row's external interval.
// Milliseconds are rounded down independently, so n known intervals can
// lose at most n-1 whole milliseconds relative to the aggregate span.
func snapshotSpan(rows []Line, span *int64, timed bool) bool {
	if len(rows) == 0 {
		return span == nil
	}
	if span == nil {
		return !timed // Older exports and clockless file imports.
	}
	var total int64
	all := true
	for _, row := range rows {
		if row.HasDelta {
			total += int64(row.DeltaMS)
		} else {
			all = false
		}
	}
	return total <= *span && (!all || *span-total < int64(len(rows)))
}
