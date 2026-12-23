package updater

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"fmt"
	"io"
	"net/http"
	"runtime"
	"strings"
	"testing"
)

type releaseTransport func(*http.Request) (*http.Response, error)

func (f releaseTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestRejectUnexpectedUpdateSourceAndDigest(t *testing.T) {
	original := httpClient
	t.Cleanup(func() { httpClient = original })
	const tag = "v0.2.0"
	calls := 0
	httpClient = &http.Client{Transport: releaseTransport(func(r *http.Request) (*http.Response, error) {
		calls++
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader("test"))}, nil
	})}
	asset := &Asset{Name: archiveName(tag), Size: 4, BrowserDownloadURL: "https://example.org/archive", Digest: "sha256:wrong"}
	if err := DownloadAndApply(asset, tag, nil); err == nil || calls != 0 {
		t.Fatal("installer followed an unrelated download URL")
	}
	asset.BrowserDownloadURL = "https://github.com/" + GitHubRepo + "/releases/download/" + tag + "/" + asset.Name
	if err := DownloadAndApply(asset, tag, nil); err == nil || !strings.Contains(err.Error(), "digest mismatch") || calls != 1 {
		t.Fatalf("expected digest rejection, got %v", err)
	}
}

func TestReleaseFallback(t *testing.T) {
	original := httpClient
	t.Cleanup(func() { httpClient = original })
	var calls []string
	httpClient = &http.Client{Transport: releaseTransport(func(r *http.Request) (*http.Response, error) {
		calls = append(calls, r.URL.String())
		body := `{"message":"unavailable"}`
		if r.URL.String() == ReleaseAPIDirect {
			body = `{"tag_name":"v0.2.0"}`
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body))}, nil
	})}
	result, err := CheckForUpdate(true)
	if err != nil || result.LatestVersion != "0.2.0" || len(calls) != 2 || calls[0] != ReleaseAPICDN || calls[1] != ReleaseAPIDirect {
		t.Fatalf("unexpected update result %+v, %v, requests %v", result, err, calls)
	}
}

func TestExtractOnlyReleaseBinary(t *testing.T) {
	const tag = "v0.2.0"
	dir := fmt.Sprintf("qobuz-dl-go-%s-%s-%s", tag, runtime.GOOS, runtime.GOARCH)
	for _, test := range []struct {
		dir, contents string
		valid         bool
	}{
		{dir, "binary", true},
		{strings.Replace(dir, tag, "v0.1.0", 1), "binary", false},
		{dir, "", false},
	} {
		var data bytes.Buffer
		gz := gzip.NewWriter(&data)
		ar := tar.NewWriter(gz)
		if err := ar.WriteHeader(&tar.Header{Name: test.dir + "/qobuz-dl-go", Size: int64(len(test.contents))}); err != nil {
			t.Fatal(err)
		}
		_, _ = io.WriteString(ar, test.contents)
		if err := ar.Close(); err != nil {
			t.Fatal(err)
		}
		if err := gz.Close(); err != nil {
			t.Fatal(err)
		}
		if _, err := extractFromTarGz(data.Bytes(), tag); (err == nil) != test.valid {
			t.Errorf("tar %q contents %q: %v", test.dir, test.contents, err)
		}
		data.Reset()
		z := zip.NewWriter(&data)
		f, err := z.Create(test.dir + "/qobuz-dl-go.exe")
		if err != nil {
			t.Fatal(err)
		}
		_, _ = io.WriteString(f, test.contents)
		if err := z.Close(); err != nil {
			t.Fatal(err)
		}
		if _, err := extractFromZip(data.Bytes(), tag); (err == nil) != test.valid {
			t.Errorf("zip %q contents %q: %v", test.dir, test.contents, err)
		}
	}
}
