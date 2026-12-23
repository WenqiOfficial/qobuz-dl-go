// Package config handles application configuration and account persistence.
// It provides functions to load and save configuration files.
package config

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

const (
	obfuscationPrefix = "obf:v1:"
	obfuscationKey    = "qobuzdlgogogo"
)

// Config holds application-level settings.
type Config struct {
	Language string `json:"language,omitempty"`
	Threads  int    `json:"threads,omitempty"`
	NoCDN    bool   `json:"nocdn,omitempty"`
	Output   string `json:"output"`   // Default output directory
	Proxy    string `json:"proxy"`    // Proxy URL (http/https/socks5)
	Quality  int    `json:"quality"`  // Audio quality: 5=MP3, 6=FLAC 16bit, 7=FLAC 24bit, 27=Hi-Res
	NoSave   bool   `json:"nosave"`   // If true, don't save credentials
	OgCover  bool   `json:"og_cover"` // If true, download original quality cover
}

// Account holds user authentication credentials.
type Account struct {
	Email            string   `json:"email"`
	Password         string   `json:"password"`
	UserToken        string   `json:"user_auth_token"`
	TokenAppID       string   `json:"token_app_id,omitempty"`
	TokenAppSecret   string   `json:"token_app_secret,omitempty"`
	AppID            string   `json:"app_id"`
	AppSecret        string   `json:"app_secret"`
	PendingAppID     string   `json:"pending_app_id,omitempty"`
	PendingAppSecret string   `json:"pending_app_secret,omitempty"`
	UserID           int      `json:"user_id"`
	PendingSecrets   []string `json:"-"` // Temporary storage, not persisted to disk

	LastBundleSHA256 string `json:"last_bundle_sha256,omitempty"`
}

// getExeDir returns the directory where the executable is located.
// This ensures config files are always relative to the application, not the working directory.
func getExeDir() string {
	exe, err := os.Executable()
	if err != nil {
		return "." // Fallback to current directory
	}
	return filepath.Dir(exe)
}

// GetConfigPath returns the path to the configuration file.
func GetConfigPath() string {
	return filepath.Join(getExeDir(), "config.json")
}

// GetAccountPath returns the path to the account credentials file.
func GetAccountPath() string {
	return filepath.Join(getExeDir(), "account.json")
}

// LoadConfig loads the configuration from disk.
// Returns default values if the config file doesn't exist.
func LoadConfig() (*Config, error) {
	path := GetConfigPath()
	if _, err := os.Stat(path); os.IsNotExist(err) {
		return &Config{Quality: 6, Output: "."}, nil // Defaults
	}

	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var cfg Config
	if err := json.Unmarshal(data, &cfg); err != nil {
		return nil, err
	}
	return &cfg, nil
}

func SavePreferences(settings Config) error {
	return updatePreferences(GetConfigPath(), map[string]any{
		"output": settings.Output, "quality": settings.Quality,
		"threads": settings.Threads, "nocdn": settings.NoCDN,
	})
}

// SaveLanguage changes only the language. Other edits on the Settings page
// remain temporary until the user chooses to save their defaults.
func SaveLanguage(language string) error {
	return updatePreferences(GetConfigPath(), map[string]any{"language": language})
}

func updatePreferences(path string, updates map[string]any) error {
	fields := make(map[string]json.RawMessage)
	data, err := os.ReadFile(path)
	if err == nil {
		if err := json.Unmarshal(data, &fields); err != nil {
			return err
		}
		if fields == nil {
			return fmt.Errorf("expected a configuration object")
		}
	} else if !os.IsNotExist(err) {
		return err
	}
	for key, value := range updates {
		fields[key], err = json.Marshal(value)
		if err != nil {
			return err
		}
	}
	data, err = json.MarshalIndent(fields, "", "  ")
	if err != nil {
		return err
	}
	return replaceFile(path, data)
}

