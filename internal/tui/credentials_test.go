package tui

import (
	"fmt"
	"strings"
	"testing"

	"github.com/gdamore/tcell/v2"

	"github.com/WenqiOfficial/qobuz-dl-go/internal/api"
	"github.com/WenqiOfficial/qobuz-dl-go/internal/auth"
	"github.com/WenqiOfficial/qobuz-dl-go/internal/config"
)

func TestLoginResponseErrorIdentifiesStep(t *testing.T) {
	ui := &app{}
	popup := ui.credentials(auth.Options{}, manualLogin, nil)
	for endpoint, step := range map[string]string{"track/getFileUrl": "应用验证", "user/login": "登录"} {
		err := &api.StatusError{Endpoint: endpoint, Code: 200, Kind: api.ErrorKindInvalidResponse, Message: "private response"}
		popup.credentialError(fmt.Errorf("wrapped: %w", err), chinese)
		if popup.note != step+"响应异常 · HTTP 200" {
			t.Fatalf("wrong feedback for %s", endpoint)
		}
	}
}

func TestEmailAdvancedOptions(t *testing.T) {
	screen := tcell.NewSimulationScreen("UTF-8")
	if err := screen.Init(); err != nil {
		t.Fatal(err)
	}
	defer screen.Fini()
	ui := &app{screen: screen, language: english}
	ui.push(home)
	ui.signIn("", nil)
	ui.activate(1)
	key := func(k tcell.Key) { ui.key(tcell.NewEventKey(k, 0, tcell.ModNone)) }
	typeText := func(s string) {
		for _, r := range s {
			ui.key(tcell.NewEventKey(tcell.KeyRune, r, tcell.ModNone))
		}
	}
	typeText(" listener@example.com ")
	key(tcell.KeyEnter)
	typeText(" my-pass ")
	if options, ok := ui.loginOptions(); !ok || options.Email != "listener@example.com" ||
		options.Password != " my-pass " || options.AppID != "" || options.AppSecret != "" {
		t.Fatal("default login should keep password whitespace and use automatic app credentials")
	}
	key(tcell.KeyTab)
	key(tcell.KeyEnter)
	typeText("123456789")
	if options, ok := ui.loginOptions(); !ok || options.AppID != "123456789" || options.AppSecret != "" {
		t.Fatal("could not pin just the App ID")
	}
	key(tcell.KeyTab)
	typeText("my-secret")
	for _, size := range [][2]int{{26, 9}, {40, 13}, {80, 24}} {
		screen.SetSize(size[0], size[1])
		ui.draw()
		var text strings.Builder
		for y := 0; y < size[1]; y++ {
			for x := 0; x < size[0]; x++ {
				r, _, _, _ := screen.GetContent(x, y)
				text.WriteRune(r)
			}
		}
		if strings.Contains(text.String(), "my-secret") || strings.Contains(text.String(), "my-pass") ||
			!strings.Contains(text.String(), "App Secret") || !strings.Contains(text.String(), "Verify and sign in") {
			t.Fatalf("form leaked credentials or clipped an essential control at %v", size)
		}
	}
	ui.popup.credentialError(api.ErrInvalidSecret, english)
	if ui.popup.form.focus != secretField || !ui.popup.field.selected {
		t.Fatal("invalid secret should be selected for replacement")
	}
	typeText("replacement")
	if options, ok := ui.loginOptions(); !ok || options.AppSecret != "replacement" ||
		options.AppID != "123456789" || options.Password != " my-pass " {
		t.Fatal("correcting an app secret lost the other fields")
	}
	ui.popup.credentialError(api.ErrBadCredentials, english)
	if _, ok := ui.loginOptions(); ok || ui.popup.form.focus != passwordField || ui.popup.form.secret.value() != "replacement" {
		t.Fatal("bad password should require a new password and keep the app credentials")
	}
}

func TestEmailPasswordReuseStaysWithOriginalAddress(t *testing.T) {
	ui := &app{user: config.Account{Email: "listener@example.com", Password: "saved"}}
	for _, password := range []string{"", "from-startup"} {
		ui.popup = ui.credentials(auth.Options{Email: ui.user.Email, Password: password}, manualLogin, nil)
		if _, ok := ui.loginOptions(); !ok || len(ui.popup.form.password.text) != 0 {
			t.Fatal("re-login should support the original password without filling the editor")
		}
		ui.popup.form.email = newEditor("other@example.com", false)
		if _, ok := ui.loginOptions(); ok || ui.popup.form.focus != passwordField {
			t.Fatal("password followed the wrong email address")
		}
	}
}

