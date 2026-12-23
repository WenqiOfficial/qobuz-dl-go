package server

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/WenqiOfficial/qobuz-dl-go/internal/api"
	"github.com/WenqiOfficial/qobuz-dl-go/internal/engine"
)

func TestStreamResponse(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/track/getFileUrl":
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprintf(w, `{"url":"http://%s/%s","mime_type":"audio/flac"}`, r.Host, r.URL.Query().Get("track_id"))
		case "/1":
			w.Header().Set("Content-Type", "audio/flac")
			_, _ = io.WriteString(w, "audio")
		case "/3":
			w.Header().Set("Content-Type", "text/html")
			_, _ = io.WriteString(w, "unavailable")
		default:
			http.Error(w, "upstream error body", http.StatusForbidden)
		}
	}))
	defer upstream.Close()
	client := api.NewClientDirect("test", "test")
	client.HTTP.SetBaseURL(upstream.URL)
	server := newServer(engine.New(client))
	server.Logger.SetOutput(io.Discard)
	for _, test := range []struct {
		target string
		status int
	}{
		{"/stream/1", http.StatusOK},
		{"/stream/2", http.StatusBadGateway},
		{"/stream/3", http.StatusBadGateway},
		{"/stream/0", http.StatusBadRequest},
		{"/stream/1?quality=bad", http.StatusBadRequest},
	} {
		rec := httptest.NewRecorder()
		server.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, test.target, nil))
		if rec.Code != test.status {
			t.Errorf("%s: got status %d, want %d", test.target, rec.Code, test.status)
		}
		if test.status == http.StatusOK && (rec.Body.String() != "audio" || rec.Result().Header.Get("Content-Type") != "audio/flac") {
			t.Errorf("%s: unexpected stream body or MIME type", test.target)
		}
		if test.status == http.StatusBadGateway && (rec.Body.String() != "Stream failed" || rec.Result().Header.Get("Content-Type") == "audio/flac") {
			t.Errorf("%s: upstream failure was served as audio", test.target)
		}
	}
}
