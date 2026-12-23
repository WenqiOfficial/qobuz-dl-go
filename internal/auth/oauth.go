package auth

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"runtime"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/WenqiOfficial/qobuz-dl-go/internal/api"
	"github.com/WenqiOfficial/qobuz-dl-go/internal/config"
)

const OAuthTimeout = 5 * time.Minute

var (
	ErrOAuthApp      = errors.New("browser login requires a registered App ID and App Secret (--app-id and --app-secret or QOBUZ_OAUTH_APP_ID and QOBUZ_OAUTH_APP_SECRET)")
	ErrOAuthRedirect = errors.New("QOBUZ_OAUTH_REDIRECT_URL must be a loopback URL such as http://127.0.0.1:8765/oauth/callback")
	ErrOAuthListen   = errors.New("cannot listen on the OAuth callback port")
	ErrOAuthBrowser  = errors.New("could not open the default browser")
	ErrOAuthDenied   = errors.New("browser authorization was declined")
)

type oauthConfig struct {
	redirect   *url.URL
	privateKey string
}

func (options Options) OAuthApp() (string, string) {
	appID, secret := strings.TrimSpace(options.AppID), strings.TrimSpace(options.AppSecret)
	if appID == "" && secret == "" {
		appID = strings.TrimSpace(os.Getenv("QOBUZ_OAUTH_APP_ID"))
		secret = strings.TrimSpace(os.Getenv("QOBUZ_OAUTH_APP_SECRET"))
	}
	return appID, secret
}

func (m *Manager) PrepareOAuth(ctx context.Context) (*api.Client, *config.Account, error) {
	if m.options.Email != "" || m.options.Password != "" || m.options.Token != "" {
		return nil, nil, errors.New("--oauth cannot be combined with --email, --password or --token")
	}
	m.options.AppID, m.options.AppSecret = m.options.OAuthApp()
	if m.options.AppID == "" {
		return nil, nil, ErrOAuthApp
	}
	browser := &oauthConfig{
		privateKey: strings.TrimSpace(os.Getenv("QOBUZ_OAUTH_PRIVATE_KEY")),
	}
	if raw := strings.TrimSpace(os.Getenv("QOBUZ_OAUTH_REDIRECT_URL")); raw != "" {
		target, err := callbackURL(raw)
		if err != nil {
			return nil, nil, err
		}
		browser.redirect = target
	}
	ctx, cancel := context.WithTimeout(ctx, OAuthTimeout)
	defer cancel()
	if m.options.AppSecret == "" {
		if err := m.loadAccount(); err != nil {
			return nil, nil, fmt.Errorf("load account: %w", err)
		}
		if m.options.AppID != m.account.AppID || strings.TrimSpace(m.account.AppSecret) == "" {
			return nil, nil, ErrOAuthApp
		}
		m.options.AppSecret = m.account.AppSecret
	}
	client, account, err := m.prepare(ctx, browser)
	if errors.Is(err, context.DeadlineExceeded) {
		return nil, nil, fmt.Errorf("browser login timed out: %w", err)
	}
	return client, account, err
}