func TestKeepPendingAppSeparateFromActiveSession(t *testing.T) {
	ui := &app{client: &api.Client{}, user: config.Account{AppID: "working", UserToken: "saved", TokenAppID: "working"}}
	opts := auth.Options{AppID: "candidate", AppSecret: "unverified"}
	origin := ui.credentials(opts, manageApp, nil)
	ui.confirmPendingApp(origin, opts, api.ErrInvalidResponse)
	ui.activate(0)
	if id, _ := ui.pendingApp(); ui.popup != origin || id != "" {
		t.Fatal("default action should return to the same form without changes")
	}
	ui.confirmPendingApp(origin, opts, api.ErrInvalidSecret)
	ui.activate(1)
	if ui.user.AppID != "working" || ui.user.TokenAppID != "working" || ui.user.UserToken != "saved" ||
		ui.client == nil || ui.user.PendingAppID != "" || ui.user.PendingAppSecret != "" {
		t.Fatal("unverified app changed the active session or the account to save")
	}
	for _, mode := range []loginMode{manualLogin, tokenLogin, manageApp} {
		form := ui.credentials(auth.Options{}, mode, nil).form
		if !form.expanded || form.appID.value() != "candidate" || form.secret.value() != "unverified" {
			t.Fatal("pending app not offered for interactive verification")
		}
	}
	if form := ui.credentials(auth.Options{AppID: "explicit"}, manualLogin, nil).form; form.appID.value() != "explicit" || form.secret.value() != "" {
		t.Fatal("a draft must not override explicit options")
	}
}

func TestTemporaryDraftPreservesSavedDraft(t *testing.T) {
	ui := &app{user: config.Account{UserToken: "saved", PendingAppID: "on-disk", PendingAppSecret: "saved-draft"}}
	load := func(options auth.Options) *auth.Manager {
		t.Helper()
		manager := ui.manager(options)
		if err := manager.LoadAccount(); err != nil {
			t.Fatal(err)
		}
		return manager
	}
	// Accepting a temporary session consumes the draft only in its own copy.
	prepared := load(ui.withPendingApp(auth.Options{Token: "temporary"}))
	ui.consumePendingApp(prepared.Account())
	ui.useSession(prepared, false)
	opts := auth.Options{AppID: "candidate", AppSecret: "unverified", Save: true}
	ui.confirmPendingApp(ui.credentials(opts, manageApp, nil), opts, api.ErrInvalidSecret)
	ui.activate(1)
	for _, options := range []auth.Options{{}, {AppID: "registered", AppSecret: "oauth-secret"}} {
		if got := load(options).Account(); got.PendingAppID != "on-disk" || got.PendingAppSecret != "saved-draft" {
			t.Fatal("restore or browser sign-in would overwrite the saved draft")
		}
	}
	got := load(ui.withPendingApp(auth.Options{Token: "new"})).Account()
	if got.PendingAppID != "candidate" || got.PendingAppSecret != "unverified" {
		t.Fatal("explicit login lost the draft needed for signed-in verification")
	}
	ui.consumePendingApp(got)
	if got.PendingAppID != "on-disk" || got.PendingAppSecret != "saved-draft" {
		t.Fatal("accepting the temporary draft should preserve the unrelated saved draft")
	}
}

func TestKeepPendingAppPreservesStartupFlags(t *testing.T) {
	ui := &app{options: auth.Options{AppID: "startup", AppSecret: "startup-secret"}}
	opts := auth.Options{AppID: "candidate", AppSecret: "unverified"}
	ui.confirmPendingApp(ui.credentials(opts, manageApp, nil), opts, api.ErrInvalidSecret)
	ui.activate(1)
	form := ui.credentials(ui.options, manualLogin, nil).form
	if form.appID.value() != "startup" || form.secret.value() != "startup-secret" {
		t.Fatal("keeping a draft discarded the startup app credentials")
	}
}

func TestStartupPasswordEscapePreservesAction(t *testing.T) {
	screen := tcell.NewSimulationScreen("UTF-8")
	if err := screen.Init(); err != nil {
		t.Fatal(err)
	}
	defer screen.Fini()
	ui := &app{screen: screen, options: auth.Options{Email: "listener@example.com"}}
	ui.push(home)
	resumed := false
	ui.withLogin(func() { resumed = true })
	escape := tcell.NewEventKey(tcell.KeyEscape, 0, tcell.ModNone)
	ui.key(escape)
	if ui.popup == nil || ui.popup.title != ui.tr("登录 Qobuz") || resumed {
		t.Fatal("Esc from the password prompt should offer another sign-in method")
	}
	ui.activate(0)
	if ui.popup.form.mode != tokenLogin || ui.popup.form.next == nil {
		t.Fatal("switching login method lost the pending action")
	}
	ui.popup.form.next()
	if !resumed {
		t.Fatal("the original action did not resume")
	}
	ui.back()
	ui.back()
	ui.push(account)
	ui.activate(0)
	ui.key(escape)
	if ui.popup != nil || ui.current().page != account {
		t.Fatal("Esc from account sign-in should return directly to the account page")
	}
}
