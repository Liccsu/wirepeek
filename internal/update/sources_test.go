package update

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
	"testing/synctest"
	"time"
)

func TestReleaseRace(t *testing.T) {
	if archiveName() == "" {
		t.Skip("no portable package")
	}
	type reply struct {
		delay time.Duration
		code  int
		body  string
	}
	body := releaseJSON([]byte("package"))
	github := reply{80, 200, body}
	first := reply{10, 200, body}
	second := reply{20, 200, body}
	blocked := reply{0, 0, ""}
	failed := reply{5, 403, ""}
	stale := reply{10, 200, strings.Replace(body, "v1.2.3", "v0.9.9", 1)}
	same := reply{10, 200, strings.Replace(body, "v1.2.3", "v1.0.0", 1)}
	other := reply{10, 200, releaseJSON([]byte("changed"))}
	for _, tc := range []struct {
		name              string
		direct, a, b      reply
		source, checkedBy string
		elapsed           time.Duration // milliseconds, including any wait for GitHub
	}{
		{"direct fastest", first, blocked, second, "GitHub", "", 10},
		{"mirror wins", github, first, blocked, "gh-proxy.org", "GitHub", 80},
		{"HTML rejected", github, reply{1, 200, "<html>"}, second, "gh.dpik.top", "GitHub", 80},
		{"stale pair", reply{3000, 200, body}, stale, stale, "GitHub", "", 3000},
		{"cached current", reply{900, 200, body}, same, same, "GitHub", "", 900},
		{"wrong digest", github, other, second, "gh.dpik.top", "GitHub", 80},
		{"mirror mismatch", github, other, blocked, "GitHub", "", 80},
		{"GitHub rate limited", failed, second, first, "gh.dpik.top", "gh-proxy.org", 20},
		{"GitHub 404", reply{1, 404, ""}, first, second, "gh-proxy.org", "gh.dpik.top", 20},
		{"GitHub blocked", blocked, first, second, "gh-proxy.org", "gh.dpik.top", 520},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := mockClient(t, 200, "", nil)
			c.sources = allSources()
			replies := map[string]reply{
				latestURL:                           tc.direct,
				"https://gh-proxy.org/" + latestURL: tc.a,
				"https://gh.dpik.top/" + latestURL:  tc.b,
				"https://ghproxy.net/" + Repository + "/releases/latest/download/" + archiveName() + ".sha256": blocked,
			}
			synctest.Test(t, func(t *testing.T) {
				finished := make(chan string, len(c.sources))
				c.http.Transport = transport(func(req *http.Request) (*http.Response, error) {
					url := req.URL.String()
					defer func() { finished <- url }()
					r, ok := replies[url]
					if !ok || req.Method != "GET" || req.Header.Get("Cache-Control") != "no-cache" || req.Header.Get("User-Agent") != "wirepeek-desktop" {
						t.Errorf("bad request %v", req)
						return nil, errors.New("unexpected URL")
					}
					if r.code == 0 {
						<-req.Context().Done()
						return nil, req.Context().Err()
					}
					select {
					case <-req.Context().Done():
						return nil, req.Context().Err()
					case <-time.After(r.delay * time.Millisecond):
						return &http.Response{StatusCode: r.code, Body: io.NopCloser(strings.NewReader(r.body))}, nil
					}
				})
				start := time.Now()
				got, err := c.Check(t.Context(), "1.0.0")
				synctest.Wait()
				if err != nil || !got.Installable || got.Latest != "1.2.3" || got.Source != tc.source || got.CheckedBy != tc.checkedBy ||
					time.Since(start) != tc.elapsed*time.Millisecond || len(finished) != len(replies) {
					t.Fatalf("result=%+v error=%v elapsed=%s finished=%d", got, err, time.Since(start), len(finished))
				}
			})
		})
	}
}

