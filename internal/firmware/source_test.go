package firmware

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSourceRevision(t *testing.T) {
	ctx := context.Background()
	match := func(sum []byte) Match {
		e := clangEntries()
		copy(e[len(e)-16:], sum)
		got, err := Resolve(ctx, v5image(t, v5unit(e, 4, 0, 3, 1)), []uint32{0x8001235})
		if err != nil || got.Matches[0].Source != "board.c:2" {
			t.Fatal(got, err)
		}
		return got.Matches[0]
	}
	m := match([]byte{0xdd, 0x8c, 0x6a, 0x39, 0x5b, 0x5d, 0xd3, 0x6c, 0x56, 0xd2, 0x32, 0x75, 0x02, 0x8f, 0x52, 0x6c}) // a LF b LF
	unknown := match(nil)
	a, _ := json.Marshal(m)
	b, _ := json.Marshal(unknown)
	if string(a) != string(b) {
		t.Fatal("source checksum exposed")
	}
	if m == unknown {
		t.Fatal("same basename and line lost revision information")
	}

	path := filepath.Join(t.TempDir(), "board.c")
	for _, tc := range []struct {
		match      Match
		data, want string
	}{
		{m, "a\nb\n", "equal"}, {m, "a\nc\n", "different"}, {m, "a\r\nb\r\n", "different"},
		{unknown, "a\nb", "unknown"}, {m, "a\n", ""}, {m, "a\x00\nb", ""}, {m, "a\nb" + strings.Repeat("x", 4<<20), ""},
	} {
		if err := os.WriteFile(path, []byte(tc.data), 0600); err != nil {
			t.Fatal(err)
		}
		got, err := tc.match.CheckSource(ctx, path)
		if got != tc.want || (err == nil) != (tc.want != "") {
			t.Fatal(got, err, tc.want)
		}
	}
	if err := os.WriteFile(path, []byte("a\nb\n"), 0600); err != nil {
		t.Fatal(err)
	}
	other := filepath.Join(filepath.Dir(path), "other.c")
	if err := os.WriteFile(other, []byte("a\nb\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := m.CheckSource(ctx, other); err == nil || strings.Contains(err.Error(), other) {
		t.Fatal(err)
	}
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := m.CheckSource(canceled, path); err != context.Canceled {
		t.Fatal(err)
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(other, path); err == nil {
		if _, err := m.CheckSource(ctx, path); err == nil {
			t.Fatal("followed source symlink")
		}
	}
}
