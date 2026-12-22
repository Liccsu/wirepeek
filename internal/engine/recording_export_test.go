package engine

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestRecordingExportAliases(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "original")
	r, err := newRecorder(path)
	if err != nil {
		t.Fatal(err)
	}
	defer r.close()
	r.offer([]byte("Hard"), newConnection)
	for kind, link := range map[string]func(string, string) error{"hard": os.Link, "symbolic": os.Symlink} {
		t.Run(kind, func(t *testing.T) {
			alias := filepath.Join(dir, kind)
			if err := link(path, alias); err != nil {
				t.Skip(err)
			}
			if _, err := PrepareExport(t.Context(), alias); err == nil {
				t.Fatal("accepted recording alias")
			}
		})
	}
	r.offer([]byte("Fault"), newConnection)
	r.close()
	matches, err := SearchRawFile(t.Context(), path, []byte("HardFault"), nil)
	if err != nil || !matches.Indexed || matches.Count != 0 {
		t.Fatal(matches, err)
	}
}

// Stage first, then let the exclusive create race only the final replacement.
func TestRecordingExportRace(t *testing.T) {
	dir := t.TempDir()
	for range 24 {
		path, temp := filepath.Join(dir, "trace"), filepath.Join(dir, "staged")
		if err := os.WriteFile(temp, []byte("{}"), 0600); err != nil {
			t.Fatal(err)
		}
		commit, err := PrepareExport(t.Context(), path)
		if err != nil {
			t.Fatal(err)
		}
		start := make(chan struct{})
		result := make(chan error, 1)
		go func() { <-start; result <- commit(temp) }()
		close(start)
		r, openErr := newRecorder(path)
		exportErr := <-result
		want := "{}"
		if openErr == nil {
			want = "evidence"
			r.offer([]byte(want), 0)
			r.close()
			if !errors.Is(exportErr, ErrExportRecording) && !errors.Is(exportErr, ErrExportChanged) {
				t.Fatal("export won after open", exportErr)
			}
			if err := os.Remove(temp); err != nil {
				t.Fatal(err)
			}
		} else if !errors.Is(openErr, os.ErrExist) || exportErr != nil {
			t.Fatal(openErr, exportErr)
		}
		if b, err := os.ReadFile(path); err != nil || string(b) != want {
			t.Fatal(string(b), err)
		}
		if err := os.Remove(path); err != nil {
			t.Fatal(err)
		}
	}
}
