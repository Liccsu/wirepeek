package app

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Liccsu/wirepeek/internal/engine"
	"github.com/Liccsu/wirepeek/internal/timeline"
)

// Build a v1 sidecar with a real boundary between Hard and Fault.
// A search must verify the index and must never join the two fragments.
func indexedExportFixture(t *testing.T, dir string) (string, func()) {
	t.Helper()
	path := filepath.Join(dir, "trace.raw")
	raw := []byte("HardFault")
	body := binary.LittleEndian.AppendUint64([]byte("WPKIDX1\n\x01"), 4)
	body = binary.LittleEndian.AppendUint64(body, uint64(len(raw)))
	sum := sha256.Sum256(append(raw, body...))
	idx := append(body, sum[:]...)
	for name, data := range map[string][]byte{path: raw, path + ".wpidx": idx} {
		if err := os.WriteFile(name, data, 0600); err != nil {
			t.Fatal(err)
		}
	}
	verify := func() {
		t.Helper()
		if got, err := os.ReadFile(path + ".wpidx"); err != nil || !bytes.Equal(got, idx) {
			t.Fatal("changed index", err)
		}
		matches, err := engine.SearchRawFile(t.Context(), path, raw, nil)
		if err != nil || !matches.Indexed || matches.Count != 0 {
			t.Fatal(matches, err)
		}
	}
	verify()
	return path + ".wpidx", verify
}

func TestDesktopExportIndex(t *testing.T) {
	app := Terminal{core: engine.New(), annotations: &annotationSummary{CaptureID: 1, digest: "probe", Schema: "wirepeek.location-summary.v1"}}
	defer app.core.Close()
	if err := app.core.ImportExample([]byte("HardFault\n")); err != nil {
		t.Fatal(err)
	}
	until := time.Now().Add(3 * time.Second)
	for app.core.Poll(0).Status.State != "DISCONNECTED" {
		if time.Now().After(until) {
			t.Fatal("import timeout")
		}
		time.Sleep(time.Millisecond)
	}
	unexpected := func() (string, error) { t.Fatal("unexpected picker"); return "", nil }
	if _, err := app.saveCapture(t.Context(), 2, unexpected); err == nil {
		t.Fatal("missing capture")
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	canceledPath := filepath.Join(t.TempDir(), "canceled.json")
	if _, err := app.saveCapture(ctx, 1, func() (string, error) { cancel(); return canceledPath, nil }); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if _, err := os.Stat(canceledPath); !os.IsNotExist(err) {
		t.Fatal(err)
	}
	if _, err := app.saveCapture(ctx, 1, unexpected); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	frozen, err := app.archive.freeze(timeline.DesktopTimeline{})
	if err != nil {
		t.Fatal(err)
	}
	type picker = func() (string, error)
	for name, save := range map[string]func(picker) (string, error){
		"capture":     func(p picker) (string, error) { return app.saveCapture(t.Context(), 1, p) },
		"timeline":    func(p picker) (string, error) { return app.saveTimeline(t.Context(), frozen.ID, p) },
		"annotations": func(p picker) (string, error) { return app.saveAnnotations(t.Context(), 1, "probe", p) },
	} {
		t.Run(name, func(t *testing.T) {
			if got, err := save(func() (string, error) { return "", nil }); err != nil || got != "" {
				t.Fatal(got, err)
			}
			pickerErr := errors.New("picker failed")
			if got, err := save(func() (string, error) { return "", pickerErr }); !errors.Is(err, pickerErr) || got != "" {
				t.Fatal(got, err)
			}
			dir := t.TempDir()
			// A regular write failure keeps the existing per-export return contract.
			wantPath := dir
			if name == "timeline" {
				wantPath = ""
			}
			if got, err := save(func() (string, error) { return dir, nil }); err == nil || got != wantPath {
				t.Fatal(got, err)
			}
			existing, verify := indexedExportFixture(t, dir)
			missing := filepath.Join(dir, "missing")
			for _, path := range []string{existing, filepath.Join(missing, "future.raw.WpIdX. "), filepath.Join(missing, "future.raw.wpidx")} {
				if got, err := save(func() (string, error) { return path, nil }); err == nil || got != "" || !strings.Contains(err.Error(), ".wpidx") {
					t.Errorf("accepted index path %q: %v", got, err)
				}
			}
			verify()
			if _, err := os.Stat(missing); !os.IsNotExist(err) {
				t.Fatal("created directory", err)
			}
			for _, base := range []string{"plain", "file.wpidx.json"} {
				path := filepath.Join(dir, "parent.wpidx", base)
				for range 2 {
					if got, err := save(func() (string, error) { return path, nil }); err != nil || got != path {
						t.Fatal(got, err)
					}
					if b, err := os.ReadFile(path); err != nil || !json.Valid(b) {
						t.Fatal("invalid export", err)
					}
				}
			}
		})
	}
}
