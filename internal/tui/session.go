package tui

import (
	"context"
	"errors"
	"fmt"
	"math"
	"os"
	"strings"
	"time"

	"github.com/WenqiOfficial/qobuz-dl-go/internal/api"
	"github.com/WenqiOfficial/qobuz-dl-go/internal/auth"
	"github.com/WenqiOfficial/qobuz-dl-go/internal/config"
)

type loginMode int

const (
	restoreLogin loginMode = iota
	manualLogin
	tokenLogin
	browserLogin
	manageApp
)

func (lang language) explainAuth(err error) string {
	var status *api.StatusError
	if errors.Is(err, api.ErrInvalidResponse) && errors.As(err, &status) {
		switch status.Endpoint {
		case "track/getFileUrl":
			return fmt.Sprintf(lang.tr("应用验证响应异常 · HTTP %d"), status.Code)
		case "user/login":
			return fmt.Sprintf(lang.tr("登录响应异常 · HTTP %d"), status.Code)
		}
	}
	return lang.explain(err)
}

func (lang language) explain(err error) string {
	var fileError *os.PathError
	switch {
	case errors.As(err, &fileError):
		return lang.tr("文件写入失败")
	case errors.Is(err, auth.ErrOAuthApp):
		return lang.tr("请配置已注册的 App ID 和 App Secret")
	case errors.Is(err, auth.ErrOAuthRedirect):
		return lang.tr("OAuth 回调地址无效")
	case errors.Is(err, auth.ErrOAuthListen):
		return lang.tr("无法监听本机回调端口")
	case errors.Is(err, auth.ErrOAuthBrowser):
		return lang.tr("无法打开默认浏览器")
	case errors.Is(err, auth.ErrOAuthDenied):
		return lang.tr("浏览器授权已取消")
	case errors.Is(err, context.DeadlineExceeded):
		return lang.tr("请求超时，请重试")
	case errors.Is(err, api.ErrRateLimited):
		var status *api.StatusError
		if errors.As(err, &status) && status.RetryAfter != nil {
			return fmt.Sprintf(lang.tr("请求过于频繁，%.0f 秒后重试"), math.Ceil(status.RetryAfter.Seconds()))
		}
		return lang.tr("请求过于频繁，请稍后重试")
	case errors.Is(err, api.ErrAppIDRejected):
		return lang.tr("账户与 App ID 不匹配")
	case errors.Is(err, api.ErrInvalidSecret):
		return lang.tr("应用凭证验证失败")
	case errors.Is(err, api.ErrBadCredentials):
		return lang.tr("邮箱或密码错误")
	case errors.Is(err, api.ErrTokenInvalid):
		return lang.tr("Token 验证未通过")
	case errors.Is(err, auth.ErrLoginRequired):
		return lang.tr("需要重新登录")
	case errors.Is(err, api.ErrForbidden):
		return lang.tr("账户或所在地区无权访问")
	case errors.Is(err, api.ErrTransient):
		return lang.tr("服务暂时不可用，请稍后重试")
	case errors.Is(err, api.ErrNotFound):
		return lang.tr("找不到该资源")
	case errors.Is(err, api.ErrInvalidResponse):
		return lang.tr("服务返回的数据格式异常")
	case errors.Is(err, context.Canceled):
		return lang.tr("已取消")
	default:
		var status *api.StatusError
		if errors.As(err, &status) {
			return fmt.Sprintf(lang.tr("服务器拒绝请求 · HTTP %d"), status.Code)
		}
		return lang.tr("连接失败，请检查网络或代理")
	}
}

func (ui *app) sessionLabel() string {
	switch {
	case ui.options.Email != "" || ui.options.Token != "":
		return ui.tr("待登录")
	case ui.check.token == expiredToken:
		return ui.identity() + ui.tr(" · 需重新登录")
	case ui.client != nil && !ui.persist:
		return ui.identity() + ui.tr(" · 临时登录")
	case ui.client != nil:
		return ui.identity() + ui.tr(" · 已登录")
	case ui.readError:
		return ui.tr("账户文件异常")
	case ui.hasAccount() && !ui.persist:
		return ui.identity() + ui.tr(" · 本次会话")
	case ui.hasAccount():
		return ui.identity() + ui.tr(" · 已保存")
	default:
		return ui.tr("未登录")
	}
}

