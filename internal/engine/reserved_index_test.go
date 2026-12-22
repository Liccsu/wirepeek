package engine

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestRecordingReservesFutureIndex(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "trace.raw")
	a, b := New(), New()
	defer a.Close()
	defer b.Close()
	if err := a.StartRecording(path); err != nil {
		t.Fatal(err)
	}
	// Before the first boundary the sidecar does not exist yet.
	a.record.Load().offer([]byte("Hard"), newConnection)
	if err := b.StartRecording(path + indexSuffix); err == nil {
		t.Error("another recorder can take the pending index name")
		b.StopRecording()
	}
	a.record.Load().offer([]byte("Fault"), newConnection)
	r := a.StopRecording()
	if r.Bytes != 9 || r.Dropped != 0 || r.Error != "" || r.Index != "trace.raw.wpidx" {
		t.Fatalf("index collision: %+v", r)
	}
	if raw, err := os.ReadFile(path); err != nil || string(raw) != "HardFault" {
		t.Fatal(err, string(raw))
	}
	if err := b.Import(path); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "indexed replay", func() bool { return b.Poll(0).Status.State == "DISCONNECTED" })
	v := b.Poll(0)
	if v.Status.Error != "" || v.Status.IndexState != "verified" || len(v.Frame.Captures) != 0 ||
		len(v.Frame.Lines) != 2 || v.Frame.Lines[0].Text != "Hard" || v.Frame.Lines[1].Text != "Fault" || v.Frame.Lines[1].Session == "" {
		t.Fatal(v.Status, v.Frame.Lines, v.Frame.Captures)
	}
}

func TestRecordingIndexNames(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "parent.wpidx")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	owned, err := root.OpenRoot(".")
	if err != nil {
		t.Fatal(err)
	}
	if r, err := newRecorderAt(owned, "reserved.wpidx"); err == nil {
		r.close()
		t.Fatal("accepted an index file")
	}
	if _, err := owned.Stat("reserved.wpidx"); !errors.Is(err, os.ErrClosed) {
		owned.Close()
		t.Fatal("recorder retained its directory", err)
	}

	e := New()
	defer e.Close()
	for _, suffix := range []string{".wpidx", ".WpIdX", ".wpidx. ", ".WPIDX . ."} {
		name := "file.raw" + suffix
		if err := e.StartRecording(filepath.Join(dir, name)); err == nil {
			e.StopRecording()
			t.Error("accepted", name)
		}
		if _, err := e.StartRecordingAt(root, "rooted-"+name); err == nil {
			e.StopRecording()
			t.Error("accepted rooted", name)
		}
	}
	if entries, err := os.ReadDir(dir); err != nil || len(entries) != 0 {
		t.Fatal(entries, err)
	}
	// Reject only the reserved suffix of the final component.
	if _, err := e.StartRecordingAt(root, "name.wpidx.raw"); err != nil {
		t.Fatal(err)
	}
	e.StopRecording()
	if err := e.StartRecording(filepath.Join(dir, "plain")); err != nil {
		t.Fatal(err)
	}
}
