package engine

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/WenqiOfficial/qobuz-dl-go/internal/api"
	"github.com/bogem/id3v2/v2"
	"github.com/go-flac/go-flac"
)

func TestIsLikelyPreviewTrack(t *testing.T) {
	tests := []struct {
		name     string
		duration int
		preview  bool
	}{
		{name: "thirty seconds", duration: 30, preview: true},
		{name: "boundary", duration: 45, preview: true},
		{name: "zero duration", duration: 0, preview: false},
		{name: "full track", duration: 120, preview: false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := isLikelyPreviewTrack(tt.duration); got != tt.preview {
				t.Fatalf("isLikelyPreviewTrack(%d) = %v, want %v", tt.duration, got, tt.preview)
			}
		})
	}
}

func TestFilterPreviewTasks(t *testing.T) {
	tasks := []trackTask{
		{Track: api.TrackMetadata{Title: "Preview", Duration: 30}},
		{Track: api.TrackMetadata{Title: "Full track", Duration: 180}},
		{Track: api.TrackMetadata{Title: "Rejected preview", Duration: 30}},
	}
	var prompted []string

	filtered := filterPreviewTasks(tasks, func(title string) bool {
		prompted = append(prompted, title)
		return title == "Preview"
	})

	if len(prompted) != 2 || prompted[0] != "Preview" || prompted[1] != "Rejected preview" {
		t.Fatalf("prompted for %v, want both preview tracks in order", prompted)
	}
	if len(filtered) != 2 || filtered[0].Track.Title != "Preview" || filtered[1].Track.Title != "Full track" {
		t.Fatalf("filtered tasks = %v, want approved preview and full track", filtered)
	}
}

func localEngine(t *testing.T, handler http.HandlerFunc) *Engine {
	t.Helper()
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
	client := api.NewClientDirect("app", "secret")
	client.HTTP.SetBaseURL(server.URL)
	client.SetUserToken("test-user")
	return New(client)
}

func TestStreamRejectsMediaErrorsBeforeWriting(t *testing.T) {
	eng := localEngine(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/track/getFileUrl":
			if r.Header.Get("X-User-Auth-Token") != "test-user" {
				t.Error("API request lost authentication")
			}
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprintf(w, `{"url":"http://%s/audio","mime_type":"audio/flac"}`, r.Host)
		case "/audio":
			if r.Header.Get("X-User-Auth-Token") != "" || r.Header.Get("X-App-Id") != "" {
				t.Error("media request included API credentials")
			}
			w.Header().Set("Retry-After", "15")
			http.Error(w, "private response", http.StatusTooManyRequests)
		default:
			http.NotFound(w, r)
		}
	})
	var output bytes.Buffer
	info, err := eng.StreamTrack(t.Context(), "1", 6, &output, nil)
	var status *api.StatusError
	if info != nil || output.Len() != 0 || !errors.Is(err, api.ErrRateLimited) ||
		!errors.As(err, &status) || status.RetryAfter == nil || *status.RetryAfter != 15*time.Second {
		t.Fatalf("info=%v err=%v output bytes=%d", info, err, output.Len())
	}
}

