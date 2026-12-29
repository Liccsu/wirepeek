package update

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"testing"
	"testing/synctest"
	"time"
)

func testDownload(t *testing.T) (*Client, Release, []byte, *os.File) {
	t.Helper()
	if archiveName() == "" {
		t.Skip("no portable package")
	}
	c := New()
	c.sources = allSources()[:2]
	file, err := os.CreateTemp(t.TempDir(), "package")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { file.Close() })
	data := make([]byte, probeBytes+4096)
	copy(data, archive(t, executable(), []byte("binary")))
	a := asset{Name: archiveName(), Size: int64(len(data)), Digest: fmt.Sprintf("sha256:%x", sha256.Sum256(data))}
	return c, Release{Latest: "1.2.3", Available: true, Installable: true, asset: a}, data, file
}

func packageResponse(data []byte, ranged bool) *http.Response {
	resp := &http.Response{StatusCode: 200, Header: make(http.Header)}
	if ranged {
		resp.StatusCode = 206
		resp.Header.Set("Content-Range", fmt.Sprintf("bytes 0-%d/%d", probeBytes-1, len(data)))
		data = data[:probeBytes]
	}
	resp.Body = io.NopCloser(bytes.NewReader(data))
	resp.ContentLength = int64(len(data))
	return resp
}

type downloadReader func([]byte) (int, error)

func (r downloadReader) Read(p []byte) (int, error) { return r(p) }

func TestDownloadRacesBodyAndCancelsSlowProbes(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c, r, data, file := testDownload(t)
		slow := c.sources[0].downloadURL("v1.2.3", r.asset.Name)
		reading := make(chan struct{})
		stopped := make(chan struct{})
		c.http.Transport = transport(func(req *http.Request) (*http.Response, error) {
			ranged := req.Header.Get("Range") != ""
			if req.URL.String() == slow {
				if !ranged {
					t.Error("slow source selected")
				}
				resp := packageResponse(data, true)
				resp.Body = io.NopCloser(downloadReader(func([]byte) (int, error) {
					close(reading)
					<-req.Context().Done()
					close(stopped)
					return 0, req.Context().Err()
				}))
				return resp, nil
			}
			<-reading
			if ranged && req.Header.Get("Range") != "bytes=0-65535" {
				t.Errorf("unexpected probe: %s", req.Header.Get("Range"))
			}
			return packageResponse(data, ranged), nil
		})
		ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
		defer cancel()
		start := time.Now()
		got, err := c.download(ctx, r, file)
		<-stopped
		if err != nil || got != c.sources[1].name || time.Since(start) != 0 {
			t.Fatalf("got %q, %v after %v", got, err, time.Since(start))
		}
	})
}

func TestDownloadOnlyWorkingSourceKeepsFullBudget(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c, r, data, file := testDownload(t)
		c.sources = allSources()
		direct := c.sources[0].downloadURL("v1.2.3", r.asset.Name)
		start := time.Now()
		c.http.Transport = transport(func(req *http.Request) (*http.Response, error) {
			if req.URL.String() != direct {
				// These failures arrive after the selected GET has begun.
				time.Sleep(time.Second)
				return &http.Response{StatusCode: 503, Body: http.NoBody}, nil
			}
			if req.Header.Get("Range") != "" {
				return packageResponse(data, true), nil
			}
			if time.Since(start) != 0 {
				t.Errorf("download waited for slower probes")
			}
			resp := packageResponse(data, false)
			reader := bytes.NewReader(data)
			resp.Body = io.NopCloser(downloadReader(func(p []byte) (int, error) {
				time.Sleep(10 * time.Second)
				n, err := reader.Read(p[:min(len(p), 4096)])
				return n, err
			}))
			return resp, nil
		})
		ctx, cancel := context.WithTimeout(t.Context(), 5*time.Minute)
		defer cancel()
		got, err := c.download(ctx, r, file)
		if err != nil || got != c.sources[0].name || time.Since(start) <= 150*time.Second {
			t.Fatalf("only usable source %q, %v after %v", got, err, time.Since(start))
		}
	})
}

