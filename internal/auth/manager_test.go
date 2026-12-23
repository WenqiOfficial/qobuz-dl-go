package auth

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/WenqiOfficial/qobuz-dl-go/internal/api"
	"github.com/WenqiOfficial/qobuz-dl-go/internal/config"
)

type testEnv struct {
	Manager       *Manager
	Server        *httptest.Server
	Saves         atomic.Int32
	Fetches       atomic.Int32
	FetchProxy    string
	FetchUseProxy bool
	FetchFunc     func(string, bool, func(string)) (string, []api.SecretCandidate, error)
	LoadError     error
}

func newTestEnv(t *testing.T, handler http.HandlerFunc, account *config.Account, options Options) *testEnv {
	t.Helper()
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)

	env := &testEnv{Server: server}
	if options.Input == nil {
		options.Input = strings.NewReader("")
	}
	if options.Output == nil {
		options.Output = io.Discard
	}
	deps := Dependencies{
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
		FetchSecretCandidates: func(_ context.Context, proxyURL string, useProxySite bool, observeBundle func(string)) (string, []api.SecretCandidate, error) {
			env.Fetches.Add(1)
			env.FetchProxy = proxyURL
			env.FetchUseProxy = useProxySite
			if env.FetchFunc != nil {
				return env.FetchFunc(proxyURL, useProxySite, observeBundle)
			}
			return "bundle-app", []api.SecretCandidate{{Timezone: "berlin", Value: "fresh-secret"}}, nil
		},
		NewClient: func(appID, appSecret string) (*api.Client, error) {
			client := api.NewClient(appID, appSecret)
			client.SetUseProxy(false)
			client.HTTP.SetBaseURL(server.URL)
			client.SetDirectBaseURL(server.URL)
			return client, nil
		},
		Sleep: func(time.Duration) {},
	}
	env.Manager = NewManagerWithDependencies(options, deps)
	return env
}

