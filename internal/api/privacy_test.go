package api

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestAPIErrorRedactsCredentialsBeforeDisplay(t *testing.T) {
	const token = "session+test/private&value"
	for _, test := range []struct {
		name string
		echo func(*http.Request) string
	}{
		{"session header", func(r *http.Request) string { return r.Header.Get("X-User-Auth-Token") }},
		{"escaped session header", func(r *http.Request) string { return url.QueryEscape(r.Header.Get("X-User-Auth-Token")) }},
		{"path escaped session header", func(r *http.Request) string { return url.PathEscape(r.Header.Get("X-User-Auth-Token")) }},
		{"app header", func(r *http.Request) string { return r.Header.Get("X-App-Id") }},
		{"signature", func(r *http.Request) string { return r.URL.Query().Get("request_sig") }},
		{"common query", func(r *http.Request) string { return r.URL.Query().Get("user_auth_token") }},
	} {
		t.Run(test.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				value := test.echo(r)
				if value == "" {
					t.Error("missing test credential")
				}
				w.Header().Set("Retry-After", "23")
				w.WriteHeader(http.StatusTooManyRequests)
				_ = json.NewEncoder(w).Encode(map[string]string{"message": "100% of quota used for " + value})
			}))
			defer server.Close()
			client := newTestClient(server.URL)
			client.SetUserToken(token)
			client.HTTP.SetCommonQueryParam("user_auth_token", "query-token")
			result, err := client.ValidateSecretDetailed()
			var status *StatusError
			if result != SecretStatusUnknown || !errors.Is(err, ErrRateLimited) || !errors.As(err, &status) ||
				status.Message != http.StatusText(http.StatusTooManyRequests) ||
				status.RetryAfter == nil || *status.RetryAfter != 23*time.Second || !strings.Contains(err.Error(), "retry after 23s") {
				t.Fatalf("expected redacted rate limit with retry time, got %v", err)
			}
		})
	}
}

func TestAPIErrorClassifiesBeforeRedaction(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusBadRequest)
		_ = json.NewEncoder(w).Encode(map[string]string{"error": "Invalid Request Signature " + r.URL.Query().Get("request_sig")})
	}))
	defer server.Close()

	result, err := newTestClient(server.URL).ValidateSecretDetailed()
	if result != SecretStatusInvalid || !errors.Is(err, ErrInvalidSecret) || strings.Contains(err.Error(), "Signature") {
		t.Fatalf("expected a redacted invalid signature, got %v", err)
	}
}

func TestAPIRejectsRedirectButMediaStillFollows(t *testing.T) {
	var visits atomic.Int32
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		visits.Add(1)
		if r.Header.Get("X-User-Auth-Token") != "" || r.Header.Get("X-App-Id") != "" {
			t.Error("redirect target received API credentials")
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer target.Close()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, target.URL, http.StatusTemporaryRedirect)
	}))
	defer server.Close()

	client := newTestClient(server.URL)
	client.SetUserToken("test-session")
	result, err := client.ValidateSecretDetailed()
	if result != SecretStatusUnknown || !errors.Is(err, ErrInvalidResponse) || visits.Load() != 0 {
		t.Fatalf("expected API redirect rejection, got %v and %d target visits", err, visits.Load())
	}

	// The media downloader reuses the underlying client without API headers.
	media := *client.HTTP.GetClient()
	media.Jar = nil
	resp, err := media.Get(server.URL + "/audio")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK || visits.Load() != 1 {
		t.Fatal("media redirect did not reach the target")
	}
}

func TestMalformedRedirectRedactsToken(t *testing.T) {
	const token = "test-session"
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Location", "/%zz/"+r.Header.Get("X-User-Auth-Token"))
		w.WriteHeader(http.StatusFound)
	}))
	defer server.Close()
	client := newTestClient(server.URL)
	client.SetUserToken(token)
	_, err := client.GetTrack("123")
	if err == nil || strings.Contains(err.Error(), token) {
		t.Fatalf("expected a redacted redirect error, got %v", err)
	}
}
