package main

import (
	"bufio"
	"bytes"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/WenqiOfficial/qobuz-dl-go/internal/auth"
	"github.com/WenqiOfficial/qobuz-dl-go/internal/config"
	"github.com/WenqiOfficial/qobuz-dl-go/internal/engine"
	"github.com/WenqiOfficial/qobuz-dl-go/internal/version"
)

func TestHelpAndCompletionSkipVersionFooter(t *testing.T) {
	original := version.Version
	version.Version = "dev"
	t.Cleanup(func() { version.Version = original })
	for _, args := range [][]string{{"dl", "--help"}, {"help", "search"}, {"__complete", "lo"}} {
		var out bytes.Buffer
		root := newRootCommand()
		root.SetArgs(args)
		root.SetOut(&out)
		root.SetErr(io.Discard)
		if err := executeCLI(root); err != nil {
			t.Fatalf("%v: %v", args, err)
		}
		if out.Len() == 0 || strings.Contains(out.String(), "Qobuz DL Go v") {
			t.Errorf("%v returned empty output or a version footer", args)
		}
	}
}

func TestInvalidInputRejectedBeforeAuthentication(t *testing.T) {
	original := newAuthManager
	t.Cleanup(func() { newAuthManager = original })
	for _, args := range [][]string{
		{"dl", "0"}, {"dl", "abc"}, {"dl", "https://play.qobuz.com/artist/42"},
		{"dl", "123", "--tracks", "1,3"}, {"dl", "https://play.qobuz.com/album/123", "--tracks", "1,x"},
		{"dl", "https://example.test/track/123"}, {"dl", "123", "--token="},
		{"dl", "123", "-q", "9"}, {"search", "test", "-n", "11"},
		{"search", "test", "--type", "unknown"}, {"search", "test", "--email= "},
		{"serve", "--port", "65536"}, {"auth", "doctor", "--token=", "--json"},
	} {
		t.Run(strings.Join(args, " "), func(t *testing.T) {
			newAuthManager = func(auth.Options) *auth.Manager {
				t.Fatal("invalid input reached authentication")
				return nil
			}
			root := newRootCommand()
			root.SetArgs(args)
			root.SetOut(io.Discard)
			root.SetErr(io.Discard)
			if err := executeCLI(root); err == nil {
				t.Fatal("expected a validation error")
			}
		})
	}
}

func TestDownloadSelectedAlbumTracks(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/user/login":
			fmt.Fprint(w, `{"user_auth_token":"session"}`)
		case "/album/get":
			fmt.Fprint(w, `{"id":"123","title":"Record","artist":{"name":"Artist"},"tracks":{"items":[
				{"id":11,"title":"First","duration":180},{"id":22,"title":"Second","duration":180},
				{"id":33,"title":"Third","duration":180}]}}`)
		case "/track/getFileUrl":
			if r.Header.Get("X-User-Auth-Token") == "" {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			if id := r.URL.Query().Get("track_id"); id != "11" && id != "33" {
				t.Errorf("requested unselected track %s", id)
			}
			fmt.Fprintf(w, `{"sample":true,"duration":30,"url":"http://%s/audio"}`, r.Host)
		default:
			t.Errorf("unexpected request to %s", r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	setupAccountCLI(t, config.Account{AppID: "app", AppSecret: "secret", UserToken: "session"}, server)
	var out bytes.Buffer
	root := newRootCommand()
	root.SetArgs([]string{"dl", "https://play.qobuz.com/album/123", "--tracks", "1,3", "-o", t.TempDir()})
	root.SetIn(strings.NewReader("\n"))
	root.SetOut(&out)
	if err := root.Execute(); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "First") || !strings.Contains(out.String(), "Third") {
		t.Fatalf("missing preview prompt for a selected track: %s", out.String())
	}
}

func TestDownloadPromptsShareInputAndRequireConsent(t *testing.T) {
	reader := bufio.NewReader(strings.NewReader("2\n\ny\nmaybe\n YES \r\n"))
	var out bytes.Buffer
	eng := &engine.Engine{}
	setDownloadPrompts(eng, reader, &out)
	failure := &engine.TransferError{Transfer: engine.Transfer{
		Quality: "FLAC 24/96", Received: 100, Total: 200, Attempt: 3, MaxAttempts: 3, Err: io.ErrUnexpectedEOF,
	}}
	change := engine.Downgrade{Title: "Track", From: failure.Quality, To: "FLAC 16/44.1", Failure: failure}
	if readSelection(reader, &out, 3) != 2 || eng.ConfirmDowngrade(change) || !eng.ConfirmPreview(change.Title) {
		t.Fatal("expected selection 2, no downgrade on blank input and an approved preview")
	}
	if eng.ConfirmDowngrade(change) || !eng.ConfirmDowngrade(change) || eng.ConfirmDowngrade(change) {
		t.Fatal("expected only YES to approve the downgrade")
	}
	if !strings.Contains(out.String(), failure.Error()) || !strings.Contains(out.String(), change.To) {
		t.Fatalf("missing failure details or quality choice in %q", out.String())
	}

	out.Reset()
	reader.Reset(strings.NewReader("\nyes\n"))
	other := engine.Alternative{Title: "Track", Album: "Other release", Quality: failure.Quality, Failure: failure}
	if eng.ConfirmAlternative(other) || !eng.ConfirmAlternative(other) || eng.ConfirmAlternative(other) {
		t.Fatal("changing releases requires explicit consent")
	}
	if !strings.Contains(out.String(), failure.Error()) || !strings.Contains(out.String(), other.Album) {
		t.Fatalf("missing failure details or alternative release in %q", out.String())
	}
}

func TestTrackResultDistinguishesTransfersFromExistingFiles(t *testing.T) {
	for _, test := range []struct {
		result engine.Progress
		want   string
	}{
		{engine.Progress{Completed: 1, Transfer: engine.Transfer{Quality: "FLAC 16/44.1"}}, "FLAC 16/44.1"},
		{engine.Progress{Completed: 1, Transfer: engine.Transfer{Quality: "FLAC 24/96", Source: "Other release"}}, `FLAC 24/96 from "Other release"`},
		{engine.Progress{Previews: 1, Transfer: engine.Transfer{Quality: "MP3"}}, "[Preview]"},
		{engine.Progress{Previews: 1}, "Preview already exists"},
		{engine.Progress{Skipped: 1}, "File already exists"},
	} {
		var out bytes.Buffer
		printTrackResult(&out, test.result)
		if !strings.Contains(out.String(), test.want) {
			t.Errorf("expected %q in %q", test.want, out.String())
		}
	}
}