func (ui *app) manager(options auth.Options) *auth.Manager {
	snapshot := ui.user
	// Only the explicit sign-in that selected this draft needs to verify it
	// after login. Never carry it into browser or background session saves.
	if draft := ui.temporaryApp; draft != nil && (options.Email != "" || options.Token != "") &&
		options.AppID == draft.id && options.AppSecret == draft.secret {
		snapshot.PendingAppID, snapshot.PendingAppSecret = draft.id, draft.secret
	}
	options.Save = false
	options.DisableProxySite = options.DisableProxySite || ui.prefs.NoCDN
	return auth.NewManagerWithDependencies(options, auth.Dependencies{
		LoadAccount: func() (*config.Account, error) { return &snapshot, nil },
	})
}

func (ui *app) wait(title string, work func() func()) {
	popup := &dialog{title: title, waiting: true}
	ui.popup = popup
	go func() {
		finish := work()
		ui.post(func() {
			if ui.popup == popup {
				ui.popup = nil
				finish()
			}
		})
	}()
}

func (ui *app) withLogin(next func()) {
	ui.startLogin(next, func() { ui.signIn(ui.tr("登录后继续"), next) })
}

func (ui *app) startLogin(next, onBack func()) {
	if ui.client != nil && ui.check.token != expiredToken {
		next()
		return
	}
	options := ui.options
	if ui.needsPassword(options) {
		ui.popup = ui.credentials(options, manualLogin, next)
		ui.popup.onBack = onBack
		return
	}
	if options.Email == "" && options.Token == "" && ui.user.UserToken == "" &&
		(ui.user.Email == "" || (ui.user.Password == "" && options.Password == "")) {
		ui.signIn(ui.tr("登录后继续"), next)
		return
	}
	mode := restoreLogin
	if options.Token != "" {
		mode = tokenLogin
	} else if options.Email != "" {
		mode = manualLogin
	}
	if mode != restoreLogin {
		options = ui.withPendingApp(options)
	}
	ui.authenticate(options, mode, next)
}

func (ui *app) signIn(note string, next func()) {
	options := ui.options
	options.Email, options.Password, options.Token = "", "", ""
	ui.choose(ui.tr("登录 Qobuz"), note,
		row{ui.tr("Token 登录"), "", func() { ui.popup = ui.credentials(options, tokenLogin, next) }},
		row{ui.tr("邮箱和密码"), "", func() {
			ui.popup = ui.credentials(options, manualLogin, next)
			ui.popup.onBack = func() { ui.signIn(note, next) }
		}},
		row{ui.tr("浏览器登录 · OAuth"), "", func() {
			options.AppID, options.AppSecret = options.OAuthApp()
			ui.popup = ui.credentials(options, browserLogin, next)
			if options.AppID != "" && (options.AppSecret != "" || options.AppID == ui.user.AppID && ui.user.AppSecret != "") {
				ui.submitCredentials()
			}
		}})
}

func (ui *app) needsPassword(options auth.Options) bool {
	return options.Email != "" && options.Password == "" &&
		(!strings.EqualFold(strings.TrimSpace(ui.user.Email), strings.TrimSpace(options.Email)) || ui.user.Password == "")
}

func (ui *app) useSession(manager *auth.Manager, save bool) {
	ui.options.Email, ui.options.Password, ui.options.Token = "", "", ""
	ui.options.AppID, ui.options.AppSecret = "", ""
	if save && manager.SavePrepared() != nil {
		save = false
	}
	user := *manager.Account()
	if !save {
		// A temporary login may consume the draft in its own copy. Later
		// saves must still preserve the last draft actually stored on disk.
		user.PendingAppID, user.PendingAppSecret = ui.user.PendingAppID, ui.user.PendingAppSecret
	}
	ui.client, ui.user, ui.persist = manager.Client(), user, save
	ui.check = checkResult(manager, nil)
	if manager.State() == auth.StateUnauthenticated {
		ui.client = nil
	}
	ui.clientUsed = false
}