func TestBrowserLogin(t *testing.T) {
	t.Setenv("QOBUZ_OAUTH_REDIRECT_URL", "")
	t.Setenv("QOBUZ_OAUTH_PRIVATE_KEY", "test-key")
	account := &config.Account{
		UserID: 2, UserToken: "old", Password: "old-password",
		AppID: "test-app", AppSecret: "test-secret", TokenAppID: "test-app", TokenAppSecret: "test-secret",
	}
	env := newTestEnv(t, func(writer http.ResponseWriter, request *http.Request) {
		writer.Header().Set("Content-Type", "application/json")
		if request.URL.Path != "/user/login" && request.Header.Get("X-User-Auth-Token") != "" {
			t.Error("browser sign-in sent the previous session")
		}
		switch request.URL.Path {
		case "/track/getFileUrl":
			writer.WriteHeader(http.StatusUnauthorized)
		case "/oauth/callback":
			if request.URL.RawQuery != "" || request.PostFormValue("code") != "sample+code" ||
				request.PostFormValue("private_key") != "test-key" || request.PostFormValue("code_verifier") == "" {
				t.Error("invalid exchange form")
			}
			io.WriteString(writer, `{"token":"new"}`)
		case "/user/login":
			if request.Header.Get("X-User-Auth-Token") != "new" {
				t.Error("expected only the newly issued token")
			}
			io.WriteString(writer, `{"user_auth_token":"validated","user":{"id":3}}`)
		default:
			http.NotFound(writer, request)
		}
	}, account, Options{AppID: "test-app", AppSecret: "test-secret", Save: true})
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	env.Manager.deps.OpenBrowser = func(raw string) error {
		page, err := url.Parse(raw)
		if err != nil || page.Host != "www.qobuz.com" || page.Query().Get("ext_app_id") != "test-app" ||
			page.Query().Get("code_challenge") == "" || strings.Contains(raw, "test-key") {
			return errors.New("invalid browser request")
		}
		callback := page.Query().Get("redirect_url")
		for _, state := range []string{"mismatch", page.Query().Get("state")} {
			response, err := http.Get(callback + "?code_autorisation=sample%2Bcode&state=" + state)
			if err != nil {
				return err
			}
			response.Body.Close()
			if state == "mismatch" && response.StatusCode != http.StatusBadRequest {
				t.Error("accepted wrong state")
			}
		}
		return nil
	}
	client, user, err := env.Manager.PrepareOAuth(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if user.UserID != 3 || user.Password != "" || user.TokenAppID != "test-app" || client.UserToken != "validated" ||
		env.Saves.Load() != 1 || env.Fetches.Load() != 0 {
		t.Fatal("browser sign-in did not isolate the new account")
	}
}

func TestPrepareDiagnosticsTreatsUnauthorizedAsValidSecret(t *testing.T) {
	var requests atomic.Int32
	env := newTestEnv(t, func(writer http.ResponseWriter, request *http.Request) {
		requests.Add(1)
		writer.WriteHeader(http.StatusUnauthorized)
		_, _ = writer.Write([]byte(`{"message":"User authentication is required"}`))
	}, &config.Account{AppID: "saved-app", AppSecret: "saved-secret"}, Options{
		DisableProxySite: true,
		Quiet:            true,
	})

	client, _, err := env.Manager.PrepareDiagnostics()
	if err != nil {
		t.Fatalf("PrepareDiagnostics() error = %v", err)
	}
	if client.AppID != "saved-app" || client.AppSecret != "saved-secret" || requests.Load() != 1 {
		t.Fatalf("client credentials = %q/%q, requests = %d", client.AppID, client.AppSecret, requests.Load())
	}
	if env.Manager.State() != StateSecretValid {
		t.Fatalf("state = %q; want %q", env.Manager.State(), StateSecretValid)
	}
}

func TestPrepareRefreshesOnlyRejectedSignature(t *testing.T) {
	env := newTestEnv(t, func(writer http.ResponseWriter, request *http.Request) {
		if request.Header.Get("X-App-Id") == "old-app" {
			writer.WriteHeader(http.StatusBadRequest)
			_, _ = writer.Write([]byte(`{"message":"Invalid Request Signature"}`))
			return
		}
		writer.WriteHeader(http.StatusUnauthorized)
		_, _ = writer.Write([]byte(`{"message":"User authentication is required"}`))
	}, &config.Account{AppID: "old-app", AppSecret: "old-secret", UserToken: "old-token", TokenAppID: "old-app"}, Options{
		DisableProxySite: true,
		Quiet:            true,
	})

	client, account, err := env.Manager.PrepareDiagnostics()
	if err != nil {
		t.Fatalf("PrepareDiagnostics() error = %v", err)
	}
	if client.AppID != "bundle-app" || client.AppSecret != "fresh-secret" {
		t.Fatalf("credentials = %q/%q", client.AppID, client.AppSecret)
	}
	if account.UserToken != "" || account.TokenAppID != "" || account.TokenAppSecret != "" {
		t.Fatal("rotating the App ID must invalidate the old token")
	}
	if env.Fetches.Load() != 1 {
		t.Fatalf("fetches = %d; want 1", env.Fetches.Load())
	}
}

func TestPrepareDoesNotRefreshAfterNetworkFailure(t *testing.T) {
	env := newTestEnv(t, nil, &config.Account{AppID: "saved-app", AppSecret: "saved-secret"}, Options{
		DisableProxySite: true,
		Quiet:            true,
	})
	env.Server.Close()

	_, _, err := env.Manager.PrepareDiagnostics()
	if err == nil || !strings.Contains(err.Error(), "could not validate app secret after retry") {
		t.Fatalf("error = %v", err)
	}
	if env.Fetches.Load() != 0 {
		t.Fatal("a transport failure must not refresh app credentials")
	}
}

func TestPrepareRateLimitedCredentialCheck(t *testing.T) {
	tests := []struct {
		name         string
		retryAfter   string
		incomplete   bool
		limitedAgain bool
		wantSleeps   []time.Duration
		wantError    bool
	}{
		{name: "no header", wantSleeps: []time.Duration{secretValidationRetryDelay}},
		{name: "malformed", retryAfter: "later", wantSleeps: []time.Duration{secretValidationRetryDelay}},
		{name: "zero", retryAfter: "0", wantSleeps: []time.Duration{0}},
		{name: "at limit", retryAfter: "5", wantSleeps: []time.Duration{5 * time.Second}},
		{name: "above limit", retryAfter: "6", wantError: true},
		{name: "above limit with incomplete body", retryAfter: "6", incomplete: true, wantError: true},
		{name: "limited twice", retryAfter: "2", limitedAgain: true, wantSleeps: []time.Duration{2 * time.Second}, wantError: true},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			var requests atomic.Int32
			env := newTestEnv(t, func(writer http.ResponseWriter, request *http.Request) {
				if request.URL.Path != "/track/getFileUrl" {
					t.Errorf("unexpected request to %s", request.URL.Path)
				}
				if requests.Add(1) == 1 {
					if test.incomplete {
						writer.Header().Set("Content-Length", "100")
					}
					if test.retryAfter != "" {
						writer.Header().Set("Retry-After", test.retryAfter)
					}
					writer.WriteHeader(http.StatusTooManyRequests)
				} else if test.limitedAgain {
					writer.Header().Set("Retry-After", "24")
					writer.WriteHeader(http.StatusTooManyRequests)
				} else {
					writer.WriteHeader(http.StatusUnauthorized)
				}
			}, &config.Account{AppID: "app-id", AppSecret: "secret"}, Options{Server: true, Save: true})
			var sleeps []time.Duration
			env.Manager.deps.Sleep = func(delay time.Duration) { sleeps = append(sleeps, delay) }

			_, _, err := env.Manager.Prepare()
			if test.wantError {
				var statusErr *api.StatusError
				if !errors.Is(err, api.ErrRateLimited) || !errors.As(err, &statusErr) || statusErr.RetryAfter == nil {
					t.Fatalf("error = %v, want rate limit with Retry-After", err)
				}
				if test.limitedAgain && *statusErr.RetryAfter != 24*time.Second {
					t.Errorf("final delay = %s, want 24s", *statusErr.RetryAfter)
				}
				if env.Saves.Load() != 0 {
					t.Error("rate-limited setup saved the account")
				}
			} else if err != nil {
				t.Fatalf("Prepare() error = %v", err)
			}
			if !slices.Equal(sleeps, test.wantSleeps) || int(requests.Load()) != 1+len(test.wantSleeps) || env.Fetches.Load() != 0 {
				t.Errorf("sleeps = %v, requests = %d, refreshes = %d", sleeps, requests.Load(), env.Fetches.Load())
			}
		})
	}
}

