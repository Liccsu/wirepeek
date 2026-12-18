package harness

import (
	"io"
	"strings"
	"testing"

	"github.com/Liccsu/wirepeek/internal/engine"
)

func TestCaptureBaselineFollowsIngest(t *testing.T) {
	l := listen(t)
	f := start(t, options(t))
	f.call("connect", fields{"kind": "tcp-client", "address": l.Addr().String()})
	conn := accept(t, l)
	write := func(msg string) {
		t.Helper()
		if _, err := io.WriteString(conn, msg); err != nil {
			t.Fatal(err)
		}
	}
	write(strings.Repeat("boot\n", 100) + "HardFault previous\n" + strings.Repeat("x\n", 30) + "> ")
	f.call("wait_for_log", fields{"text": "> "})
	// Do not wait for a UI tick. The data is already observable via wait_for_log.
	mark := f.call("list_captures", nil)
	if mark["lastId"] != float64(1) {
		t.Fatalf("prior fault missing from baseline: %v", mark)
	}
	c := mark["cursor"].(fields)
	if c["line"] != float64(131) || c["partialBytes"] != float64(2) ||
		mark["droppedBytes"] != float64(0) || mark["suppressed"] != float64(0) {
		t.Fatal(mark)
	}
	if got := f.call("get_capture", fields{"id": mark["lastId"]}); got["total"] != float64(131) {
		t.Fatal(got["total"])
	}
	write("READY\n")
	f.call("wait_for_log", fields{"text": "READY", "cursor": c})
	f.fail("wait_for_capture", fields{"afterId": mark["lastId"], "requireComplete": true, "timeoutMs": 150}, "WAIT_TIMEOUT")
	write("HardFault new\n" + strings.Repeat("trace\n", 30))
	hit := f.call("wait_for_capture", fields{"afterId": mark["lastId"], "requireComplete": true})
	if hit["id"] != float64(2) || hit["triggerId"] != float64(133) {
		t.Fatal(hit)
	}
}

func TestTimedCaptureCannotSatisfyStrictCounts(t *testing.T) {
	l := listen(t)
	o := options(t)
	o.Engine = engine.NewTimed()
	t.Cleanup(o.Engine.Close)
	f := start(t, o)
	f.call("connect", fields{"kind": "tcp-client", "address": l.Addr().String()})
	conn := accept(t, l)
	if _, err := io.WriteString(conn, strings.Repeat("boot\n", 100)+"HardFault\n"+strings.Repeat("x\n", 30)); err != nil {
		t.Fatal(err)
	}
	hit := f.call("wait_for_capture", nil)
	if hit["timed"] != true || hit["before"] != float64(100) || hit["after"] != float64(30) || hit["complete"] != true || hit["beforeReason"] != "short history" {
		t.Fatal(hit)
	}
	f.fail("wait_for_capture", fields{"requireComplete": true}, "timed window")
}