func (ui *app) authenticate(options auth.Options, mode loginMode, next func()) {
	origin := ui.popup
	missingID := options.AppSecret != "" && options.AppID == "" && ui.user.AppID == ""
	if origin == nil && (mode == tokenLogin || mode == manualLogin || missingID) {
		origin = ui.credentials(options, mode, next)
	}
	if missingID {
		origin.invalidField(appIDField, ui.tr("请输入匹配的 App ID"))
		ui.popup = origin
		return
	}
	manager := ui.manager(options)
	title := ui.tr("正在验证账户")
	if mode == browserLogin {
		title = ui.tr("等待浏览器授权")
	} else if mode == manageApp {
		title = ui.tr("正在验证应用凭证")
	}
	ctx, cancel := context.WithCancel(ui.ctx)
	ui.wait(title, func() func() {
		defer cancel()
		var err error
		switch mode {
		case browserLogin:
			_, _, err = manager.PrepareOAuth(ctx)
		case manageApp:
			err = manager.CheckCredentials(ctx)
		default:
			_, _, err = manager.PrepareContext(ctx)
		}
		return func() {
			if err != nil {
				if mode == restoreLogin {
					ui.check = checkResult(manager, err)
				}
				if origin != nil && origin.form != nil {
					ui.popup = origin
					origin.credentialError(err, ui.language)
					if mode == manageApp {
						ui.confirmPendingApp(origin, options, err)
					}
				} else if errors.Is(err, api.ErrAppIDRejected) || errors.Is(err, api.ErrInvalidSecret) {
					if mode == restoreLogin && ui.user.UserToken != "" {
						options.Token, mode = ui.user.UserToken, tokenLogin
					}
					ui.popup = ui.credentials(options, mode, next)
					ui.popup.credentialError(err, ui.language)
				} else if errors.Is(err, auth.ErrLoginRequired) || errors.Is(err, api.ErrBadCredentials) || errors.Is(err, api.ErrTokenInvalid) {
					ui.signIn(ui.explain(err), next)
				} else {
					ui.notify(ui.explainAuth(err))
				}
				return
			}
			use := func(save bool) {
				if mode == manageApp || mode == tokenLogin || mode == manualLogin {
					ui.consumePendingApp(manager.Account())
				}
				ui.useSession(manager, save)
				next()
				ui.startNext()
				if save && !ui.persist {
					ui.notify(ui.tr("保存失败，本次登录仅在当前窗口有效"))
				}
			}
			canSave := options.Save && !ui.readError
			if mode == restoreLogin {
				use(canSave && ui.persist)
				return
			}
			if !canSave || mode == manageApp && !ui.persist && ui.hasAccount() {
				use(false)
				return
			}
			title, detail, label := ui.tr("登录成功"), manager.Account().Email, ui.tr("记住此账户")
			if mode == manageApp {
				title, detail, label = ui.tr("验证通过"), ui.maskedAppID(manager.Client().AppID), ui.tr("保存应用凭证")
			}
			ui.choose(title, detail, row{label, "", func() { use(true) }},
				row{ui.tr("仅本次使用"), "", func() { use(false) }})
			if origin != nil && origin.form != nil {
				ui.popup.onBack = func() { ui.popup = origin }
			}
		}
	})
	ui.popup.cancel = cancel
	if origin != nil && origin.form != nil {
		ui.popup.onBack = func() {
			ui.popup = origin
			origin.note = ui.tr("已取消验证")
		}
	}
	if mode == browserLogin {
		ui.popup.note = "www.qobuz.com"
		ui.popup.deadline = time.Now().Add(auth.OAuthTimeout)
	}
}

func (ui *app) hasAccount() bool {
	return ui.client != nil || ui.user.UserToken != "" || ui.user.Email != "" && ui.user.Password != ""
}