func TestPrepareReportsRejectedAppIDWithoutRefreshing(t *testing.T) {
	env := newTestEnv(t, func(writer http.ResponseWriter, request *http.Request) {
		writer.WriteHeader(http.StatusUnauthorized)
		_, _ = writer.Write([]byte(`{"message":"Invalid app_id"}`))
	}, &config.Account{AppID: "rejected-app", AppSecret: "secret"}, Options{
		DisableProxySite: true,
		Quiet:            true,
	})

	_, _, err := env.Manager.PrepareDiagnostics()
	if err == nil || !errors.Is(err, api.ErrAppIDRejected) {
		t.Fatalf("error = %v; want App ID rejection", err)
	}
	if env.Fetches.Load() != 0 {
		t.Fatal("App ID rejection must not rotate credentials")
	}
}

func TestPrepareDoesNotReplaceExplicitInvalidSecret(t *testing.T) {
	env := newTestEnv(t, func(writer http.ResponseWriter, request *http.Request) {
		writer.WriteHeader(http.StatusBadRequest)
		_, _ = writer.Write([]byte(`{"message":"Invalid Request Signature"}`))
	}, &config.Account{}, Options{
		AppID:            "custom-app",
		AppSecret:        "bad-secret",
		DisableProxySite: true,
		Quiet:            true,
	})

	_, _, err := env.Manager.PrepareDiagnostics()
	if err == nil || !strings.Contains(err.Error(), "explicit credentials are not replaced") {
		t.Fatalf("error = %v", err)
	}
	if env.Fetches.Load() != 0 {
		t.Fatal("explicit invalid credentials must not trigger a bundle fetch")
	}
}

func TestPrepareExplicitEmailForcesPasswordLogin(t *testing.T) {
	var tokenValidations, passwordLogins atomic.Int32
	env := newTestEnv(t, func(writer http.ResponseWriter, request *http.Request) {
		if request.Header.Get("X-App-Id") != "new-app" {
			t.Error("request did not use the selected app")
		}
		writer.Header().Set("Content-Type", "application/json")
		switch request.URL.Path {
		case "/track/getFileUrl":
			writer.WriteHeader(http.StatusUnauthorized)
			_, _ = writer.Write([]byte(`{"message":"User authentication is required"}`))
		case "/user/login":
			if request.URL.Query().Get("app_id") != "new-app" {
				t.Error("login did not use the selected app")
			}
			if request.Header.Get("X-User-Auth-Token") != "" || request.URL.Query().Has("user_auth_token") {
				tokenValidations.Add(1)
				writer.WriteHeader(http.StatusUnauthorized)
				_, _ = writer.Write([]byte(`{"message":"Invalid user auth token"}`))
				return
			}
			passwordLogins.Add(1)
			_, _ = writer.Write([]byte(`{"user_auth_token":"fresh-token","user":{"id":42}}`))
		default:
			http.NotFound(writer, request)
		}
	}, &config.Account{
		Email:          "old@example.com",
		Password:       "old-password",
		UserToken:      "saved-token",
		TokenAppID:     "app-id",
		TokenAppSecret: "secret",
		AppID:          "app-id",
		AppSecret:      "secret",
	}, Options{
		Email:            "new@example.com",
		Password:         "new-password",
		AppID:            "new-app",
		AppSecret:        "new-secret",
		DisableProxySite: true,
		Quiet:            true,
		Save:             true,
	})

	client, account, err := env.Manager.Prepare()
	if err != nil {
		t.Fatalf("Prepare() error = %v", err)
	}
	if tokenValidations.Load() != 0 || passwordLogins.Load() != 1 {
		t.Fatalf("token/password requests = %d/%d; want 0/1", tokenValidations.Load(), passwordLogins.Load())
	}
	if client.UserToken != "fresh-token" || account.Email != "new@example.com" || account.Password != "new-password" {
		t.Fatalf("client token = %q, account = %+v", client.UserToken, account)
	}
	if account.AppID != "new-app" || account.TokenAppID != "new-app" ||
		account.AppSecret != "new-secret" || account.TokenAppSecret != "new-secret" {
		t.Fatal("session was not bound to the chosen app")
	}
	if env.Manager.State() != StateAuthenticated || env.Saves.Load() != 1 {
		t.Fatalf("state/saves = %q/%d", env.Manager.State(), env.Saves.Load())
	}
}

