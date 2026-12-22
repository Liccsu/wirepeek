package engine

import (
	"bufio"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

type Recording struct {
	Path    string `json:"path"`
	Index   string `json:"index,omitempty"`
	Active  bool   `json:"active"`
	Bytes   uint64 `json:"bytes"`
	Dropped uint64 `json:"dropped"`
	Error   string `json:"error"`
}
type rawChunk struct {
	data  []byte
	start segment
}
type recorder struct {
	channelRecordID  uint64 // immutable once published, scoped to the primary engine or extra channel group
	path             string
	queue            chan rawChunk
	stop             chan struct{}
	done             chan struct{}
	accept           sync.RWMutex
	active           atomic.Bool
	indexed          atomic.Bool
	written, dropped atomic.Uint64
	queued           atomic.Uint64
	err              atomic.Pointer[string]
	once             sync.Once
}

func newRecorder(path string) (*recorder, error) {
	dir, err := os.OpenRoot(filepath.Dir(path))
	if err != nil {
		return nil, fmt.Errorf("raw log: %w", err)
	}
	return newRecorderAt(dir, filepath.Base(path))
}

// IsRecordingIndexPath identifies the reserved suffix of a RAW sidecar.
// Win32 may treat trailing dots and spaces as insignificant.
func IsRecordingIndexPath(path string) bool {
	name := strings.TrimRight(filepath.Base(path), " .")
	return strings.HasSuffix(strings.ToLower(name), indexSuffix)
}

// The writer owns dir for the lifetime of both files. A stale index cannot
// silently attach to a new recording, even when only one segment is written.
func newRecorderAt(dir *os.Root, name string) (*recorder, error) {
	// A different writer may need this name only at its next boundary.
	if IsRecordingIndexPath(name) {
		return nil, errors.Join(errors.New("请勿使用分界索引扩展名 .wpidx 录制原始字节"), dir.Close())
	}
	if _, err := dir.Lstat(name + indexSuffix); !errors.Is(err, os.ErrNotExist) {
		if err == nil {
			err = os.ErrExist
		}
		return nil, errors.Join(fmt.Errorf("RAW_INDEX: %s%s: %w", name, indexSuffix, err), dir.Close())
	}
	recordingSetup.RLock()
	defer recordingSetup.RUnlock()
	f, err := dir.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return nil, errors.Join(fmt.Errorf("raw log: %w", err), dir.Close())
	}
	info, err := f.Stat()
	if err != nil {
		return nil, errors.Join(fmt.Errorf("raw log: %w", err), f.Close(), dir.Close())
	}
	r := newWriterRecorder(filepath.Join(dir.Name(), name), f, dir)
	recordingFiles.Store(r, info)
	return r, nil
}
func newWriterRecorder(path string, w io.WriteCloser, dir *os.Root) *recorder {
	r := &recorder{path: path, queue: make(chan rawChunk, 128), stop: make(chan struct{}), done: make(chan struct{})}
	r.active.Store(true)
	go r.run(w, dir)
	return r
}
func (r *recorder) fail(err error) {
	for {
		prev := r.err.Load()
		s := err.Error()
		if prev != nil {
			s = *prev + " · " + s
		}
		if r.err.CompareAndSwap(prev, &s) {
			break
		}
	}
	r.active.Store(false)
}
func (r *recorder) offer(b []byte, start segment) {
	if !r.active.Load() {
		return
	}
	// Closing never makes the transport wait, including slow disk flushes.
	if !r.accept.TryRLock() {
		r.dropped.Add(uint64(len(b)))
		return
	}
	defer r.accept.RUnlock()
	if !r.active.Load() {
		return
	}
	select {
	case r.queue <- rawChunk{b, start}:
		r.queued.Add(uint64(len(b)))
	default:
		r.dropped.Add(uint64(len(b)))
		r.fail(fmt.Errorf("RAW_QUEUE_FULL: recording stopped; %d byte chunk omitted", len(b)))
	}
}
func (r *recorder) close() {
	r.once.Do(func() { r.accept.Lock(); r.active.Store(false); close(r.stop); r.accept.Unlock() })
	<-r.done
}
func (r *recorder) status() Recording {
	s := Recording{Path: r.path, Active: r.active.Load(), Bytes: r.written.Load(), Dropped: r.dropped.Load()}
	if r.indexed.Load() {
		s.Index = filepath.Base(r.path) + indexSuffix
	}
	if p := r.err.Load(); p != nil {
		s.Error = *p
	}
	select {
	case <-r.done:
		// Only a finished writer can distinguish buffered bytes from loss.
		s.Bytes = r.written.Load()
		if queued := r.queued.Load(); queued > s.Bytes {
			s.Dropped += queued - s.Bytes
		}
	default:
	}
	return s
}

type countingWriter struct {
	io.Writer
	bytes *atomic.Uint64
}

func (w countingWriter) Write(b []byte) (int, error) {
	n, err := w.Writer.Write(b)
	w.bytes.Add(uint64(n))
	return n, err
}

func (r *recorder) run(w io.WriteCloser, dir *os.Root) {
	defer close(r.done)
	defer recordingFiles.Delete(r)
	var idx indexWriter
	digest := sha256.New()
	// Count only bytes accepted by the file, not bytes in the buffer.
	bw := bufio.NewWriterSize(io.MultiWriter(countingWriter{w, &r.written}, digest), 64<<10)
	tick := time.NewTicker(time.Second)
	defer tick.Stop()
	failed, indexFailed := false, false
	write := func(b rawChunk) {
		if failed || indexFailed {
			return
		}
		if b.start != 0 {
			offset := r.written.Load() + uint64(bw.Buffered())
			if offset > 0 {
				if err := idx.add(dir, filepath.Base(r.path), b.start, offset); err != nil {
					indexFailed = true
					r.fail(fmt.Errorf("RAW_INDEX: %w", err))
					return
				}
				r.indexed.Store(true)
			}
		}
		_, err := bw.Write(b.data)
		if err != nil {
			failed = true
			r.fail(fmt.Errorf("RAW_WRITE: %w", err))
		}
	}
	finish := func() {
		var flushErr error
		if !failed {
			flushErr = bw.Flush()
		}
		if err := errors.Join(flushErr, w.Close()); err != nil {
			r.fail(fmt.Errorf("RAW_CLOSE: %w", err))
			failed = true
		}
		if err := idx.finish(dir, digest, r.written.Load(), !failed); err != nil {
			r.fail(fmt.Errorf("RAW_INDEX: %w", err))
		}
	}
	drain := func() {
		for {
			select {
			case b := <-r.queue:
				write(b)
			default:
				finish()
				return
			}
		}
	}
	for {
		select {
		case b := <-r.queue:
			write(b)
		case <-tick.C:
			if !failed {
				if err := bw.Flush(); err != nil {
					failed = true
					r.fail(fmt.Errorf("RAW_FLUSH: %w", err))
				}
			}
			if !r.active.Load() {
				// Failed recordings drain their accepted prefix and close themselves.
				drain()
				return
			}
		case <-r.stop:
			drain()
			return
		}
	}
}
