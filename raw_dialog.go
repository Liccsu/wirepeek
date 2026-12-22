package main

import (
	"context"
	"errors"
	"path/filepath"
	"sync"

	"github.com/Liccsu/wirepeek/internal/engine"
	"github.com/Liccsu/wirepeek/internal/stream"
	"github.com/egoist/mygo"
)

type rawSearchState struct {
	mu       sync.Mutex
	token    string
	progress rawProgress
}

type rawProgress struct {
	Done int64 `json:"done"`
	Size int64 `json:"size"`
}

type rawResult struct {
	Name     string              `json:"name"`
	Size     int64               `json:"size"`
	Indexed  bool                `json:"indexed"`
	Count    int64               `json:"count"`
	Offsets  []int64             `json:"offsets"`
	Contexts []engine.RawContext `json:"contexts"`
}

// The token identifies a UI request, never a path or a reusable file grant.
func (t *Terminal) SearchRaw(ctx context.Context, token, query, mode string) (*rawResult, error) {
	return t.searchRaw(ctx, token, query, mode, func() (string, error) {
		paths, err := mygo.Dialog.Open(mygo.OpenDialogOptions{Parent: mygo.CallerWindow(ctx), Title: "只读搜索整个原始日志"})
		if err != nil {
			return "", errors.New("无法打开日志选择框")
		}
		if len(paths) == 0 {
			return "", nil
		}
		return paths[0], nil
	}, engine.SearchRawFile)
}

type rawScanner func(context.Context, string, []byte, func(int64, int64)) (engine.FileMatches, error)

func (t *Terminal) searchRaw(ctx context.Context, token, query, mode string, choose func() (string, error), scan rawScanner) (*rawResult, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if token == "" || len(token) > 80 || len(query) > 1536 {
		return nil, errors.New("请求无效或查询过长")
	}
	switch mode {
	case "utf8":
		mode = "ascii" // literal UTF-8, without line ending
	case "gbk", "gb18030", "hex":
	default:
		return nil, errors.New("请选择有效的查询编码")
	}
	needle, err := stream.Encode(query, mode, "raw")
	if err != nil || len(needle) > 512 {
		return nil, errors.New("请检查编码及查询长度（1 至 512 字节），HEX 需成对输入")
	}
	s := &t.rawSearch
	s.mu.Lock()
	if s.token != "" {
		s.mu.Unlock()
		return nil, errors.New("已有文件搜索正在进行")
	}
	s.token = token
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		s.token, s.progress = "", rawProgress{}
		s.mu.Unlock()
	}()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	path, err := choose()
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if err != nil || path == "" {
		return nil, err
	}
	r, err := scan(ctx, path, needle, func(done, size int64) {
		s.mu.Lock()
		s.progress = rawProgress{Done: done, Size: size}
		s.mu.Unlock()
	})
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if err != nil {
		return nil, err
	}
	if r.Size > 1<<53-1 {
		return nil, errors.New("文件超出可精确显示的偏移范围")
	}
	return &rawResult{Name: filepath.Base(path), Size: r.Size, Indexed: r.Indexed, Count: r.Count, Offsets: r.Offsets, Contexts: r.Contexts}, nil
}

func (t *Terminal) RawSearchProgress(token string) rawProgress {
	s := &t.rawSearch
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.token != token {
		return rawProgress{}
	}
	return s.progress
}
