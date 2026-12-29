package update

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"sync/atomic"
	"time"
)

const (
	probeBytes   = 64 << 10
	downloadIdle = 15 * time.Second
)

// Race the first chunk, not a homepage or HEAD. A buffered result per
// source lets slower probes finish while the first transfer is in flight.
func (c *Client) download(ctx context.Context, r Release, file *os.File) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	type result struct {
		name, url string
		err       error
	}
	ready := make(chan result, len(c.sources))
	var backups atomic.Int32
	for _, s := range c.sources {
		go func() {
			url := s.downloadURL("v"+r.Latest, r.asset.Name)
			err := c.probeArchive(ctx, url, r.asset)
			if err == nil {
				backups.Add(1)
			}
			ready <- result{s.name, url, err}
		}()
	}
	var failures []string
	for range c.sources {
		var candidate result
		select {
		case <-ctx.Done():
			return "", ctx.Err()
		case candidate = <-ready:
		}
		err := candidate.err
		if err == nil {
			if err := file.Truncate(0); err != nil {
				return "", err
			}
			if _, err := file.Seek(0, io.SeekStart); err != nil {
				return "", err
			}
			backups.Add(-1)
			err = c.fetchArchive(ctx, candidate.url, r.asset, file, &backups)
			if err == nil {
				return candidate.name, nil
			}
			var disk *os.PathError
			if errors.As(err, &disk) {
				return "", err
			}
		}
		failures = append(failures, candidate.name+" "+err.Error())
	}
	if ctx.Err() != nil {
		return "", ctx.Err()
	}
	return "", fmt.Errorf("更新包下载失败（%s），请重试或从发布记录下载。", strings.Join(failures, "，"))
}

func (c *Client) probeArchive(ctx context.Context, url string, a asset) error {
	ctx, cancel := context.WithTimeout(ctx, downloadIdle)
	defer cancel()
	n := min(a.Size, probeBytes)
	body, err := c.archiveBody(ctx, url, a.Size, n)
	if err != nil {
		return err
	}
	defer body.Close()
	buf := make([]byte, n)
	if _, err = io.ReadFull(body, buf); err != nil {
		return transferError(ctx, err)
	}
	// Skip interstitials and proxy error pages returned as HTTP 200.
	magic := "\x1f\x8b"
	if strings.HasSuffix(a.Name, ".zip") {
		magic = "PK\x03\x04"
	}
	if !strings.HasPrefix(string(buf[:min(len(buf), 4)]), magic) {
		return errors.New("返回内容不是更新包")
	}
	return nil
}

// A zero probe size requests a complete file. A mirror may ignore Range
// (200), or reject it, in which case read only the prefix of a plain GET.
func (c *Client) archiveBody(ctx context.Context, url string, size, probe int64) (io.ReadCloser, error) {
	req, err := c.request(ctx, url)
	if err != nil {
		return nil, errors.New("更新地址异常")
	}
	req.Header.Set("Accept-Encoding", "identity")
	if probe > 0 {
		req.Header.Set("Range", fmt.Sprintf("bytes=0-%d", probe-1))
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, transferError(ctx, err)
	}
	switch resp.StatusCode {
	case http.StatusOK:
		if resp.ContentLength <= 0 || resp.ContentLength == size {
			return resp.Body, nil
		}
	case http.StatusPartialContent:
		if probe > 0 && (resp.ContentLength <= 0 || resp.ContentLength == probe) &&
			resp.Header.Get("Content-Range") == fmt.Sprintf("bytes 0-%d/%d", probe-1, size) {
			return resp.Body, nil
		}
	default:
		resp.Body.Close()
		switch resp.StatusCode {
		case http.StatusBadRequest, http.StatusForbidden, http.StatusMethodNotAllowed,
			http.StatusRequestedRangeNotSatisfiable, http.StatusNotImplemented:
			if probe > 0 {
				return c.archiveBody(ctx, url, size, 0)
			}
		}
		return nil, fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	resp.Body.Close()
	return nil, errors.New("更新包长度或分段范围不符")
}

// Never propagate a redirected URL (which may carry an expiring token).
func transferError(ctx context.Context, err error) error {
	if ctx.Err() != nil || errors.Is(err, context.DeadlineExceeded) {
		return errors.New("传输超时或已取消")
	}
	if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
		return errors.New("更新包不完整")
	}
	return networkError(err)
}

func (c *Client) fetchArchive(ctx context.Context, url string, a asset, file *os.File, backups *atomic.Int32) error {
	start := time.Now()
	deadline, bounded := ctx.Deadline()
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	idle := time.AfterFunc(downloadIdle, cancel)
	defer idle.Stop()
	body, err := c.archiveBody(ctx, url, a.Size, 0)
	if err != nil {
		return err
	}
	defer body.Close()
	reader := io.LimitReader(body, a.Size+1)
	hash := sha256.New()
	buf := make([]byte, probeBytes)
	var total int64
	for {
		n, readErr := reader.Read(buf)
		if n > 0 {
			// A trickle of bytes must not consume the whole deadline, but
			// only reserve time for other sources that passed their probe.
			remaining := time.Duration(backups.Load())
			if bounded && remaining > 0 && time.Since(start) >= deadline.Sub(start)/(1+remaining) {
				return errors.New("下载超时")
			}
			idle.Reset(downloadIdle)
			if _, err := file.Write(buf[:n]); err != nil {
				return err
			}
			hash.Write(buf[:n])
			total += int64(n)
		}
		if readErr == io.EOF && ctx.Err() == nil {
			break
		}
		if readErr != nil || ctx.Err() != nil {
			return transferError(ctx, readErr)
		}
	}
	if total != a.Size {
		return errors.New("更新包大小不符")
	}
	if !strings.EqualFold(fmt.Sprintf("sha256:%x", hash.Sum(nil)), a.Digest) {
		return errors.New("SHA-256 校验失败")
	}
	return nil
}
