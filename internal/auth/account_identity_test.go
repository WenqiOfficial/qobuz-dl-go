package auth

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"reflect"
	"sync/atomic"
	"testing"

	"github.com/WenqiOfficial/qobuz-dl-go/internal/api"
	"github.com/WenqiOfficial/qobuz-dl-go/internal/config"
)

func TestPrepareRejectedExplicitTokenOnlyRefreshesSavedSession(t *testing.T) {
	for _, test := range []struct {
		name    string
		token   string
		refresh bool
	}{
		{name: "different token", token: "another-token"},
		{name: "saved token", token: "saved-token", refresh: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			saved := config.Account{
				AppID: "test-app", AppSecret: "test-secret", UserToken: "saved-token",
				TokenAppID: "test-app", TokenAppSecret: "test-secret",
				Email: "first@example.test", Password: "first-password", UserID: 42,
			}
			account := saved
			var validations, passwordLogins atomic.Int32
			env := newTestEnv(t, func(writer http.ResponseWriter, request *http.Request) {
				switch request.URL.Path {
				case "/track/getFileUrl":
					writer.WriteHeader(http.StatusUnauthorized)
				case "/user/login":
					query := request.URL.Query()
					if request.Header.Get("X-User-Auth-Token") == test.token {
						validations.Add(1)
						writer.WriteHeader(http.StatusUnauthorized)
						_, _ = io.WriteString(writer, `{"message":"Invalid user auth token"}`)
						return
					}
					if query.Get("email") != saved.Email || query.Get("password") != saved.Password {
						t.Error("unexpected credentials in login request")
					}
					passwordLogins.Add(1)
					_, _ = io.WriteString(writer, `{"user_auth_token":"refreshed-token"}`)
				default:
					http.NotFound(writer, request)
				}
			}, &account, Options{Token: test.token, Save: true, AllowPrompt: true})

			_, result, err := env.Manager.Prepare()
			if validations.Load() != 1 {
				t.Fatalf("token requests = %d, want 1", validations.Load())
			}
			if test.refresh {
				if err != nil || result.UserToken != "refreshed-token" || result.UserID != saved.UserID || passwordLogins.Load() != 1 || env.Saves.Load() != 1 {
					t.Fatalf("expected saved session to refresh once, got %v, password requests = %d, saves = %d", err, passwordLogins.Load(), env.Saves.Load())
				}
				return
			}
			if !errors.Is(err, api.ErrTokenInvalid) || passwordLogins.Load() != 0 || env.Saves.Load() != 0 || !reflect.DeepEqual(account, saved) {
				t.Fatalf("expected rejected token and untouched account, got %v, password requests = %d, saves = %d", err, passwordLogins.Load(), env.Saves.Load())
			}
		})
	}
}

func TestPreparePasswordAccountSwitchWithPartialProfile(t *testing.T) {
	account := &config.Account{
		AppID: "test-app", AppSecret: "test-secret", UserToken: "first-token",
		UserID: 42, Email: "first@example.test", Password: "first-password",
	}
	options := Options{Email: "second@example.test", Password: "second-password", Save: true}
	env := newTestEnv(t, func(writer http.ResponseWriter, request *http.Request) {
		switch request.URL.Path {
		case "/track/getFileUrl":
			writer.WriteHeader(http.StatusUnauthorized)
		case "/user/login":
			if request.URL.Query().Get("email") != options.Email || request.URL.Query().Get("password") != options.Password {
				t.Error("expected the new account credentials")
			}
			_, _ = io.WriteString(writer, `{"user_auth_token":"second-token"}`)
		default:
			http.NotFound(writer, request)
		}
	}, account, options)

	_, result, err := env.Manager.Prepare()
	if err != nil {
		t.Fatal(err)
	}
	if result.UserID != 0 || result.Email != options.Email || result.Password != options.Password || result.UserToken != "second-token" {
		t.Error("password login with a partial profile retained the previous identity")
	}
}

