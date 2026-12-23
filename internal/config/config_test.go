package config

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestAccountObfuscationRoundTrip(t *testing.T) {
	original := &Account{
		Email:            "user@example.com",
		Password:         "p@ssw0rd 密码",
		UserToken:        "user-token",
		TokenAppID:       "123456789",
		TokenAppSecret:   "token-app-secret",
		AppID:            "123456789",
		AppSecret:        "app-secret",
		PendingAppID:     "other-app",
		PendingAppSecret: "pending-secret",
		UserID:           42,
	}

	data, err := marshalAccount(original)
	if err != nil {
		t.Fatalf("marshal account: %v", err)
	}
	for _, plaintext := range []string{original.Password, original.UserToken, original.AppSecret, original.TokenAppSecret, original.PendingAppSecret} {
		if strings.Contains(string(data), plaintext) {
			t.Fatalf("stored account contains plaintext credential %q", plaintext)
		}
	}

	var stored map[string]any
	if err := json.Unmarshal(data, &stored); err != nil {
		t.Fatalf("decode stored JSON: %v", err)
	}
	for _, field := range []string{"password", "user_auth_token", "app_secret", "token_app_secret", "pending_app_secret"} {
		value, ok := stored[field].(string)
		if !ok || !strings.HasPrefix(value, obfuscationPrefix) {
			t.Fatalf("stored field %q is not obfuscated: %v", field, stored[field])
		}
	}

	loaded, err := unmarshalAccount(data)
	if err != nil {
		t.Fatalf("unmarshal account: %v", err)
	}
	if loaded.Email != original.Email || loaded.Password != original.Password ||
		loaded.UserToken != original.UserToken || loaded.AppID != original.AppID ||
		loaded.AppSecret != original.AppSecret || loaded.UserID != original.UserID ||
		loaded.PendingAppID != original.PendingAppID || loaded.PendingAppSecret != original.PendingAppSecret ||
		loaded.TokenAppID != original.TokenAppID || loaded.TokenAppSecret != original.TokenAppSecret {
		t.Fatalf("round trip mismatch: got %+v, want %+v", loaded, original)
	}
	if original.Password != "p@ssw0rd 密码" || original.UserToken != "user-token" || original.AppSecret != "app-secret" {
		t.Fatal("marshaling mutated the in-memory account")
	}
}

func TestAccountAcceptsLegacyPlaintext(t *testing.T) {
	data := []byte(`{"email":"user@example.com","password":"legacy-password","user_auth_token":"legacy-token","app_id":"123456789","app_secret":"legacy-secret"}`)
	loaded, err := unmarshalAccount(data)
	if err != nil {
		t.Fatalf("unmarshal legacy account: %v", err)
	}
	if loaded.Password != "legacy-password" || loaded.UserToken != "legacy-token" || loaded.AppSecret != "legacy-secret" {
		t.Fatalf("legacy credentials changed: %+v", loaded)
	}
}

func TestAccountRejectsMalformedObfuscation(t *testing.T) {
	for _, field := range []string{"password", "user_auth_token", "app_secret", "token_app_secret"} {
		data := []byte(`{"` + field + `":"obf:v1:not-base64!"}`)
		if _, err := unmarshalAccount(data); err == nil {
			t.Fatalf("expected malformed %s to fail", field)
		}
	}
}

func TestAccountRejectsNull(t *testing.T) {
	if _, err := unmarshalAccount([]byte("null")); err == nil {
		t.Fatal("a null account must report a read error")
	}
}

func TestLanguageChangePreservesOtherPreferences(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	if err := os.WriteFile(path, []byte(`{"threads":5,"extra":{"preserve":true}}`), 0600); err != nil {
		t.Fatal(err)
	}
	if err := updatePreferences(path, map[string]any{"language": "en"}); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var settings struct {
		Config
		Extra struct{ Preserve bool }
	}
	if err := json.Unmarshal(data, &settings); err != nil || settings.Language != "en" || settings.Threads != 5 || !settings.Extra.Preserve {
		t.Fatalf("unexpected settings after changing language: %s (%v)", data, err)
	}
}

func TestSaveAccountReplacesLegacyFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "account.json")
	if err := os.WriteFile(path, []byte(`{"password":"old-password","app_id":"saved-app"}`), 0600); err != nil {
		t.Fatal(err)
	}
	if err := saveAccount(path, &Account{AppID: "saved-app", AppSecret: "app-secret"}); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	account, err := unmarshalAccount(data)
	if err != nil {
		t.Fatal(err)
	}
	if account.Password != "" || account.AppID != "saved-app" || account.AppSecret != "app-secret" ||
		strings.Contains(string(data), "app-secret") {
		t.Fatal("account replacement did not persist the expected credentials")
	}
}

func TestSaveAccountCleansUpAfterRenameFailure(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "account.json")
	if err := os.Mkdir(path, 0700); err != nil {
		t.Fatal(err)
	}
	if err := saveAccount(path, &Account{UserToken: "test-token"}); err == nil {
		t.Fatal("expected replacing a directory to fail")
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || entries[0].Name() != "account.json" || !entries[0].IsDir() {
		t.Fatal("failed save changed the destination or left a temporary credential file")
	}
}

func TestAccountRetainsOptionalBundleFingerprint(t *testing.T) {
	legacy, err := unmarshalAccount([]byte(`{"user_id":42}`))
	if err != nil || legacy.LastBundleSHA256 != "" {
		t.Fatalf("legacy account = %+v, error = %v", legacy, err)
	}
	data, err := marshalAccount(legacy)
	if err != nil || strings.Contains(string(data), `"last_bundle_sha256"`) {
		t.Fatalf("saved legacy account = %s, error = %v", data, err)
	}
	legacy.LastBundleSHA256 = strings.Repeat("cd", 32)
	data, err = marshalAccount(legacy)
	if err != nil {
		t.Fatal(err)
	}
	loaded, err := unmarshalAccount(data)
	if err != nil || loaded.LastBundleSHA256 != legacy.LastBundleSHA256 {
		t.Fatalf("bundle fingerprint did not round trip: account = %+v, error = %v", loaded, err)
	}
}

func TestAccountEmptyCredentialsRemainEmpty(t *testing.T) {
	data, err := marshalAccount(&Account{})
	if err != nil {
		t.Fatalf("marshal empty account: %v", err)
	}
	if strings.Contains(string(data), obfuscationPrefix) {
		t.Fatal("empty credentials should not be obfuscated")
	}
	loaded, err := unmarshalAccount(data)
	if err != nil {
		t.Fatalf("unmarshal empty account: %v", err)
	}
	if loaded.Password != "" || loaded.UserToken != "" || loaded.AppSecret != "" || loaded.TokenAppSecret != "" {
		t.Fatalf("empty credentials changed: %+v", loaded)
	}
}