func TestPendingAppLoginChecksBeforeAdoptingSession(t *testing.T) {
	for _, tc := range []struct {
		name   string
		reject bool
		token  string
	}{
		{name: "email"},
		{name: "token", token: "provided"},
		{name: "rejected secret", reject: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			account := &config.Account{Email: "old@example.com", UserToken: "old", TokenAppID: "working", AppID: "working",
				PendingAppID: "candidate", PendingAppSecret: "candidate-secret"}
			options := Options{AppID: "candidate", AppSecret: "candidate-secret", Save: true, Token: tc.token}
			if options.Token == "" {
				options.Email, options.Password = "new@example.com", "password"
			}
			var checks atomic.Int32
			env := newTestEnv(t, func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				if r.Header.Get("X-App-Id") != "candidate" {
					t.Error("selected app missing")
				}
				switch r.URL.Path {
				case "/user/login":
					if r.Header.Get("X-User-Auth-Token") != tc.token {
						t.Error("login inherited an unrelated session")
					}
					_, _ = w.Write([]byte(`{"user_auth_token":"fresh","user":{"id":42}}`))
				case "/track/getFileUrl":
					checks.Add(1)
					if r.Header.Get("X-User-Auth-Token") != "fresh" {
						t.Error("app check did not use the new session")
					}
					if tc.reject {
						w.WriteHeader(http.StatusBadRequest)
						_, _ = w.Write([]byte(`{"message":"Invalid Request Signature"}`))
						return
					}
					if tc.token == "" {
						_, _ = w.Write([]byte(`{"track_id":5966783,"duration":30,"restrictions":[]}`))
						return
					}
					_, _ = w.Write([]byte(`{"url":"https://example.com/audio"}`))
				default:
					http.NotFound(w, r)
				}
			}, account, options)
			_, _, err := env.Manager.Prepare()
			if checks.Load() != 1 || env.Fetches.Load() != 0 {
				t.Fatal("expected exactly one check of the submitted app")
			}
			if tc.reject {
				if !errors.Is(err, api.ErrInvalidSecret) || env.Manager.SavePrepared() == nil || env.Saves.Load() != 0 ||
					account.UserToken != "old" || account.TokenAppID != "working" || account.PendingAppID != "candidate" {
					t.Fatal("failed app check changed the saved session")
				}
				return
			}
			if err != nil || env.Saves.Load() != 1 || account.UserToken != "fresh" || account.TokenAppID != "candidate" ||
				account.PendingAppID != "" || account.PendingAppSecret != "" {
				t.Fatalf("verified session not adopted: %v", err)
			}
		})
	}
}

func TestPendingAppRejectsAnonymousServerAfterTokenRejection(t *testing.T) {
	saved := config.Account{
		AppID: "working", AppSecret: "secret", UserToken: "expired",
		TokenAppID: "working", TokenAppSecret: "secret",
		PendingAppID: "candidate", PendingAppSecret: "candidate-secret",
	}
	account := saved
	var logins atomic.Int32
	env := newTestEnv(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/user/login" || r.Header.Get("X-User-Auth-Token") != saved.UserToken {
			t.Error("expected only validation of the supplied token")
		} else {
			logins.Add(1)
		}
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = io.WriteString(w, `{"message":"Invalid user auth token"}`)
	}, &account, Options{
		AppID: saved.PendingAppID, AppSecret: saved.PendingAppSecret, Token: saved.UserToken,
		Server: true, Save: true,
	})

	_, _, err := env.Manager.Prepare()
	if !errors.Is(err, ErrLoginRequired) || logins.Load() != 1 {
		t.Fatalf("expected a required login after token rejection, got %v, requests = %d", err, logins.Load())
	}
	if env.Manager.SavePrepared() == nil || env.Saves.Load() != 0 || !reflect.DeepEqual(account, saved) {
		t.Fatal("unauthenticated server changed the saved session or draft")
	}
}

func TestPrepareExpiredTokenUsesSavedPasswordWithoutRefreshingSecret(t *testing.T) {
	var trackRequests, tokenValidations, passwordLogins atomic.Int32
	env := newTestEnv(t, func(writer http.ResponseWriter, request *http.Request) {
		writer.Header().Set("Content-Type", "application/json")
		switch request.URL.Path {
		case "/track/getFileUrl":
			trackRequests.Add(1)
			if request.Header.Get("X-User-Auth-Token") != "expired-token" {
				t.Error("restoring the same bound app should check it with its saved session")
			}
			writer.WriteHeader(http.StatusUnauthorized)
			_, _ = writer.Write([]byte(`{"message":"User authentication is required"}`))
		case "/user/login":
			if request.Header.Get("X-User-Auth-Token") == "expired-token" {
				tokenValidations.Add(1)
				writer.WriteHeader(http.StatusUnauthorized)
				_, _ = writer.Write([]byte(`{"message":"Invalid user auth token"}`))
				return
			}
			passwordLogins.Add(1)
			_, _ = writer.Write([]byte(`{"user_auth_token":"renewed-token","user":{"id":42,"email":"user@example.com"}}`))
		default:
			http.NotFound(writer, request)
		}
	}, &config.Account{
		Email:          "user@example.com",
		Password:       "saved-password",
		UserToken:      "expired-token",
		TokenAppID:     "app-id",
		TokenAppSecret: "secret",
		AppID:          "app-id",
		AppSecret:      "secret",
	}, Options{
		DisableProxySite: true,
		AllowPrompt:      true,
		Quiet:            true,
		Save:             true,
	})
	env.FetchFunc = func(string, bool, func(string)) (string, []api.SecretCandidate, error) {
		return "", nil, errors.New("must not refresh secret for an expired token")
	}

	client, account, err := env.Manager.Prepare()
	if err != nil {
		t.Fatalf("Prepare() error = %v", err)
	}
	if env.Fetches.Load() != 0 || trackRequests.Load() != 1 || tokenValidations.Load() != 1 || passwordLogins.Load() != 1 {
		t.Fatalf("fetch/track/token/password = %d/%d/%d/%d", env.Fetches.Load(), trackRequests.Load(), tokenValidations.Load(), passwordLogins.Load())
	}
	if client.UserToken != "renewed-token" || account.UserToken != "renewed-token" || account.TokenAppID != "app-id" {
		t.Fatalf("client token = %q, account = %+v", client.UserToken, account)
	}
	if env.Manager.State() != StateAuthenticated {
		t.Fatalf("state = %q; want authenticated", env.Manager.State())
	}
}