func (m *Manager) loginWithBrowser(ctx context.Context, browser oauthConfig) error {
	var randomBytes [32]byte
	rand.Read(randomBytes[:])
	verifier := base64.RawURLEncoding.EncodeToString(randomBytes[:])
	digest := sha256.Sum256([]byte(verifier))
	if m.options.AllowPrompt {
		fmt.Fprintln(m.options.Output, "Complete sign-in in your browser within 5 minutes. Press Ctrl+C to cancel.")
	}
	code, err := browser.authorize(ctx, m.client.AppID, base64.RawURLEncoding.EncodeToString(digest[:]), m.deps.OpenBrowser)
	if err != nil {
		return err
	}
	client := m.client.WithContext(ctx)
	token, err := client.ExchangeOAuthCode(code, browser.privateKey, verifier)
	if err != nil {
		return fmt.Errorf("exchange authorization code: %w", err)
	}
	response, err := client.LoginWithToken(token)
	if err != nil {
		return fmt.Errorf("validate browser session: %w", err)
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	m.client.SetUserToken(response.UserAuthToken)
	m.updateAccountFromToken(response, false)
	m.state = StateTokenValid
	return nil
}

func callbackURL(raw string) (*url.URL, error) {
	target, err := url.Parse(raw)
	if err != nil || target.Scheme != "http" || target.Hostname() != "127.0.0.1" ||
		target.User != nil || target.Path == "" || target.RawQuery != "" || target.ForceQuery || strings.Contains(raw, "#") {
		return nil, ErrOAuthRedirect
	}
	port, err := strconv.ParseUint(target.Port(), 10, 16)
	if err != nil || port == 0 || target.Port() != strconv.FormatUint(port, 10) {
		return nil, ErrOAuthRedirect
	}
	return target, nil
}

type authorization struct {
	code string
	err  error
}

func (browser oauthConfig) authorize(ctx context.Context, appID, challenge string, open func(string) error) (string, error) {
	state := rand.Text()
	target := browser.redirect
	if target == nil {
		target = &url.URL{Scheme: "http", Host: "127.0.0.1:0", Path: "/oauth/callback/" + state}
	}
	listener, err := net.Listen("tcp4", target.Host)
	if err != nil {
		return "", ErrOAuthListen
	}
	defer listener.Close()
	target.Host = listener.Addr().String()
	result := make(chan authorization, 1)
	var received atomic.Bool
	handler := http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		writer.Header().Set("Cache-Control", "no-store")
		writer.Header().Set("Referrer-Policy", "no-referrer")
		writer.Header().Set("Content-Type", "text/plain; charset=utf-8")
		if request.Method != http.MethodGet || request.Host != target.Host || request.URL.EscapedPath() != target.EscapedPath() {
			http.NotFound(writer, request)
			return
		}
		params, err := url.ParseQuery(request.URL.RawQuery)
		requireState := browser.redirect != nil || params.Has("state")
		if err != nil || len(params["state"]) > 1 || (requireState && params.Get("state") != state) {
			http.Error(writer, "Invalid login session.", http.StatusBadRequest)
			return
		}
		codes := append(params["code"], params["code_autorisation"]...)
		var reply authorization
		switch {
		case params.Has("error") && len(codes) == 0:
			reply.err = ErrOAuthDenied
		case !params.Has("error") && len(codes) == 1 && strings.TrimSpace(codes[0]) != "":
			reply.code = codes[0]
		default:
			http.Error(writer, "Invalid authorization response.", http.StatusBadRequest)
			return
		}
		if !received.CompareAndSwap(false, true) {
			http.Error(writer, "Login already received.", http.StatusGone)
			return
		}
		writer.Header().Set("Content-Type", "text/html; charset=utf-8")
		writer.Header().Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; frame-ancestors 'none'")
		fmt.Fprint(writer, returnToTerminal)
		result <- reply
	})
	server := &http.Server{
		Handler: handler, ReadHeaderTimeout: 5 * time.Second, WriteTimeout: 5 * time.Second,
		MaxHeaderBytes: 16 << 10,
	}
	defer server.Close()
	failures := make(chan error, 2)
	go func() {
		if err := server.Serve(listener); err != nil && !errors.Is(err, http.ErrServerClosed) {
			failures <- ErrOAuthListen
		}
	}()
	params := url.Values{
		"ext_app_id":            {appID},
		"redirect_url":          {target.String()},
		"state":                 {state},
		"code_challenge":        {challenge},
		"code_challenge_method": {"S256"},
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}
	go func() {
		if err := open("https://www.qobuz.com/signin/oauth?" + params.Encode()); err != nil {
			failures <- ErrOAuthBrowser
		}
	}()
	select {
	case <-ctx.Done():
		return "", ctx.Err()
	case err := <-failures:
		return "", err
	case reply := <-result:
		drain, cancel := context.WithTimeout(ctx, time.Second)
		defer cancel()
		server.Shutdown(drain)
		return reply.code, reply.err
	}
}

const returnToTerminal = `<!doctype html>
<html lang="zh-CN"><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1">
<title>Qobuz DL Go</title>
<style>
body{background:#0a101c;color:#f1f6fc;font:16px system-ui;display:grid;place-items:center;margin:0;min-height:100vh}
main{padding:2rem}strong{color:#58e7c5;letter-spacing:.13em}h1{font-size:1.6rem}p{color:#a2b6ce}
</style>
<main><strong>◉ QOBUZ DL GO</strong><h1>请返回终端查看登录结果</h1><p>可以关闭此标签页了。</p></main></html>`

func openBrowser(target string) error {
	var command *exec.Cmd
	switch runtime.GOOS {
	case "windows":
		command = exec.Command("rundll32.exe", "url.dll,FileProtocolHandler", target)
	case "darwin":
		command = exec.Command("open", target)
	default:
		command = exec.Command("xdg-open", target)
	}
	for _, entry := range os.Environ() {
		if !strings.HasPrefix(strings.ToUpper(entry), "QOBUZ_OAUTH_") {
			command.Env = append(command.Env, entry)
		}
	}
	return command.Run()
}
