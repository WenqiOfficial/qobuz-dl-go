// Package auth owns Qobuz app credentials, user tokens, and login state.
package auth

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"golang.org/x/term"

	"github.com/WenqiOfficial/qobuz-dl-go/internal/api"
	"github.com/WenqiOfficial/qobuz-dl-go/internal/config"
)

const (
	secretValidationRetryDelay    = 500 * time.Millisecond
	maxSecretValidationRetryDelay = 5 * time.Second
)

var ErrLoginRequired = errors.New("authentication required: provide --token or --email/--password")

// State describes the furthest authentication stage reached by a Manager.
type State string

const (
	StateNew             State = "new"
	StateAccountLoaded   State = "account_loaded"
	StateAppCredentials  State = "app_credentials_ready"
	StateSecretValid     State = "secret_valid"
	StateTokenValid      State = "token_valid"
	StateAuthenticated   State = "authenticated"
	StateUnauthenticated State = "unauthenticated"
)

// Options contains command-line values and runtime behavior for authentication.
type Options struct {
	AppID            string
	AppSecret        string
	Email            string
	Password         string
	Token            string
	ProxyURL         string
	DisableProxySite bool
	Server           bool
	AllowPrompt      bool
	Quiet            bool
	Save             bool
	Input            io.Reader
	Output           io.Writer
}

// Dependencies isolates disk, network, and timing side effects for tests.
type Dependencies struct {
	LoadAccount           func() (*config.Account, error)
	SaveAccount           func(*config.Account) error
	FetchSecretCandidates func(ctx context.Context, proxyURL string, useProxySite bool, observeBundle func(string)) (string, []api.SecretCandidate, error)
	NewClient             func(appID, appSecret string) (*api.Client, error)
	OpenBrowser           func(string) error
	Sleep                 func(time.Duration)
}

// Manager performs credential preparation and user authentication.
type Manager struct {
	options              Options
	deps                 Dependencies
	account              *config.Account
	client               *api.Client
	state                State
	observedBundleSHA256 string
}

// NewManager creates a Manager using production dependencies.
func NewManager(options Options) *Manager {
	return NewManagerWithDependencies(options, Dependencies{})
}

// NewManagerWithDependencies creates a Manager with injectable side effects.
func NewManagerWithDependencies(options Options, deps Dependencies) *Manager {
	if options.Input == nil {
		options.Input = os.Stdin
	}
	if options.Output == nil {
		options.Output = os.Stdout
	}
	defaults := defaultDependencies(options)
	if deps.LoadAccount == nil {
		deps.LoadAccount = defaults.LoadAccount
	}
	if deps.SaveAccount == nil {
		deps.SaveAccount = defaults.SaveAccount
	}
	if deps.FetchSecretCandidates == nil {
		deps.FetchSecretCandidates = defaults.FetchSecretCandidates
	}
	if deps.NewClient == nil {
		deps.NewClient = defaults.NewClient
	}
	if deps.OpenBrowser == nil {
		deps.OpenBrowser = openBrowser
	}
	if deps.Sleep == nil {
		deps.Sleep = defaults.Sleep
	}
	return &Manager{
		options: options,
		deps:    deps,
		state:   StateNew,
	}
}

func defaultDependencies(options Options) Dependencies {
	return Dependencies{
		LoadAccount:           config.LoadAccount,
		SaveAccount:           config.SaveAccount,
		FetchSecretCandidates: api.FetchSecretCandidates,
		NewClient: func(appID, appSecret string) (*api.Client, error) {
			client := api.NewClient(appID, appSecret)
			client.SetUseProxy(!options.DisableProxySite)
			if options.ProxyURL != "" {
				if err := client.SetProxy(options.ProxyURL); err != nil {
					return nil, fmt.Errorf("configure proxy: %w", err)
				}
			}
			return client, nil
		},
		Sleep: time.Sleep,
	}
}

// State returns the farthest successful stage reached by the manager.
func (m *Manager) State() State {
	return m.state
}