func TestPrepareServerWithoutUserCredentialsStartsWithoutLogin(t *testing.T) {
	var logins atomic.Int32
	env := newTestEnv(t, func(writer http.ResponseWriter, request *http.Request) {
		writer.Header().Set("Content-Type", "application/json")
		switch request.URL.Path {
		case "/track/getFileUrl":
			writer.WriteHeader(http.StatusUnauthorized)
			_, _ = writer.Write([]byte(`{"message":"User authentication is required"}`))
		case "/user/login":
			logins.Add(1)
			_, _ = writer.Write([]byte(`{"user_auth_token":"unexpected"}`))
		default:
			http.NotFound(writer, request)
		}
	}, &config.Account{}, Options{
		Server:           true,
		AllowPrompt:      false,
		DisableProxySite: true,
		Quiet:            true,
		Save:             true,
	})

	client, account, err := env.Manager.Prepare()
	if err != nil {
		t.Fatalf("Prepare() error = %v", err)
	}
	if logins.Load() != 0 || client.UserToken != "" {
		t.Fatalf("logins = %d, token = %q; server should start unauthenticated", logins.Load(), client.UserToken)
	}
	if account.AppID != "bundle-app" || account.AppSecret != "fresh-secret" || account.UserToken != "" {
		t.Fatalf("saved account = %+v", account)
	}
	if env.Manager.State() != StateUnauthenticated || env.Saves.Load() != 1 {
		t.Fatalf("state/saves = %q/%d", env.Manager.State(), env.Saves.Load())
	}
}

func TestPrepareExplicitEmailDoesNotReuseOtherSavedPassword(t *testing.T) {
	var logins atomic.Int32
	env := newTestEnv(t, func(writer http.ResponseWriter, request *http.Request) {
		writer.Header().Set("Content-Type", "application/json")
		switch request.URL.Path {
		case "/track/getFileUrl":
			writer.WriteHeader(http.StatusUnauthorized)
			_, _ = writer.Write([]byte(`{"message":"User authentication is required"}`))
		case "/user/login":
			logins.Add(1)
			_, _ = writer.Write([]byte(`{"user_auth_token":"unexpected"}`))
		}
	}, &config.Account{
		Email:     "old@example.com",
		Password:  "old-password",
		AppID:     "app-id",
		AppSecret: "secret",
	}, Options{
		Email:            "new@example.com",
		AllowPrompt:      false,
		DisableProxySite: true,
		Quiet:            true,
	})

	_, _, err := env.Manager.Prepare()
	if err == nil || !strings.Contains(err.Error(), "authentication required") {
		t.Fatalf("error = %v; want authentication required", err)
	}
	if logins.Load() != 0 {
		t.Fatalf("logins = %d; must not reuse another account's saved password", logins.Load())
	}
}

func TestValidateUserTokenUsesIssuingAppIDAffinity(t *testing.T) {
	var appIDs []string
	env := newTestEnv(t, func(writer http.ResponseWriter, request *http.Request) {
		writer.Header().Set("Content-Type", "application/json")
		switch request.URL.Path {
		case "/track/getFileUrl":
			writer.WriteHeader(http.StatusUnauthorized)
			_, _ = writer.Write([]byte(`{"message":"User authentication is required"}`))
		case "/user/login":
			appID := request.Header.Get("X-App-Id")
			appIDs = append(appIDs, appID)
			if appID == "current-app" {
				writer.WriteHeader(http.StatusUnauthorized)
				_, _ = writer.Write([]byte(`{"message":"Invalid app_id"}`))
				return
			}
			_, _ = writer.Write([]byte(`{"user_auth_token":"token","user":{"id":42}}`))
		}
	}, &config.Account{
		AppID:          "current-app",
		AppSecret:      "current-secret",
		TokenAppID:     "issuing-app",
		TokenAppSecret: "issuing-secret",
	}, Options{
		DisableProxySite: true,
		Quiet:            true,
	})

	client, _, err := env.Manager.PrepareDiagnostics()
	if err != nil {
		t.Fatalf("PrepareDiagnostics() error = %v", err)
	}
	response, err := env.Manager.ValidateUserToken("token")
	if err != nil || response.UserAuthToken != "token" {
		t.Fatalf("response = %#v, error = %v", response, err)
	}
	if client.AppID != "issuing-app" || env.Manager.Client().AppID != "issuing-app" {
		t.Fatalf("client App ID = %q", client.AppID)
	}
	if strings.Join(appIDs, ",") != "current-app,issuing-app" {
		t.Fatalf("App ID attempts = %v", appIDs)
	}
	if env.Manager.State() != StateTokenValid {
		t.Fatalf("state = %q; want token valid", env.Manager.State())
	}
}

