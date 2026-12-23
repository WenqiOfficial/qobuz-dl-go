package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/WenqiOfficial/qobuz-dl-go/internal/api"
	"github.com/WenqiOfficial/qobuz-dl-go/internal/auth"
	"github.com/WenqiOfficial/qobuz-dl-go/internal/config"
	"github.com/WenqiOfficial/qobuz-dl-go/internal/version"
)

type authDoctorTestEnv struct {
	Server    *httptest.Server
	Saves     atomic.Int32
	Fetches   atomic.Int32
	LoadError error
	FetchFunc func(observeBundle func(string)) (string, []api.SecretCandidate, error)
}

func setupAuthDoctorTest(t *testing.T, handler http.HandlerFunc, account *config.Account) *authDoctorTestEnv {
	t.Helper()
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)

	env := &authDoctorTestEnv{Server: server}
	oldFactory := newAuthManager
	oldAppID, oldAppSecret := flagAppID, flagAppSecret
	oldEmail, oldPassword, oldToken := flagEmail, flagPassword, flagToken
	oldProxy, oldNoCDN, oldNoSave := flagProxy, flagNoCDN, flagNoSave
	t.Cleanup(func() {
		newAuthManager = oldFactory
		flagAppID, flagAppSecret = oldAppID, oldAppSecret
		flagEmail, flagPassword, flagToken = oldEmail, oldPassword, oldToken
		flagProxy, flagNoCDN, flagNoSave = oldProxy, oldNoCDN, oldNoSave
	})
	flagAppID, flagAppSecret = "", ""
	flagEmail, flagPassword, flagToken = "", "", ""
	flagProxy, flagNoCDN = "", true
	flagNoSave = true

	newAuthManager = func(options auth.Options) *auth.Manager {
		options.Input = strings.NewReader("")
		options.Output = io.Discard
		deps := auth.Dependencies{
			LoadAccount: func() (*config.Account, error) {
				if env.LoadError != nil {
					return nil, env.LoadError
				}
				if account == nil {
					return &config.Account{}, nil
				}
				return account, nil
			},
			SaveAccount: func(*config.Account) error {
				env.Saves.Add(1)
				return nil
			},
			FetchSecretCandidates: func(_ context.Context, _ string, _ bool, observeBundle func(string)) (string, []api.SecretCandidate, error) {
				env.Fetches.Add(1)
				if env.FetchFunc != nil {
					return env.FetchFunc(observeBundle)
				}
				return "bundle-app", []api.SecretCandidate{{Timezone: "berlin", Value: "fresh-secret"}}, nil
			},
			NewClient: func(appID, appSecret string) (*api.Client, error) {
				client := api.NewClient(appID, appSecret)
				client.SetUseProxy(false)
				client.HTTP.SetBaseURL(server.URL)
				return client, nil
			},
			Sleep: func(time.Duration) {},
		}
		return auth.NewManagerWithDependencies(options, deps)
	}
	return env
}

func TestAuthDoctorReportsMissingTokenWithoutPromptingOrSaving(t *testing.T) {
	var logins atomic.Int32
	env := setupAuthDoctorTest(t, func(writer http.ResponseWriter, request *http.Request) {
		writer.Header().Set("Content-Type", "application/json")
		switch request.URL.Path {
		case "/track/getFileUrl":
			writer.WriteHeader(http.StatusUnauthorized)
			_, _ = writer.Write([]byte(`{"message":"User authentication is required"}`))
		case "/user/login":
			logins.Add(1)
			_, _ = writer.Write([]byte(`{"user_auth_token":"unexpected"}`))
		}
	}, &config.Account{AppID: "app-id", AppSecret: "secret-value", Email: "user@example.com", Password: "saved-password"})

	var output bytes.Buffer
	if err := runAuthDoctor(&output, false); err != nil {
		t.Fatalf("runAuthDoctor() error = %v", err)
	}
	if logins.Load() != 0 || env.Saves.Load() != 0 {
		t.Fatalf("logins/saves = %d/%d; doctor must be read-only", logins.Load(), env.Saves.Load())
	}
	text := output.String()
	if !strings.Contains(text, "[MISSING] token") {
		t.Fatalf("output = %q", text)
	}
	if strings.Contains(text, "secret-value") || strings.Contains(text, "saved-password") {
		t.Fatalf("output leaked credentials: %q", text)
	}
}

