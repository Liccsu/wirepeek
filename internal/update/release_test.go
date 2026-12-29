package update

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestStableVersions(t *testing.T) {
	for _, tc := range []struct {
		tag, current  string
		want, invalid bool
	}{
		{"v0.1.0", "0.1.0-dev", true, false}, {"v1.10.0", "1.9.9", true, false},
		{"v2.0.0", "2.0.0", false, false}, {"v0.0.9", "0.1.0-dev", false, false},
		{"v1.1.0-beta", "1.0.0", false, true}, {"v01.1.1", "1.0.0", false, true},
		{"v1.1.0", "unknown", false, true}, {"../1.2.3", "1.0.0", false, true},
	} {
		if got, err := newer(tc.tag, tc.current); got != tc.want || (err != nil) != tc.invalid {
			t.Errorf("%v: %v %v", tc, got, err)
		}
	}
}

type transport func(*http.Request) (*http.Response, error)

func (f transport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func mockClient(t *testing.T, code int, metadata string, download []byte) *Client {
	t.Helper()
	c := New()
	c.sources = c.sources[:1] // Direct-only fixture. Multi-source cases exercise the full list.
	c.path = filepath.Join(t.TempDir(), executable())
	if err := os.WriteFile(c.path, []byte("original"), 0755); err != nil {
		t.Fatal(err)
	}
	c.original, _ = os.Stat(c.path)
	c.http.Transport = transport(func(req *http.Request) (*http.Response, error) {
		switch req.URL.String() {
		case latestURL:
			return &http.Response{StatusCode: code, Body: io.NopCloser(strings.NewReader(metadata))}, nil
		case Repository + "/releases/download/v1.2.3/" + archiveName():
			return &http.Response{StatusCode: 200, Body: io.NopCloser(bytes.NewReader(download))}, nil
		}
		return nil, fmt.Errorf("unexpected URL %s", req.URL)
	})
	return c
}

func TestCheck(t *testing.T) {
	for _, tc := range []struct {
		code              int
		body              string
		available, failed bool
	}{
		{404, "", false, false}, {403, "", false, true}, {503, "", false, true},
		{200, "<html>", false, true}, {200, `{"tag_name":"v0.1.0"}`, false, false},
		{200, `{"tag_name":"v1.2.3","prerelease":true}`, false, true},
		{200, `{"tag_name":"v1.2.3","draft":true}`, false, true},
		{200, `{"tag_name":"v1.2.3","assets":[{"name":"other.zip"}]}`, true, false},
		{200, fmt.Sprintf(`{"tag_name":"v1.2.3","assets":[{"name":%q,"size":1}]}`, archiveName()), true, false},
	} {
		c := mockClient(t, tc.code, tc.body, nil)
		got, err := c.Check(t.Context(), "0.1.0")
		if (err != nil) != tc.failed || got.Available != tc.available || got.Installable {
			t.Errorf("%v: %#v %v", tc, got, err)
		}
	}
	for _, url := range []string{"http://release-assets.githubusercontent.com/file", "https://example.org/file", "https://github.com.example.org/file"} {
		req, _ := http.NewRequest("GET", url, nil)
		if allowRedirect(req, nil) == nil {
			t.Fatal("unexpected redirect", url)
		}
	}
}

func archive(t *testing.T, name string, data []byte) []byte {
	t.Helper()
	must := func(err error) {
		if err != nil {
			t.Fatal(err)
		}
	}
	var out bytes.Buffer
	if strings.HasSuffix(name, ".exe") {
		w := zip.NewWriter(&out)
		f, err := w.Create(name)
		must(err)
		_, err = f.Write(data)
		must(err)
		must(w.Close())
	} else {
		gz := gzip.NewWriter(&out)
		w := tar.NewWriter(gz)
		must(w.WriteHeader(&tar.Header{Name: name, Size: int64(len(data)), Mode: 0755}))
		_, err := w.Write(data)
		must(err)
		must(w.Close())
		must(gz.Close())
	}
	return out.Bytes()
}

func TestExtractOnlyTopLevelProgram(t *testing.T) {
	for _, name := range []string{"wirepeek.exe", "wirepeek"} {
		for _, prefix := range []string{"", "../", "nested/"} {
			f, err := os.CreateTemp(t.TempDir(), "archive")
			if err != nil {
				t.Fatal(err)
			}
			if _, err = f.Write(archive(t, prefix+name, []byte("program"))); err != nil {
				t.Fatal(err)
			}
			var out bytes.Buffer
			err = extract(f, &out, name)
			f.Close()
			if (err == nil) != (prefix == "") || (prefix == "" && out.String() != "program") || (prefix != "" && out.Len() != 0) {
				t.Errorf("%q got %q %v", prefix+name, out.String(), err)
			}
		}
	}
}

func releaseJSON(data []byte) string {
	return fmt.Sprintf(`{"tag_name":"v1.2.3","assets":[{"name":%q,"size":%d,"digest":"sha256:%x","browser_download_url":"https://example.org/ignore"}]}`, archiveName(), len(data), sha256.Sum256(data))
}

func TestFailedInstallPreservesOriginal(t *testing.T) {
	if archiveName() == "" {
		t.Skip("no portable package")
	}
	data := archive(t, executable(), []byte("not an executable"))
	corrupt := bytes.Clone(data)
	corrupt[0] ^= 1
	for _, download := range [][]byte{data, corrupt, data[:len(data)-1], append(bytes.Clone(data), 0)} {
		c := mockClient(t, 200, releaseJSON(data), download)
		r, err := c.Check(t.Context(), "0.1.0")
		if err != nil || !r.Installable || r.Latest != "1.2.3" {
			t.Fatal(r, err)
		}
		if err = c.Install(t.Context(), r); err == nil {
			t.Fatal("bad update installed")
		}
		got, err := os.ReadFile(c.path)
		files, _ := os.ReadDir(filepath.Dir(c.path))
		if string(got) != "original" || err != nil || len(files) != 1 {
			t.Fatal(got, files, err)
		}
	}
}

func TestPortableInstall(t *testing.T) {
	if archiveName() == "" {
		t.Skip("no portable package")
	}
	// Use a real build when running the distribution checks. Only a temporary
	// copy is installed and no downloaded program is ever executed.
	path := os.Getenv("WIREPEEK_EXE")
	if path == "" {
		t.Skip("set WIREPEEK_EXE to test a local release binary")
	}
	exe, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	data := archive(t, executable(), exe)
	// Direct release metadata, a fast but corrupt file mirror, and
	// a successful retry on a different, download-only mirror.
	c := mockClient(t, 200, releaseJSON(data), data)
	c.sources = allSources()
	direct := c.http.Transport
	fallback := make(chan struct{})
	c.http.Transport = transport(func(req *http.Request) (*http.Response, error) {
		ranged := req.Header.Get("Range") != ""
		switch req.URL.String() {
		case latestURL:
			return direct.RoundTrip(req)
		case c.sources[1].downloadURL("v1.2.3", archiveName()):
			if ranged {
				return packageResponse(data, true), nil
			}
			close(fallback)
			bad := bytes.Clone(data)
			bad[len(bad)-1] ^= 1
			return packageResponse(bad, false), nil
		case c.sources[3].downloadURL("v1.2.3", archiveName()):
			select {
			case <-fallback:
				return packageResponse(data, ranged), nil
			case <-req.Context().Done():
				return nil, req.Context().Err()
			}
		default:
			return &http.Response{StatusCode: 503, Body: http.NoBody}, nil
		}
	})
	r, err := c.Check(t.Context(), "0.1.0")
	if err != nil || !r.Installable || r.Source != "GitHub" {
		t.Fatal(r, err)
	}
	source, err := c.InstallWithSource(t.Context(), r)
	if err != nil || source != "ghproxy.net" {
		t.Fatal(source, err)
	}
	got, err := os.ReadFile(c.path)
	if err != nil || !bytes.Equal(got, exe) {
		t.Fatal("program mismatch", err)
	}
}
