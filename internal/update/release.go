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
	Source      string `json:"source"`
	CheckedBy   string `json:"checkedBy,omitempty"`
	Notice      string `json:"notice,omitempty"`
	asset       asset
}

type asset struct {
	Name   string `json:"name"`
	Size   int64  `json:"size"`
	Digest string `json:"digest"`
}

type Client struct {
	sources  []source
	http     *http.Client
	path     string
	original os.FileInfo
}

func New() *Client {
	path, _ := os.Executable()
	info, _ := os.Lstat(path)
	return &Client{sources: allSources(), path: path, original: info, http: &http.Client{CheckRedirect: allowRedirect}}
}

var errRedirect = errors.New("更新地址异常")

func allowRedirect(req *http.Request, via []*http.Request) error {
	if len(via) > 3 || (len(via) > 0 && strings.HasSuffix(via[0].URL.Path, "/releases/latest")) || req.URL.Scheme != "https" || req.URL.User != nil ||
		(req.URL.Host != "release-assets.githubusercontent.com" && req.URL.Host != "objects.githubusercontent.com") {
		return errRedirect
	}
	return nil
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

func (c *Client) checkSource(ctx context.Context, s source, current string) (Release, error) {
	if !s.api {
		return c.checkChecksum(ctx, s, current)
	}
	req, err := c.request(ctx, s.prefix+latestURL)
	if err != nil {
		return Release{}, errRedirect
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("Cache-Control", "no-cache")
	resp, err := c.http.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return Release{}, ctx.Err()
		}
		return Release{}, networkError(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound && s.prefix == "" {
		return Release{Source: s.name}, nil
	}
	if resp.StatusCode != http.StatusOK {
		return Release{}, fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	var release struct {
		Tag        string  `json:"tag_name"`
		Draft      bool    `json:"draft"`
		Prerelease bool    `json:"prerelease"`
		Assets     []asset `json:"assets"`
	}
	const limit = 2 << 20
	data, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil {
		return Release{}, networkError(err)
	}
	if len(data) > limit || json.Unmarshal(data, &release) != nil || release.Draft || release.Prerelease {
		return Release{}, errors.New("无法读取正式版本信息，请稍后重试。")
	}
	result, err := releaseVersion(s, release.Tag, current)
	if err != nil || !result.Available || !c.portable() {
		return result, err
	}
	name := archiveName()
	for _, a := range release.Assets {
		if name != a.Name {
			continue
		}
		if !validDigest(a.Digest) || a.Size <= 0 || a.Size > maxArchive {
			return result, nil
		}
		a.Digest = strings.ToLower(a.Digest)
		result.Installable, result.asset = true, a
		break
	}
	return result, nil
}

func releaseVersion(s source, tag, current string) (Release, error) {
	available, err := newer(tag, current)
	if err != nil {
		return Release{}, err
	}
	result := Release{Source: s.name, Latest: strings.TrimPrefix(tag, "v"), Available: available}
	// A cached mirror predating the installed build cannot tell us if
	// we're up to date. Keep waiting for GitHub or a fresher mirror.
	if s.prefix != "" && !available && result.Latest != current {
		return Release{}, errors.New("镜像版本早于当前版本")
	}
	return result, nil
}

func (c *Client) portable() bool {
	return archiveName() != "" && filepath.Base(c.path) == executable() && c.original != nil && c.original.Mode().IsRegular()
}

func validDigest(digest string) bool {
	if !strings.HasPrefix(digest, "sha256:") || len(digest) != len("sha256:")+64 {
		return false
	}
	_, err := hex.DecodeString(digest[len("sha256:"):])
	return err == nil
}
