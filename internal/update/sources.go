package update

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"strings"
	"syscall"
	"time"
)

// Only public, fixed WirePeek paths can be sent to these services. A file
// proxy need not support the GitHub API. Never use a URL from mirror JSON.
type source struct {
	name, prefix string
	api          bool
}

func allSources() []source {
	return []source{
		{name: "GitHub", api: true},
		{name: "gh-proxy.org", prefix: "https://gh-proxy.org/", api: true},
		{name: "gh.dpik.top", prefix: "https://gh.dpik.top/", api: true},
		{name: "ghproxy.net", prefix: "https://ghproxy.net/"},
	}
}

func (s source) downloadURL(tag, name string) string {
	return s.prefix + Repository + "/releases/download/" + tag + "/" + name
}

func (c *Client) request(ctx context.Context, url string) (*http.Request, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "wirepeek-desktop")
	return req, nil
}

// Only expose stable diagnostic codes. net/http errors can contain an
// entire redirected URL with an expiring download token.
func networkError(err error) error {
	var errno syscall.Errno
	var dns *net.DNSError
	var netErr net.Error
	switch {
	case errors.As(err, &errno):
		return fmt.Errorf("网络错误 %d（%s）", uint64(errno), errno.Error())
	case errors.As(err, &netErr) && netErr.Timeout():
		return errors.New("连接超时")
	case errors.As(err, &dns):
		return errors.New("DNS 解析失败")
	case errors.Is(err, errRedirect):
		return errRedirect
	default:
		return errors.New("连接失败或传输中断")
	}
}

type checkResult struct {
	source  source
	release Release
	err     error
}

// Race actual release documents, including parsing and validation. A direct
// response is authoritative. Mirrors may respond faster but a single proxy
// never supplies both an executable and its only integrity check.
func (c *Client) Check(ctx context.Context, current string) (Release, error) {
	if !stable.MatchString(strings.TrimSuffix(current, "-dev")) {
		return Release{}, errors.New("无法识别版本号。")
	}
	if err := ctx.Err(); err != nil {
		return Release{}, err
	}
	checks, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	ready := make(chan checkResult, len(c.sources))
	pending := 0
	for _, s := range c.sources {
		if !s.api && archiveName() == "" {
			continue
		}
		pending++
		go func() {
			result, err := c.checkSource(checks, s, current)
			ready <- checkResult{s, result, err}
		}()
	}

	var mirrors []Release
	var failures []string
	var grace <-chan time.Time
	var noRelease, confirmed Release
	directDone := false
	for pending > 0 {
		select {
		case <-ctx.Done():
			return Release{}, ctx.Err()
		case <-grace:
			return confirmed, ctx.Err()
		case item := <-ready:
			if err := ctx.Err(); err != nil {
				return Release{}, err
			}
			pending--
			direct := item.source.prefix == ""
			if direct {
				directDone = true
			}
			r := item.release
			switch {
			case item.err != nil:
				failures = append(failures, item.source.name+" "+item.err.Error())
			case direct && r.Latest == "":
				// A 404 can also mean an empty repository.
				noRelease = r
			case direct:
				for _, m := range mirrors {
					if match, ok := confirm(m, r); ok {
						return match, nil
					}
				}
				return r, nil
			default:
				if confirmed.Source == "" {
					for _, m := range mirrors {
						if match, ok := confirm(m, r); ok {
							confirmed = match
							// Prefer a timely official response over two cached copies.
							wait := 500 * time.Millisecond
							if !match.Available {
								wait = 2 * time.Second
							}
							grace = time.After(wait)
							break
						}
					}
				}
				mirrors = append(mirrors, r)
			}
			if directDone && confirmed.Source != "" {
				return confirmed, nil
			}
		}
	}
	if err := ctx.Err(); err != nil {
		return Release{}, err
	}
	if len(mirrors) == 0 {
		if noRelease.Source != "" {
			return noRelease, nil
		}
		return Release{}, fmt.Errorf("检查更新失败（%s），请检查网络后重试。", strings.Join(failures, "，"))
	}
	if len(mirrors) > 1 {
		return Release{}, errors.New("GitHub 直连不可用，镜像返回的版本或校验值不一致。请稍后重试或查看发布记录。")
	}
	// A single mirror can supply a hint, never a pending installation.
	best := mirrors[0]
	best.Installable = false
	best.asset = asset{}
	best.Notice = "仅一个镜像可用，暂时无法核对版本。请稍后重试或查看发布记录。"
	return best, nil
}

// A file-only proxy has the release checksum but no size. Require an
// independent API response for the size and the same SHA-256 for the bytes.
func confirm(first, other Release) (Release, bool) {
	a, b := first.asset, other.asset
	if first.Source == other.Source || first.Latest != other.Latest || a.Name != b.Name || a.Digest != b.Digest ||
		(a.Size != 0 && b.Size != 0 && a.Size != b.Size) {
		return Release{}, false
	}
	if other.Installable {
		first.asset, first.Installable = b, true
	}
	first.CheckedBy = other.Source
	return first, true
}
