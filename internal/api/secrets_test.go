package api

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/imroc/req/v3"
)

func TestPlayerRequestStopsWhenCanceled(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		requests.Add(1)
		cancel()
		select {
		case <-request.Context().Done():
		case <-time.After(3 * time.Second):
			t.Error("cancellation did not reach the pending request")
		}
	}))
	defer server.Close()
	_, _, _, err := fetchPlayerCredentialsFromHosts(ctx, req.NewClient(), server.URL, server.URL, nil)
	if !errors.Is(err, context.Canceled) || requests.Load() != 1 {
		t.Fatalf("expected one canceled request, got %d, %v", requests.Load(), err)
	}
}

func TestPlayerBundleObservation(t *testing.T) {
	const script = "/* public player */\nconsole.log('hello');\n"
	for _, test := range []struct {
		name        string
		status      int
		contentType string
		body        string
		wantDigest  bool
	}{
		{"unrecognized JS layout", 200, "text/javascript; charset=utf-8", script, true},
		{"HTML", 200, "text/html", "Service unavailable", false},
		{"HTML with script MIME type", 200, "application/javascript", "\uFEFF  <!DOCTYPE html>", false},
		{"empty", 200, "application/javascript", " \r\n", false},
		{"proxy error text", 200, "text/plain", "Service unavailable", false},
		{"partial response", 206, "text/javascript", script, false},
		{"server error", 503, "text/javascript", script, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			var requests atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
				requests.Add(1)
				switch request.URL.Path {
				case "/login":
					fmt.Fprint(writer, `<script src="/bundle.js"></script>`)
				case "/bundle.js":
					writer.Header().Set("Content-Type", test.contentType)
					writer.WriteHeader(test.status)
					fmt.Fprint(writer, test.body)
				default:
					http.NotFound(writer, request)
				}
			}))
			defer server.Close()

			var digests []string
			_, _, _, err := fetchSecretCandidatesFromHost(t.Context(), req.NewClient(), server.URL, func(digest string) {
				digests = append(digests, digest)
			})
			if err == nil || requests.Load() != 2 {
				t.Fatalf("error = %v, requests = %d, want an unrecognized layout after two requests", err, requests.Load())
			}
			if test.wantDigest {
				if len(digests) != 1 || digests[0] != fmt.Sprintf("%x", sha256.Sum256([]byte(test.body))) {
					t.Fatalf("bundle digests = %v", digests)
				}
			} else if len(digests) != 0 {
				t.Fatalf("unexpected bundle digests %v", digests)
			}
		})
	}
}

func TestPlayerRateLimitStopsFallback(t *testing.T) {
	for _, test := range []struct {
		path      string
		endpoint  string
		requests  int32
		truncated bool
	}{
		{"/login", "player/login", 1, false},
		{"/bundle.js", "player/bundle", 2, false},
		{"/login", "player/login", 1, true},
		{"/bundle.js", "player/bundle", 2, true},
	} {
		t.Run(fmt.Sprintf("%s/truncated=%t", test.endpoint, test.truncated), func(t *testing.T) {
			var proxyRequests, directRequests atomic.Int32
			proxy := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
				proxyRequests.Add(1)
				switch request.URL.Path {
				case test.path:
					if test.truncated {
						writer.Header().Set("Content-Length", "1000")
					}
					writer.Header().Set("Retry-After", "12")
					writer.WriteHeader(http.StatusTooManyRequests)
					fmt.Fprint(writer, `<script src="/bundle.js"></script>`)
				case "/login":
					fmt.Fprint(writer, `<script src="/bundle.js"></script>`)
				default:
					http.NotFound(writer, request)
				}
			}))
			defer proxy.Close()
			direct := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
				directRequests.Add(1)
				http.NotFound(writer, request)
			}))
			defer direct.Close()

			_, _, _, err := fetchPlayerCredentialsFromHosts(t.Context(), req.NewClient(), proxy.URL, direct.URL, func(string) {
				t.Error("unexpected bundle digest for a rate-limited response")
			})
			var status *StatusError
			if !errors.Is(err, ErrRateLimited) || !errors.As(err, &status) || status.Endpoint != test.endpoint || status.RetryAfter == nil || *status.RetryAfter != 12*time.Second {
				t.Fatalf("rate limit error = %+v", err)
			}
			if proxyRequests.Load() != test.requests || directRequests.Load() != 0 {
				t.Fatalf("proxy/direct requests = %d/%d, want %d/0", proxyRequests.Load(), directRequests.Load(), test.requests)
			}
		})
	}
}

