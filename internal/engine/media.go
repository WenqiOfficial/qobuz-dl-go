package engine

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/WenqiOfficial/qobuz-dl-go/internal/api"
)

// Reuse the configured transport and proxy, but never send API credentials
// or cookies to hosts named in a media URL.
func (e *Engine) mediaResponse(ctx context.Context, address string) (*http.Response, error) {
	return e.requestMedia(ctx, address, 0, "")
}

func (e *Engine) requestMedia(ctx context.Context, address string, offset int64, ifRange string) (*http.Response, error) {
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, address, nil)
	if err != nil || request.URL.Host == "" || request.URL.User != nil || (request.URL.Scheme != "https" && request.URL.Scheme != "http") {
		return nil, errors.New("invalid media URL")
	}
	request.Header.Set("User-Agent", api.UserAgent)
	request.Header.Set("Accept-Encoding", "identity")
	if offset > 0 {
		request.Header.Set("Range", fmt.Sprintf("bytes=%d-", offset))
		if ifRange != "" {
			request.Header.Set("If-Range", ifRange)
		}
	}
	client := *e.Client.HTTP.GetClient()
	client.Jar = nil
	resp, err := client.Do(request)
	if err != nil {
		// Media URLs can carry signed query parameters.
		var requestErr *url.Error
		if errors.As(err, &requestErr) {
			err = requestErr.Err
		}
		return nil, fmt.Errorf("media request failed: %w", err)
	}
	if resp.StatusCode != http.StatusOK && !(offset > 0 && resp.StatusCode == http.StatusPartialContent) {
		resp.Body.Close()
		status := &api.StatusError{Code: resp.StatusCode, Endpoint: "media"}
		if resp.StatusCode == http.StatusTooManyRequests {
			status.Kind = api.ErrorKindRateLimited
			status.RetryAfter = api.RetryAfter(resp.Header)
		}
		return nil, status
	}
	return resp, nil
}

type progressWriter struct {
	io.Writer
	callback ProgressCallback
	last     time.Time
	current  int64
	total    int64
}

func (w *progressWriter) Write(data []byte) (int, error) {
	n, err := w.Writer.Write(data)
	w.current += int64(n)
	if time.Since(w.last) >= 200*time.Millisecond {
		w.last = time.Now()
		w.callback(w.current, w.total)
	}
	return n, err
}

func copyAudio(dst io.Writer, resp *http.Response, progress ProgressCallback) error {
	defer resp.Body.Close()
	contentType, _, _ := strings.Cut(resp.Header.Get("Content-Type"), ";")
	switch strings.ToLower(strings.TrimSpace(contentType)) {
	case "text/html", "application/json", "application/xml", "text/xml":
		return ErrInvalidMedia
	}
	if progress != nil {
		dst = &progressWriter{Writer: dst, callback: progress, total: resp.ContentLength}
	}
	n, err := io.Copy(dst, resp.Body)
	if progress != nil && n > 0 {
		progress(n, resp.ContentLength)
	}
	if err != nil {
		return err
	}
	if n == 0 || (resp.ContentLength >= 0 && resp.ContentLength != n) {
		return io.ErrUnexpectedEOF
	}
	return nil
}

// A hard link publishes the complete file without replacing an existing one.
// The caller removes the staging name. On volumes without hard links, reserve
// the destination exclusively before renaming the staged file over it.
func publishFile(temp, path string) error {
	if err := os.Link(temp, path); err == nil || errors.Is(err, os.ErrExist) {
		return err
	}
	placeholder, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	if err = placeholder.Close(); err == nil {
		err = os.Rename(temp, path)
	}
	if err != nil {
		os.Remove(path)
	}
	return err
}