func TestPreparePreservesTokenWhenIssuingAppIDIsRateLimited(t *testing.T) {
	account := &config.Account{
		AppID: "current-app", AppSecret: "current-secret", UserToken: "test-token",
		TokenAppID: "issuing-app", TokenAppSecret: "issuing-secret",
		Email: "listener@example.test", Password: "test-password",
	}
	var logins atomic.Int32
	env := newTestEnv(t, func(writer http.ResponseWriter, request *http.Request) {
		if request.URL.Path == "/track/getFileUrl" {
			writer.WriteHeader(http.StatusUnauthorized)
			return
		}
		logins.Add(1)
		if request.URL.Path != "/user/login" || request.Header.Get("X-User-Auth-Token") != "test-token" {
			t.Errorf("unexpected authentication request to %s", request.URL.Path)
		}
		if request.Header.Get("X-App-Id") == "current-app" {
			writer.WriteHeader(http.StatusUnauthorized)
			_, _ = io.WriteString(writer, `{"message":"Invalid app_id"}`)
			return
		}
		writer.Header().Set("Retry-After", "30")
		writer.WriteHeader(http.StatusTooManyRequests)
	}, account, Options{Save: true})

	_, _, err := env.Manager.Prepare()
	if !errors.Is(err, api.ErrRateLimited) || !strings.Contains(err.Error(), "retry after 30s") {
		t.Fatalf("error = %v", err)
	}
	if logins.Load() != 2 || env.Saves.Load() != 0 || account.UserToken != "test-token" || account.TokenAppID != "issuing-app" {
		t.Fatalf("logins = %d, saves = %d, issuing App ID = %q", logins.Load(), env.Saves.Load(), account.TokenAppID)
	}
}

func TestPrepareHonorsSaveFlag(t *testing.T) {
	handler := func(writer http.ResponseWriter, request *http.Request) {
		writer.WriteHeader(http.StatusUnauthorized)
		_, _ = writer.Write([]byte(`{"message":"User authentication is required"}`))
	}
	account := &config.Account{AppID: "app-id", AppSecret: "secret"}
	noSave := newTestEnv(t, handler, account, Options{
		Server:           true,
		DisableProxySite: true,
		Quiet:            true,
		Save:             false,
	})
	if _, _, err := noSave.Manager.Prepare(); err != nil {
		t.Fatalf("Prepare(no save) error = %v", err)
	}
	if noSave.Saves.Load() != 0 {
		t.Fatalf("saves = %d; want 0", noSave.Saves.Load())
	}

	save := newTestEnv(t, handler, account, Options{
		Server:           true,
		DisableProxySite: true,
		Quiet:            true,
		Save:             true,
	})
	if _, _, err := save.Manager.Prepare(); err != nil {
		t.Fatalf("Prepare(save) error = %v", err)
	}
	if save.Saves.Load() != 1 {
		t.Fatalf("saves = %d; want 1", save.Saves.Load())
	}
}

func TestBundleFingerprintFollowsAccountSave(t *testing.T) {
	cached := strings.Repeat("a", 64)
	observed := strings.Repeat("b", 64)
	tests := []struct {
		name        string
		diagnostics bool
		save        bool
		fetchErr    error
		saveErr     error
	}{
		{name: "normal save", save: true},
		{name: "nosave"},
		{name: "read-only diagnostics", diagnostics: true, save: true},
		{name: "failed preparation", save: true, fetchErr: errors.New("unrecognized player build")},
		{name: "failed save", save: true, saveErr: errors.New("account write failed")},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			account := &config.Account{LastBundleSHA256: cached}
			env := newTestEnv(t, func(writer http.ResponseWriter, request *http.Request) {
				writer.WriteHeader(http.StatusUnauthorized)
			}, account, Options{Server: true, Save: test.save})
			env.FetchFunc = func(_ string, _ bool, observeBundle func(string)) (string, []api.SecretCandidate, error) {
				observeBundle(observed)
				return "app-id", []api.SecretCandidate{{Value: "secret"}}, test.fetchErr
			}
			var attemptedDigest string
			env.Manager.deps.SaveAccount = func(saved *config.Account) error {
				attemptedDigest = saved.LastBundleSHA256
				return test.saveErr
			}

			prepare := env.Manager.Prepare
			if test.diagnostics {
				prepare = env.Manager.PrepareDiagnostics
			}
			_, _, err := prepare()
			wantErr := test.fetchErr
			if test.saveErr != nil {
				wantErr = test.saveErr
			}
			if !errors.Is(err, wantErr) || env.Manager.ObservedBundleSHA256() != observed || env.Fetches.Load() != 1 {
				t.Fatalf("err = %v, observed = %q, fetches = %d", err, env.Manager.ObservedBundleSHA256(), env.Fetches.Load())
			}
			wantAttempt, wantCached := "", cached
			if test.save && !test.diagnostics && test.fetchErr == nil {
				wantAttempt = observed
				if test.saveErr == nil {
					wantCached = observed
				}
			}
			if attemptedDigest != wantAttempt || account.LastBundleSHA256 != wantCached {
				t.Fatalf("attempted/cache = %q/%q, want %q/%q", attemptedDigest, account.LastBundleSHA256, wantAttempt, wantCached)
			}
			if test.fetchErr != nil {
				return
			}
			if _, _, err := env.Manager.PrepareDiagnostics(); err != nil {
				t.Fatal(err)
			}
			if env.Manager.ObservedBundleSHA256() != "" || account.LastBundleSHA256 != wantCached || env.Fetches.Load() != 1 {
				t.Fatal("checking saved credentials should reuse the diagnostic fingerprint without fetching the player")
			}
		})
	}
}

