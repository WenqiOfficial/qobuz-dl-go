package tui

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/gdamore/tcell/v2"

	"github.com/WenqiOfficial/qobuz-dl-go/internal/api"
	"github.com/WenqiOfficial/qobuz-dl-go/internal/auth"
	"github.com/WenqiOfficial/qobuz-dl-go/internal/config"
)

type credentialControl int

const (
	tokenField credentialControl = iota
	emailField
	passwordField
	advancedOptions
	appIDField
	secretField
	submitForm
)

type credentialForm struct {
	mode          loginMode
	options       auth.Options
	next          func()
	token         *editor
	email         *editor
	password      *editor
	reusePassword bool
	appID         *editor
	secret        *editor
	expanded      bool
	focus         credentialControl
}

type appDraft struct {
	id, secret string
}

func (ui *app) pendingApp() (string, string) {
	if draft := ui.temporaryApp; draft != nil {
		return draft.id, draft.secret
	}
	return ui.user.PendingAppID, ui.user.PendingAppSecret
}

func (ui *app) withPendingApp(options auth.Options) auth.Options {
	if id, secret := ui.pendingApp(); id != "" && options.AppID == "" && options.AppSecret == "" {
		options.AppID, options.AppSecret = id, secret
	}
	return options
}

func (ui *app) consumePendingApp(account *config.Account) {
	if ui.temporaryApp != nil {
		// The temporary draft superseded the saved one only for this attempt.
		account.PendingAppID, account.PendingAppSecret = ui.user.PendingAppID, ui.user.PendingAppSecret
		ui.temporaryApp = nil
		return
	}
	account.PendingAppID, account.PendingAppSecret = "", ""
}

func (ui *app) credentials(options auth.Options, mode loginMode, next func()) *dialog {
	if mode == manualLogin || mode == tokenLogin || mode == manageApp {
		options = ui.withPendingApp(options)
	}
	form := &credentialForm{
		mode: mode, options: options, next: next,
		appID:    newEditor(options.AppID, false),
		secret:   newEditor(options.AppSecret, true),
		expanded: options.AppID != "" || options.AppSecret != "",
	}
	popup := &dialog{title: ui.tr("应用凭证"), form: form}
	switch mode {
	case manualLogin:
		popup.title = ui.tr("邮箱和密码")
		form.email = newEditor(options.Email, false)
		form.password = newEditor("", true)
		form.reusePassword = options.Email != "" && !ui.needsPassword(options)
	case tokenLogin:
		popup.title = ui.tr("Token 登录")
		form.token = newEditor(options.Token, true)
	case browserLogin:
		popup.title = ui.tr("浏览器登录 · OAuth")
	}
	if mode == tokenLogin || mode == browserLogin {
		popup.onBack = func() { ui.signIn("", next) }
	}
	if mode == manualLogin && options.Email != "" {
		popup.focusControl(passwordField)
	} else {
		popup.focusControl(form.controls()[0])
	}
	return popup
}

func (form *credentialForm) controls() []credentialControl {
	var controls []credentialControl
	switch form.mode {
	case manualLogin:
		controls = []credentialControl{emailField, passwordField, advancedOptions}
	case tokenLogin:
		controls = []credentialControl{tokenField, advancedOptions}
	}
	if len(controls) == 0 || form.expanded {
		controls = append(controls, appIDField, secretField)
	}
	return append(controls, submitForm)
}

// A password supplied at startup or stored on disk is never copied into
// the editor. Only offer it for the address that opened this form.
func (form *credentialForm) canReusePassword() bool {
	return form.reusePassword && strings.EqualFold(form.email.value(), strings.TrimSpace(form.options.Email))
}

func (form *credentialForm) input(control credentialControl) *editor {
	switch control {
	case emailField:
		return form.email
	case passwordField:
		return form.password
	case tokenField:
		return form.token
	case appIDField:
		return form.appID
	case secretField:
		return form.secret
	}
	return nil
}

func (popup *dialog) focusControl(control credentialControl) {
	popup.form.focus = control
	popup.field = popup.form.input(control)
}

func (popup *dialog) moveControl(delta int) {
	controls := popup.form.controls()
	for index, control := range controls {
		if control == popup.form.focus {
			popup.focusControl(controls[(index+delta+len(controls))%len(controls)])
			return
		}
	}
}

func (ui *app) credentialKey(event *tcell.EventKey) {
	popup := ui.popup
	switch event.Key() {
	case tcell.KeyUp, tcell.KeyBacktab:
		popup.moveControl(-1)
	case tcell.KeyDown, tcell.KeyTab:
		popup.moveControl(1)
	case tcell.KeyEnter:
		switch popup.form.focus {
		case advancedOptions:
			popup.toggleAdvanced()
		case emailField:
			if popup.form.email.value() == "" {
				popup.invalidField(emailField, ui.tr("请输入邮箱"))
			} else {
				popup.focusControl(passwordField)
			}
		default:
			ui.submitCredentials()
		}
	default:
		if popup.field != nil {
			switch event.Key() {
			case tcell.KeyRune, tcell.KeyBackspace, tcell.KeyBackspace2, tcell.KeyDelete, tcell.KeyCtrlU:
				popup.note = ""
			}
			ui.edit(event)
		} else if event.Rune() == ' ' {
			if popup.form.focus == advancedOptions {
				popup.toggleAdvanced()
			} else {
				ui.submitCredentials()
			}
		}
	}
}