func TestAuthDoctorReportsAccountLoadFailure(t *testing.T) {
	env := setupAuthDoctorTest(t, nil, nil)
	env.LoadError = errors.New("malformed account file")

	var output bytes.Buffer
	err := runAuthDoctor(&output, false)
	if err == nil || !strings.Contains(err.Error(), "malformed account file") {
		t.Fatalf("error = %v; want account load failure", err)
	}
	if !strings.Contains(output.String(), "[ERROR] account") {
		t.Fatalf("output = %q", output.String())
	}
}

func TestAuthDoctorJSONReportsValidTokenWithoutSecrets(t *testing.T) {
	env := setupAuthDoctorTest(t, func(writer http.ResponseWriter, request *http.Request) {
		writer.Header().Set("Content-Type", "application/json")
		switch request.URL.Path {
		case "/track/getFileUrl":
			writer.WriteHeader(http.StatusUnauthorized)
			_, _ = writer.Write([]byte(`{"message":"User authentication is required"}`))
		case "/user/login":
			if request.Header.Get("X-User-Auth-Token") != "saved-token-value" {
				t.Error("expected the saved token in the session header")
			}
			_, _ = writer.Write([]byte(`{"user_auth_token":"saved-token-value","user":{"id":42}}`))
		}
	}, &config.Account{
		AppID:          "app-id",
		AppSecret:      "secret-value",
		UserToken:      "saved-token-value",
		TokenAppID:     "app-id",
		TokenAppSecret: "secret-value",
	})

	var output bytes.Buffer
	if err := runAuthDoctor(&output, true); err != nil {
		t.Fatalf("runAuthDoctor() error = %v", err)
	}
	var reports []authDiagnostic
	if err := json.Unmarshal(output.Bytes(), &reports); err != nil {
		t.Fatalf("decode JSON output: %v\n%s", err, output.String())
	}
	statuses := make(map[string]string)
	for _, report := range reports {
		statuses[report.Step] = report.Status
	}
	if statuses["account"] != "ok" || statuses["app_id"] != "ok" || statuses["secret"] != "ok" || statuses["token"] != "ok" {
		t.Fatalf("statuses = %#v", statuses)
	}
	for _, sensitive := range []string{"secret-value", "saved-token-value"} {
		if strings.Contains(output.String(), sensitive) {
			t.Fatalf("JSON output leaked sensitive value %q: %s", sensitive, output.String())
		}
	}
	if env.Fetches.Load() != 0 || env.Saves.Load() != 0 {
		t.Fatalf("fetches/saves = %d/%d; doctor must not refresh or save", env.Fetches.Load(), env.Saves.Load())
	}
}

func TestAuthDoctorReportsInvalidToken(t *testing.T) {
	setupAuthDoctorTest(t, func(writer http.ResponseWriter, request *http.Request) {
		writer.Header().Set("Content-Type", "application/json")
		switch request.URL.Path {
		case "/track/getFileUrl":
			writer.WriteHeader(http.StatusUnauthorized)
			_, _ = writer.Write([]byte(`{"message":"User authentication is required"}`))
		case "/user/login":
			writer.WriteHeader(http.StatusUnauthorized)
			_, _ = writer.Write([]byte(`{"message":"Invalid user auth token"}`))
		}
	}, &config.Account{
		AppID:          "app-id",
		AppSecret:      "secret-value",
		UserToken:      "expired-token-value",
		TokenAppID:     "app-id",
		TokenAppSecret: "secret-value",
	})

	var output bytes.Buffer
	err := runAuthDoctor(&output, false)
	if !errors.Is(err, api.ErrTokenInvalid) {
		t.Fatalf("error = %v; want invalid token", err)
	}
	if !strings.Contains(output.String(), "[TOKEN_INVALID] token") {
		t.Fatalf("output = %q", output.String())
	}
	if strings.Contains(output.String(), "expired-token-value") || strings.Contains(output.String(), "secret-value") {
		t.Fatalf("output leaked credentials: %q", output.String())
	}
}

