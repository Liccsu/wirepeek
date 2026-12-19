package engine

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"
	"hash"
	"io"
	"os"
)

// Only nonempty segments after the first require an index. Version 1 stores
// magic, (kind byte, absolute byte offset u64 LE)*, RAW length u64 LE, then
// SHA-256 of RAW followed by all preceding index bytes. RAW stays unchanged.
type segment byte

const (
	newConnection segment = 1
	targetReset   segment = 2
	indexSuffix           = ".wpidx"
	indexMagic            = "WPKIDX1\n"
	entrySize             = 9
	maxEntries            = 65536
	maxIndexSize          = len(indexMagic) + entrySize*maxEntries + 8 + sha256.Size
)

type indexWriter struct {
	file *os.File
	body []byte
}

func (w *indexWriter) add(dir *os.Root, name string, kind segment, offset uint64) error {
	if w.file == nil {
		// Reserve the sidecar before the first byte across a discontinuity.
		// An interrupted recording leaves an invalid index, never a false join.
		f, err := dir.OpenFile(name+indexSuffix, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
		if err != nil {
			return err
		}
		w.file = f
		w.body = []byte(indexMagic)
	}
	if len(w.body) >= len(indexMagic)+entrySize*maxEntries {
		return fmt.Errorf("recording stopped at %d segment boundaries", maxEntries)
	}
	w.body = binary.LittleEndian.AppendUint64(append(w.body, byte(kind)), offset)
	return nil
}

func (w *indexWriter) finish(dir *os.Root, digest hash.Hash, size uint64, valid bool) error {
	var err error
	if w.file != nil {
		if valid {
			w.body = binary.LittleEndian.AppendUint64(w.body, size)
			digest.Write(w.body)
			_, err = w.file.Write(digest.Sum(w.body))
		}
		err = errors.Join(err, w.file.Close())
	}
	if dir != nil {
		err = errors.Join(err, dir.Close())
	}
	return err
}

// Read the sidecar using the same file authority as the user-selected RAW.
// The MCP request's root is closed as soon as the import has started.
func readIndex(name string, stat func(string) (os.FileInfo, error), open func(string) (*os.File, error)) ([]byte, error) {
	info, err := stat(name)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() || info.Size() > int64(maxIndexSize) {
		return nil, fmt.Errorf("expected a regular index of at most %d bytes", maxIndexSize)
	}
	f, err := open(name)
	if err != nil {
		return nil, err
	}
	if info, err := f.Stat(); err != nil || !info.Mode().IsRegular() {
		return nil, errors.Join(err, fmt.Errorf("not a regular index"), f.Close())
	}
	b, err := io.ReadAll(io.LimitReader(f, int64(maxIndexSize)+1))
	if err = errors.Join(err, f.Close()); err != nil {
		return nil, err
	}
	n := len(b) - len(indexMagic) - 8 - sha256.Size
	if len(b) > maxIndexSize || n < entrySize || n%entrySize != 0 || !bytes.HasPrefix(b, []byte(indexMagic)) {
		return nil, fmt.Errorf("invalid or unfinished index")
	}
	return b, nil
}

// indexLayout validates framing and offsets only. No result may leave the
// reader until the digest over the same RAW bytes and index has passed.
func indexLayout(size int64, idx []byte) (replayEntries, error) {
	n := len(idx) - len(indexMagic) - 8 - sha256.Size
	if size < 0 || n < entrySize || n%entrySize != 0 || len(idx) > maxIndexSize || !bytes.HasPrefix(idx, []byte(indexMagic)) {
		return nil, fmt.Errorf("invalid or unfinished index")
	}
	body := idx[:len(idx)-sha256.Size]
	if binary.LittleEndian.Uint64(body[len(body)-8:]) != uint64(size) {
		return nil, fmt.Errorf("RAW length mismatch")
	}
	entries := body[len(indexMagic) : len(body)-8]
	var prev uint64
	for p := entries; len(p) > 0; p = p[entrySize:] {
		kind, offset := segment(p[0]), binary.LittleEndian.Uint64(p[1:])
		if (kind != newConnection && kind != targetReset) || offset <= prev || offset >= uint64(size) {
			return nil, fmt.Errorf("invalid recording boundary at %d", offset)
		}
		prev = offset
	}
	return entries, nil
}

func checkIndexDigest(h hash.Hash, idx []byte) error {
	end := len(idx) - sha256.Size
	h.Write(idx[:end])
	if !bytes.Equal(h.Sum(nil), idx[end:]) {
		return fmt.Errorf("SHA-256 mismatch between RAW and index")
	}
	return nil
}

// Verify before clearing the previous logs. No unverified offset reaches the
// framer. Large recordings are hashed on the cancellable file worker.
func verifyIndex(ctx context.Context, f io.ReaderAt, size int64, idx []byte) (replayEntries, error) {
	entries, err := indexLayout(size, idx)
	if err != nil {
		return nil, err
	}
	digest := sha256.New()
	buf := make([]byte, 128<<10)
	for pos := int64(0); pos < size; {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		n, err := f.ReadAt(buf[:min(int64(len(buf)), size-pos)], pos)
		if err != nil {
			return nil, err
		}
		digest.Write(buf[:n])
		pos += int64(n)
	}
	if err := checkIndexDigest(digest, idx); err != nil {
		return nil, err
	}
	return entries, nil
}

type replayEntries []byte

// Limit each packet to a continuous run, even at a file read boundary.
func (p *replayEntries) split(pos int64, available int) (segment, int) {
	var kind segment
	if len(*p) > 0 && int64(binary.LittleEndian.Uint64((*p)[1:])) == pos {
		kind = segment((*p)[0])
		*p = (*p)[entrySize:]
	}
	if len(*p) > 0 {
		remaining := int64(binary.LittleEndian.Uint64((*p)[1:])) - pos
		available = int(min(int64(available), remaining))
	}
	return kind, available
}
