package engine

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"time"

	"github.com/Liccsu/wirepeek/internal/stream"
	"github.com/Liccsu/wirepeek/internal/transport"
)

// Import parses an existing RX log with the same framing and crash rules as a
// live session. Only file reads may wait for the ingest queue. A live device
// is never disconnected or throttled to make room for an import.
func (e *Engine) Import(path string) error {
	return e.ImportEncoded(path, "")
}

// ImportEncoded applies a single explicit text encoding to a raw file.
// Boundary indexes always refer to unmodified byte offsets.
func (e *Engine) ImportEncoded(path, encoding string) error {
	return e.openLog(path, os.Stat, os.Lstat, os.Open, false, encoding)
}

// ImportAt confines both the preflight check and open to the same directory.
func (e *Engine) ImportAt(root *os.Root, name string, replace bool) error {
	return e.ImportAtEncoded(root, name, replace, "")
}

func (e *Engine) ImportAtEncoded(root *os.Root, name string, replace bool, encoding string) error {
	return e.openLog(name, root.Stat, root.Lstat, root.Open, !replace, encoding)
}

func (e *Engine) openLog(path string, stat, lstat func(string) (os.FileInfo, error), open func(string) (*os.File, error), emptyOnly bool, encoding string) error {
	codec, err := stream.NewTextCodec(encoding)
	if err != nil {
		return err
	}
	// Opening a named pipe can wait forever for a writer. Check the path
	// before opening it, then check the actual descriptor again below.
	if info, err := stat(path); err != nil {
		return err
	} else if !info.Mode().IsRegular() {
		return fmt.Errorf("请选择普通日志文件")
	}
	f, err := open(path)
	if err != nil {
		return err
	}
	info, err := f.Stat()
	if err != nil {
		return errors.Join(err, f.Close())
	}
	if !info.Mode().IsRegular() {
		return errors.Join(fmt.Errorf("请选择普通日志文件"), f.Close())
	}
	idx, err := readIndex(path+indexSuffix, lstat, open)
	if err != nil {
		return errors.Join(fmt.Errorf("RAW_INDEX: %w", err), f.Close())
	}
	return e.importLog(filepath.Base(path), logSource{ReaderAt: f, Close: f.Close, index: idx, codec: codec, encoding: encoding}, info.Size(), emptyOnly)
}

// ImportExample goes through the file reader, including its connection and
// recording guards. Mark the source in snapshot metadata as well as the UI.
func (e *Engine) ImportExample(data []byte) error {
	return e.importLog("示例 · uart-fault.txt", logSource{ReaderAt: bytes.NewReader(data), Close: func() error { return nil }}, int64(len(data)), true)
}

type logSource struct {
	io.ReaderAt
	Close    func() error
	index    []byte
	codec    stream.TextCodec
	encoding string
}

func (e *Engine) importLog(name string, f logSource, size int64, emptyOnly bool) error {
	e.control.Lock()
	defer e.control.Unlock()
	s := e.status.Load()
	if e.closed || s.State != "DISCONNECTED" || s.RetryAt != 0 {
		return errors.Join(fmt.Errorf("请先断开连接或停止重连"), f.Close())
	}
	if r := e.record.Load(); r != nil && r.active.Load() {
		return errors.Join(fmt.Errorf("请先停止录制"), f.Close())
	}
	e.stop()
	if emptyOnly {
		// A disconnect can reach the UI before the last RX packet. Check the
		// worker after the session boundary, not the last published UI frame.
		var occupied bool
		e.dispatchLocked(func(w *worker) {
			occupied = w.ring.Len() != 0 || w.framer.PendingBytes() != 0
		}, true)
		if occupied {
			return errors.Join(fmt.Errorf("BUFFER_NOT_EMPTY: 已收到日志，保留当前缓冲区。清空后可打开。"), f.Close())
		}
	}
	id, err := e.nextSessionLocked()
	if err != nil {
		return errors.Join(err, f.Close())
	}
	ctx, cancel := context.WithCancel(context.Background())
	e.cancel = cancel
	e.sessionDone = make(chan struct{})
	state := transport.Status{SessionID: id, ReceiveEncoding: f.encoding, State: "IMPORTING", Source: "file", Endpoint: name, FileSize: size}
	if f.index != nil {
		state.IndexState = "checking"
	}
	e.setStatus(state)
	go e.importFile(ctx, f, state, e.sessionDone)
	return nil
}

func (e *Engine) importFile(ctx context.Context, f logSource, state transport.Status, done chan struct{}) {
	defer close(done)
	importedAt := time.Now().Format(time.RFC3339Nano)
	var entries replayEntries
	state.IndexState = "absent"
	if f.index != nil {
		var err error
		entries, err = verifyIndex(ctx, f, state.FileSize, f.index)
		if err != nil {
			state.State = "DISCONNECTED"
			state.IndexState = "invalid"
			state.Error = fmt.Sprintf("RAW_INDEX: %v", errors.Join(err, f.Close()))
			e.setStatus(state)
			return
		}
	}
	name := state.Endpoint
	if f.index != nil {
		state.IndexState = "verified"
	}
	e.input <- packet{command: func(w *worker) {
		w.detector.Boundary("打开日志")
		w.clearBuffer()
		w.framer.Codec = f.codec
		// Raw logs and examples have no receive clock.
		w.detector.SetTimed(false)
		w.meta = map[string]string{"transport": "file", "endpoint": name, "boundary_index": state.IndexState, "imported_at": importedAt}
		if f.encoding != "" {
			w.meta["receive_encoding"] = f.encoding
		}
	}}
	// Read the length seen at open, even if another program keeps appending.
	reader := io.NewSectionReader(f, 0, state.FileSize)
	progress := time.Now()
	reason := "文件结束"
	for ctx.Err() == nil {
		b := make([]byte, 32768)
		n, err := reader.Read(b)
		for data := b[:n]; len(data) > 0 && ctx.Err() == nil; {
			start, count := entries.split(state.FileRead, len(data))
			select {
			case e.input <- packet{data: data[:count:count], replay: start}:
				state.FileRead += int64(count)
				data = data[count:]
			case <-ctx.Done():
			}
		}
		if err != nil {
			if err != io.EOF {
				state.Error = err.Error()
			} else if state.FileRead != state.FileSize && ctx.Err() == nil {
				state.Error = fmt.Sprintf("日志已截断 (%d / %d B)", state.FileRead, state.FileSize)
			}
			break
		}
		if time.Since(progress) >= 100*time.Millisecond {
			progress = time.Now()
			e.setStatus(state)
		}
	}
	if ctx.Err() != nil {
		reason = "已停止读取"
	}
	if err := f.Close(); err != nil {
		state.Error = fmt.Sprintf("%s %v", state.Error, err)
	}
	if state.Error != "" {
		reason = state.Error
	}
	ack := make(chan struct{})
	e.input <- packet{boundary: reason, ack: ack}
	<-ack
	state.State = "DISCONNECTED"
	e.setStatus(state)
}