func TestAuthDoctorJSONStaysValidWhenDiagnosisFails(t *testing.T) {
	setupAuthDoctorTest(t, func(writer http.ResponseWriter, request *http.Request) {
		writer.Header().Set("Content-Type", "application/json")
		switch request.URL.Path {
		case "/track/getFileUrl":
			writer.WriteHeader(http.StatusUnauthorized)
			_, _ = writer.Write([]byte(`{"message":"User authentication is required"}`))
		case "/user/login":
			writer.WriteHeader(http.StatusUnauthorized)
			_, _ = writer.Write([]byte(`{"message":"Invalid user auth token"}`))
		}
	}, &config.Account{
		AppID:          "app-id",
		AppSecret:      "secret-value",
		UserToken:      "expired-token-value",
		TokenAppID:     "app-id",
		TokenAppSecret: "secret-value",
	})

	var output bytes.Buffer
	err := runAuthDoctor(&output, true)
	if !errors.Is(err, api.ErrTokenInvalid) {
		t.Fatalf("error = %v; want invalid token", err)
	}
	var reports []authDiagnostic
	if err := json.Unmarshal(output.Bytes(), &reports); err != nil {
		t.Fatalf("JSON output was not valid: %v\n%s", err, output.String())
	}
}

func TestAuthDoctorReportsInvalidSecretWithoutLeakingIt(t *testing.T) {
	env := setupAuthDoctorTest(t, func(writer http.ResponseWriter, request *http.Request) {
		writer.Header().Set("Content-Type", "application/json")
		writer.WriteHeader(http.StatusBadRequest)
		_, _ = writer.Write([]byte(`{"message":"Invalid Request Signature"}`))
	}, &config.Account{AppID: "app-id", AppSecret: "bad-secret-value"})
	env.FetchFunc = func(func(string)) (string, []api.SecretCandidate, error) {
		return "bundle-app", []api.SecretCandidate{{Timezone: "berlin", Value: "fresh-secret-value"}}, nil
	}

	var output bytes.Buffer
	err := runAuthDoctor(&output, false)
	if !errors.Is(err, api.ErrInvalidSecret) {
		t.Fatalf("error = %v; want invalid secret", err)
	}
	if env.Fetches.Load() != 1 {
		t.Fatalf("fetches = %d; want one refresh attempt", env.Fetches.Load())
	}
	if !strings.Contains(output.String(), "[INVALID_SECRET] authentication") {
		t.Fatalf("output = %q", output.String())
	}
	if strings.Contains(output.String(), "bad-secret-value") || strings.Contains(output.String(), "fresh-secret-value") {
		t.Fatalf("output leaked app secrets: %q", output.String())
	}
}

func TestAuthDoctorReportsObservedBundleWhenFetchFails(t *testing.T) {
	cached := strings.Repeat("ab", 32)
	observed := strings.Repeat("cd", 32)
	account := &config.Account{LastBundleSHA256: cached}
	env := setupAuthDoctorTest(t, nil, account)
	fetchErr := errors.New("unknown player version")
	env.FetchFunc = func(observeBundle func(string)) (string, []api.SecretCandidate, error) {
		observeBundle(observed)
		return "", nil, fetchErr
	}

	var output bytes.Buffer
	if err := runAuthDoctor(&output, false); !errors.Is(err, fetchErr) {
		t.Fatalf("got %v, want fetch error", err)
	}
	if !strings.Contains(output.String(), "[OBSERVED] bundle: SHA-256 "+observed+" (changed since last save)") ||
		strings.Contains(output.String(), cached) {
		t.Fatalf("unexpected bundle report: %s", output.String())
	}
	if account.LastBundleSHA256 != cached || env.Saves.Load() != 0 || env.Fetches.Load() != 1 {
		t.Fatalf("cached digest = %q, saves = %d, fetches = %d", account.LastBundleSHA256, env.Saves.Load(), env.Fetches.Load())
	}
}

