package engine

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"sync/atomic"
	"testing"

	"github.com/WenqiOfficial/qobuz-dl-go/internal/api"
	"github.com/bogem/id3v2/v2"
	"github.com/go-flac/go-flac"
)

const retryTrack = `{"id":1,"title":"Song","performer":{"name":"Artist"},"duration":180}`

func TestDownloadTrackRetriesWithFreshURL(t *testing.T) {
	for _, mode := range []string{"resume", "restart", "wrong range"} {
		t.Run(mode, func(t *testing.T) {
			t.Parallel()
			const etag = `"original"`
			frame := append([]byte{0xff, 0xfb, 0x90, 0x64}, make([]byte, 413)...)
			audio := bytes.Repeat(frame, 2)
			audio[len(audio)-1] = 42 // Distinguish the two frames.
			n := len(frame)
			if mode == "restart" {
				audio[n-1] = 10 // The refreshed 200 must replace even the first frame.
			}
			var urls, transfers atomic.Int32
			eng := localEngine(t, func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/track/get":
					fmt.Fprint(w, retryTrack)
				case "/track/getFileUrl":
					fmt.Fprintf(w, `{"url":"http://%s/audio/%d","mime_type":"audio/mpeg","duration":180}`, r.Host, urls.Add(1))
				default:
					attempt := transfers.Add(1)
					if r.Method != http.MethodGet || r.URL.Path != fmt.Sprintf("/audio/%d", attempt) {
						t.Errorf("expected fresh media URL for attempt %d, got %s %s", attempt, r.Method, r.URL.Path)
					}
					w.Header().Set("Content-Type", "audio/mpeg")
					w.Header().Set("ETag", etag)
					if attempt == 1 {
						w.Header().Set("Content-Length", strconv.Itoa(len(audio)))
						w.Write(frame)
						return
					}
					if attempt == 2 && (r.Header.Get("Range") != fmt.Sprintf("bytes=%d-", n) || r.Header.Get("If-Range") != etag) {
						t.Error("retry did not request the remaining bytes with the original ETag")
					}
					if mode == "restart" {
						w.Header().Set("ETag", `"replacement"`)
						w.Write(audio)
						return
					}
					start := n
					if mode == "wrong range" {
						start--
					}
					w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", start, len(audio)-1, len(audio)))
					w.WriteHeader(http.StatusPartialContent)
					w.Write(audio[start:])
				}
			})
			dir := t.TempDir()
			err := eng.DownloadTrack(t.Context(), "1", 5, dir, nil)
			if mode == "wrong range" {
				if err == nil || transfers.Load() < 2 {
					t.Fatalf("expected rejected range on retry, got %v after %d transfers", err, transfers.Load())
				}
				if files, err := os.ReadDir(dir); err != nil || len(files) != 0 {
					t.Fatalf("invalid range left files %v, err=%v", files, err)
				}
				return
			}
			if err != nil || transfers.Load() != 2 {
				t.Fatalf("expected success after one retry, got %v after %d transfers", err, transfers.Load())
			}
			data, err := os.ReadFile(filepath.Join(dir, "Artist - Song.mp3"))
			if err != nil {
				t.Fatal(err)
			}
			tag, err := id3v2.ParseReader(bytes.NewReader(data), id3v2.Options{Parse: true})
			if err != nil || tag.Title() != "Song" || tag.Size() > len(data) || !bytes.Equal(data[tag.Size():], audio) {
				t.Fatalf("tag or audio changed after retry, err=%v", err)
			}
		})
	}
}

