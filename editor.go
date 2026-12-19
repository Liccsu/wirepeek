package main

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"path/filepath"
	"runtime"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/Liccsu/wirepeek/internal/firmware"
	"github.com/egoist/mygo"
)

var errEditorPath = errors.New("请选择本机 C、C++、汇编、Rust 或 Go 源码，路径不能包含特殊分隔符")

// Build only a vscode://file URL. No workspace, remote authority, shell
// command, URL or editor executable can be supplied by the page or ELF.
func editorURL(path string, line uint32) (string, error) {
	if line == 0 || !utf8.ValidString(path) || !filepath.IsAbs(path) || filepath.Clean(path) != path {
		return "", errEditorPath
	}
	switch strings.ToLower(filepath.Ext(path)) {
	case ".c", ".h", ".cpp", ".cxx", ".cc", ".hpp", ".hxx", ".hh", ".s", ".asm", ".rs", ".go":
	default:
		return "", errEditorPath
	}
	volume := filepath.VolumeName(path)
	if volume != "" && (len(volume) != 2 || volume[1] != ':' || !strings.ContainsRune("abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ", rune(volume[0]))) {
		return "", errEditorPath
	}
	rest := filepath.ToSlash(path[len(volume):])
	if strings.ContainsAny(rest, "\\:?#%") || strings.HasPrefix(rest, "//") || strings.IndexFunc(rest, func(r rune) bool { return !unicode.IsPrint(r) }) >= 0 {
		return "", errEditorPath
	}
	if volume != "" {
		rest = "/" + volume + rest
	}
	target := url.URL{Scheme: "vscode", Host: "file", Path: fmt.Sprintf("%s:%d:1", rest, line)}
	return target.String(), nil
}

// Windows legacy MessageBox ignores custom labels and the default button.
// Require positive verification there. The legacy fallback has no checkbox.
func editorConsent(result mygo.MessageResult, windows bool) bool {
	return result.Button == 0 && (!windows || result.CheckboxChecked)
}

func (t *Terminal) OpenSource(ctx context.Context, id uint64, digest string, index int) (bool, error) {
	confirm := func(path string, line uint32, status string) (bool, error) {
		state := "无法核对源码版本，行号可能有偏差"
		if status == "equal" {
			state = "源码校验值一致，目标固件仍未核验"
		}
		opts := mygo.MessageOptions{
			Parent: mygo.CallerWindow(ctx), Type: mygo.MessageQuestion, Title: "源码定位",
			Message: fmt.Sprintf("将快照 #%d 的源码位置交给系统注册的 vscode 处理程序？", id),
			Detail:  fmt.Sprintf("%s\n第 %d 行\n%s", path, line, state),
			Buttons: []string{"打开源码", "取消"}, DefaultButton: 1, CancelButton: 1,
		}
		const windows = runtime.GOOS == "windows"
		if windows {
			opts.CheckboxLabel = "允许将上述文件位置交给编辑器"
		}
		answer, err := mygo.Dialog.Message(opts)
		if err != nil {
			return false, errors.New("无法确认源码定位请求")
		}
		if windows && answer.Button == 0 && !answer.CheckboxChecked {
			return false, errors.New("未勾选授权，不会打开源码")
		}
		return editorConsent(answer, windows), err
	}
	return t.openSource(ctx, id, digest, index, sourcePicker(ctx), confirm, mygo.Shell.OpenExternal)
}

func (t *Terminal) openSource(ctx context.Context, id uint64, digest string, index int, choose func() (string, error), confirm func(string, uint32, string) (bool, error), launch func(string) error) (bool, error) {
	if !t.firmwareBusy.CompareAndSwap(false, true) {
		return false, errors.New("固件操作尚未结束")
	}
	defer t.firmwareBusy.Store(false)
	if err := t.validateSource(ctx, id, digest, index); err != nil {
		return false, err
	}
	path, err := choose()
	if err != nil || path == "" {
		return false, err
	}
	line := t.annotations.Rows[index].SourceLine
	target, err := editorURL(path, line)
	if err != nil {
		return false, err
	}
	inspect := func() (firmware.SourceRevision, error) {
		readCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		return t.sources[index].InspectSource(readCtx, path)
	}
	before, err := inspect()
	if err != nil {
		return false, err
	}
	if before.Comparison == "different" {
		return false, errors.New("源码校验值不同，请选择与固件对应的版本")
	}
	yes, err := confirm(path, line, before.Comparison)
	if err != nil {
		return false, err
	}
	if !yes {
		return false, nil
	}
	after, err := inspect()
	if err != nil {
		return false, err
	}
	if after != before {
		return false, errors.New("确认期间源码已变化，请重新选择")
	}
	if err := ctx.Err(); err != nil {
		return false, err
	}
	if err := launch(target); err != nil {
		return false, errors.New("无法发送定位请求，请检查 VS Code 的 vscode 协议关联")
	}
	return true, nil
}
