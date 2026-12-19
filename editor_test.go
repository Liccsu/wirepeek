package main

import (
	"context"
	"errors"
	"github.com/egoist/mygo"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/Liccsu/wirepeek/internal/firmware"
)

func TestEditorTarget(t *testing.T) {
	dir := t.TempDir()
	for _, base := range []string{"a:9.c", "bad\n.c", "x%2F.c", "a?b.c", "b#c.c", "\u202ex.c", "a.code-workspace", "main.cmd"} {
		if _, err := editorURL(filepath.Join(dir, base), 3); err == nil {
			t.Errorf("accepted %q", base)
		}
	}
	for _, path := range []string{"board.c", "//server/share/a.c", "vscode://other/file.c", dir + string(os.PathSeparator) + "../a.c"} {
		if _, err := editorURL(path, 1); err == nil {
			t.Errorf("accepted %q", path)
		}
	}
	if runtime.GOOS == "windows" {
		u, e := editorURL(`C:\test folder\board.c`, 2)
		if e != nil || u != "vscode://file/C:/test%20folder/board.c:2:1" {
			t.Fatal(u, e)
		}
	}
}
func TestOpenSelectedSource(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "中文 folder")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "board.c")
	write := func(data string) {
		if err := os.WriteFile(path, []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	write("a\nb")
	app := Terminal{annotations: &annotationSummary{CaptureID: 7, digest: "sha", Rows: []annotationRow{{SourceLine: 2}}}, sources: []firmware.Match{{Status: "matched", Source: "board.c:2"}}}
	ctx := context.Background()
	calls := 0
	choose := func() (string, error) { calls++; return path, nil }
	launched := 0
	launch := func(target string) error {
		launched++
		u, e := url.Parse(target)
		want := filepath.ToSlash(path) + ":2:1"
		if runtime.GOOS == "windows" {
			want = "/" + want
		}
		if e != nil || u.Scheme != "vscode" || u.Host != "file" || u.Path != want || u.RawQuery != "" || u.Fragment != "" || strings.Contains(target, " ") {
			t.Fatal(target, e)
		}
		return nil
	}
	allow := func(p string, line uint32, state string) (bool, error) {
		if p != path || line != 2 || state != "unknown" {
			t.Fatal(p, line, state)
		}
		return true, nil
	}
	for _, tc := range []struct {
		id  uint64
		sha string
		i   int
	}{{8, "sha", 0}, {7, "old", 0}, {7, "sha", -1}, {7, "sha", 1}} {
		if _, e := app.openSource(ctx, tc.id, tc.sha, tc.i, choose, allow, launch); e == nil || calls != 0 {
			t.Fatal(tc, e)
		}
	}
	if ok, e := app.openSource(ctx, 7, "sha", 0, choose, func(string, uint32, string) (bool, error) { return false, nil }, launch); ok || e != nil {
		t.Fatal(ok, e)
	}
	if ok, e := app.openSource(ctx, 7, "sha", 0, choose, func(string, uint32, string) (bool, error) { write("a\nc"); return true, nil }, launch); ok || e == nil {
		t.Fatal(ok, e)
	}
	canceled, cancel := context.WithCancel(ctx)
	if ok, e := app.openSource(canceled, 7, "sha", 0, choose, func(string, uint32, string) (bool, error) { cancel(); return true, nil }, launch); ok || e != context.Canceled {
		t.Fatal(ok, e)
	}
	if launched != 0 {
		t.Fatal(launched)
	}
	if ok, e := app.openSource(ctx, 7, "sha", 0, choose, allow, launch); !ok || e != nil || launched != 1 {
		t.Fatal(ok, e, launched)
	}
	if ok, e := app.openSource(ctx, 7, "sha", 0, choose, allow, func(string) error { return errors.New(path) }); ok || e == nil || strings.Contains(e.Error(), path) {
		t.Fatal(ok, e)
	}
}

func TestEditorConsent(t *testing.T) {
	for _, tc := range []struct {
		windows       bool
		button        int
		checked, want bool
	}{
		{true, 0, false, false}, {true, 1, false, false}, {true, 1, true, false}, {true, -1, true, false}, {true, 0, true, true},
		{false, -1, false, false}, {false, 1, false, false}, {false, 0, false, true},
	} {
		if editorConsent(mygo.MessageResult{Button: tc.button, CheckboxChecked: tc.checked}, tc.windows) != tc.want {
			t.Fatal(tc)
		}
	}
}
