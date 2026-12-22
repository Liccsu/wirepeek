package engine

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
)

type RawContext struct {
	Before string `json:"before"`
	After  string `json:"after"`
}

// RawMatches counts overlapping exact byte matches. Keep only the first 128
// zero-based offsets even for very common patterns.
type RawMatches struct {
	Count    int64
	Offsets  []int64
	Contexts []RawContext
}

// ScanRaw runs on a file worker, without capturing or locking an Engine.
// The caller owns the reader and sidecar and must check file stability before
// publishing. Progress reports bytes only, never unverified match offsets.
func ScanRaw(ctx context.Context, source io.ReaderAt, size int64, index, needle []byte, progress func(int64)) (RawMatches, error) {
	if err := ctx.Err(); err != nil {
		return RawMatches{}, err
	}
	if size < 0 || len(needle) == 0 || len(needle) > maxQueryBytes {
		return RawMatches{}, errors.New("invalid RAW size or search length")
	}
	// Progress callbacks must not be able to change a validated boundary
	// or invalidate the prefix table by reusing their caller's buffers.
	needle = bytes.Clone(needle)
	var entries replayEntries
	if index != nil {
		if len(index) > maxIndexSize {
			return RawMatches{}, errors.New("oversized RAW index")
		}
		index = bytes.Clone(index)
		var err error
		entries, err = indexLayout(size, index)
		if err != nil {
			return RawMatches{}, err
		}
	}
	// KMP retains just a prefix length across reads. A recorded boundary
	// invalidates it even at the very first byte of the next block.
	prefix := make([]int, len(needle))
	for i, j := 1, 0; i < len(needle); i++ {
		for j > 0 && needle[i] != needle[j] {
			j = prefix[j-1]
		}
		if needle[i] == needle[j] {
			j++
		}
		prefix[i] = j
	}
	var out RawMatches
	matched := 0
	digest := sha256.New()
	// Keep the tail of the same indexed segment before the read buffer.
	// A match can start in that tail and finish in the new block.
	const radius = 16
	carry := len(needle) + radius
	buf := make([]byte, carry+(64<<10))
	start := carry
	pending := 0
	for pos := int64(0); pos < size; {
		if err := ctx.Err(); err != nil {
			return RawMatches{}, err
		}
		block := buf[carry:][:min(size-pos, 64<<10)]
		base := carry
		n, err := source.ReadAt(block, pos)
		if err != nil && !(err == io.EOF && n == len(block)) {
			return RawMatches{}, err
		}
		if n != len(block) {
			return RawMatches{}, io.ErrUnexpectedEOF
		}
		if index != nil {
			digest.Write(block)
		}
		for len(block) > 0 {
			boundary, count := entries.split(pos, len(block))
			if boundary != 0 {
				matched = 0
				start = base
			} else {
				// Finish suffixes from the preceding read, even after
				// the 128th hit. This slice ends at the next boundary.
				for j := pending; j < len(out.Contexts); j++ {
					c := &out.Contexts[j]
					need := radius - len(c.After)/2
					c.After += fmt.Sprintf("%X", block[:min(count, need)])
				}
			}
			pending = len(out.Contexts)
			for i, b := range block[:count] {
				for matched > 0 && needle[matched] != b {
					matched = prefix[matched-1]
				}
				if needle[matched] == b {
					matched++
				}
				if matched == len(needle) {
					if out.Count < 128 {
						out.Offsets = append(out.Offsets, pos+int64(i+1-len(needle)))
						end := base + i + 1
						begin := end - len(needle)
						out.Contexts = append(out.Contexts, RawContext{
							Before: fmt.Sprintf("%X", buf[max(start, begin-radius):begin]),
							After:  fmt.Sprintf("%X", buf[end:min(base+count, end+radius)]),
						})
					}
					out.Count++
					matched = prefix[matched-1]
				}
			}
			base += count
			block = block[count:]
			pos += int64(count)
		}
		keep := min(carry, base-start)
		start = carry - keep
		copy(buf[start:carry], buf[base-keep:base])
		if progress != nil {
			progress(pos)
		}
	}
	if err := ctx.Err(); err != nil {
		return RawMatches{}, err
	}
	if index != nil {
		if err := checkIndexDigest(digest, index); err != nil {
			return RawMatches{}, err
		}
	}
	if err := ctx.Err(); err != nil {
		return RawMatches{}, err
	}
	return out, nil
}
