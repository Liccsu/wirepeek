// Package update checks and installs portable WirePeek releases. No network
// requests are made until the desktop asks for a check.
package update

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"
)

const (
	Repository = "https://github.com/Liccsu/wirepeek"
	latestURL  = "https://api.github.com/repos/Liccsu/wirepeek/releases/latest"
	maxArchive = 128 << 20
)

type Release struct {
	Latest      string `json:"latest"`
	Available   bool   `json:"available"`
	Installable bool   `json:"installable"`
	asset       asset
}

type asset struct {
	Name   string `json:"name"`
	Size   int64  `json:"size"`
	Digest string `json:"digest"`
}

type Client struct {
	http     *http.Client
	path     string
	original os.FileInfo
}

func New() *Client {
	path, _ := os.Executable()
	info, _ := os.Lstat(path)
	return &Client{path: path, original: info, http: &http.Client{CheckRedirect: allowRedirect}}
}

func allowRedirect(req *http.Request, via []*http.Request) error {
	if len(via) > 3 || req.URL.Scheme != "https" || req.URL.User != nil ||
		(req.URL.Host != "release-assets.githubusercontent.com" && req.URL.Host != "objects.githubusercontent.com") {
		return errors.New("更新地址异常")
	}
	return nil
}

func (c *Client) get(ctx context.Context, url string) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "wirepeek-desktop")
	if url == latestURL {
		req.Header.Set("Accept", "application/vnd.github+json")
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, errors.New("无法连接 GitHub，请检查网络后重试。")
	}
	if resp.StatusCode == http.StatusOK || url == latestURL && resp.StatusCode == http.StatusNotFound {
		return resp, nil
	}
	resp.Body.Close()
	return nil, fmt.Errorf("GitHub 返回 HTTP %d，请稍后重试。", resp.StatusCode)
}

// The release workflow accepts vMAJOR.MINOR.PATCH. A development build
// sorts immediately below the stable version with the same numbers.
var stable = regexp.MustCompile(`^(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)$`)

func newer(tag, current string) (bool, error) {
	base := strings.TrimSuffix(current, "-dev")
	a, b := stable.FindStringSubmatch(strings.TrimPrefix(tag, "v")), stable.FindStringSubmatch(base)
	if !strings.HasPrefix(tag, "v") || a == nil || b == nil {
		return false, errors.New("无法识别版本号。")
	}
	var x, y [3]int
	for i := range x {
		left, err := strconv.Atoi(a[i+1])
		right, err2 := strconv.Atoi(b[i+1])
		if err != nil || err2 != nil {
			return false, errors.New("版本号超出范围。")
		}
		x[i], y[i] = left, right
	}
	return slices.Compare(x[:], y[:]) > 0 || x == y && current != base, nil
}

func executable() string {
	if runtime.GOOS == "windows" {
		return "wirepeek.exe"
	}
	return "wirepeek"
}

func archiveName() string {
	switch runtime.GOOS + "-" + runtime.GOARCH {
	case "windows-amd64":
		return "wirepeek-windows-amd64.zip"
	case "linux-amd64", "darwin-arm64":
		return "wirepeek-" + runtime.GOOS + "-" + runtime.GOARCH + ".tar.gz"
	}
	return ""
}

func (c *Client) Check(ctx context.Context, current string) (Release, error) {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	resp, err := c.get(ctx, latestURL)
	if err != nil {
		return Release{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound {
		return Release{}, nil
	}
	var release struct {
		Tag        string  `json:"tag_name"`
		Draft      bool    `json:"draft"`
		Prerelease bool    `json:"prerelease"`
		Assets     []asset `json:"assets"`
	}
	const limit = 2 << 20
	data, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil || len(data) > limit || json.Unmarshal(data, &release) != nil || release.Draft || release.Prerelease {
		return Release{}, errors.New("无法读取正式版本信息，请稍后重试。")
	}
	available, err := newer(release.Tag, current)
	if err != nil {
		return Release{}, err
	}
	result := Release{Latest: strings.TrimPrefix(release.Tag, "v"), Available: available}
	name := archiveName()
	if !available || name == "" || filepath.Base(c.path) != executable() || c.original == nil || !c.original.Mode().IsRegular() {
		return result, nil
	}
	for _, a := range release.Assets {
		if name != a.Name {
			continue
		}
		digest, err := hex.DecodeString(strings.TrimPrefix(a.Digest, "sha256:"))
		if !strings.HasPrefix(a.Digest, "sha256:") || err != nil || len(digest) != 32 || a.Size <= 0 || a.Size > maxArchive {
			return result, nil
		}
		result.Installable, result.asset = true, a
		break
	}
	return result, nil
}
