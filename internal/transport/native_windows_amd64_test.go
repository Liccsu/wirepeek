package transport

import (
	"context"
	"debug/pe"
	"encoding/binary"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func fakeDLL(t *testing.T, dir, name string, machine uint16) string {
	t.Helper()
	path := filepath.Join(dir, name)
	// Headers only. This is deliberately not a loadable library.
	b := make([]byte, 128)
	copy(b, "MZ")
	binary.LittleEndian.PutUint32(b[60:], 64)
	copy(b[64:], "PE\x00\x00")
	binary.LittleEndian.PutUint16(b[68:], machine)
	binary.LittleEndian.PutUint16(b[86:], pe.IMAGE_FILE_DLL)
	if err := os.WriteFile(path, b, 0600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestNativeLibraryChoice(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("LOCALAPPDATA", dir)
	path := fakeDLL(t, dir, "JLinkARM.dll", pe.IMAGE_FILE_MACHINE_AMD64)
	for _, invalid := range []string{
		filepath.Base(path), fakeDLL(t, dir, "other.dll", pe.IMAGE_FILE_MACHINE_AMD64), fakeDLL(t, dir, "JLink_x64.dll", pe.IMAGE_FILE_MACHINE_ARM64),
	} {
		if _, err := SelectJLinkLibrary(invalid); err == nil {
			t.Fatal("accepted", invalid)
		}
	}
	info, err := SelectJLinkLibrary(path)
	if err != nil || info.Name != "JLinkARM.dll · 64 位" || info != JLinkInfo() {
		t.Fatalf("selection %+v %v", info, err)
	}
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_APPEND, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = f.Write([]byte("changed")); err != nil {
		t.Fatal(err)
	}
	if err = f.Close(); err != nil {
		t.Fatal(err)
	}
	if updated := JLinkInfo(); updated.Name != "" || !strings.Contains(updated.Error, "变更") {
		t.Fatal(updated)
	}
	if link, err := Open(context.Background(), nativeRTTConfigForTest(), nil); link != nil || err == nil || !strings.Contains(err.Error(), "变更") {
		t.Fatalf("changed library was not blocked: %v %v", link, err)
	}
	if err = os.WriteFile(path, []byte("not a DLL"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := SelectJLinkLibrary(path); err == nil {
		t.Fatal("accepted malformed DLL")
	}
}

func TestNativeLibraryWorker32(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("LOCALAPPDATA", dir)
	path := fakeDLL(t, dir, "JLinkARM.dll", pe.IMAGE_FILE_MACHINE_I386)
	if l, err := inspectLibrary(path); err != nil || l.bits != 32 {
		t.Fatal(l, err)
	}
	info, err := SelectJLinkLibrary(path)
	if _, e := fs.Stat(workers, host32); e != nil {
		if err == nil || !strings.Contains(err.Error(), "32 位通信进程") {
			t.Fatalf("missing worker: %+v %v", info, err)
		}
		return
	}
	if err != nil || info.Name != "JLinkARM.dll · 32 位" {
		t.Fatalf("selection %+v %v", info, err)
	}
	// The embedded worker must reach LoadLibraryEx and return the original
	// failure over the pipes without attempting another connection backend.
	link, err := Open(t.Context(), nativeRTTConfigForTest(), nil)
	if link != nil || err == nil || !strings.Contains(err.Error(), "LoadLibraryEx") {
		t.Fatalf("worker: %v %v", link, err)
	}
}
