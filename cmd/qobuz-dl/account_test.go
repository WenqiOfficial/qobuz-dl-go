package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/WenqiOfficial/qobuz-dl-go/internal/api"
	"github.com/WenqiOfficial/qobuz-dl-go/internal/auth"
	"github.com/WenqiOfficial/qobuz-dl-go/internal/config"
	"github.com/WenqiOfficial/qobuz-dl-go/internal/version"
)

type accountCLIStore struct {
	saved   config.Account
	writes  int
	loadErr error
	saveErr error
}

func setupAccountCLI(t *testing.T, account config.Account, server *httptest.Server) *accountCLIStore {
	t.Helper()
	store := &accountCLIStore{saved: account}
	originalFactory, originalVersion := newAuthManager, version.Version
	t.Cleanup(func() { newAuthManager, version.Version = originalFactory, originalVersion })
	version.Version = "dev"
	newAuthManager = func(options auth.Options) *auth.Manager {
		return auth.NewManagerWithDependencies(options, auth.Dependencies{
			LoadAccount: func() (*config.Account, error) {
				saved := store.saved
				return &saved, store.loadErr
			},
			SaveAccount: func(updated *config.Account) error {
				store.writes++
				if store.saveErr == nil {
					store.saved = *updated
				}
				return store.saveErr
			},
			FetchSecretCandidates: func(context.Context, string, bool, func(string)) (string, []api.SecretCandidate, error) {
				t.Error("unexpected app credential discovery")
				return "", nil, errors.New("unexpected discovery")
			},
			NewClient: func(appID, appSecret string) (*api.Client, error) {
				if server == nil {
					t.Error("local command constructed an API client")
					return nil, errors.New("unexpected client")
				}
				client := api.NewClient(appID, appSecret)
				client.SetUseProxy(false)
				client.HTTP.SetBaseURL(server.URL)
				return client, nil
			},
		})
	}
	return store
}

func runAccountCLI(t *testing.T, input string, args ...string) (string, error) {
	t.Helper()
	var output bytes.Buffer
	root := newRootCommand()
	root.SetArgs(args)
	root.SetIn(strings.NewReader(input))
	root.SetOut(&output)
	root.SetErr(&output)
	err := executeCLI(root)
	message := output.String()
	if err != nil {
		message += err.Error()
	}
	for _, unwanted := range []string{"fixture-password", "fixture-token", "fixture-secret", "Qobuz DL Go v"} {
		if strings.Contains(message, unwanted) {
			t.Errorf("%s output contains %q", args[0], unwanted)
		}
	}
	return output.String(), err
}

func TestAccountCLILifecycle(t *testing.T) {
	var checks, passwords, tokens atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		writer.Header().Set("Content-Type", "application/json")
		switch request.URL.Path {
		case "/track/getFileUrl":
			checks.Add(1)
			writer.WriteHeader(http.StatusUnauthorized)
		case "/user/login":
			query := request.URL.Query()
			switch {
			case request.Header.Get("X-User-Auth-Token") == "fixture-token-temporary":
				tokens.Add(1)
				_, _ = io.WriteString(writer, `{"user_auth_token":"fixture-token-rotated","user":{"id":7}}`)
			case query.Get("email") == "listener@example.test" && query.Get("password") == "fixture-password":
				count := passwords.Add(1)
				fmt.Fprintf(writer, `{"user_auth_token":"fixture-token-%d","user":{"id":7,"email":"listener@example.test"}}`, count)
			default:
				t.Error("unexpected login credentials")
				writer.WriteHeader(http.StatusUnauthorized)
			}
		default:
			t.Errorf("unexpected request to %s", request.URL.Path)
			http.NotFound(writer, request)
		}
	}))
	t.Cleanup(server.Close)
	app := config.Account{AppID: "app-id", AppSecret: "fixture-secret", LastBundleSHA256: strings.Repeat("ab", 32)}
	store := setupAccountCLI(t, app, server)
	run := func(input string, args ...string) string {
		t.Helper()
		output, err := runAccountCLI(t, input, args...)
		if err != nil {
			t.Fatalf("%s failed: %v", args[0], err)
		}
		return output
	}

	prompts := run("listener@example.test\nfixture-password\n", "login")
	if !strings.Contains(prompts, "Email:") || !strings.Contains(prompts, "Password:") {
		t.Fatalf("missing credential prompts in %q", prompts)
	}
	if output := run("", "status"); !strings.Contains(output, "Local session: token saved.") {
		t.Fatalf("unexpected status %q", output)
	}
	run("", "login", "--email", "listener@example.test")
	if store.saved.UserToken != "fixture-token-2" || store.saved.TokenAppID != app.AppID ||
		store.saved.TokenAppSecret != app.AppSecret || store.saved.Password != "fixture-password" || store.saved.UserID != 7 {
		t.Fatal("fresh password login did not persist the new session and its issuing app")
	}
	before := store.saved
	if output := run("", "login", "--nosave", "--token", "fixture-token-temporary"); !strings.Contains(output, "this run only") {
		t.Fatalf("missing temporary login confirmation in %q", output)
	}
	_, err := runAccountCLI(t, "", "login", "--email", "listener@example.test", "--token", "fixture-token-temporary")
	if err == nil || !strings.Contains(err.Error(), "--email") || !strings.Contains(err.Error(), "--token") {
		t.Fatalf("conflicting credentials returned %v", err)
	}
	_, err = runAccountCLI(t, "", "logout", "--nosave")
	if err == nil || !strings.Contains(err.Error(), "--nosave") {
		t.Fatalf("logout --nosave returned %v", err)
	}
	if !reflect.DeepEqual(store.saved, before) || store.writes != 2 {
		t.Fatalf("temporary login or rejected commands changed storage; writes = %d", store.writes)
	}
	if output := run("", "logout"); !strings.Contains(output, "Signed out on this device.") {
		t.Fatalf("unexpected logout confirmation %q", output)
	}
	if !reflect.DeepEqual(store.saved, app) {
		t.Fatal("logout must clear user credentials and preserve the app configuration")
	}
	if output := run("", "status"); !strings.Contains(output, "Local session: signed out.") {
		t.Fatalf("unexpected status after logout %q", output)
	}
	if output := run("", "logout"); !strings.Contains(output, "No saved login.") {
		t.Fatalf("unexpected repeat logout confirmation %q", output)
	}
	if _, err := runAccountCLI(t, "", "login"); err == nil {
		t.Fatal("login after logout succeeded without supplying new credentials")
	}
	if checks.Load() != 4 || passwords.Load() != 2 || tokens.Load() != 1 || store.writes != 3 {
		t.Fatalf("checks/password logins/token logins/writes = %d/%d/%d/%d",
			checks.Load(), passwords.Load(), tokens.Load(), store.writes)
	}
}