// Account returns the current account after a preparation step.
func (m *Manager) Account() *config.Account {
	return m.account
}

func (m *Manager) ObservedBundleSHA256() string {
	return m.observedBundleSHA256
}

// Client returns the current API client after a preparation step.
func (m *Manager) Client() *api.Client {
	return m.client
}

// LoadAccount loads the persisted account once, if it has not been loaded yet.
func (m *Manager) LoadAccount() error {
	return m.loadAccount()
}

// Prepare runs the full credential, token, and login sequence.
func (m *Manager) Prepare() (*api.Client, *config.Account, error) {
	return m.PrepareContext(context.Background())
}

func (m *Manager) PrepareContext(ctx context.Context) (*api.Client, *config.Account, error) {
	return m.prepare(ctx, nil)
}

func (m *Manager) initialize(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := m.validateOptions(); err != nil {
		return err
	}
	if err := m.loadAccount(); err != nil {
		return fmt.Errorf("load account %s: %w", config.GetAccountPath(), err)
	}
	return nil
}

func (m *Manager) prepareApplication(ctx context.Context) error {
	if err := m.initialize(ctx); err != nil {
		return err
	}
	_, err := m.prepareAppCredentials(ctx, false)
	return err
}

func (m *Manager) prepare(ctx context.Context, browser *oauthConfig) (*api.Client, *config.Account, error) {
	if err := m.initialize(ctx); err != nil {
		return nil, nil, err
	}
	if browser == nil && m.pendingAppSelected() {
		if err := m.loginWithPendingApp(ctx); err != nil {
			return nil, nil, err
		}
	} else {
		restoring := browser == nil && m.options.Email == "" && m.options.Password == "" && m.options.Token == ""
		if _, err := m.prepareAppCredentials(ctx, restoring); err != nil {
			return nil, nil, err
		}
		m.discardRotatedToken()
		if browser != nil {
			if err := m.loginWithBrowser(ctx, *browser); err != nil {
				return nil, nil, err
			}
		} else if err := m.ensureUserAuthentication(ctx); err != nil {
			return nil, nil, err
		}
	}
	if err := ctx.Err(); err != nil {
		return nil, nil, err
	}
	m.syncAccountCredentials()
	if m.options.Save {
		if err := m.SavePrepared(); err != nil {
			return nil, nil, fmt.Errorf("save account credentials: %w", err)
		}
	}
	return m.client, m.account, nil
}

func (m *Manager) pendingAppSelected() bool {
	return (strings.TrimSpace(m.options.Email) != "" || strings.TrimSpace(m.options.Token) != "") &&
		m.account.PendingAppID != "" && m.options.AppID == m.account.PendingAppID &&
		m.account.PendingAppSecret != "" && m.options.AppSecret == m.account.PendingAppSecret
}