// LoadAccount loads saved account credentials from disk.
// Returns an empty Account if the file doesn't exist.
func LoadAccount() (*Account, error) {
	data, err := os.ReadFile(GetAccountPath())
	if os.IsNotExist(err) {
		return &Account{}, nil
	}
	if err != nil {
		return nil, err
	}
	return unmarshalAccount(data)
}

// SaveAccount persists account credentials to disk with restricted permissions (0600).
func SaveAccount(acc *Account) error {
	return saveAccount(GetAccountPath(), acc)
}

// SavePendingApp only changes the draft for a future interactive sign-in.
// Never write a temporary session or rebind an existing token to an unchecked app.
func SavePendingApp(id, secret string) error {
	acc, err := LoadAccount()
	if err != nil {
		return err
	}
	acc.PendingAppID, acc.PendingAppSecret = id, secret
	return SaveAccount(acc)
}

func saveAccount(path string, acc *Account) error {
	data, err := marshalAccount(acc)
	if err != nil {
		return err
	}
	return replaceFile(path, data)
}

func replaceFile(path string, data []byte) error {
	file, err := os.CreateTemp(filepath.Dir(path), "."+strings.TrimSuffix(filepath.Base(path), ".json")+"-*.tmp")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	if _, err := file.Write(data); err != nil {
		file.Close()
		return err
	}
	if err := file.Close(); err != nil {
		return err
	}
	return os.Rename(file.Name(), path)
}

func marshalAccount(acc *Account) ([]byte, error) {
	if acc == nil {
		return nil, fmt.Errorf("account is nil")
	}
	stored := *acc
	stored.Password = obfuscateCredential(stored.Password)
	stored.UserToken = obfuscateCredential(stored.UserToken)
	stored.TokenAppSecret = obfuscateCredential(stored.TokenAppSecret)
	stored.AppSecret = obfuscateCredential(stored.AppSecret)
	stored.PendingAppSecret = obfuscateCredential(stored.PendingAppSecret)
	return json.MarshalIndent(&stored, "", "  ")
}

func unmarshalAccount(data []byte) (*Account, error) {
	var acc *Account
	if err := json.Unmarshal(data, &acc); err != nil {
		return nil, err
	}
	if acc == nil {
		return nil, fmt.Errorf("expected an account JSON object")
	}
	var err error
	if acc.Password, err = deobfuscateCredential(acc.Password); err != nil {
		return nil, fmt.Errorf("decode account password: %w", err)
	}
	if acc.UserToken, err = deobfuscateCredential(acc.UserToken); err != nil {
		return nil, fmt.Errorf("decode account user token: %w", err)
	}
	if acc.AppSecret, err = deobfuscateCredential(acc.AppSecret); err != nil {
		return nil, fmt.Errorf("decode account app secret: %w", err)
	}
	if acc.PendingAppSecret, err = deobfuscateCredential(acc.PendingAppSecret); err != nil {
		return nil, fmt.Errorf("decode pending app secret: %w", err)
	}
	if acc.TokenAppSecret, err = deobfuscateCredential(acc.TokenAppSecret); err != nil {
		return nil, fmt.Errorf("decode token app secret: %w", err)
	}
	return acc, nil
}

func obfuscateCredential(value string) string {
	if value == "" {
		return ""
	}
	data := []byte(value)
	key := []byte(obfuscationKey)
	for index := range data {
		data[index] ^= key[index%len(key)]
	}
	return obfuscationPrefix + base64.StdEncoding.EncodeToString(data)
}

func deobfuscateCredential(value string) (string, error) {
	if value == "" || !strings.HasPrefix(value, obfuscationPrefix) {
		return value, nil
	}
	data, err := base64.StdEncoding.DecodeString(value[len(obfuscationPrefix):])
	if err != nil {
		return "", fmt.Errorf("invalid obfuscated credential: %w", err)
	}
	key := []byte(obfuscationKey)
	for index := range data {
		data[index] ^= key[index%len(key)]
	}
	return string(data), nil
}
