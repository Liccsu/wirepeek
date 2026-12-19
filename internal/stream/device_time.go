package stream

import (
	"regexp"
	"strings"
	"time"
)

// Keep the original offset and precision. time.Parse alone accepts a
// one-digit hour, a comma, excess fractional digits and out-of-range zones.
var deviceClock = regexp.MustCompile(`^[0-9]{4}-[0-9]{2}-[0-9]{2}T[0-9]{2}:[0-9]{2}:[0-9]{2}([.][0-9]{1,9})?(Z|[+-]([01][0-9]|2[0-3]):[0-5][0-9])$`)

// TriggerDeviceTime is an unverified claim from a complete trigger line,
// never a clock for ordering, receive deltas or timed capture.
func (c Capture) TriggerDeviceTime() string {
	var stamp string
	for field := range strings.FieldsSeq(c.completeTriggerText()) {
		v, ok := strings.CutPrefix(field, "DEVICE_TIME=")
		if !ok {
			continue
		}
		if stamp != "" || !deviceClock.MatchString(v) {
			return ""
		}
		if _, err := time.Parse(time.RFC3339Nano, v); err != nil {
			return ""
		}
		stamp = v
	}
	return stamp
}