func TestDownloadTrackRequiresConsentForQualityDowngrade(t *testing.T) {
	for _, allow := range []bool{false, true} {
		t.Run(fmt.Sprintf("allow=%t", allow), func(t *testing.T) {
			t.Parallel()
			file := flac.File{
				Meta:   []*flac.MetaDataBlock{{Type: flac.StreamInfo, Data: make([]byte, 34)}},
				Frames: []byte{0xff, 0xf8, 1},
			}
			audio := file.Marshal()
			var approved atomic.Bool
			var highURLs, high, cd atomic.Int32
			eng := localEngine(t, func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/track/get":
					fmt.Fprint(w, retryTrack)
				case "/track/getFileUrl":
					switch r.URL.Query().Get("format_id") {
					case "7":
						highURLs.Add(1)
						fmt.Fprintf(w, `{"url":"http://%s/high","mime_type":"audio/flac","duration":180,"bit_depth":24,"sampling_rate":96}`, r.Host)
					case "6":
						if !approved.Load() {
							t.Error("requested lower quality before confirmation")
						}
						fmt.Fprintf(w, `{"url":"http://%s/cd","mime_type":"audio/flac","duration":180,"bit_depth":16,"sampling_rate":44.1}`, r.Host)
					default:
						t.Error("unexpected format")
						http.NotFound(w, r)
					}
				case "/high":
					high.Add(1)
					w.Header().Set("Content-Type", "audio/flac")
					w.Header().Set("Content-Length", strconv.Itoa(len(audio)))
					w.Write(audio[:len(audio)/2])
				case "/cd":
					cd.Add(1)
					w.Header().Set("Content-Type", "audio/flac")
					w.Write(audio)
				default:
					t.Errorf("unexpected request %s", r.URL.Path)
					http.NotFound(w, r)
				}
			})
			if allow {
				eng.ConfirmDowngrade = func(d Downgrade) bool {
					if approved.Swap(true) || high.Load() < 2 || d.Failure == nil || d.From == d.To {
						t.Errorf("unexpected downgrade proposal %+v", d)
					}
					return true
				}
			}
			dir := t.TempDir()
			err := eng.DownloadTrack(t.Context(), "1", 7, dir, nil)
			if highURLs.Load() < 2 || high.Load() < 2 {
				t.Fatalf("expected a high-resolution retry with a refreshed URL, got lookups=%d transfers=%d", highURLs.Load(), high.Load())
			}
			if !allow {
				if err == nil || cd.Load() != 0 {
					t.Fatalf("expected only high-resolution attempts, got high=%d cd=%d err=%v", high.Load(), cd.Load(), err)
				}
				if files, err := os.ReadDir(dir); err != nil || len(files) > 0 {
					t.Fatalf("failed transfer left files %v, err=%v", files, err)
				}
				return
			}
			if err != nil || !approved.Load() || cd.Load() != 1 {
				t.Fatalf("expected one approved CD transfer, got %d, err=%v", cd.Load(), err)
			}
			saved, err := flac.ParseFile(filepath.Join(dir, "Artist - Song.flac"))
			if err != nil || len(saved.Meta) != 2 || !bytes.Equal(saved.Frames, file.Frames) {
				t.Fatalf("invalid FLAC after downgrade, err=%v", err)
			}
			tags, err := ParseVorbisComment(saved.Meta[1].Data)
			if err != nil || !slices.Contains(tags.Comments, "TITLE=Song") {
				t.Fatalf("missing FLAC title after downgrade, err=%v", err)
			}
		})
	}
}

func TestBareMediaTagRequiresMatchingOverlap(t *testing.T) {
	audio := bytes.Repeat([]byte("01234567"), 1024)
	for _, change := range []bool{false, true} {
		file, err := os.CreateTemp(t.TempDir(), "*.part")
		if err != nil {
			t.Fatal(err)
		}
		defer file.Close()
		if _, err = file.Write(audio[:5120]); err != nil {
			t.Fatal(err)
		}
		p := partialAudio{file: file, etag: "opaque", state: Transfer{Received: 5120, Total: 8192}}
		e := localEngine(t, func(w http.ResponseWriter, r *http.Request) {
			if r.Header.Get("Range") != "bytes=1024-" || r.Header.Get("If-Range") != "" {
				t.Error("expected overlapping range with no If-Range")
			}
			w.Header().Set("Content-Range", "bytes 1024-8191/8192")
			w.Header().Set("ETag", "opaque")
			w.WriteHeader(206)
			part := bytes.Clone(audio[1024:])
			if change {
				part[4095]++
			}
			w.Write(part)
		})
		err = e.readAudio(t.Context(), e.Client.HTTP.BaseURL+"/audio", &p, func(Transfer) {})
		got, readErr := os.ReadFile(file.Name())
		if readErr != nil {
			t.Fatal(readErr)
		}
		if change {
			if !errors.Is(err, ErrMediaChanged) || !bytes.Equal(got, audio[:5120]) {
				t.Fatal("mismatched overlap was appended")
			}
		} else if err != nil || !bytes.Equal(got, audio) || p.state.Received != 8192 {
			t.Fatalf("incorrect resume: %v (%d bytes)", err, len(got))
		}
	}
}

