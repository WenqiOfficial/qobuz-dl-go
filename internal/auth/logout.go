package auth

import (
	"fmt"

	"github.com/WenqiOfficial/qobuz-dl-go/internal/config"
)

func (m *Manager) Logout() (bool, error) {
	if !m.options.Save {
		return false, fmt.Errorf("cannot remove the saved login with --nosave")
	}
	if err := m.loadAccount(); err != nil {
		return false, fmt.Errorf("load account %s: %w", config.GetAccountPath(), err)
	}
	account := *m.account
	changed := account.Email != "" || account.Password != "" || account.UserID != 0 ||
		account.UserToken != "" || account.TokenAppID != "" || account.TokenAppSecret != ""
	if changed {
		account.Email = ""
		account.Password = ""
		account.UserID = 0
		account.UserToken = ""
		account.TokenAppID = ""
		account.TokenAppSecret = ""
		if err := m.deps.SaveAccount(&account); err != nil {
			return false, fmt.Errorf("remove saved login: %w", err)
		}
		*m.account = account
	}
	if m.client != nil {
		m.client.SetUserToken("")
	}
	m.state = StateUnauthenticated
	return changed, nil
}
