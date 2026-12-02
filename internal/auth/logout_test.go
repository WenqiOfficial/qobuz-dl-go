package auth

import (
	"errors"
	"testing"

	"github.com/WenqiOfficial/qobuz-dl-go/internal/api"
	"github.com/WenqiOfficial/qobuz-dl-go/internal/config"
)

func TestLogoutClearsClientOnlyAfterSave(t *testing.T) {
	account := &config.Account{UserToken: "test-token", Password: "test-password", AppID: "test-app"}
	writeErr := errors.New("account file is read-only")
	manager := NewManagerWithDependencies(Options{Save: true}, Dependencies{
		LoadAccount: func() (*config.Account, error) { return account, nil },
		SaveAccount: func(*config.Account) error { return writeErr },
	})
	if err := manager.LoadAccount(); err != nil {
		t.Fatal(err)
	}
	client := api.NewClient(account.AppID, "")
	client.SetUserToken(account.UserToken)
	manager.client = client
	manager.state = StateTokenValid

	if changed, err := manager.Logout(); changed || !errors.Is(err, writeErr) {
		t.Fatalf("failed logout returned changed=%t, err=%v", changed, err)
	}
	if account.UserToken != "test-token" || account.Password != "test-password" || manager.State() != StateTokenValid ||
		client.HTTP.Headers.Get("X-User-Auth-Token") != "test-token" {
		t.Fatal("failed logout changed the active session")
	}
	writeErr = nil
	if changed, err := manager.Logout(); !changed || err != nil {
		t.Fatalf("retry returned changed=%t, err=%v", changed, err)
	}
	if account.UserToken != "" || account.Password != "" || manager.State() != StateUnauthenticated ||
		client.UserToken != "" || client.HTTP.Headers.Get("X-User-Auth-Token") != "" {
		t.Fatal("successful logout left an active session")
	}
}
