package tui

import (
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/gdamore/tcell/v2"

	"github.com/WenqiOfficial/qobuz-dl-go/internal/api"
	"github.com/WenqiOfficial/qobuz-dl-go/internal/auth"
)

type credentialControl int

const (
	tokenField credentialControl = iota
	advancedOptions
	appIDField
	secretField
	submitForm
)

type credentialForm struct {
	mode     loginMode
	options  auth.Options
	next     func()
	token    *editor
	appID    *editor
	secret   *editor
	expanded bool
	focus    credentialControl
}

func (ui *app) credentials(options auth.Options, mode loginMode, next func()) *dialog {
	form := &credentialForm{
		mode: mode, options: options, next: next,
		token: newEditor(options.Token, true), appID: newEditor(options.AppID, false),
		secret:   newEditor(options.AppSecret, true),
		expanded: mode != tokenLogin || options.AppID != "" || options.AppSecret != "",
	}
	popup := &dialog{title: ui.tr("应用凭证"), form: form}
	switch mode {
	case tokenLogin:
		popup.title = ui.tr("Token 登录")
	case browserLogin:
		popup.title = ui.tr("浏览器登录 · OAuth")
	}
	if mode == tokenLogin || mode == browserLogin {
		popup.onBack = func() { ui.signIn("", next) }
	}
	popup.focusControl(form.controls()[0])
	return popup
}

func (form *credentialForm) controls() []credentialControl {
	if form.mode != tokenLogin {
		return []credentialControl{appIDField, secretField, submitForm}
	}
	if !form.expanded {
		return []credentialControl{tokenField, advancedOptions, submitForm}
	}
	return []credentialControl{tokenField, advancedOptions, appIDField, secretField, submitForm}
}

func (form *credentialForm) input(control credentialControl) *editor {
	switch control {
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
		if popup.form.focus == advancedOptions {
			popup.toggleAdvanced()
		} else {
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
	options := form.options
	options.AppID, options.AppSecret = form.appID.value(), form.secret.value()
	if form.mode == tokenLogin {
		options.Token = form.token.value()
		if options.Token == "" {
			popup.invalidField(tokenField, ui.tr("请输入 User Token"))
			return
		}
	}
	if options.AppID == "" && form.mode == browserLogin {
		popup.invalidField(appIDField, ui.tr("请输入匹配的 App ID"))
		return
	}
	if form.mode == browserLogin && options.AppSecret == "" && (options.AppID != ui.user.AppID || ui.user.AppSecret == "") {
		popup.invalidField(secretField, ui.tr("请输入已注册应用的 App Secret"))
		return
	}
	if ui.needsPassword(options) {
		ui.password(options, form.next)
		return
	}
	ui.authenticate(options, form.mode, form.next)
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
		popup.note = lang.explain(err)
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