func TestAuthDoctorReportsCachedBundleAndTokenRateLimit(t *testing.T) {
	digest := strings.Repeat("AB", 32)
	var tokenRequests atomic.Int32
	env := setupAuthDoctorTest(t, func(writer http.ResponseWriter, request *http.Request) {
		switch request.URL.Path {
		case "/track/getFileUrl":
			writer.WriteHeader(http.StatusUnauthorized)
		case "/user/login":
			tokenRequests.Add(1)
			writer.Header().Set("Retry-After", "45")
			writer.WriteHeader(http.StatusTooManyRequests)
		default:
			t.Errorf("unexpected path %q", request.URL.Path)
		}
	}, &config.Account{AppID: "app-id", AppSecret: "secret-value", UserToken: "token-value", LastBundleSHA256: digest})

	var output bytes.Buffer
	if err := runAuthDoctor(&output, true); !errors.Is(err, api.ErrRateLimited) {
		t.Fatalf("got %v, want rate limit", err)
	}
	var reports []authDiagnostic
	if err := json.Unmarshal(output.Bytes(), &reports); err != nil {
		t.Fatal(err)
	}
	var cached, limited bool
	for _, report := range reports {
		switch report.Step {
		case "bundle":
			cached = report.Status == "cached" && report.Detail == "SHA-256 "+strings.ToLower(digest)
		case "token":
			limited = report.Status == "rate_limited" && strings.Contains(report.Detail, "retry after 45s")
		}
	}
	if !cached || !limited || tokenRequests.Load() != 1 || env.Saves.Load() != 0 || env.Fetches.Load() != 0 {
		t.Fatalf("reports = %+v, token requests = %d, saves = %d, fetches = %d", reports, tokenRequests.Load(), env.Saves.Load(), env.Fetches.Load())
	}
}

func TestAuthDoctorOmitsMalformedCachedFingerprint(t *testing.T) {
	malformed := strings.Repeat("z", 64)
	setupAuthDoctorTest(t, func(writer http.ResponseWriter, request *http.Request) {
		writer.WriteHeader(http.StatusUnauthorized)
	}, &config.Account{AppID: "app-id", AppSecret: "secret-value", LastBundleSHA256: malformed})

	var output bytes.Buffer
	if err := runAuthDoctor(&output, true); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(output.String(), `"step": "bundle"`) || strings.Contains(output.String(), malformed) {
		t.Fatalf("unexpected bundle data: %s", output.String())
	}
}

func TestAuthDoctorCLIOutput(t *testing.T) {
	originalVersion := version.Version
	version.Version = "dev"
	t.Cleanup(func() { version.Version = originalVersion })
	digest := strings.Repeat("ab", 32)
	for _, test := range []struct {
		name       string
		outputFlag string
		limited    bool
	}{
		{"successful JSON", "--json", false},
		{"rate-limited JSON", "--json", true},
		{"text", "--json=false", false},
	} {
		t.Run(test.name, func(t *testing.T) {
			env := setupAuthDoctorTest(t, func(writer http.ResponseWriter, request *http.Request) {
				switch request.URL.Path {
				case "/track/getFileUrl":
					writer.WriteHeader(http.StatusUnauthorized)
				case "/user/login":
					if test.limited {
						writer.Header().Set("Retry-After", "45")
						writer.WriteHeader(http.StatusTooManyRequests)
						return
					}
					_, _ = io.WriteString(writer, `{"user_auth_token":"test-token"}`)
				default:
					t.Errorf("unexpected request to %s", request.URL.Path)
				}
			}, &config.Account{AppID: "test-app", AppSecret: "test-secret", UserToken: "test-token", LastBundleSHA256: digest})

			var output bytes.Buffer
			root := newRootCommand()
			root.SetOut(&output)
			root.SetArgs([]string{"auth", "doctor", test.outputFlag})
			err := executeCLI(root)
			var wantErr error
			if test.limited {
				wantErr = api.ErrRateLimited
			}
			if !errors.Is(err, wantErr) {
				t.Fatalf("executeCLI() error = %v", err)
			}
			if env.Saves.Load() != 0 || env.Fetches.Load() != 0 {
				t.Fatalf("saves = %d, fetches = %d", env.Saves.Load(), env.Fetches.Load())
			}
			if test.outputFlag == "--json=false" {
				if !strings.Contains(output.String(), "[CACHED] bundle") || !strings.Contains(output.String(), "Qobuz DL Go v") {
					t.Fatalf("unexpected text output: %s", &output)
				}
				return
			}
			var reports []authDiagnostic
			if err := json.Unmarshal(output.Bytes(), &reports); err != nil {
				t.Fatalf("CLI stdout is not a JSON document: %v\n%s", err, &output)
			}
			wantStatus := "ok"
			if test.limited {
				wantStatus = "rate_limited"
			}
			if len(reports) == 0 || reports[len(reports)-1].Step != "token" || reports[len(reports)-1].Status != wantStatus {
				t.Fatalf("missing %s token result in %s", wantStatus, &output)
			}
		})
	}
}