func TestDownloadFailsOverAfterProbe(t *testing.T) {
	for _, failure := range []string{"http", "short", "extra", "sha256", "interrupted", "idle", "budget"} {
		t.Run(failure, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				c, r, data, file := testDownload(t)
				direct := c.sources[0].downloadURL("v1.2.3", r.asset.Name)
				var full []string
				c.http.Transport = transport(func(req *http.Request) (*http.Response, error) {
					url := req.URL.String()
					if req.Header.Get("Range") != "" {
						if url == direct {
							time.Sleep(time.Millisecond)
						}
						return packageResponse(data, true), nil
					}
					full = append(full, url)
					resp := packageResponse(data, false)
					if url == direct {
						return resp, nil
					}
					resp.ContentLength = -1
					switch failure {
					case "http":
						resp.StatusCode = 502
					case "short":
						resp.Body = io.NopCloser(bytes.NewReader(data[:len(data)-1]))
					case "extra":
						resp.Body = io.NopCloser(bytes.NewReader(append(bytes.Clone(data), 0)))
					case "sha256":
						bad := bytes.Clone(data)
						bad[len(data)-1] ^= 1
						resp.Body = io.NopCloser(bytes.NewReader(bad))
					case "interrupted":
						resp.Body = io.NopCloser(downloadReader(func([]byte) (int, error) { return 0, io.ErrUnexpectedEOF }))
					case "idle":
						<-req.Context().Done()
						return nil, req.Context().Err()
					case "budget":
						resp.Body = io.NopCloser(downloadReader(func(p []byte) (int, error) {
							time.Sleep(time.Second)
							p[0] = 0
							return 1, req.Context().Err()
						}))
					}
					return resp, nil
				})
				ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
				defer cancel()
				got, err := c.download(ctx, r, file)
				if err != nil || got != c.sources[0].name || len(full) != 2 || full[0] == direct || full[1] != direct {
					t.Fatalf("wrong fallback %q: %v, %v", got, err, full)
				}
				actual, err := os.ReadFile(file.Name())
				if err != nil || !bytes.Equal(actual, data) {
					t.Fatal("fallback left mixed bytes", err)
				}
			})
		})
	}
}

func TestProbeIgnoresUnsupportedRangeAndRejectsBadResponses(t *testing.T) {
	c, r, data, _ := testDownload(t)
	url := c.sources[0].downloadURL("v1.2.3", r.asset.Name)
	for _, mode := range []string{"ignore", "reject", "forbidden", "html", "wrong-range", "short", "wrong-size"} {
		reader := bytes.NewReader(data)
		c.http.Transport = transport(func(req *http.Request) (*http.Response, error) {
			resp := packageResponse(data, false)
			resp.Body = io.NopCloser(reader)
			switch mode {
			case "reject", "forbidden":
				if req.Header.Get("Range") != "" {
					resp.StatusCode = 416
					if mode == "forbidden" {
						resp.StatusCode = 403
					}
				}
			case "html":
				resp.Body = io.NopCloser(strings.NewReader(strings.Repeat("<html>", probeBytes)))
			case "wrong-range":
				resp.StatusCode = 206
				resp.ContentLength = probeBytes
				resp.Header.Set("Content-Range", "bytes 1-65536/69632")
			case "short":
				resp.Body = io.NopCloser(bytes.NewReader(data[:3]))
			case "wrong-size":
				resp.ContentLength++
			}
			return resp, nil
		})
		err := c.probeArchive(t.Context(), url, r.asset)
		if mode == "ignore" || mode == "reject" || mode == "forbidden" {
			if err != nil || reader.Len() != len(data)-probeBytes {
				t.Fatalf("%s: %v, remaining %d", mode, err, reader.Len())
			}
		} else if err == nil {
			t.Errorf("accepted %s", mode)
		}
	}
}

func TestDownloadErrorsHideURLsAndHonorCancellation(t *testing.T) {
	c, r, _, file := testDownload(t)
	c.http.Transport = transport(func(req *http.Request) (*http.Response, error) {
		if req.URL.String() == c.sources[0].downloadURL("v1.2.3", r.asset.Name) {
			return &http.Response{StatusCode: 403, Body: http.NoBody}, nil
		}
		return nil, errors.New("redirect failed: ?token=private")
	})
	_, err := c.download(t.Context(), r, file)
	if err == nil || !strings.Contains(err.Error(), "403") || strings.Contains(err.Error(), "private") ||
		!strings.Contains(err.Error(), c.sources[1].name) {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := c.download(ctx, r, file); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}