func TestUnconfirmedRelease(t *testing.T) {
	body := releaseJSON([]byte("good"))
	for _, tc := range []struct {
		name, a, b, wantError string
	}{
		{"one mirror", body, "<html>", ""},
		{"one current", strings.Replace(body, "v1.2.3", "v1.0.0", 1), "", ""},
		{"version mismatch", body, strings.Replace(body, "v1.2.3", "v1.3.0", 1), "不一致"},
		{"digest mismatch", body, releaseJSON([]byte("diff")), "不一致"},
		{"none", "", "<html>", "GitHub"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if tc.name == "digest mismatch" && archiveName() == "" {
				t.Skip("no portable package")
			}
			c := mockClient(t, 200, "", nil)
			c.sources = allSources()
			c.http.Transport = transport(func(req *http.Request) (*http.Response, error) {
				switch req.URL.String() {
				case latestURL:
					return nil, errors.New("private?token=secret")
				case c.sources[1].prefix + latestURL:
					return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(tc.a))}, nil
				default:
					return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(tc.b))}, nil
				}
			})
			got, err := c.Check(t.Context(), "1.0.0")
			if got.Installable || got.asset != (asset{}) || got.CheckedBy != "" {
				t.Fatal("unconfirmed install", got)
			}
			if tc.wantError == "" {
				if err != nil || got.Notice == "" || got.Source != c.sources[1].name || got.Available != (tc.a == body) {
					t.Fatal(got, err)
				}
			} else if err == nil || !strings.Contains(err.Error(), tc.wantError) || strings.Contains(err.Error(), "secret") {
				t.Fatal(got, err)
			}
		})
	}
}

func TestCheckCancellationAndRedirects(t *testing.T) {
	c := New()
	ctx, cancel := context.WithCancel(t.Context())
	c.http.Transport = transport(func(req *http.Request) (*http.Response, error) {
		cancel()
		<-req.Context().Done()
		return nil, req.Context().Err()
	})
	if _, err := c.Check(ctx, "1.0.0"); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	target, _ := http.NewRequest("GET", "https://release-assets.githubusercontent.com/file", nil)
	for _, s := range c.sources {
		meta, _ := http.NewRequest("GET", s.prefix+latestURL, nil)
		pkg, _ := http.NewRequest("GET", s.downloadURL("v1.2.3", "file.zip"), nil)
		if allowRedirect(target, []*http.Request{meta}) == nil || allowRedirect(target, []*http.Request{pkg}) != nil {
			t.Fatal("incorrect redirect policy", s.name)
		}
	}
}

func TestFileMirrorCheck(t *testing.T) {
	if archiveName() == "" {
		t.Skip("no release file")
	}
	data := []byte("file")
	body := releaseJSON(data)
	checksum := fmt.Sprintf("%x  %s\r\n", sha256.Sum256(data), archiveName())
	for _, tc := range []struct {
		name               string
		fileFirst          bool
		location, contents string
		want               string
	}{
		{"API first", false, "", checksum, "gh-proxy.org"},
		{"checksum first", true, "", checksum, "ghproxy.net"},
		{"different digest", false, "", fmt.Sprintf("%x  %s\n", sha256.Sum256([]byte("oops")), archiveName()), "conflict"},
		{"wrong archive", false, "", checksum + "not-wirepeek", "unverified"},
		{"oversized", false, "", checksum + strings.Repeat(" ", 300), "unverified"},
		{"unrelated redirect", false, "https://example.org/download/", checksum, "unverified"},
		{"missing tag", false, "https://ghproxy.net/" + Repository + "/releases/download/latest/" + archiveName() + ".sha256", checksum, "unverified"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := mockClient(t, 200, body, nil)
			c.sources = allSources()
			s := c.sources[3]
			file := archiveName() + ".sha256"
			location := s.downloadURL("v1.2.3", file)
			synctest.Test(t, func(t *testing.T) {
				c.http.Transport = transport(func(req *http.Request) (*http.Response, error) {
					switch req.URL.String() {
					case latestURL, c.sources[2].prefix + latestURL:
						return &http.Response{StatusCode: 403, Body: http.NoBody}, nil
					case c.sources[1].prefix + latestURL:
						if tc.fileFirst {
							time.Sleep(time.Second)
						}
						return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body))}, nil
					case s.prefix + Repository + "/releases/latest/download/" + file:
						dest := location
						if tc.location != "" {
							dest = tc.location
						}
						return &http.Response{StatusCode: 302, Header: http.Header{"Location": {dest}}, Body: http.NoBody, Request: req}, nil
					case location:
						if !tc.fileFirst {
							time.Sleep(time.Second)
						}
						return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(tc.contents))}, nil
					default:
						t.Errorf("unexpected request to %s", req.URL)
						return nil, errors.New("unexpected request")
					}
				})
				got, err := c.Check(t.Context(), "1.0.0")
				switch tc.want {
				case "unverified":
					if err != nil || got.Notice == "" || got.Installable {
						t.Fatal(got, err)
					}
				case "conflict":
					if err == nil || got.Installable {
						t.Fatal(got, err)
					}
				default:
					if err != nil || got.Source != tc.want || got.CheckedBy == "" || got.CheckedBy == got.Source || !got.Installable || got.asset.Size != int64(len(data)) || got.asset.Digest != "sha256:"+checksum[:64] {
						t.Fatal(got, err)
					}
				}
			})
		})
	}
}
