package api

import (
	"errors"
	"math"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/imroc/req/v3"
)

func TestParseRetryAfter(t *testing.T) {
	now := time.Date(2026, time.January, 2, 12, 0, 0, 125*int(time.Millisecond), time.UTC)
	deadline := now.Truncate(time.Second).Add(time.Minute)
	tests := []struct {
		name  string
		value string
		want  time.Duration
	}{
		{"seconds", "17", 17 * time.Second},
		{"zero", "0", 0},
		{"leading zeros and whitespace", "\t007 ", 7 * time.Second},
		{"HTTP date", deadline.Format(http.TimeFormat), deadline.Sub(now)},
		{"past HTTP date", now.Add(-time.Hour).Format(http.TimeFormat), 0},
		{"largest whole seconds", "9223372036", 9223372036 * time.Second},
		{"duration overflow", "9223372037", math.MaxInt64},
		{"integer overflow", strings.Repeat("9", 100), math.MaxInt64},
		{"distant HTTP date", time.Date(9999, 1, 1, 0, 0, 0, 0, time.UTC).Format(http.TimeFormat), math.MaxInt64},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			got := parseRetryAfter(test.value, now)
			if got == nil || *got != test.want {
				t.Fatalf("parseRetryAfter(%q) = %v, want %v", test.value, got, test.want)
			}
		})
	}
	for _, invalid := range []string{"", "+17", "-1", "0.1", "12x", "1e2", "1, 2", "tomorrow"} {
		if got := parseRetryAfter(invalid, now); got != nil {
			t.Errorf("parseRetryAfter(%q) = %v, want nil", invalid, *got)
		}
	}
}

func TestResponseErrorRetryAfter(t *testing.T) {
	tests := []struct {
		name     string
		status   int
		values   []string
		sentinel error
		wantHint string
	}{
		{"rate limited", http.StatusTooManyRequests, []string{"75"}, ErrRateLimited, "(retry after 75s)"},
		{"immediate", http.StatusTooManyRequests, []string{"0"}, ErrRateLimited, "(retry after 0s)"},
		{"overflow", http.StatusTooManyRequests, []string{strings.Repeat("9", 100)}, ErrRateLimited, "(server retry delay exceeds the supported range)"},
		{"missing", http.StatusTooManyRequests, nil, ErrRateLimited, ""},
		{"malformed", http.StatusTooManyRequests, []string{"private-header"}, ErrRateLimited, ""},
		{"duplicate", http.StatusTooManyRequests, []string{"1", "80"}, ErrRateLimited, ""},
		{"other status", http.StatusServiceUnavailable, []string{"75"}, ErrTransient, ""},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			header := make(http.Header)
			for _, value := range test.values {
				header.Add("Retry-After", value)
			}
			response := &req.Response{Response: &http.Response{StatusCode: test.status, Header: header}}
			response.SetBodyString(`{"message":"Please wait"}`)
			err := responseError(response, "user/login")
			var statusErr *StatusError
			if !errors.Is(err, test.sentinel) || !errors.As(err, &statusErr) {
				t.Fatalf("unexpected status error %v", err)
			}
			if (statusErr.RetryAfter != nil) != (test.wantHint != "") || statusErr.Message != "Please wait" {
				t.Fatalf("status = %+v", *statusErr)
			}
			if !strings.HasSuffix(err.Error(), strings.TrimSpace("Please wait "+test.wantHint)) {
				t.Errorf("error = %q, expected hint %q", err, test.wantHint)
			}
		})
	}
}

func TestStatusErrorRoundsRetryHintUpToWholeSeconds(t *testing.T) {
	wait := 1200 * time.Millisecond
	err := &StatusError{Code: http.StatusTooManyRequests, RetryAfter: &wait}
	if !strings.HasSuffix(err.Error(), "(retry after 2s)") {
		t.Fatalf("error = %q", err.Error())
	}
}

func TestIncompleteRateLimitResponseStopsRetries(t *testing.T) {
	for _, test := range []struct {
		name     string
		endpoint string
		call     func(*Client) error
	}{
		{"password login", "user/login", func(client *Client) error {
			_, err := client.Login("listener@example.test", "test-password")
			return err
		}},
		{"token login", "user/login", func(client *Client) error {
			_, err := client.LoginWithToken("test-token")
			return err
		}},
		{"quality fallback", "track/getFileUrl", func(client *Client) error {
			_, _, err := client.GetTrackURLWithFallback("123", 27)
			return err
		}},
		{"search", "album/search", func(client *Client) error {
			_, err := client.SearchAlbums("test", 1)
			return err
		}},
	} {
		t.Run(test.name, func(t *testing.T) {
			var requests atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
				requests.Add(1)
				writer.Header().Set("Retry-After", "45")
				writer.Header().Set("Content-Length", "100")
				writer.WriteHeader(http.StatusTooManyRequests)
			}))
			defer server.Close()

			client := newTestClient(server.URL)
			client.UseProxy = true
			client.currentBase = BaseURLProxy
			client.SetDirectBaseURL(server.URL)
			err := test.call(client)
			var status *StatusError
			if !errors.Is(err, ErrRateLimited) || !errors.As(err, &status) || status.Endpoint != test.endpoint ||
				status.RetryAfter == nil || *status.RetryAfter != 45*time.Second || requests.Load() != 1 {
				t.Fatalf("error = %v, requests = %d; want a single 429 with a 45s wait", err, requests.Load())
			}
		})
	}
}