func (popup *dialog) toggleAdvanced() {
	popup.form.expanded = !popup.form.expanded
	popup.focusControl(advancedOptions)
	if popup.form.expanded {
		popup.focusControl(appIDField)
	}
}

func (field *editor) value() string {
	return strings.TrimSpace(string(field.text))
}

func (ui *app) submitCredentials() {
	popup := ui.popup
	if time.Now().Before(popup.deadline) {
		return
	}
	popup.note = ""
	form := popup.form
	options, ok := ui.loginOptions()
	if ok {
		ui.authenticate(options, form.mode, form.next)
	}
}

func (ui *app) loginOptions() (auth.Options, bool) {
	popup := ui.popup
	form := popup.form
	options := form.options
	options.AppID, options.AppSecret = form.appID.value(), form.secret.value()
	switch form.mode {
	case manualLogin:
		options.Email = form.email.value()
		if options.Email == "" {
			popup.invalidField(emailField, ui.tr("请输入邮箱"))
			return auth.Options{}, false
		}
		if len(form.password.text) > 0 {
			options.Password = string(form.password.text)
		} else if !form.canReusePassword() {
			popup.invalidField(passwordField, ui.tr("请输入密码"))
			return auth.Options{}, false
		}
	case tokenLogin:
		options.Token = form.token.value()
		if options.Token == "" {
			popup.invalidField(tokenField, ui.tr("请输入 User Token"))
			return auth.Options{}, false
		}
	case browserLogin:
		if options.AppID == "" {
			popup.invalidField(appIDField, ui.tr("请输入匹配的 App ID"))
			return auth.Options{}, false
		}
		if options.AppSecret == "" && (options.AppID != ui.user.AppID || ui.user.AppSecret == "") {
			popup.invalidField(secretField, ui.tr("请输入已注册应用的 App Secret"))
			return auth.Options{}, false
		}
	}
	return options, true
}

// Offer to keep only the user's input. A failed check must not make the
// attempted client or its unverified credentials the active session.
func (ui *app) confirmPendingApp(origin *dialog, options auth.Options, err error) {
	if errors.Is(err, context.Canceled) || options.AppID == "" && options.AppSecret == "" {
		return
	}
	id := options.AppID
	if id == "" {
		id = ui.user.AppID
	}
	if id == "" {
		return
	}
	save := options.Save && !ui.readError && (ui.persist || !ui.hasAccount())
	action := ui.tr("仍然保存")
	if !save {
		action = ui.tr("仅本次保留")
	}
	back := func() { ui.popup = origin }
	ui.choose(ui.tr("应用凭证待验证"), ui.explainAuth(err),
		row{ui.tr("返回修改"), "", back},
		row{action, "", func() {
			if save {
				if err := config.SavePendingApp(id, options.AppSecret); err != nil {
					back()
					origin.note = ui.tr("保存失败，请检查账户文件权限")
					return
				}
				ui.user.PendingAppID, ui.user.PendingAppSecret = id, options.AppSecret
				ui.temporaryApp = nil
			} else {
				ui.temporaryApp = &appDraft{id: id, secret: options.AppSecret}
			}
			if !ui.hasAccount() {
				ui.check = accountCheck{}
			}
			if save {
				ui.notify(ui.tr("已保存，登录时重新验证"))
			} else {
				ui.notify(ui.tr("仅本次保留，登录时重新验证"))
			}
		}})
	ui.popup.onBack = back
}

func (popup *dialog) invalidField(control credentialControl, note string) {
	if control == appIDField || control == secretField {
		popup.form.expanded = true
	}
	popup.focusControl(control)
	popup.field.selected = len(popup.field.text) > 0
	popup.note = note
}

func (popup *dialog) credentialError(err error, lang language) {
	switch {
	case popup.form.mode == manualLogin && (errors.Is(err, api.ErrBadCredentials) || errors.Is(err, auth.ErrLoginRequired)):
		popup.form.options.Password = ""
		popup.form.reusePassword = false
		popup.form.password = newEditor("", true)
		popup.invalidField(passwordField, lang.explain(err))
	case errors.Is(err, api.ErrAppIDRejected):
		popup.invalidField(appIDField, lang.tr("App ID 不匹配"))
	case errors.Is(err, api.ErrInvalidSecret), errors.Is(err, auth.ErrOAuthApp):
		popup.invalidField(secretField, lang.tr("App Secret 验证失败"))
	case errors.Is(err, api.ErrTokenInvalid), errors.Is(err, auth.ErrLoginRequired):
		if popup.form.mode == tokenLogin {
			popup.invalidField(tokenField, lang.tr("Token 未通过验证，请核对 Token 和 App ID"))
		} else if popup.form.mode == manageApp {
			popup.note = lang.tr("当前 Token 未通过验证，请重新登录")
		} else {
			popup.note = lang.explain(err)
		}
	default:
		popup.note = lang.explainAuth(err)
		var response *api.StatusError
		if errors.Is(err, api.ErrRateLimited) && errors.As(err, &response) && response.RetryAfter != nil && *response.RetryAfter > 0 {
			popup.deadline = time.Now().Add(*response.RetryAfter)
			popup.note = ""
		}
	}
}

func (popup *dialog) formStatus(lang language) string {
	if !popup.deadline.IsZero() {
		if delay := time.Until(popup.deadline); delay > 0 {
			return fmt.Sprintf(lang.tr("限流 · %d 秒后重试"), 1+(delay-1)/time.Second)
		}
		popup.deadline = time.Time{}
	}
	return popup.note
}
