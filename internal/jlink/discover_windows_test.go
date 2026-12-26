package jlink

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestDiscoverInstalled(t *testing.T) {
	root := t.TempDir()
	create := func(parts ...string) string {
		t.Helper()
		path := filepath.Join(root, filepath.Join(parts...))
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte("dummy"), 0600); err != nil {
			t.Fatal(err)
		}
		return path
	}
	newest := create("Programs", "SEGGER", "JLink_V1000", "JLink_x64.dll")
	x86 := create("Programs", "SEGGER", "JLink_V1000", "JLinkARM.dll")
	patch := create("Programs86", "SEGGER", "JLink_V810b", "JLink_x64.dll")
	older := create("Programs", "SEGGER", "JLink V8.10a", "JLink_x64.dll")
	reg := create("Registered", "JLink_x64.dll")
	keil := create("Keil_v5", "ARM", "Segger", "JLinkARM.dll")
	system := create("System32", "JLink_x64.dll")
	wow := create("SysWOW64", "JLinkARM.dll")
	create("Programs", "SEGGER", "JLink_other", "JLink_x64.dll")
	create("Programs", "SEGGER", "JLink", "other.dll")
	create("JLink_x64.dll")
	t.Chdir(root)
	roots := installRoots{
		segger:   []string{filepath.Dir(reg), strings.ToUpper(filepath.Dir(reg)), filepath.Dir(newest), "", ".", "Registered"},
		programs: []string{filepath.Join(root, "Programs"), filepath.Join(root, "Programs86")},
		keil:     []string{filepath.Join(root, "Keil_v5"), filepath.Join(root, "Keil_v5", "ARM")},
		system:   []string{filepath.Dir(system), filepath.Dir(wow)},
	}
	want := []string{newest, patch, older, reg, system, x86, keil, wow}
	if got := discoverInstalled(roots); !slices.Equal(got, want) {
		t.Fatalf("got %q, want %q", got, want)
	}
	// Test the ARM form on its own. A duplicate root must not hide a missing
	// path conversion in either direction.
	roots = installRoots{keil: roots.keil[1:]}
	if got := discoverInstalled(roots); !slices.Equal(got, []string{keil}) {
		t.Fatalf("MDK ARM directory: %q", got)
	}
}

func TestDiscoverNoSearchPath(t *testing.T) {
	root := t.TempDir()
	t.Chdir(root)
	t.Setenv("PATH", root)
	if err := os.WriteFile("JLink_x64.dll", nil, 0600); err != nil {
		t.Fatal(err)
	}
	if got := discoverInstalled(installRoots{segger: []string{"", ".", "C:relative", "\\\\server\\share", "\\\\?\\C:\\bogus"}}); len(got) != 0 {
		t.Fatalf("unexpected library %q", got)
	}
}
