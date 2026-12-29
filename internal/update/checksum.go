package update

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
)

// File-only proxies expose the stable tag in the redirect for the latest
// published checksum. Parse only the expected path, never follow a supplied
// URL. A digest from this route still needs a matching release with a size.
func (c *Client) checkChecksum(ctx context.Context, s source, current string) (Release, error) {
	name := archiveName()
	path := s.prefix + Repository + "/releases/"
	req, err := c.request(ctx, path+"latest/download/"+name+".sha256")
	if err != nil {
		return Release{}, errRedirect
	}
	req.Header.Set("Cache-Control", "no-cache")
	client := *c.http
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	resp, err := client.Do(req)
	if err != nil {
		return Release{}, networkError(err)
	}
	resp.Body.Close()
	switch resp.StatusCode {
	case 301, 302, 303, 307, 308:
	default:
		return Release{}, fmt.Errorf("版本跳转异常（HTTP %d）", resp.StatusCode)
	}
	location, err := resp.Location()
	if err != nil {
		return Release{}, errRedirect
	}
	rest, ok := strings.CutPrefix(location.String(), path+"download/")
	tag, file, _ := strings.Cut(rest, "/")
	if !ok || file != name+".sha256" {
		return Release{}, errRedirect
	}
	result, err := releaseVersion(s, tag, current)
	if err != nil || !result.Available || !c.portable() {
		return result, err
	}

	req, err = c.request(ctx, s.downloadURL(tag, file))
	if err != nil {
		return Release{}, errRedirect
	}
	resp, err = c.http.Do(req)
	if err != nil {
		return Release{}, networkError(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return Release{}, fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, 257))
	if err != nil {
		return Release{}, networkError(err)
	}
	fields := strings.Fields(string(data))
	if len(data) > 256 || len(fields) != 2 || fields[1] != name || !validDigest("sha256:"+fields[0]) {
		return Release{}, errors.New("发布包校验文件异常")
	}
	result.asset = asset{Name: name, Digest: "sha256:" + strings.ToLower(fields[0])}
	return result, nil
}
