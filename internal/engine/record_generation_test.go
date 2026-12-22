package engine

import (
	"errors"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

func TestRecordingGenerationDrain(t *testing.T) {
	e := New()
	defer e.Close()
	if err := e.StopRecordingByID(1); err == nil {
		t.Fatal("no writer")
	}
	w := &stalledWriter{release: make(chan struct{}), entered: make(chan struct{})}
	release := sync.OnceFunc(func() { close(w.release) })
	defer release()
	old := filepath.Join(t.TempDir(), "old")
	if err := os.WriteFile(old, nil, 0600); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(old)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.startRecording(func() (*recorder, error) {
		r := newWriterRecorder(old, w, nil)
		recordingFiles.Store(r, info)
		return r, nil
	}); err != nil {
		t.Fatal(err)
	}
	e.record.Load().offer([]byte("pending"), 0)
	id := e.Poll(0).RecordingID
	stopped := make(chan error, 1)
	go func() { stopped <- e.StopRecordingByID(id) }()
	select {
	case <-w.entered:
	case <-time.After(3 * time.Second):
		t.Fatal("flush did not start")
	}
	waitFor(t, "draining", func() bool { return !e.Poll(0).Recording.Active })
	if v := e.Poll(0); v.RecordingID != id || v.RecordingFinished {
		t.Fatal(v)
	}
	path := filepath.Join(t.TempDir(), "next.raw")
	started := make(chan error, 1)
	go func() { started <- e.StartRecording(path) }()
	waitFor(t, "replacement", func() bool { return e.Poll(0).RecordingID != id })
	if err := e.StopRecordingByID(id); err == nil {
		t.Fatal("retired writer")
	}
	for _, name := range []string{old, path} {
		if _, err := PrepareExport(t.Context(), name); err == nil {
			t.Fatal("unprotected writer", name)
		}
	}
	release()
	if err := <-stopped; err != nil {
		t.Fatal(err)
	}
	if err := <-started; err != nil {
		t.Fatal(err)
	}
	if _, err := PrepareExport(t.Context(), old); err != nil {
		t.Fatal("retired writer", err)
	}
	if _, err := PrepareExport(t.Context(), path); err == nil {
		t.Fatal("replacement lost protection")
	}
	if v := e.Poll(0); !v.Recording.Active || v.Recording.Path != path || v.Recording.Bytes != 0 {
		t.Fatal(v.Recording)
	}
}

func TestRecordingGenerationLimit(t *testing.T) {
	e := New()
	defer e.Close()
	e.lastRecordingID = 1<<53 - 2
	dir := t.TempDir()
	if err := e.StartRecording(filepath.Join(dir, "last.raw")); err != nil {
		t.Fatal(err)
	}
	if err := e.StopRecordingByID(1<<53 - 1); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "lost.raw")
	if err := e.StartRecording(path); err == nil {
		t.Fatal("unsafe desktop ID")
	}
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatal(err)
	}
}