func TestPreparePinnedAppValidatesSavedToken(t *testing.T) {
	account := &config.Account{
		AppID: "old-app", AppSecret: "old-secret", UserToken: "saved-token",
		Email: "test@example.test", Password: "saved-password",
	}
	env := newTestEnv(t, func(writer http.ResponseWriter, request *http.Request) {
		if request.URL.Path == "/track/getFileUrl" {
			writer.WriteHeader(http.StatusUnauthorized)
			return
		}
		if request.Header.Get("X-App-Id") != "new-app" || request.Header.Get("X-User-Auth-Token") != "saved-token" || request.URL.RawQuery != "" {
			t.Error("expected only a token check under the pinned app")
		}
		io.WriteString(writer, `{"user_auth_token":"verified-token"}`)
	}, account, Options{AppID: "new-app", Save: true})
	_, result, err := env.Manager.Prepare()
	if err != nil || result.UserToken != "verified-token" || result.TokenAppID != "new-app" || env.Saves.Load() != 1 {
		t.Fatalf("saved token was not verified and rebound: %v", err)
	}
}

func TestCheckCredentialsBeforeApplyingAppChange(t *testing.T) {
	for _, scenario := range []struct {
		name, token string
		reject      bool
		discover    bool
		sameApp     bool
	}{
		{name: "signed out"},
		{name: "same bound app", token: "saved-token", sameApp: true},
		{name: "current token", token: "saved-token"},
		{name: "rejected token", token: "saved-token", reject: true},
		{name: "rejected token with no pinned secret", token: "saved-token", reject: true, discover: true},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			account := config.Account{AppID: "old-app", AppSecret: "old-secret", UserToken: scenario.token}
			if scenario.sameApp {
				account.AppID, account.AppSecret = "new-app", "new-secret"
				account.TokenAppID, account.TokenAppSecret = account.AppID, account.AppSecret
			}
			if scenario.token != "" {
				account.Email, account.Password = "listener@example.test", "saved-password"
			}
			var logins atomic.Int32
			env := newTestEnv(t, func(writer http.ResponseWriter, request *http.Request) {
				if request.URL.Path == "/track/getFileUrl" {
					if request.Header.Get("X-User-Auth-Token") != "" {
						t.Error("app check used the saved session before token validation")
					}
					writer.WriteHeader(http.StatusUnauthorized)
					return
				}
				logins.Add(1)
				if request.Header.Get("X-User-Auth-Token") != scenario.token || request.URL.RawQuery != "" || request.Header.Get("X-App-Id") != "new-app" {
					t.Error("expected only the existing token under the selected App ID")
				}
				if scenario.reject {
					writer.WriteHeader(http.StatusUnauthorized)
					return
				}
				_, _ = io.WriteString(writer, `{"user_auth_token":"verified-token"}`)
			}, &account, Options{AppID: "new-app", AppSecret: "new-secret", Save: true})
			if scenario.discover {
				env.Manager.options.AppSecret = ""
			}
			err := env.Manager.CheckCredentials(t.Context())
			if env.Saves.Load() != 0 || logins.Load() > 1 {
				t.Fatal("credential check saved or repeated login")
			}
			if scenario.reject {
				if !errors.Is(err, api.ErrTokenInvalid) || env.Manager.SavePrepared() == nil || account.AppID != "old-app" || account.UserToken != scenario.token {
					t.Fatal("rejected change must preserve the original binding")
				}
				return
			}
			if err != nil || account.AppID != "new-app" || env.Manager.SavePrepared() != nil || env.Saves.Load() != 1 {
				t.Fatalf("failed to apply verified credentials: %v", err)
			}
			if scenario.token == "" {
				if logins.Load() != 0 || env.Manager.State() != StateUnauthenticated {
					t.Fatal("app-only check started a user session")
				}
			} else if account.UserToken != "verified-token" || account.TokenAppID != account.AppID || account.TokenAppSecret != account.AppSecret {
				t.Fatal("verified token was not bound to the new app")
			}
		})
	}
}