func TestAlbumKeepsCollidingTracksAndReportsFailures(t *testing.T) {
	eng := localEngine(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/album/get":
			fmt.Fprint(w, `{"id":"album","title":"Record","artist":{"name":"Artist"},"tracks":{"items":[
				{"id":1,"title":"Mix?","track_number":1,"media_number":1},
				{"id":2,"title":"Mix/","track_number":1,"media_number":2},
				{"id":3,"title":"Missing","track_number":2,"media_number":2}]}}`)
		case "/track/getFileUrl":
			fmt.Fprintf(w, `{"url":"http://%s/audio/%s","mime_type":"audio/flac"}`, r.Host, r.URL.Query().Get("track_id"))
		case "/audio/1", "/audio/2":
			w.Header().Set("Content-Type", "audio/flac")
			file := flac.File{
				Meta:   []*flac.MetaDataBlock{{Type: flac.StreamInfo, Data: make([]byte, 34)}},
				Frames: []byte{0xff, 0xf8, r.URL.Path[len(r.URL.Path)-1]},
			}
			w.Write(file.Marshal())
		case "/audio/3":
			w.WriteHeader(http.StatusNoContent)
		default:
			http.NotFound(w, r)
		}
	})
	dir := t.TempDir()
	if err := eng.DownloadAlbum(t.Context(), "album", 6, dir); err == nil {
		t.Error("album containing an empty download reported success")
	}
	albumDir := filepath.Join(dir, "Artist - Record")
	entries, err := os.ReadDir(albumDir)
	if err != nil || len(entries) != 2 {
		t.Fatalf("files=%v err=%v", entries, err)
	}
	seen := make(map[byte]bool)
	for _, entry := range entries {
		file, err := flac.ParseFile(filepath.Join(albumDir, entry.Name()))
		if err != nil || len(file.Meta) != 2 || len(file.Frames) != 3 {
			t.Fatalf("unexpected FLAC file %s: %v", entry.Name(), err)
		}
		seen[file.Frames[2]] = true
	}
	if !seen['1'] || !seen['2'] {
		t.Fatal("one of the tracks was overwritten")
	}
}

func TestTruncatedFLACDoesNotPanic(t *testing.T) {
	path := filepath.Join(t.TempDir(), "short.flac")
	if err := os.WriteFile(path, []byte("fLaC\x80\x00\x00\x00"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := NewTagger().WriteFlacTags(path, &api.TrackMetadata{}, &api.AlbumMetadata{}, nil); err == nil {
		t.Fatal("expected missing frames to be rejected")
	}
}

func TestSanitizeFilenamePreservesUTF8(t *testing.T) {
	name := sanitizeFilename(strings.Repeat("曲", 100))
	if len(name) > 200 || !utf8.ValidString(name) {
		t.Fatalf("invalid truncated name %q", name)
	}
}

func TestTrackPublishesOnlyAfterTagging(t *testing.T) {
	eng := localEngine(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/track/get":
			fmt.Fprint(w, `{"id":1,"title":"Song","performer":{"name":"Artist"}}`)
		case "/track/getFileUrl":
			fmt.Fprintf(w, `{"url":"http://%s/audio","mime_type":"audio/mpeg"}`, r.Host)
		case "/audio":
			w.Header().Set("Content-Type", "audio/mpeg")
			w.Write(append([]byte{0xff, 0xfb, 0x90, 0x64}, make([]byte, 413)...))
		default:
			http.NotFound(w, r)
		}
	})
	dir := t.TempDir()
	path := filepath.Join(dir, "Artist - Song.mp3")
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	if err := eng.DownloadTrack(ctx, "1", 5, dir, func(_, _ int64) { cancel() }); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled transfer: %v", err)
	}
	if entries, err := os.ReadDir(dir); err != nil || len(entries) != 0 {
		t.Fatalf("cancelled transfer left %v, err=%v", entries, err)
	}
	if err := eng.DownloadTrack(t.Context(), "1", 5, dir, nil); err != nil {
		t.Fatal(err)
	}
	tag, err := id3v2.Open(path, id3v2.Options{Parse: true})
	if err != nil {
		t.Fatal(err)
	}
	title := tag.Title()
	tag.Close()
	if title != "Song" {
		t.Fatalf("title=%q", title)
	}
	var progress Progress
	eng.OnProgress = func(p Progress) { progress = p }
	if err := eng.DownloadTrack(t.Context(), "1", 5, dir, nil); err != nil || progress.Skipped != 1 {
		t.Fatalf("repeat download: progress=%+v err=%v", progress, err)
	}
}

func TestPublishFileDoesNotReplaceExistingFile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "existing.flac")
	temp := filepath.Join(dir, "track.part")
	if err := os.WriteFile(path, []byte("keep"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(temp, []byte("new"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := publishFile(temp, path); !errors.Is(err, os.ErrExist) {
		t.Fatalf("publish existing: %v", err)
	}
	if data, err := os.ReadFile(path); err != nil || string(data) != "keep" {
		t.Fatalf("existing file changed: %q, %v", data, err)
	}
}
