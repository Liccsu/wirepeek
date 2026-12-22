package main

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Liccsu/wirepeek/internal/engine"
)

func TestRawDialog(t *testing.T) {
	var app Terminal // no live engine
	ctx := t.Context()
	p := filepath.Join(t.TempDir(), "private", "test.raw")
	if err := os.Mkdir(filepath.Dir(p), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte("中\xd6\xd0\x00"), 0600); err != nil {
		t.Fatal(err)
	}
	calls := 0
	pick := func() (string, error) { calls++; return p, nil }
	for _, q := range []struct{ token, query, mode string }{
		{"", "x", "hex"}, {"r", "a", "hex"}, {"r", " ", "hex"}, {"r", "x", "regex"}, {"r", "", "utf8"},
		{"r", strings.Repeat("a", 513), "utf8"}, {"r", strings.Repeat("00 ", 513), "hex"}, {"r", "😀", "gbk"},
	} {
		if got, err := app.searchRaw(ctx, q.token, q.query, q.mode, pick, engine.SearchRawFile); err == nil || got != nil || calls != 0 {
			t.Fatal(q, got, err, calls)
		}
	}
	for _, q := range []struct {
		query, mode string
		at          int64
	}{{"中", "utf8", 0}, {"中", "gbk", 3}, {"中", "gb18030", 3}, {"D0 00", "hex", 4}} {
		got, err := app.searchRaw(ctx, "job", q.query, q.mode, pick, engine.SearchRawFile)
		b, _ := json.Marshal(got)
		if q.mode == "hex" && (got == nil || len(got.Contexts) != 1 || got.Contexts[0].Before != "E4B8ADD6" || got.Contexts[0].After != "") {
			t.Fatal("missing HEX context", string(b))
		}
		if err != nil || got == nil || got.Name != "test.raw" || got.Size != 6 || got.Count != 1 || got.Offsets[0] != q.at || strings.Contains(string(b), "private") {
			t.Fatal(string(b), err)
		}
	}
	if r, e := app.searchRaw(ctx, "new", "x", "utf8", func() (string, error) { return "", nil }, engine.SearchRawFile); r != nil || e != nil {
		t.Fatal(r, e)
	}
}

func TestRawDialogCancel(t *testing.T) {
	var app Terminal
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	started := make(chan struct{})
	release := make(chan struct{})
	finished := make(chan error, 1)
	pick := func() (string, error) { return "selected.raw", nil }
	go func() {
		r, err := app.searchRaw(ctx, "one", "x", "utf8", pick, func(ctx context.Context, path string, q []byte, progress func(int64, int64)) (engine.FileMatches, error) {
			progress(65536, 90000)
			close(started)
			<-release // simulate a late result despite cancellation
			return engine.FileMatches{Size: 90000}, nil
		})
		if r != nil {
			t.Error("stale result")
		}
		finished <- err
	}()
	<-started
	defer func() {
		close(release)
		if e := <-finished; e != context.Canceled {
			t.Error(e)
		}
		if app.RawSearchProgress("one").Size != 0 {
			t.Error("stale job")
		}
	}()
	if app.RawSearchProgress("old").Done != 0 {
		t.Fatal("wrong token")
	}
	if p := app.RawSearchProgress("one"); p.Done != 65536 || p.Size != 90000 {
		t.Fatal(p)
	}
	if _, err := app.searchRaw(ctx, "new", "x", "utf8", func() (string, error) { t.Fatal("busy picker"); return "", nil }, engine.SearchRawFile); err == nil {
		t.Fatal("concurrent start")
	}
	cancel()
}

func TestRawCancelDuringPicker(t *testing.T) {
	var app Terminal
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	r, err := app.searchRaw(ctx, "two", "x", "utf8", func() (string, error) {
		cancel()
		return "selected.raw", nil
	}, func(context.Context, string, []byte, func(int64, int64)) (engine.FileMatches, error) {
		t.Fatal("scan after cancel")
		return engine.FileMatches{}, nil
	})
	if r != nil || err != context.Canceled {
		t.Fatal(r, err)
	}
}

func TestRawCanceledBeforeDispatch(t *testing.T) {
	var app Terminal
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if r, err := app.searchRaw(ctx, "early", "x", "utf8", func() (string, error) { t.Fatal("late picker"); return "", nil }, engine.SearchRawFile); r != nil || err != context.Canceled {
		t.Fatal(r, err)
	}
}
