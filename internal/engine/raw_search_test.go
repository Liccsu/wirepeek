package engine

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"io"
	"slices"
	"testing"
)

func rawTestIndex(data []byte, offsets ...int) []byte {
	b := []byte(indexMagic)
	for i, n := range offsets {
		b = binary.LittleEndian.AppendUint64(append(b, byte(1+i%2)), uint64(n))
	}
	b = binary.LittleEndian.AppendUint64(b, uint64(len(data)))
	h := sha256.New()
	h.Write(data)
	h.Write(b)
	return h.Sum(b)
}

func TestRawSearch(t *testing.T) {
	data := bytes.Repeat([]byte("x\n"), 128<<10)
	marker := []byte("START\x00\xff")
	offsets := []int64{0, 65533, 131072, int64(len(data) - len(marker))}
	for _, i := range offsets {
		copy(data[i:], marker)
	}
	for _, tc := range []struct {
		idx  []byte
		want []int64
	}{
		{nil, offsets},
		{rawTestIndex(data, 65536, 131073), []int64{0, offsets[3]}},
		{rawTestIndex(data, 65533, 131072, 131079), offsets},
	} {
		var last int64
		got, e := ScanRaw(t.Context(), bytes.NewReader(data), int64(len(data)), tc.idx, marker, func(n int64) {
			if n <= last || n-last > 65536 {
				t.Fatal(n, last)
			}
			last = n
		})
		if e != nil || got.Count != int64(len(tc.want)) || !slices.Equal(got.Offsets, tc.want) || last != int64(len(data)) {
			t.Fatal(got, e, last)
		}
	}
	repeated := bytes.Repeat([]byte("a"), 1<<20)
	got, err := ScanRaw(t.Context(), bytes.NewReader(repeated), int64(len(repeated)), nil, []byte("aaa"), nil)
	if err != nil || got.Count != 1<<20-2 || len(got.Offsets) != 128 || got.Offsets[127] != 127 {
		t.Fatal(got, err)
	}
}

func TestRawSearchRejectsPartialResults(t *testing.T) {
	data := bytes.Repeat([]byte("a"), 1<<17)
	valid := rawTestIndex(data, 5)
	bad := bytes.Clone(valid)
	bad[len(bad)-1] ^= 1
	for _, idx := range [][]byte{bad, {}, valid[:20], rawTestIndex(data, 0), rawTestIndex(data, 7, 7)} {
		if got, err := ScanRaw(t.Context(), bytes.NewReader(data), int64(len(data)), idx, []byte("aa"), nil); err == nil || got.Count != 0 || len(got.Offsets) > 0 {
			t.Fatal(got, err)
		}
	}
	for _, n := range []int64{65536, int64(len(data))} {
		ctx, cancel := context.WithCancel(t.Context())
		got, e := ScanRaw(ctx, bytes.NewReader(data), int64(len(data)), valid, []byte("a"), func(done int64) {
			if done == n {
				cancel()
			}
		})
		cancel()
		if e != context.Canceled || got.Count != 0 {
			t.Fatal(got, e)
		}
	}
	if got, e := ScanRaw(t.Context(), bytes.NewReader(data), int64(len(data)+1), nil, []byte("a"), nil); e != io.EOF || got.Count != 0 {
		t.Fatal(got, e)
	}
	for _, needle := range [][]byte{nil, make([]byte, 513)} {
		if _, e := ScanRaw(t.Context(), bytes.NewReader(data), int64(len(data)), nil, needle, nil); e == nil {
			t.Fatal(len(needle))
		}
	}
}

func FuzzRawSearch(f *testing.F) {
	f.Add([]byte("ababababa"), []byte("aba"), uint16(4))
	f.Add([]byte("aaaaaa"), []byte("aa"), uint16(1))
	f.Fuzz(func(t *testing.T, data, pattern []byte, cut uint16) {
		if len(data) < 2 || len(data) > 1<<17 || len(pattern) == 0 || len(pattern) > 512 {
			return
		}
		split := 1 + int(cut)%(len(data)-1)
		got, e := ScanRaw(t.Context(), bytes.NewReader(data), int64(len(data)), rawTestIndex(data, split), pattern, nil)
		if e != nil {
			t.Fatal(e)
		}
		var count int64
		for i := 0; i+len(pattern) <= len(data); i++ {
			if i < split && i+len(pattern) > split {
				continue
			}
			if bytes.Equal(data[i:i+len(pattern)], pattern) {
				if count < 128 && (int64(len(got.Offsets)) <= count || got.Offsets[count] != int64(i)) {
					t.Fatal(i, got)
				}
				count++
			}
		}
		if count != got.Count || int64(len(got.Offsets)) != min(count, 128) {
			t.Fatal(count, got)
		}
	})
}

func TestRawSearchSnapshotsInputs(t *testing.T) {
	data := bytes.Repeat([]byte("a"), 65540)
	pattern := []byte("aa")
	idx := rawTestIndex(data, 65537)
	changed := idx[len(idx)-1] ^ 1
	got, err := ScanRaw(t.Context(), bytes.NewReader(data), int64(len(data)), idx, pattern, func(int64) {
		pattern[0] = 'b'
		idx[len(idx)-1] = changed
	})
	if err != nil || got.Count != int64(len(data)-2) {
		t.Fatal(err, got.Count)
	}
}
