package harness

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/Liccsu/wirepeek/internal/engine"
)

type FileInput struct {
	Name string `json:"name" jsonschema:"A file name in the configured root, ending in .raw, .log, .txt or .bin. No directories."`
}

func (s *service) file(name string, export bool, run func(*os.Root) error) error {
	if !filepath.IsLocal(name) || strings.ContainsAny(name, "/\\:\x00") || len(name) > 240 || name != strings.TrimSpace(name) {
		return fmt.Errorf("INVALID_NAME: expected a single local file name")
	}
	switch strings.ToLower(filepath.Ext(name)) {
	case ".json":
		if !export {
			return fmt.Errorf("use .raw, .log, .bin or .txt for byte streams")
		}
	case ".raw", ".log", ".bin", ".txt":
		if export {
			return fmt.Errorf("capture exports require .json")
		}
	default:
		return fmt.Errorf("unsupported file extension")
	}
	r, err := os.OpenRoot(s.Root)
	if err != nil {
		return err
	}
	return errors.Join(run(r), r.Close())
}

func (s *service) importLog(ctx context.Context, start func() error) (any, error) {
	if !s.opening.TryLock() {
		return nil, fmt.Errorf("LINK_BUSY: connect or import in progress")
	}
	defer s.opening.Unlock()
	if err := start(); err != nil {
		return nil, err
	}
	s.changed(Reset)
	ctx, cancel := context.WithTimeout(ctx, 120*time.Second)
	defer cancel()
	return s.wait(ctx, func(v engine.View) (any, bool, error) {
		if v.Status.State == "IMPORTING" {
			return nil, false, nil
		}
		if v.Status.Source != "file" {
			return nil, false, fmt.Errorf("import interrupted by %s", v.Status.State)
		}
		if v.Status.Error != "" {
			return nil, false, errors.New(v.Status.Error)
		}
		if v.Status.FileRead != v.Status.FileSize {
			return nil, false, fmt.Errorf("IMPORT_INTERRUPTED: %d/%d", v.Status.FileRead, v.Status.FileSize)
		}
		return s.status(v), true, nil
	})
}

func (s *service) files() {
	tool(s, "start_recording", "Record exact incoming bytes in a new file under root. Can start before connecting. Never overwrites.", control, func(_ context.Context, in FileInput) (any, error) {
		var started engine.Recording
		err := s.file(in.Name, false, func(r *os.Root) error {
			var err error
			started, err = s.Engine.StartRecordingAt(r, in.Name)
			return err
		})
		return started, err
	})
	tool(s, "stop_recording", "Flush and close the current RX file. Treat write errors or lost bytes as failure.", control, func(_ context.Context, _ empty) (any, error) {
		r := s.Engine.StopRecording()
		if r.Error != "" || r.Dropped != 0 {
			return nil, fmt.Errorf("RECORDING_FAILED: %s, written=%d dropped=%d", r.Error, r.Bytes, r.Dropped)
		}
		return r, nil
	})
	tool(s, "export_capture", "Export one full capture, raw hex and metadata to a NEW .json file under root.", control, func(_ context.Context, in struct {
		ID   uint64 `json:"id"`
		Name string `json:"name" jsonschema:"A new .json file without directory components"`
	}) (any, error) {
		c, err := s.Engine.Capture(in.ID)
		if err != nil {
			return nil, err
		}
		data, err := json.MarshalIndent(c, "", "  ")
		if err != nil {
			return nil, err
		}
		err = s.file(in.Name, true, func(r *os.Root) error {
			f, err := r.OpenFile(in.Name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
			if err != nil {
				return err
			}
			_, err = f.Write(data)
			if err = errors.Join(err, f.Close()); err != nil {
				return errors.Join(err, r.Remove(in.Name))
			}
			return nil
		})
		return fields{"name": in.Name, "bytes": len(data), "id": c.ID}, err
	})
	tool(s, "open_example", "Load the bundled local UART fault trace into an empty idle terminal and wait for the last frame. No hardware required.", control, func(ctx context.Context, _ empty) (any, error) {
		return s.importLog(ctx, func() error { return s.Engine.ImportExample(s.Example) })
	})
	tool(s, "open_log", "Load a regular RX file under root when disconnected and not recording. Wait for completion (120 s) or use disconnect to interrupt.", control, func(ctx context.Context, in struct {
		FileInput
		ReceiveEncoding string `json:"receiveEncoding,omitempty" jsonschema:"Text for the whole file: utf-8 (default), gbk, gb18030. Raw evidence is unchanged."`
		Replace         bool   `json:"replace,omitempty" jsonschema:"Explicitly replace any current log buffer, retaining captures"`
	}) (any, error) {
		return s.importLog(ctx, func() error {
			return s.file(in.Name, false, func(r *os.Root) error { return s.Engine.ImportAtEncoded(r, in.Name, in.Replace, in.ReceiveEncoding) })
		})
	})
}
