package engine

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/WenqiOfficial/qobuz-dl-go/internal/api"
)

var (
	ErrInvalidRange = errors.New("inconsistent media range")
	ErrInvalidMedia = errors.New("expected audio data")
	ErrMediaChanged = errors.New("audio format or content changed during download")
	ErrTagging      = errors.New("audio tagging failed")
	ErrMediaWrite   = errors.New("local file operation failed")
	ErrMediaNetwork = errors.New("media transfer failed")
)

const transferAttempts = 3

// Transfer is a point-in-time report. It never contains a signed URL.
type Transfer struct {
	Received, Total      int64
	Attempt, MaxAttempts int
	Quality              string
	Source               string
	Err                  error
}

func (s Transfer) String() string {
	total := "?"
	if s.Total > 0 {
		total = fmt.Sprint(s.Total)
	}
	msg := fmt.Sprintf("%s, %d/%s bytes, attempt %d/%d", s.Quality, s.Received, total, s.Attempt, s.MaxAttempts)
	if s.Err != nil {
		msg += ", " + transferReason(s.Err)
	}
	return msg
}

type TransferError struct{ Transfer }

func (e *TransferError) Error() string { return e.Transfer.String() }
func (e *TransferError) Unwrap() error { return e.Err }

type Downgrade struct {
	Title, From, To string
	Failure         *TransferError
}

type Alternative struct {
	Title, Album, Quality string
	Failure               *TransferError
}

// TransferCause normalizes transport errors for both interfaces. Never expose
// a signed location or the server's response text through a progress message.
func TransferCause(err error) error {
	var status *api.StatusError
	var n net.Error
	var file *os.PathError
	switch {
	case err == nil:
		return nil
	case errors.Is(err, ErrTagging):
		return ErrTagging
	case errors.As(err, &file):
		return ErrMediaWrite
	case errors.Is(err, context.Canceled):
		return context.Canceled
	case errors.Is(err, api.ErrInvalidResponse):
		return api.ErrInvalidResponse
	case errors.Is(err, api.ErrTrackUnavailable):
		return api.ErrTrackUnavailable
	case errors.As(err, &status):
		return &api.StatusError{Code: status.Code, Kind: status.Kind, RetryAfter: status.RetryAfter}
	case errors.Is(err, io.ErrUnexpectedEOF), errors.Is(err, io.EOF):
		return io.ErrUnexpectedEOF
	case errors.Is(err, context.DeadlineExceeded), errors.As(err, &n) && n.Timeout():
		return context.DeadlineExceeded
	case errors.Is(err, ErrInvalidRange):
		return ErrInvalidRange
	case errors.Is(err, ErrInvalidMedia):
		return ErrInvalidMedia
	case errors.Is(err, ErrMediaChanged):
		return ErrMediaChanged
	default:
		return ErrMediaNetwork
	}
}

func transferReason(err error) string {
	cause := TransferCause(err)
	switch cause {
	case nil:
		return ""
	case io.ErrUnexpectedEOF:
		return "connection closed before the audio was complete"
	case context.DeadlineExceeded:
		return "request timed out"
	}
	if status, ok := cause.(*api.StatusError); ok {
		reason := fmt.Sprintf("HTTP %d (%s)", status.Code, http.StatusText(status.Code))
		if status.RetryAfter != nil {
			reason += fmt.Sprintf(", retry after %s", *status.RetryAfter)
		}
		return reason
	}
	return cause.Error()
}

type audioSource struct {
	trackID, formatID int
	info              api.TrackURLResponse
	album             string
}

func (s audioSource) quality() string {
	if getFileExtensionFromMimeType(s.info.MimeType) == ".mp3" {
		return "MP3"
	}
	if s.info.BitDepth > 0 && s.info.SamplingRate > 0 {
		return fmt.Sprintf("FLAC %d/%g", s.info.BitDepth, s.info.SamplingRate)
	}
	return "FLAC"
}

func (s Transfer) percent() int {
	if s.Total <= 0 {
		return 0
	}
	return min(100, int(float64(s.Received)/float64(s.Total)*100))
}

func sameAudio(a, b api.TrackURLResponse) bool {
	return strings.EqualFold(a.MimeType, b.MimeType) && a.BitDepth == b.BitDepth &&
		a.SamplingRate == b.SamplingRate && a.Duration == b.Duration && a.Sample == b.Sample
}

// A partial file is scoped to one track, one rendition and one live job.
type partialAudio struct {
	file  *os.File
	etag  string
	state Transfer
}

