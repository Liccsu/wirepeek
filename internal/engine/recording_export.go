package engine

import (
	"context"
	"errors"
	"os"
	"sync"
)

// Recording opens may overlap. Export checks exclude the whole interval
// from exclusive create through registration, before the writer is visible
// in the channel list. Never hold this lock for encoding, writing or sync.
var recordingSetup sync.RWMutex

// A retired writer may still be flushing while its replacement is active.
// Deletion never waits for another open or export.
var recordingFiles sync.Map // *recorder -> os.FileInfo

var (
	ErrExportRecording = errors.New("无法覆盖正在录制或收尾的 RAW 文件，请选择其他位置")
	ErrExportChanged   = errors.New("导出目标已变化或无法核对，请重新选择位置")
)

// PrepareExport pins the selected identity, including absence. Even if a
// new recording starts and finishes while the JSON is being staged, it
// must not be replaced. Only opens in this process participate in the lock.
func PrepareExport(ctx context.Context, path string) (func(string) error, error) {
	recordingSetup.Lock()
	selected, err := exportFileInfo(path)
	recordingSetup.Unlock()
	if err != nil {
		return nil, err
	}
	return func(temp string) error {
		recordingSetup.Lock()
		defer recordingSetup.Unlock()
		current, err := exportFileInfo(path)
		if err != nil {
			return err
		}
		if (selected == nil) != (current == nil) || selected != nil && !os.SameFile(selected, current) {
			return ErrExportChanged
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		return os.Rename(temp, path)
	}, nil
}

func exportFileInfo(path string) (os.FileInfo, error) {
	info, err := os.Stat(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	// On Windows SameFile may fail to load an ID lazily. Resolve it now,
	// without opening a potentially special file for reading.
	if !os.SameFile(info, info) {
		return nil, ErrExportChanged
	}
	recordingFiles.Range(func(_, value any) bool {
		if os.SameFile(info, value.(os.FileInfo)) {
			err = ErrExportRecording
			return false
		}
		return true
	})
	return info, err
}
