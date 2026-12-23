package engine

import (
	"bytes"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"

	"github.com/WenqiOfficial/qobuz-dl-go/internal/api"
)

func TestAlbumSeparatesFullPreviewAndRestrictedTracks(t *testing.T) {
	var full, preview atomic.Int32
	eng := localEngine(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/album/get":
			fmt.Fprint(w, `{"id":"album","title":"Record","artist":{"name":"Artist"},"tracks":{"items":[
				{"id":1,"track_number":1,"title":"Full","duration":180},
				{"id":2,"track_number":2,"title":"Clip","duration":180},
				{"id":3,"track_number":3,"title":"Locked","duration":180}]}}`)
		case "/track/getFileUrl":
			id := r.URL.Query().Get("track_id")
			if id == "3" {
				fmt.Fprint(w, `{"track_id":3,"duration":180,"restrictions":[{"code":"TrackRestrictedByPurchaseCredentials"}]}`)
				return
			}
			// Both durations match the catalog. Only the sample flag identifies the clip.
			fmt.Fprintf(w, `{"track_id":%s,"url":"http://%s/audio/%s","mime_type":"audio/mpeg","duration":180,"sample":%t}`, id, r.Host, id, id == "2")
		case "/audio/1", "/audio/2":
			if r.URL.Path == "/audio/1" {
				full.Add(1)
			} else {
				preview.Add(1)
			}
			w.Header().Set("Content-Type", "audio/mpeg")
			w.Write(append([]byte{0xff, 0xfb, 0x90, 0x64}, make([]byte, 413)...))
		default:
			t.Errorf("unexpected request %s", r.URL.Path)
			http.NotFound(w, r)
		}
	})
	dir := t.TempDir()
	albumDir := filepath.Join(dir, "Artist - Record")
	var original []byte
	var prompts int
	run := func(normal, clip TrackStatus, completed int, previewVisits int32) {
		t.Helper()
		var p Progress
		eng.OnProgress = func(update Progress) { p = update }
		if err := eng.DownloadAlbum(t.Context(), "album", 5, dir); err != nil {
			t.Fatal(err)
		}
		if p.Total != 3 || p.Percent != 100 || p.Completed != completed || p.Skipped != 1-completed ||
			p.Failed != 0 || p.Restricted != 1 || p.Previews != 1 || len(p.Tracks) != 3 ||
			p.Tracks[0].Status != normal || p.Tracks[1].Status != clip || p.Tracks[2].Status != StatusRestricted {
			t.Fatalf("unexpected album result %+v", p)
		}
		if full.Load() != 1 || preview.Load() != previewVisits || prompts != int(previewVisits) {
			t.Fatalf("full transfers=%d, preview transfers=%d, prompts=%d", full.Load(), preview.Load(), prompts)
		}
		files, err := os.ReadDir(albumDir)
		if err != nil || len(files) != 1+int(previewVisits) || files[0].Name() != "01. Full.mp3" ||
			(len(files) == 2 && files[1].Name() != "02. Clip [Preview].mp3") {
			t.Fatalf("unexpected album files %v, err=%v", files, err)
		}
		data, err := os.ReadFile(filepath.Join(albumDir, "01. Full.mp3"))
		if err != nil || len(data) == 0 || (original != nil && !bytes.Equal(data, original)) {
			t.Fatalf("full track missing or changed, err=%v", err)
		}
		original = data
	}
	run(StatusComplete, StatusPreviewSkipped, 1, 0)
	eng.ConfirmPreview = func(string) bool {
		prompts++
		return true
	}
	run(StatusExisting, StatusPreviewSaved, 0, 1)
	run(StatusExisting, StatusPreviewSaved, 0, 1) // No new prompt or transfer.
}

func TestEmptyDestinationBlocksMediaTransfer(t *testing.T) {
	eng := localEngine(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/track/get":
			fmt.Fprint(w, `{"id":1,"title":"Song","performer":{"name":"Artist"}}`)
		case "/track/getFileUrl":
			fmt.Fprintf(w, `{"url":"http://%s/audio","mime_type":"audio/mpeg"}`, r.Host)
		default:
			t.Errorf("unexpected request %s", r.URL.Path)
			http.NotFound(w, r)
		}
	})
	dir := t.TempDir()
	path := filepath.Join(dir, "Artist - Song.mp3")
	if err := os.WriteFile(path, nil, 0600); err != nil {
		t.Fatal(err)
	}
	if err := eng.DownloadTrack(t.Context(), "1", 5, dir, nil); !errors.Is(err, os.ErrExist) {
		t.Fatalf("expected file conflict, got %v", err)
	}
	if data, err := os.ReadFile(path); err != nil || len(data) != 0 {
		t.Fatalf("empty file missing or changed, err=%v", err)
	}
}

func TestAlbumSelectionPreservesDiscNamesAndPositions(t *testing.T) {
	album := &api.AlbumMetadata{}
	album.Tracks.Items = []api.TrackMetadata{
		{ID: 11, Title: "Mix", TrackNumber: 1, MediaNumber: 1},
		{ID: 22, Title: "Mix", TrackNumber: 1, MediaNumber: 2},
	}
	for _, positions := range [][]int{{}, {0}, {3}, {1, 1}} {
		if _, err := albumTasks(album, positions); err == nil {
			t.Errorf("accepted invalid selection %v", positions)
		}
	}
	all, err := albumTasks(album, nil)
	if err != nil || len(all) != 2 || all[0].FileName == all[1].FileName {
		t.Fatalf("expected distinct disc filenames, got %+v, err=%v", all, err)
	}
	selected, err := albumTasks(album, []int{2})
	if err != nil || len(selected) != 1 || selected[0].Index != 2 || selected[0].Track.ID != 22 || selected[0].FileName != all[1].FileName {
		t.Fatalf("selection changed track or filename, got %+v, err=%v", selected, err)
	}
}