func TestPrepareNewTokenIgnoresAnotherTokensIssuingApp(t *testing.T) {
	account := &config.Account{
		AppID: "current-app", AppSecret: "current-secret", UserToken: "saved-token",
		TokenAppID: "saved-issuing-app", TokenAppSecret: "saved-issuing-secret",
	}
	var logins atomic.Int32
	env := newTestEnv(t, func(writer http.ResponseWriter, request *http.Request) {
		switch request.URL.Path {
		case "/track/getFileUrl":
			writer.WriteHeader(http.StatusUnauthorized)
		case "/user/login":
			logins.Add(1)
			if request.Header.Get("X-App-Id") != "current-app" || request.Header.Get("X-User-Auth-Token") != "other-token" {
				t.Error("new token used a different session's issuing app")
			}
			writer.WriteHeader(http.StatusUnauthorized)
			_, _ = io.WriteString(writer, `{"message":"Invalid app_id"}`)
		default:
			http.NotFound(writer, request)
		}
	}, account, Options{Token: "other-token", Save: true})

	_, _, err := env.Manager.Prepare()
	if !errors.Is(err, api.ErrAppIDRejected) || logins.Load() != 1 || env.Saves.Load() != 0 {
		t.Fatalf("expected one rejected token request, got %v, requests = %d, saves = %d", err, logins.Load(), env.Saves.Load())
	}
}

func TestPrepareTokenKeepsCredentialsOnlyForVerifiedAccount(t *testing.T) {
	const (
		firstID       = 42
		firstEmail    = "first@example.test"
		firstPassword = "first-password"
	)
	for _, test := range []struct {
		name, token, password string
		email                 string
		id                    int
		wantEmail             string
		wantID                int
		wantPassword          string
	}{
		{name: "new token without profile", token: "new-token"},
		{name: "saved token rotates without profile", token: "saved-token", wantEmail: firstEmail, wantID: firstID, wantPassword: firstPassword},
		{name: "matching ID", token: "new-token", id: firstID, wantID: firstID, wantEmail: firstEmail, wantPassword: firstPassword},
		{name: "matching email", token: "new-token", email: "FIRST@example.test", wantEmail: "FIRST@example.test", wantID: firstID, wantPassword: firstPassword},
		{name: "conflicting IDs with matching emails", token: "new-token", email: firstEmail, id: 99, wantEmail: firstEmail, wantID: 99},
		{name: "different ID only", token: "new-token", id: 99, wantID: 99},
		{name: "new account and explicit password", token: "new-token", email: "second@example.test", password: "second-password", wantEmail: "second@example.test", wantPassword: "second-password"},
	} {
		t.Run(test.name, func(t *testing.T) {
			account := &config.Account{
				AppID: "test-app", AppSecret: "test-secret", UserToken: "saved-token",
				UserID: firstID, Email: firstEmail, Password: firstPassword,
			}
			env := newTestEnv(t, func(writer http.ResponseWriter, request *http.Request) {
				switch request.URL.Path {
				case "/track/getFileUrl":
					writer.WriteHeader(http.StatusUnauthorized)
				case "/user/login":
					if request.Header.Get("X-User-Auth-Token") != test.token {
						t.Error("expected the selected token")
					}
					response := api.LoginResponse{UserAuthToken: "rotated-token"}
					response.User.ID, response.User.Email = test.id, test.email
					if err := json.NewEncoder(writer).Encode(response); err != nil {
						t.Error(err)
					}
				default:
					http.NotFound(writer, request)
				}
			}, account, Options{Token: test.token, Password: test.password, Save: true})

			client, result, err := env.Manager.Prepare()
			if err != nil {
				t.Fatal(err)
			}
			if result.Email != test.wantEmail || result.UserID != test.wantID || result.Password != test.wantPassword {
				t.Errorf("email = %q, user ID = %d, expected password present = %t", result.Email, result.UserID, result.Password == test.wantPassword)
			}
			if client.UserToken != "rotated-token" || result.UserToken != client.UserToken || result.TokenAppID != client.AppID || env.Saves.Load() != 1 {
				t.Error("validated session or its issuing App ID was not saved")
			}
		})
	}
}