// Quoted strong tags support If-Range. Some CDNs send bare opaque tags.
// For those require an identical tag, total length and a matching 4 KiB
// overlap before appending. Never resume a weak or unlabelled response.
func (p *partialAudio) resumePoint() (int64, string) {
	n, tag := p.state.Received, p.etag
	if n <= 0 || n >= p.state.Total || tag == "" || strings.HasPrefix(tag, "W/") {
		return 0, ""
	}
	if len(tag) > 2 && tag[0] == '"' && tag[len(tag)-1] == '"' && !strings.ContainsAny(tag[1:len(tag)-1], "\" \t") {
		return n, tag
	}
	if n > 4096 && !strings.ContainsAny(tag, "\" \t,") {
		return n - 4096, ""
	}
	return 0, ""
}

func (p *partialAudio) prepare(resp *http.Response, start int64) error {
	encoding := resp.Header.Get("Content-Encoding")
	if encoding != "" && !strings.EqualFold(encoding, "identity") || resp.Uncompressed {
		return ErrInvalidMedia
	}
	tag := resp.Header.Get("ETag")
	if resp.StatusCode == http.StatusOK {
		if resp.Header.Get("Content-Range") != "" {
			return ErrInvalidRange
		}
		// The server ignored Range or the object changed. Never append a 200.
		if err := p.file.Truncate(0); err != nil {
			return err
		}
		if _, err := p.file.Seek(0, io.SeekStart); err != nil {
			return err
		}
		p.state.Received, p.state.Total, p.etag = 0, resp.ContentLength, tag
		return nil
	}
	total := p.state.Total
	want := fmt.Sprintf("bytes %d-%d/%d", start, total-1, total)
	if !strings.EqualFold(resp.Header.Get("Content-Range"), want) ||
		resp.ContentLength >= 0 && resp.ContentLength != total-start {
		return ErrInvalidRange
	}
	if tag != p.etag {
		return ErrMediaChanged
	}
	if overlap := p.state.Received - start; overlap > 0 {
		saved, incoming := make([]byte, overlap), make([]byte, overlap)
		if _, err := p.file.ReadAt(saved, start); err != nil {
			return err
		}
		if _, err := io.ReadFull(resp.Body, incoming); err != nil {
			return err
		}
		if !bytes.Equal(saved, incoming) {
			return ErrMediaChanged
		}
	}
	resp.ContentLength = total - p.state.Received
	return nil
}

func (e *Engine) readAudio(ctx context.Context, address string, p *partialAudio, report func(Transfer)) error {
	start, validator := p.resumePoint()
	resp, err := e.requestMedia(ctx, address, start, validator)
	if err != nil {
		return err
	}
	if err := p.prepare(resp, start); err != nil {
		resp.Body.Close()
		return err
	}
	base := p.state.Received
	p.state.Err = nil
	report(p.state)
	err = copyAudio(p.file, resp, func(n, _ int64) {
		p.state.Received = base + n
		report(p.state)
	})
	if err == nil && p.state.Received < 2 {
		// A one-byte body can also arrive as a clean chunked response.
		return io.ErrUnexpectedEOF
	}
	return err
}

func interrupted(err error) bool {
	var n net.Error
	var file *os.PathError
	if errors.As(err, &file) || errors.Is(err, context.Canceled) {
		return false
	}
	return errors.Is(err, io.ErrUnexpectedEOF) || errors.Is(err, io.EOF) || errors.As(err, &n)
}

func retryMedia(err error) bool {
	var status *api.StatusError
	return interrupted(err) || errors.As(err, &status) && (status.Code >= 500 || status.Code == http.StatusRequestTimeout)
}

func (e *Engine) downloadSource(ctx context.Context, client *api.Client, src audioSource, path string, report func(Transfer), tag func(string) error) error {
	file, err := os.CreateTemp(filepath.Dir(path), ".qobuz-*"+filepath.Ext(path)+".part")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	defer file.Close()
	p := partialAudio{file: file, state: Transfer{Quality: src.quality(), Source: src.album, MaxAttempts: transferAttempts}}
	address := src.info.URL
	for attempt := 1; attempt <= transferAttempts; attempt++ {
		p.state.Attempt = attempt
		report(p.state)
		if attempt > 1 {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(time.Duration(attempt-1) * 350 * time.Millisecond):
			}
			fresh, err := client.GetTrackURL(strconv.Itoa(src.trackID), src.formatID)
			if err != nil {
				return fmt.Errorf("refresh media address: %w", err)
			}
			if !sameAudio(src.info, *fresh) {
				p.state.Err = ErrMediaChanged
				return &TransferError{p.state}
			}
			address = fresh.URL
		}
		err = e.readAudio(ctx, address, &p, report)
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err == nil {
			break
		}
		p.state.Err = err
		if attempt == transferAttempts || !retryMedia(err) {
			return &TransferError{p.state}
		}
	}
	if err := file.Close(); err != nil {
		return err
	}
	if err := tag(file.Name()); err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return fmt.Errorf("%w: %w", ErrTagging, err)
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	return publishFile(file.Name(), path)
}