func TestPreparePersistsExplicitAppCredentials(t *testing.T) {
	env := newTestEnv(t, func(writer http.ResponseWriter, request *http.Request) {
		writer.WriteHeader(http.StatusUnauthorized)
		_, _ = writer.Write([]byte(`{"message":"User authentication is required"}`))
	}, &config.Account{PendingSecrets: []string{"stale"}}, Options{
		AppID:            "custom-app",
		AppSecret:        "custom-secret",
		Server:           true,
		DisableProxySite: true,
		Quiet:            true,
		Save:             true,
	})

	_, account, err := env.Manager.Prepare()
	if err != nil {
		t.Fatalf("Prepare() error = %v", err)
	}
	if account.AppID != "custom-app" || account.AppSecret != "custom-secret" {
		t.Fatalf("saved credentials = %q/%q; want custom pair", account.AppID, account.AppSecret)
	}
	if account.PendingSecrets != nil {
		t.Fatalf("PendingSecrets = %v; want nil", account.PendingSecrets)
	}
	if env.Saves.Load() != 1 {
		t.Fatalf("saves = %d; want 1", env.Saves.Load())
	}
}

func TestPrepareRejectsEmailAndTokenTogether(t *testing.T) {
	env := newTestEnv(t, nil, &config.Account{}, Options{
		Email: "user@example.com",
		Token: "token",
		Quiet: true,
	})

	_, _, err := env.Manager.Prepare()
	if err == nil || !strings.Contains(err.Error(), "mutually exclusive") {
		t.Fatalf("error = %v; want mutual exclusion", err)
	}
}

func TestPrepareReportsAccountLoadFailure(t *testing.T) {
	env := newTestEnv(t, nil, nil, Options{Quiet: true})
	env.LoadError = errors.New("malformed account file")

	_, _, err := env.Manager.Prepare()
	if err == nil || !strings.Contains(err.Error(), "load account") {
		t.Fatalf("error = %v; want account load failure", err)
	}
}

func TestPreparePromptsForMissingCredentials(t *testing.T) {
	var loginEmail, loginPassword string
	output := &strings.Builder{}
	env := newTestEnv(t, func(writer http.ResponseWriter, request *http.Request) {
		writer.Header().Set("Content-Type", "application/json")
		switch request.URL.Path {
		case "/track/getFileUrl":
			writer.WriteHeader(http.StatusUnauthorized)
			_, _ = writer.Write([]byte(`{"message":"User authentication is required"}`))
		case "/user/login":
			loginEmail = request.URL.Query().Get("email")
			loginPassword = request.URL.Query().Get("password")
			_, _ = writer.Write([]byte(`{"user_auth_token":"prompted-token","user":{"id":42,"email":"typed@example.com"}}`))
		}
	}, &config.Account{AppID: "app-id", AppSecret: "secret", Password: "orphaned-password"}, Options{
		AllowPrompt:      true,
		DisableProxySite: true,
		Input:            strings.NewReader("typed@example.com\n prompted-password \r\n"),
		Output:           output,
		Quiet:            false,
	})

	client, account, err := env.Manager.Prepare()
	if err != nil {
		t.Fatalf("Prepare() error = %v", err)
	}
	if loginEmail != "typed@example.com" || loginPassword != " prompted-password " {
		t.Fatalf("login credentials = %q/%q", loginEmail, loginPassword)
	}
	if client.UserToken != "prompted-token" || account.Email != "typed@example.com" || account.Password != " prompted-password " {
		t.Fatalf("client token = %q, account = %+v", client.UserToken, account)
	}
	if !strings.Contains(output.String(), "Email:") || !strings.Contains(output.String(), "Password:") {
		t.Fatalf("prompt output = %q", output.String())
	}
	if env.Manager.State() != StateAuthenticated {
		t.Fatalf("state = %q; want authenticated", env.Manager.State())
	}
}

func TestPrepareDiagnosticsDoesNotLoginOrSave(t *testing.T) {
	var logins atomic.Int32
	env := newTestEnv(t, func(writer http.ResponseWriter, request *http.Request) {
		writer.Header().Set("Content-Type", "application/json")
		switch request.URL.Path {
		case "/track/getFileUrl":
			if request.Header.Get("X-User-Auth-Token") != "" {
				t.Error("diagnostic app check used the saved session")
			}
			writer.WriteHeader(http.StatusUnauthorized)
			_, _ = writer.Write([]byte(`{"message":"User authentication is required"}`))
		case "/user/login":
			logins.Add(1)
			_, _ = writer.Write([]byte(`{"user_auth_token":"token","user":{"id":42}}`))
		}
	}, &config.Account{AppID: "app-id", AppSecret: "secret", UserToken: "saved-token", TokenAppID: "app-id", TokenAppSecret: "secret"}, Options{
		DisableProxySite: true,
		Quiet:            true,
		Save:             true,
	})

	client, account, err := env.Manager.PrepareDiagnostics()
	if err != nil {
		t.Fatalf("PrepareDiagnostics() error = %v", err)
	}
	if logins.Load() != 0 || env.Saves.Load() != 0 || client.UserToken != "" || account.UserToken != "saved-token" {
		t.Fatalf("logins/saves/token = %d/%d/%q", logins.Load(), env.Saves.Load(), client.UserToken)
	}
	if env.Manager.State() != StateSecretValid {
		t.Fatalf("state = %q; want secret valid", env.Manager.State())
	}
}
