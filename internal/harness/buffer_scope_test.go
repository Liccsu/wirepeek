package harness

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestOfflineSearchScope(t *testing.T) {
	f := start(t, options(t))
	const name = "boot.log"
	data := "UNIQUE_BOOT_MARKER\n" + strings.Repeat("ok\n", 9999) + "UNIQUE_TAIL_MARKER\n"
	if err := os.WriteFile(filepath.Join(f.o.Root, name), []byte(data), 0600); err != nil {
		t.Fatal(err)
	}
	f.call("open_log", fields{"name": name})
	stats := f.call("get_log_stats", nil)["stats"].(fields)
	if stats["spanLines"] != float64(0) || stats["spanMs"] != float64(0) {
		t.Fatal(stats)
	}
	for _, tc := range []struct {
		text                 string
		until, scanned, hits int
	}{
		{"UNIQUE_BOOT_MARKER", 0, 10000, 0},
		{"UNIQUE_TAIL_MARKER", 0, 10000, 1},
		{"UNIQUE_TAIL_MARKER", 10000, 9999, 0},
		{"ok", 1, 0, 0},
	} {
		out := f.call("search_logs", fields{"text": tc.text, "until": tc.until})
		if out["evicted"] != float64(1) || out["oldest"] != float64(2) ||
			out["scanned"] != float64(tc.scanned) || out["count"] != float64(tc.hits) {
			t.Fatal(tc, out["oldest"], out["evicted"], out["scanned"], out["count"])
		}
	}
	f.call("clear_logs", nil)
	out := f.call("search_logs", fields{"text": "ok"})
	if out["evicted"] != float64(0) || out["scanned"] != float64(0) {
		t.Fatal(out)
	}
}

func TestExcludeScope(t *testing.T) {
	f := start(t, options(t))
	f.call("open_example", nil)
	hits := f.call("search_logs", fields{"text": "HardFault"})
	rest := f.call("search_logs", fields{"text": "HardFault", "exclude": true})
	if hits["count"].(float64)+rest["count"].(float64) != hits["scanned"] || rest["scanned"] != hits["scanned"] {
		t.Fatal(hits["count"], rest["count"])
	}
	f.fail("search_logs", fields{"text": "0A", "hex": true, "exclude": true}, "HEX")
	f.fail("wait_for_log", fields{"text": "HardFault", "exclude": true}, "exclude")
}
