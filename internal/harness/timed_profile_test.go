package harness

import (
	"io"
	"strings"
	"testing"
)

func TestTimedProfileIsolation(t *testing.T) {
	l := listen(t)
	f := start(t, options(t))
	link := fields{"kind": "tcp-client", "address": l.Addr().String(), "timedCapture": true}
	f.call("save_profile", fields{"name": "burst", "config": link, "mode": "ascii", "ending": "raw"})
	f.fail("connect", fields{"profile": "burst", "timedCapture": true}, "mutually exclusive")
	f.fail("connect", fields{"profile": "burst", "timedCapture": false}, "mutually exclusive")
	f.call("connect", fields{"profile": "burst"})
	send := func() {
		t.Helper()
		conn := accept(t, l)
		if _, err := io.WriteString(conn, strings.Repeat("a\n", 150)+"HardFault\n"+strings.Repeat("x\n", 40)); err != nil {
			t.Fatal(err)
		}
	}
	send()
	hit := f.call("wait_for_capture", nil)
	if hit["timed"] != true || hit["before"] != float64(150) || hit["after"] != float64(40) || hit["complete"] != true {
		t.Fatal(hit)
	}
	f.call("disconnect", nil)
	f.call("clear_logs", nil)
	f.call("open_example", nil)
	file := f.call("wait_for_capture", fields{"afterId": 1, "requireComplete": true})
	if file["id"] != float64(2) || file["timed"] == true || file["at"] != "" {
		t.Fatal(file)
	}
	f.call("connect", link)
	send()
	again := f.call("wait_for_capture", fields{"afterId": 2, "onTrigger": true})
	if again["timed"] != true {
		t.Fatal(again)
	}
	f.call("disconnect", nil)
	delete(link, "timedCapture")
	f.call("connect", link)
	send()
	legacy := f.call("wait_for_capture", fields{"afterId": 3, "requireComplete": true})
	if legacy["id"] != float64(4) || legacy["timed"] == true {
		t.Fatal(legacy)
	}
	original := f.call("get_capture", fields{"id": 1})["capture"].(fields)
	if original["timed"] != true || original["before"] != float64(150) {
		t.Fatal("original capture changed")
	}
}