func TestAlbumOneByteRecovery(t *testing.T) {
	for _, choice := range []string{"accepted", "declined", "refreshed as preview", "rate limited"} {
		t.Run(choice, func(t *testing.T) {
			t.Parallel()
			audio := (&flac.File{Meta: []*flac.MetaDataBlock{{Type: flac.StreamInfo, Data: make([]byte, 34)}}, Frames: []byte{0xff, 0xf8, 7}}).Marshal()
			var approved atomic.Bool
			var reads, questions atomic.Int32
			e := localEngine(t, func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				switch r.URL.Path {
				case "/album/get":
					fmt.Fprint(w, `{"id":"single","title":"Original","artist":{"name":"Artist"},"tracks":{"items":[{"track_number":1,"id":1,"title":"Song","isrc":"recording","duration":180,"performer":{"name":"Artist"}}]}}`)
				case "/track/search":
					fmt.Fprint(w, `{"tracks":{"items":[
						{"id":2,"title":"Song","isrc":"other","performer":{"name":"Artist"},"duration":180,"album":{"title":"Different"}},
						{"id":3,"title":"Song","isrc":"recording","performer":{"name":"Artist"},"duration":180,"album":{"title":"Clip"}},
						{"id":4,"title":"Song","isrc":"recording","performer":{"name":"Artist"},"duration":180,"album":{"title":"Record"}}
					]}}`)
				case "/track/getFileUrl":
					id := r.URL.Query().Get("track_id")
					if id == "2" || r.URL.Query().Get("format_id") != "27" {
						t.Error("wrong recording or lower format")
					}
					clip := id == "3" || choice == "refreshed as preview" && reads.Load() > 0
					fmt.Fprintf(w, `{"url":"http://%s/audio/%s?private=hidden","mime_type":"audio/flac","duration":180,"bit_depth":24,"sampling_rate":96,"sample":%t}`, r.Host, id, clip)
				case "/audio/1":
					reads.Add(1)
					if choice == "rate limited" {
						w.Header().Set("Retry-After", "30")
						w.WriteHeader(429)
						return
					}
					w.Header().Set("Content-Type", "audio/flac")
					w.Header().Set("Content-Length", strconv.Itoa(len(audio)))
					w.Write(audio[:1])
				case "/audio/4":
					if !approved.Load() || r.Header.Get("Range") != "" {
						t.Error("cross-release resume or missing consent")
					}
					w.Header().Set("Content-Type", "audio/flac")
					w.Write(audio)
				default:
					t.Errorf("unexpected path %s", r.URL.Path)
				}
			})
			var final Progress
			e.OnProgress = func(p Progress) { final = p }
			e.ConfirmAlternative = func(a Alternative) bool {
				questions.Add(1)
				if a.Album != "Record" || a.Quality != "FLAC 24/96" || a.Failure.Received != 1 || a.Failure.Total != int64(len(audio)) || a.Failure.Attempt != 3 {
					t.Errorf("wrong recovery details: %+v", a)
				}
				approved.Store(choice == "accepted")
				return approved.Load()
			}
			dir := t.TempDir()
			err := e.DownloadAlbum(t.Context(), "single", 27, dir)
			albumDir := filepath.Join(dir, "Artist - Original")
			if choice == "accepted" {
				if err != nil || final.Completed != 1 || final.Tracks[0].Transfer.Source != "Record" || questions.Load() != 1 {
					t.Fatalf("recovery failed: %v, %+v", err, final)
				}
				got, err := flac.ParseFile(filepath.Join(albumDir, "01. Song.flac"))
				if err != nil || len(got.Meta) < 2 {
					t.Fatalf("bad FLAC: %v", err)
				}
				tags, err := ParseVorbisComment(got.Meta[1].Data)
				if err != nil || !slices.Contains(tags.Comments, "ALBUM=Original") {
					t.Error("original album tag was not retained")
				}
				return
			}
			if entries, readErr := os.ReadDir(albumDir); readErr != nil || len(entries) != 0 || err == nil || final.Failed != 1 {
				t.Fatalf("unsafe recovery: %v, %v", entries, err)
			}
			if bytes.Contains([]byte(err.Error()), []byte("hidden")) {
				t.Error("media address leaked")
			}
			switch choice {
			case "declined":
				if questions.Load() != 1 || !errors.Is(err, io.ErrUnexpectedEOF) || final.Tracks[0].Transfer.Received != 1 {
					t.Errorf("failure lost: %v", err)
				}
			case "refreshed as preview":
				if questions.Load() != 0 || reads.Load() != 1 || !errors.Is(err, ErrMediaChanged) {
					t.Errorf("unexpected preview handling: %v", err)
				}
			case "rate limited":
				if questions.Load() != 0 || reads.Load() != 1 || !errors.Is(err, api.ErrRateLimited) {
					t.Errorf("unexpected rate limit handling: %v", err)
				}
			}
		})
	}
}