// A user-confirmed draft may have failed the anonymous media check. Test
// this exact pair in a signed-in session before adopting either credential.
func (m *Manager) loginWithPendingApp(ctx context.Context) error {
	attempt := *m
	attempt.options.Server = false // A draft requires sign-in even when serve allows anonymous access.
	account := *m.account
	attempt.account = &account
	client, err := attempt.newClient(m.options.AppID, m.options.AppSecret)
	if err != nil {
		return err
	}
	attempt.client = client
	if err := attempt.ensureUserAuthentication(ctx); err != nil {
		return err
	}
	if (attempt.state != StateAuthenticated && attempt.state != StateTokenValid) || client.UserToken == "" {
		return ErrLoginRequired
	}
	if status, err := attempt.validateSecretWithRetry(ctx, client); status != api.SecretStatusValid {
		return fmt.Errorf("check app credentials after sign-in: %w", err)
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	account.PendingAppID, account.PendingAppSecret = "", ""
	*m.account, m.client, m.state = account, client, attempt.state
	return nil
}

func (m *Manager) SavePrepared() error {
	if m.account == nil || m.client == nil ||
		(m.state != StateAuthenticated && m.state != StateTokenValid && m.state != StateUnauthenticated) {
		return ErrLoginRequired
	}
	account := *m.account
	if m.observedBundleSHA256 != "" {
		account.LastBundleSHA256 = m.observedBundleSHA256
	}
	if err := m.deps.SaveAccount(&account); err != nil {
		return err
	}
	m.account.LastBundleSHA256 = account.LastBundleSHA256
	return nil
}

// PrepareDiagnostics prepares app credentials without logging in or saving.
func (m *Manager) PrepareDiagnostics() (*api.Client, *config.Account, error) {
	if err := m.prepareApplication(context.Background()); err != nil {
		return nil, nil, err
	}
	m.discardRotatedToken()
	m.syncAccountCredentials()
	return m.client, m.account, nil
}

func (m *Manager) CheckCredentials(ctx context.Context) error {
	if err := m.prepareApplication(ctx); err != nil {
		return err
	}
	if strings.TrimSpace(m.options.Email) != "" {
		return nil
	}
	token := strings.TrimSpace(m.options.Token)
	if token == "" {
		token = m.account.UserToken
	}
	usingSavedToken := token == m.account.UserToken
	if token != "" {
		response, err := m.validateTokenWithAppAffinity(ctx, token)
		if err != nil {
			return err
		}
		m.updateAccountFromToken(response, usingSavedToken)
		m.state = StateTokenValid
	} else {
		m.state = StateUnauthenticated
	}
	m.syncAccountCredentials()
	return ctx.Err()
}

// ValidateUserToken validates a token against the prepared app credentials.
func (m *Manager) ValidateUserToken(token string) (*api.LoginResponse, error) {
	if m.client == nil || m.account == nil {
		return nil, fmt.Errorf("app credentials are not prepared")
	}
	token = strings.TrimSpace(token)
	if token == "" {
		return nil, fmt.Errorf("user token is empty")
	}
	response, err := m.validateTokenWithAppAffinity(context.Background(), token)
	if err == nil {
		m.state = StateTokenValid
	}
	return response, err
}

// Automatic app rotation invalidates the saved session. A pinned app must
// instead be checked against the selected token, even if its secret was missing.
func (m *Manager) discardRotatedToken() {
	if strings.TrimSpace(m.options.AppID) == "" && m.client.AppID != m.account.AppID {
		m.clearToken()
	}
}

func (m *Manager) syncAccountCredentials() {
	if m.client == nil || m.account == nil {
		return
	}
	m.account.AppID = m.client.AppID
	m.account.AppSecret = m.client.AppSecret
	m.account.PendingSecrets = nil
}

func (m *Manager) validateOptions() error {
	if strings.TrimSpace(m.options.Email) != "" && strings.TrimSpace(m.options.Token) != "" {
		return fmt.Errorf("--email and --token are mutually exclusive; use --email to force a fresh password login")
	}
	return nil
}

func (m *Manager) loadAccount() error {
	if m.account != nil {
		return nil
	}
	account, err := m.deps.LoadAccount()
	if err != nil {
		return err
	}
	if account == nil {
		account = &config.Account{}
	}
	m.account = account
	m.state = StateAccountLoaded
	return nil
}

func (m *Manager) prepareAppCredentials(ctx context.Context, restoring bool) (*api.Client, error) {
	m.observedBundleSHA256 = ""
	appID := strings.TrimSpace(m.options.AppID)
	appSecret := strings.TrimSpace(m.options.AppSecret)
	pinnedAppID := appID
	explicitSecret := appSecret != ""
	if appID == "" {
		appID = m.account.AppID
	}
	if appSecret == "" && m.account.AppID == appID {
		appSecret = m.account.AppSecret
	}
	if explicitSecret && appID == "" {
		return nil, fmt.Errorf("--app-secret requires --app-id or a saved App ID")
	}
	if appID == "" {
		return m.refreshAppCredentials(ctx, "")
	}

	client, err := m.newClient(appID, appSecret)
	if err != nil {
		return nil, err
	}
	m.client = client
	m.state = StateAppCredentials

	// Repeat a successful signed-in check with the same bound pair on
	// restore. Never lend a saved token to a new app or an explicit login.
	bound := restoring && m.account.UserToken != "" &&
		appID == m.account.TokenAppID && appSecret != "" && appSecret == m.account.TokenAppSecret
	if bound {
		client.SetUserToken(m.account.UserToken)
	}
	status, validationErr := m.validateSecretWithRetry(ctx, client)
	if bound {
		client.SetUserToken("")
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if status == api.SecretStatusValid {
		m.state = StateSecretValid
		return client, nil
	}
	if status == api.SecretStatusUnknown {
		if errors.Is(validationErr, api.ErrAppIDRejected) {
			return nil, fmt.Errorf("saved App ID was rejected by Qobuz; provide a matching --app-id/--app-secret pair or remove the saved App ID: %w", validationErr)
		}
		if errors.Is(validationErr, api.ErrRateLimited) {
			return nil, fmt.Errorf("app credential check was rate limited: %w", validationErr)
		}
		return nil, fmt.Errorf("could not validate app secret after retry: %w", validationErr)
	}
	if explicitSecret {
		return nil, fmt.Errorf("custom App ID/App Secret failed validation; explicit credentials are not replaced automatically: %w", validationErr)
	}
	return m.refreshAppCredentials(ctx, pinnedAppID)
}

func (m *Manager) refreshAppCredentials(ctx context.Context, pinnedAppID string) (*api.Client, error) {
	m.print("App credentials are missing or invalid. Fetching fresh credentials...")
	fetchedID, candidates, fetchErr := m.deps.FetchSecretCandidates(ctx, m.options.ProxyURL, !m.options.DisableProxySite, func(digest string) {
		m.observedBundleSHA256 = digest
	})
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if fetchErr != nil {
		return nil, fmt.Errorf("fetch app credentials: %w", fetchErr)
	}
	if fetchedID == "" || len(candidates) == 0 {
		return nil, fmt.Errorf("fetch app credentials: no usable App ID or Secret candidates: %w", api.ErrInvalidResponse)
	}
	targetAppID := pinnedAppID
	if targetAppID == "" {
		targetAppID = fetchedID
	}
	client, err := m.newClient(targetAppID, "")
	if err != nil {
		return nil, err
	}
	validSecret, err := client.WithContext(ctx).FindValidSecret(secretCandidateValues(candidates))
	if err != nil {
		return nil, fmt.Errorf("validate refreshed app credentials: %w", err)
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	client.AppSecret = validSecret
	m.client = client
	m.state = StateSecretValid
	return client, nil
}

func (m *Manager) validateSecretWithRetry(ctx context.Context, client *api.Client) (api.SecretStatus, error) {
	client = client.WithContext(ctx)
	status, err := client.ValidateSecretDetailed()
	if status != api.SecretStatusUnknown {
		return status, err
	}
	delay := secretValidationRetryDelay
	var statusErr *api.StatusError
	if errors.As(err, &statusErr) && statusErr.RetryAfter != nil {
		delay = *statusErr.RetryAfter
		if delay > maxSecretValidationRetryDelay {
			return status, err
		}
	}
	if ctx.Done() == nil {
		m.deps.Sleep(delay)
	} else {
		select {
		case <-ctx.Done():
			return api.SecretStatusUnknown, ctx.Err()
		case <-time.After(delay):
		}
	}
	return client.ValidateSecretDetailed()
}

func (m *Manager) ensureUserAuthentication(ctx context.Context) error {
	forcePasswordLogin := strings.TrimSpace(m.options.Email) != ""
	if forcePasswordLogin {
		m.clearToken()
	}

	userToken := strings.TrimSpace(m.options.Token)
	if userToken == "" && !forcePasswordLogin {
		userToken = m.account.UserToken
	}

	if userToken != "" && !forcePasswordLogin {
		m.print("Validating user token...")
		usingSavedToken := userToken == m.account.UserToken
		response, tokenErr := m.validateTokenWithAppAffinity(ctx, userToken)
		if tokenErr == nil {
			m.updateAccountFromToken(response, usingSavedToken)
			m.state = StateTokenValid
			return nil
		}
		if !usingSavedToken || !errors.Is(tokenErr, api.ErrTokenInvalid) {
			return fmt.Errorf("validate user token: %w", tokenErr)
		}
		m.print("Saved user token is invalid or expired. Signing in again...")
		m.clearToken()
	}

	if m.client.UserToken == "" {
		email, password := m.resolveLoginCredentials()
		hasCredentials := email != "" && password != ""
		if m.options.Server && !hasCredentials && !m.options.AllowPrompt &&
			strings.TrimSpace(m.options.Email) == "" && strings.TrimSpace(m.options.Password) == "" {
			m.print("Warning: Starting server without user authentication. Some features may fail.")
			m.state = StateUnauthenticated
			return nil
		}
		response, loginErr := m.loginWithPassword(ctx, email, password)
		if loginErr != nil {
			return loginErr
		}
		m.updateAccountFromLogin(response)
		m.state = StateAuthenticated
	}

	if m.client.UserToken == "" {
		m.clearToken()
		m.state = StateUnauthenticated
	}
	return nil
}

func (m *Manager) validateTokenWithAppAffinity(ctx context.Context, token string) (*api.LoginResponse, error) {
	client := m.client.WithContext(ctx)
	response, err := client.LoginWithToken(token)
	m.client.UserToken = client.UserToken
	explicitApp := strings.TrimSpace(m.options.AppID) != "" || strings.TrimSpace(m.options.AppSecret) != ""
	boundToOtherToken := m.account.UserToken != "" && m.account.UserToken != token
	if !errors.Is(err, api.ErrAppIDRejected) || explicitApp ||
		boundToOtherToken || m.account.TokenAppID == "" || m.account.TokenAppID == m.client.AppID {
		return response, err
	}
	if m.account.TokenAppSecret == "" {
		return nil, fmt.Errorf("token was rejected by App ID %s and no matching saved secret exists for its issuing App ID %s: %w", m.client.AppID, m.account.TokenAppID, err)
	}

	affinityClient, clientErr := m.newClient(m.account.TokenAppID, m.account.TokenAppSecret)
	if clientErr != nil {
		return nil, clientErr
	}
	response, affinityErr := affinityClient.WithContext(ctx).LoginWithToken(token)
	if affinityErr != nil {
		return nil, fmt.Errorf("validate token with its issuing App ID %s after App ID %s was rejected: %w", m.account.TokenAppID, m.client.AppID, affinityErr)
	}
	if status, checkErr := m.validateSecretWithRetry(ctx, affinityClient); status != api.SecretStatusValid {
		m.state = StateAppCredentials
		return nil, fmt.Errorf("validate credentials of the token's issuing app: %w", checkErr)
	}
	*m.client = *affinityClient
	m.client.UserToken = response.UserAuthToken
	return response, nil
}

func (m *Manager) resolveLoginCredentials() (string, string) {
	email := strings.TrimSpace(m.options.Email)
	savedEmail := strings.TrimSpace(m.account.Email)
	if email == "" {
		email = savedEmail
	}
	password := m.options.Password
	if password == "" && savedEmail != "" && strings.EqualFold(email, savedEmail) {
		password = m.account.Password
	}
	return email, password
}

func (m *Manager) loginWithPassword(ctx context.Context, email, password string) (*api.LoginResponse, error) {
	if email == "" || password == "" {
		if !m.options.AllowPrompt {
			return nil, ErrLoginRequired
		}
		var promptErr error
		email, password, promptErr = m.promptCredentials(email, password)
		if promptErr != nil {
			return nil, promptErr
		}
	}
	if email == "" || password == "" {
		return nil, ErrLoginRequired
	}

	m.print("Logging in...")
	response, err := m.client.WithContext(ctx).Login(email, password)
	if err != nil {
		return nil, fmt.Errorf("login failed: %w", err)
	}
	m.client.UserToken = response.UserAuthToken
	if !strings.EqualFold(strings.TrimSpace(m.account.Email), email) {
		m.account.UserID = 0
	}
	m.account.Email = email
	m.account.Password = password
	return response, nil
}

func (m *Manager) promptCredentials(email, password string) (string, string, error) {
	m.print("Authentication required.")
	reader := bufio.NewReader(m.options.Input)
	if email == "" {
		fmt.Fprint(m.options.Output, "Email: ")
		value, err := reader.ReadString('\n')
		if err != nil && strings.TrimSpace(value) == "" {
			return email, password, fmt.Errorf("read email: %w", err)
		}
		email = strings.TrimSpace(value)
	}
	if password == "" {
		value, err := m.readSecret(reader, "Password: ")
		if err != nil {
			return email, password, fmt.Errorf("read password: %w", err)
		}
		password = value
	}
	return email, password, nil
}

func (m *Manager) readSecret(reader *bufio.Reader, prompt string) (string, error) {
	fmt.Fprint(m.options.Output, prompt)
	if file, ok := m.options.Input.(*os.File); ok && term.IsTerminal(int(file.Fd())) {
		secret, err := term.ReadPassword(int(file.Fd()))
		fmt.Fprintln(m.options.Output)
		if err != nil {
			return "", err
		}
		return string(secret), nil
	}
	value, err := reader.ReadString('\n')
	if err != nil && strings.TrimSpace(value) == "" {
		return "", err
	}
	return strings.TrimSuffix(strings.TrimSuffix(value, "\n"), "\r"), nil
}

func (m *Manager) updateAccountFromToken(response *api.LoginResponse, usingSavedToken bool) {
	sameAccount := usingSavedToken
	email := strings.TrimSpace(response.User.Email)
	savedEmail := strings.TrimSpace(m.account.Email)
	switch {
	case response.User.ID > 0 && m.account.UserID > 0:
		sameAccount = response.User.ID == m.account.UserID
	case email != "" && savedEmail != "":
		sameAccount = strings.EqualFold(email, savedEmail)
	}
	if !sameAccount {
		m.account.Email = ""
		m.account.Password = ""
		m.account.UserID = 0
	}
	m.updateAccountFromLogin(response)
}

func (m *Manager) updateAccountFromLogin(response *api.LoginResponse) {
	if response == nil || m.account == nil {
		return
	}
	if email := strings.TrimSpace(response.User.Email); email != "" {
		m.account.Email = email
	}
	if m.options.Password != "" {
		m.account.Password = m.options.Password
	}
	m.account.UserToken = response.UserAuthToken
	if m.client == nil {
		m.account.TokenAppID = ""
		m.account.TokenAppSecret = ""
	} else {
		m.account.TokenAppID = m.client.AppID
		m.account.TokenAppSecret = m.client.AppSecret
	}
	if response.User.ID > 0 {
		m.account.UserID = response.User.ID
	}
}

func (m *Manager) clearToken() {
	if m.account != nil {
		m.account.UserToken = ""
		m.account.TokenAppID = ""
		m.account.TokenAppSecret = ""
	}
	if m.client != nil {
		m.client.SetUserToken("")
	}
}

func (m *Manager) newClient(appID, appSecret string) (*api.Client, error) {
	client, err := m.deps.NewClient(appID, appSecret)
	if err != nil {
		return nil, err
	}
	if client == nil {
		return nil, fmt.Errorf("client factory returned nil")
	}
	return client, nil
}

func (m *Manager) print(message string) {
	if !m.options.Quiet {
		fmt.Fprintln(m.options.Output, message)
	}
}

func secretCandidateValues(candidates []api.SecretCandidate) []string {
	values := make([]string, 0, len(candidates))
	for _, candidate := range candidates {
		values = append(values, candidate.Value)
	}
	return values
}
