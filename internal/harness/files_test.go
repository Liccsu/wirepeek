package harness

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Liccsu/wirepeek/internal/stream"
)

func TestRecordingAndExportAreRootedAndExclusive(t *testing.T) {
	o := options(t)
	f := start(t, o)
	for _, name := range []string{"../bad.raw", `..\bad.raw`, "/tmp/bad.raw", "a/b.raw", "ok.raw:bad.raw", " bad.log"} {
		f.fail("start_recording", fields{"name": name}, "INVALID_NAME")
	}
	f.fail("start_recording", fields{"name": "file.json"}, "byte streams")
	f.call("start_recording", fields{"name": "first.raw"})
	f.fail("open_example", nil, "录制")
	f.call("stop_recording", nil)
	f.fail("start_recording", fields{"name": "first.raw"}, "raw log:")
	f.call("open_example", nil)
	f.fail("export_capture", fields{"name": "fault.bin", "id": 1}, ".json")
	f.call("export_capture", fields{"name": "fault.json", "id": 1})
	f.fail("export_capture", fields{"name": "fault.json", "id": 1}, "fault.json")
	b, err := os.ReadFile(filepath.Join(o.Root, "fault.json"))
	if err != nil {
		t.Fatal(err)
	}
	var capture stream.Capture
	if err := json.Unmarshal(b, &capture); err != nil || len(capture.Lines) != 131 || capture.Lines[100].Hex == "" {
		t.Fatalf("export: %v, lines %d", err, len(capture.Lines))
	}

	log := bytes.Repeat([]byte("prefix\n"), 3)
	log = append(log, []byte("Watchdog\n")...)
	log = append(log, bytes.Repeat([]byte("after\n"), 30)...)
	if err := os.WriteFile(filepath.Join(o.Root, "trace.log"), log, 0600); err != nil {
		t.Fatal(err)
	}
	f.fail("open_log", fields{"name": "trace.log"}, "BUFFER_NOT_EMPTY")
	f.call("open_log", fields{"name": "trace.log", "replace": true})
	f.fail("wait_for_capture", fields{"afterId": 1, "requireComplete": true}, "before=3/100")
	if last := f.call("list_captures", nil)["lastId"]; last != float64(2) {
		t.Fatal(last)
	}
}

func TestOpenLogRejectsEscape(t *testing.T) {
	o := options(t)
	f := start(t, o)
	secret := filepath.Join(t.TempDir(), "outside.log")
	if err := os.WriteFile(secret, []byte("outside"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(secret, filepath.Join(o.Root, "link.log")); err != nil {
		t.Skip("symlinks unavailable:", err)
	}
	if _, err := f.invoke("open_log", fields{"name": "link.log"}); err == nil {
		t.Fatal("read outside of root")
	}
	if b, err := os.ReadFile(secret); err != nil || string(b) != "outside" {
		t.Fatal(string(b), err)
	}
}

func TestPageBudgetAndCursor(t *testing.T) {
	o := options(t)
	f := start(t, o)
	// A long binary capture must be available by paging even when a single
	// MCP response would exceed the byte budget.
	log := strings.Repeat(strings.Repeat("A", 4000)+"\n", 100) + "Kernel panic\n" + strings.Repeat(strings.Repeat("B", 4000)+"\n", 30)
	if err := os.WriteFile(filepath.Join(o.Root, "long.log"), []byte(log), 0600); err != nil {
		t.Fatal(err)
	}
	f.call("open_log", fields{"name": "long.log"})
	next := 0
	for next < 131 {
		part := f.call("get_capture", fields{"id": 1, "offset": next, "includeHex": true})
		lines := part["capture"].(fields)["lines"].([]any)
		if len(lines) == 0 || len(lines) > 12 {
			t.Fatalf("bad page: %d", len(lines))
		}
		for _, row := range lines {
			next++
			if row.(fields)["id"] != float64(next) {
				t.Fatal("line missing", next)
			}
		}
		if part["nextOffset"] != float64(next) || part["more"] != (next < 131) {
			t.Fatalf("bad offset %d", next)
		}
	}
	center := f.call("read_logs", fields{"around": 101, "limit": 3})
	if center["lines"].([]any)[1].(fields)["id"] != float64(101) {
		t.Fatal("missing anchor")
	}
	prev := f.call("read_logs", fields{"before": 101, "limit": 2, "until": center["until"]})
	if prev["lines"].([]any)[0].(fields)["id"] != float64(99) {
		t.Fatal("wrong previous page")
	}
	n := f.call("search_logs", fields{"text": "^B", "regex": true, "after": 101, "limit": 1})
	if n["count"] != float64(30) || n["lines"].([]any)[0].(fields)["id"] != float64(102) {
		t.Fatal("bad search page")
	}
	f.fail("get_capture", fields{"id": 1, "offset": 131}, "offset")
	f.fail("read_logs", fields{"after": 4, "before": 8}, "choose one")
	f.fail("read_logs", fields{"limit": 201}, "limit")
	f.fail("wait_for_capture", fields{"onTrigger": true, "requireComplete": true}, "mutually exclusive")
}
