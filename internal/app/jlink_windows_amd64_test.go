package app

import (
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/sys/windows"
)

func TestOpenDeviceManager(t *testing.T) {
	// Exercise the exact shell arguments but never start MMC or trigger UAC in CI.
	dir := filepath.Join(t.TempDir(), "Windows System", "System32")
	for _, tc := range []struct {
		result error
		notice string
	}{
		{nil, ""},
		{windows.ERROR_CANCELLED, ""},
		{windows.ERROR_ELEVATION_REQUIRED, "无需以管理员身份运行 WirePeek"},
		{windows.ERROR_ACCESS_DENIED, "Win+X"},
		{windows.ERROR_FILE_NOT_FOUND, "手动打开"},
	} {
		calls := 0
		err := openDeviceManager(dir, func(hwnd windows.Handle, verb, file, args, cwd *uint16, mode int32) error {
			calls++
			str := windows.UTF16PtrToString
			if hwnd != 0 || mode != windows.SW_SHOWNORMAL || str(verb) != "open" ||
				str(file) != filepath.Join(dir, "mmc.exe") || str(cwd) != dir ||
				str(args) != `"`+filepath.Join(dir, "devmgmt.msc")+`"` {
				t.Fatalf("unexpected launch %q %q %q %q", str(verb), str(file), str(args), str(cwd))
			}
			return tc.result
		})
		if calls != 1 || tc.notice == "" && err != nil ||
			tc.notice != "" && (err == nil || !strings.Contains(err.Error(), tc.notice)) {
			t.Fatalf("%v: %d launches, error %v", tc.result, calls, err)
		}
		if tc.result == windows.ERROR_FILE_NOT_FOUND && !errors.Is(err, tc.result) {
			t.Fatal("unexpected shell error lost")
		}
	}
}