func (ui *app) accountRows() []row {
	ready := func() { ui.notify(ui.sessionLabel()) }
	guard := func(action func()) func() {
		return func() {
			if ui.pending() != nil {
				ui.notify(ui.tr("请先完成或取消下载任务"))
				return
			}
			action()
		}
	}
	startup := ui.options.Email != "" || ui.options.Token != ""
	var items []row
	if ui.pending() != nil && ui.client == nil {
		items = append(items, row{ui.tr("登录并继续下载"), "", func() { ui.withLogin(ui.startNext) }})
	} else if !ui.hasAccount() || startup {
		items = append(items, row{ui.tr("登录"), "", guard(func() {
			if startup {
				ui.startLogin(ready, nil)
				return
			}
			ui.signIn("", ready)
		})})
	}
	manageLabel := ui.tr("管理应用凭证")
	if startup {
		manageLabel = ui.tr("高级登录选项")
	}
	manageDetail := ""
	if id, _ := ui.pendingApp(); id != "" {
		manageDetail = ui.tr("待验证")
	}
	items = append(items, row{ui.tr("检查连接"), "", ui.diagnose},
		row{manageLabel, manageDetail, guard(func() {
			options := ui.options
			if startup {
				mode := manualLogin
				if options.Token != "" {
					mode = tokenLogin
				}
				ui.popup = ui.credentials(options, mode, ready)
				ui.popup.form.expanded = true
				ui.popup.focusControl(appIDField)
				return
			}
			options.Password = ""
			ui.popup = ui.credentials(options, manageApp, func() { ui.notify(ui.tr("已更新应用凭证")) })
		})})
	if ui.hasAccount() && !startup {
		items = append(items, row{ui.tr("重新登录"), "", guard(func() {
			options := ui.options
			if ui.user.Email != "" && ui.user.Password != "" {
				options.Email = ui.user.Email
				ui.popup = ui.credentials(options, manualLogin, ready)
				return
			}
			options.Token = ui.user.UserToken
			ui.popup = ui.credentials(options, tokenLogin, ready)
		})})
	}
	if ui.hasAccount() || startup {
		items = append(items, row{ui.tr("切换账户"), "", guard(func() { ui.signIn(ui.tr("使用其他账户"), ready) })})
	}
	if ui.hasAccount() && !startup {
		label := ui.tr("退出登录")
		if !ui.persist {
			label = ui.tr("结束本次会话")
		}
		items = append(items, row{label, "", guard(func() {
			ui.choose(label, ui.identity(), row{ui.tr("返回"), "", nil}, row{label, "", ui.logout})
		})})
	}
	return items
}

func (ui *app) logout() {
	if ui.persist {
		manager := auth.NewManager(auth.Options{Save: true})
		if _, err := manager.Logout(); err != nil {
			ui.notify(ui.tr("退出失败，请检查账户文件权限"))
			return
		}
		ui.user = *manager.Account()
	} else if ui.options.Save && !ui.readError {
		saved, err := config.LoadAccount()
		if err != nil {
			ui.notify(ui.tr("无法读取已保存的账户"))
			return
		}
		ui.user = *saved
	} else {
		ui.user = config.Account{AppID: ui.user.AppID, AppSecret: ui.user.AppSecret,
			PendingAppID: ui.user.PendingAppID, PendingAppSecret: ui.user.PendingAppSecret}
	}
	ui.client = nil
	ui.check = accountCheck{}
	ui.options.Email, ui.options.Password, ui.options.Token = "", "", ""
	ui.persist = ui.options.Save && !ui.readError
	ui.current().selected = 0
	ui.notify(ui.sessionLabel())
}

const expiredToken = "未通过"

type accountCheck struct {
	token, application, appID string
	checkedAt                 time.Time
}

func checkResult(manager *auth.Manager, err error) accountCheck {
	result := accountCheck{checkedAt: time.Now()}
	if client := manager.Client(); client != nil {
		result.appID = client.AppID
	}
	switch manager.State() {
	case auth.StateTokenValid, auth.StateAuthenticated:
		result.token, result.application = "有效", "有效"
	case auth.StateUnauthenticated:
		result.application = "有效"
	case auth.StateSecretValid:
		result.application = "有效"
		if errors.Is(err, api.ErrTokenInvalid) || errors.Is(err, auth.ErrLoginRequired) || errors.Is(err, api.ErrBadCredentials) {
			result.token = expiredToken
		} else if errors.Is(err, api.ErrAppIDRejected) {
			result.token = "应用不匹配"
		} else if err != nil {
			result.token = "未确认"
		}
	default:
		result.application = "未确认"
		if errors.Is(err, api.ErrInvalidSecret) {
			result.application = "密钥无效"
		} else if errors.Is(err, api.ErrAppIDRejected) {
			result.application = "ID 被拒绝"
		}
	}
	return result
}

func (ui *app) diagnose() {
	options := ui.options
	if !ui.hasAccount() || options.Email != "" || options.Token != "" {
		options = ui.withPendingApp(options)
	}
	manager := ui.manager(options)
	previous := ui.client
	ctx, cancel := context.WithCancel(ui.ctx)
	ui.wait(ui.tr("正在检查连接"), func() func() {
		defer cancel()
		err := manager.CheckCredentials(ctx)
		return func() {
			if previous != ui.client {
				ui.notify(ui.tr("会话已变化，请重新检查"))
				return
			}
			ui.check = checkResult(manager, err)
			if err != nil {
				ui.notify(ui.explainAuth(err))
			} else if ui.check.token == "" {
				ui.notify(ui.tr("应用凭证有效"))
			} else {
				ui.notify(ui.tr("应用凭证和 Token 均有效"))
			}
		}
	})
	ui.popup.cancel = cancel
}