func TestExtractAppID(t *testing.T) {
	tests := []struct {
		name   string
		bundle string
		want   string
	}{
		{
			name:   "production bundle",
			bundle: `production:{api:{appId:"123456789",appSecret:"0123456789abcdef0123456789abcdef"`,
			want:   "123456789",
		},
		{
			name:   "whitespace and single quotes",
			bundle: `production: { api: { appId: '123456789', appSecret: '0123456789abcdef0123456789abcdef'`,
			want:   "123456789",
		},
		{
			name:   "fallback without decoy constraint",
			bundle: `production:{api:{appId:"12345",appSecret:"changed"`,
			want:   "12345",
		},
		{
			name:   "missing app ID",
			bundle: `production:{api:{appSecret:"secret"`,
			want:   "",
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if got := extractAppID(test.bundle); got != test.want {
				t.Fatalf("extractAppID() = %q, want %q", got, test.want)
			}
		})
	}
}

func TestFetchSecretCandidatesOrdersAndDeduplicates(t *testing.T) {
	bundle := `production:{api:{appId:"123456789",appSecret:"decoy"` +
		secretFragment("london", "London", "london-secret") +
		secretFragment("berlin", "Berlin", "berlin-secret") +
		secretFragment("abidjan", "Abidjan", "abidjan-secret")
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		switch request.URL.Path {
		case "/login":
			_, _ = writer.Write([]byte(`<script src="/assets/bundle.js"></script>`))
		case "/assets/bundle.js":
			_, _ = writer.Write([]byte(bundle))
		default:
			http.NotFound(writer, request)
		}
	}))
	defer server.Close()

	var fingerprint string
	appID, candidates, privateKey, err := fetchSecretCandidatesFromHost(t.Context(), req.NewClient(), server.URL, func(digest string) {
		fingerprint = digest
	})
	if err != nil {
		t.Fatalf("fetchSecretCandidatesFromHost() error = %v", err)
	}
	if fingerprint != fmt.Sprintf("%x", sha256.Sum256([]byte(bundle))) {
		t.Fatalf("bundle fingerprint = %q", fingerprint)
	}
	if appID != "123456789" {
		t.Fatalf("appID = %q", appID)
	}
	if privateKey != "" {
		t.Fatalf("privateKey = %q", privateKey)
	}
	wantTimezones := []string{"berlin", "abidjan", "london"}
	wantSecrets := []string{"berlin-secret", "abidjan-secret", "london-secret"}
	if len(candidates) != len(wantSecrets) {
		t.Fatalf("len(candidates) = %d", len(candidates))
	}
	for index, candidate := range candidates {
		if candidate.Timezone != wantTimezones[index] || candidate.Value != wantSecrets[index] {
			t.Fatalf("candidate[%d] = %+v", index, candidate)
		}
	}

	_, legacySecrets, _, err := fetchSecretsFromHost(req.NewClient(), server.URL)
	if err != nil {
		t.Fatalf("fetchSecretsFromHost() error = %v", err)
	}
	for index, secret := range legacySecrets {
		if secret != wantSecrets[index] {
			t.Fatalf("legacySecrets[%d] = %q", index, secret)
		}
	}
}

func TestFetchSecretCandidatesSkipsInvalidAndDuplicateSecrets(t *testing.T) {
	encoded := base64.StdEncoding.EncodeToString([]byte("same-secret"))
	validCombined := encoded + fmt.Sprintf("%044s", "")
	bundle := `appId:"12345",appSecret:""` +
		`x.initialSeed("bad",window.utimezone.london)` +
		`name:"test/London",info:"",extras:""` +
		`x.initialSeed("bad",window.utimezone.berlin)` +
		`name:"test/Berlin",info:"",extras:""` +
		`x.initialSeed("` + validCombined + `",window.utimezone.abidjan)` +
		`name:"test/Abidjan",info:"",extras:""` +
		`x.initialSeed("` + validCombined + `",window.utimezone.paris)` +
		`name:"test/Paris",info:"",extras:""`
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		if request.URL.Path == "/login" {
			_, _ = writer.Write([]byte(`<script src="bundle.js"></script>`))
			return
		}
		_, _ = writer.Write([]byte(bundle))
	}))
	defer server.Close()

	_, candidates, _, err := fetchSecretCandidatesFromHost(t.Context(), req.NewClient(), server.URL, nil)
	if err != nil {
		t.Fatalf("fetchSecretCandidatesFromHost() error = %v", err)
	}
	if len(candidates) != 1 || candidates[0].Timezone != "abidjan" || candidates[0].Value != "same-secret" {
		t.Fatalf("candidates = %+v", candidates)
	}
}

func secretFragment(timezone, capitalizedTimezone, secret string) string {
	encoded := base64.StdEncoding.EncodeToString([]byte(secret))
	combined := encoded + fmt.Sprintf("%044s", "")
	return `x.initialSeed("` + combined + `",window.utimezone.` + timezone + `)` +
		`name:"test/` + capitalizedTimezone + `",info:"",extras:""`
}