func TestAccountCLILocalStates(t *testing.T) {
	for _, test := range []struct {
		name   string
		saved  config.Account
		status string
		writes int
	}{
		{"empty account", config.Account{}, "signed out", 0},
		{"password login", config.Account{Email: "listener@example.test", Password: "fixture-password"}, "saved password available", 1},
		{"orphaned password", config.Account{Password: "fixture-password"}, "signed out", 1},
		{"orphaned user ID", config.Account{UserID: 7}, "signed out", 1},
		{"orphaned token binding", config.Account{TokenAppID: "app-id", TokenAppSecret: "fixture-secret"}, "signed out", 1},
	} {
		t.Run(test.name, func(t *testing.T) {
			store := setupAccountCLI(t, test.saved, nil)
			output, err := runAccountCLI(t, "", "status")
			if err != nil || !strings.Contains(output, "Local session: "+test.status+".") || store.writes != 0 {
				t.Fatalf("status returned %q, %v; writes = %d", output, err, store.writes)
			}
			if _, err := runAccountCLI(t, "", "logout"); err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(store.saved, config.Account{}) || store.writes != test.writes {
				t.Fatalf("logout left user data or made an unexpected number of writes (%d)", store.writes)
			}
		})
	}
}

func TestAccountCLIRejectsEmptyLoginFlags(t *testing.T) {
	original := config.Account{UserToken: "fixture-token"}
	store := setupAccountCLI(t, original, nil)
	for _, flag := range []string{"--email", "--token"} {
		if _, err := runAccountCLI(t, "", "login", flag, " "); err == nil || !strings.Contains(err.Error(), flag) {
			t.Fatalf("login with empty %s returned %v", flag, err)
		}
	}
	if store.writes != 0 || !reflect.DeepEqual(store.saved, original) {
		t.Fatal("login with an empty explicit credential changed the saved account")
	}
}

func TestAccountCLIStoreFailures(t *testing.T) {
	original := config.Account{UserToken: "fixture-token", Password: "fixture-password"}
	store := setupAccountCLI(t, original, nil)
	store.loadErr = errors.New("unreadable account")
	for _, command := range []string{"login", "logout", "status"} {
		if _, err := runAccountCLI(t, "", command); !errors.Is(err, store.loadErr) {
			t.Fatalf("%s lost account read error: %v", command, err)
		}
	}
	if store.writes != 0 {
		t.Fatalf("account read failures caused %d writes", store.writes)
	}
	store.loadErr = nil
	store.saveErr = errors.New("account storage is full")
	if _, err := runAccountCLI(t, "", "logout"); !errors.Is(err, store.saveErr) {
		t.Fatalf("logout lost account write error: %v", err)
	}
	if !reflect.DeepEqual(store.saved, original) || store.writes != 1 {
		t.Fatal("failed logout changed the saved account or retried the write")
	}
}
