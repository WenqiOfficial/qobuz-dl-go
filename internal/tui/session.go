package tui

import (
	"context"
	"errors"
	"fmt"
	"math"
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
	browserLogin
)

func explain(err error) string {
	switch {
	case errors.Is(err, auth.ErrOAuthApp):
		return "请配置已注册的 App ID 和 App Secret"
	case errors.Is(err, auth.ErrOAuthRedirect):
		return "OAuth 回调地址无效"
	case errors.Is(err, auth.ErrOAuthListen):
		return "无法监听本机回调端口"
	case errors.Is(err, auth.ErrOAuthBrowser):
		return "无法打开默认浏览器"
	case errors.Is(err, auth.ErrOAuthDenied):
		return "浏览器授权已取消"
	case errors.Is(err, context.DeadlineExceeded):
		return "请求超时，请重试"
	case errors.Is(err, api.ErrRateLimited):
		var status *api.StatusError
		if errors.As(err, &status) && status.RetryAfter != nil {
			return fmt.Sprintf("请求过于频繁，%.0f 秒后重试", math.Ceil(status.RetryAfter.Seconds()))
		}
		return "请求过于频繁，请稍后重试"
	case errors.Is(err, api.ErrAppIDRejected):
		return "账户与 App ID 不匹配"
	case errors.Is(err, api.ErrInvalidSecret):
		return "应用凭证验证失败"
	case errors.Is(err, api.ErrBadCredentials):
		return "邮箱或密码错误"
	case errors.Is(err, api.ErrTokenInvalid), errors.Is(err, auth.ErrLoginRequired):
		return "登录已过期"
	case errors.Is(err, api.ErrForbidden):
		return "账户或所在地区无权访问"
	case errors.Is(err, api.ErrNotFound):
		return "找不到该资源"
	case errors.Is(err, api.ErrInvalidResponse):
		return "响应异常，请检查代理设置"
	case errors.Is(err, context.Canceled):
		return "已取消"
	default:
		return "连接失败，请检查网络或代理"
	}
}

func (ui *app) sessionLabel() string {
	switch {
	case ui.client != nil && !ui.persist:
		return ui.identity() + " · 临时登录"
	case ui.client != nil:
		return ui.identity() + " · 已登录"
	case ui.readError:
		return "账户文件异常"
	case ui.user.UserToken != "" || (ui.user.Email != "" && ui.user.Password != ""):
		return ui.identity() + " · 已保存"
	default:
		return "未登录"
	}
}

func (ui *app) manager(options auth.Options) *auth.Manager {
	snapshot := ui.user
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
	if ui.client != nil {
		next()
		return
	}
	options := ui.options
	if options.Email != "" && options.Password == "" &&
		(!strings.EqualFold(ui.user.Email, options.Email) || ui.user.Password == "") {
		ui.password(options.Email, next)
		return
	}
	if options.Email == "" && options.Token == "" && ui.user.UserToken == "" &&
		(ui.user.Email == "" || (ui.user.Password == "" && options.Password == "")) {
		ui.signIn("登录后继续", next)
		return
	}
	mode := restoreLogin
	if options.Email != "" || options.Token != "" {
		mode = manualLogin
	}
	ui.authenticate(options, mode, next)
}

func (ui *app) signIn(note string, next func()) {
	ui.choose("登录 Qobuz", note,
		row{"浏览器登录 · OAuth", "", func() { ui.browserLogin(next) }},
		row{"邮箱和密码", "", func() {
			ui.prompt("邮箱", "", ui.user.Email, false, func(value string) {
				ui.password(strings.TrimSpace(value), next)
			})
		}},
		row{"Token", "", func() {
			ui.prompt("Token", "", "", true, func(value string) {
				options := ui.options
				options.Email, options.Password, options.Token = "", "", strings.TrimSpace(value)
				if options.Token == "" {
					ui.signIn("Token 为空", next)
					return
				}
				ui.authenticate(options, manualLogin, next)
			})
		}})
}

func (ui *app) browserLogin(next func()) {
	options := ui.options
	options.Email, options.Password, options.Token = "", "", ""
	options.AppID, options.AppSecret = options.OAuthApp()
	start := func(appID string) {
		options.AppID = strings.TrimSpace(appID)
		if options.AppSecret == "" && options.AppID == ui.user.AppID {
			options.AppSecret = ui.user.AppSecret
		}
		if options.AppSecret != "" {
			ui.authenticate(options, browserLogin, next)
			return
		}
		ui.prompt("App Secret", "OAuth · "+options.AppID, "", true, func(value string) {
			options.AppSecret = strings.TrimSpace(value)
			ui.authenticate(options, browserLogin, next)
		})
	}
	if options.AppID == "" {
		ui.prompt("App ID", "已注册的 Qobuz 应用", "", false, start)
		return
	}
	start(options.AppID)
}

func (ui *app) password(email string, next func()) {
	ui.prompt("密码", email, "", true, func(password string) {
		options := ui.options
		options.Email, options.Password, options.Token = email, password, ""
		ui.authenticate(options, manualLogin, next)
	})
}

func (ui *app) useSession(manager *auth.Manager, save bool) {
	ui.options.Email, ui.options.Password, ui.options.Token = "", "", ""
	if save && manager.SavePrepared() != nil {
		save = false
	}
	ui.client, ui.user, ui.persist = manager.Client(), *manager.Account(), save
	ui.clientUsed = false
}

func (ui *app) authenticate(options auth.Options, mode loginMode, next func()) {
	manager := ui.manager(options)
	browser := mode == browserLogin
	title := "正在验证账户"
	if browser {
		title = "等待浏览器授权"
	}
	ctx, cancel := context.WithCancel(ui.ctx)
	ui.wait(title, func() func() {
		defer cancel()
		var user *config.Account
		var err error
		if browser {
			_, user, err = manager.PrepareOAuth(ctx)
		} else {
			_, user, err = manager.Prepare()
		}
		return func() {
			if err != nil {
				if browser || errors.Is(err, auth.ErrLoginRequired) || errors.Is(err, api.ErrBadCredentials) || errors.Is(err, api.ErrTokenInvalid) {
					ui.signIn(explain(err), next)
				} else {
					ui.notify(explain(err))
				}
				return
			}
			use := func(save bool) {
				ui.useSession(manager, save)
				next()
				ui.startNext()
				if save && !ui.persist {
					ui.notify("保存失败，本次登录仅在当前窗口有效")
				}
			}
			if mode != restoreLogin && options.Save && !ui.readError {
				ui.choose("登录成功", user.Email, row{"记住此账户", "", func() { use(true) }},
					row{"仅本次使用", "", func() { use(false) }})
			} else {
				use(!ui.readError && options.Save && mode == restoreLogin && ui.persist)
			}
		}
	})
	ui.popup.cancel = cancel
	if browser {
		ui.popup.note = "www.qobuz.com"
		ui.popup.deadline = time.Now().Add(auth.OAuthTimeout)
	}
}

func (ui *app) accountRows() []row {
	login := "登录"
	if ui.client != nil || ui.user.UserToken != "" || ui.user.Password != "" {
		login = "切换账户"
	}
	items := []row{
		{login, "浏览器 / 邮箱 / Token", func() {
			if ui.pending() != nil {
				ui.notify("请先完成或取消下载任务")
				return
			}
			if ui.options.Email != "" || ui.options.Token != "" {
				ui.withLogin(func() { ui.notify(ui.sessionLabel()) })
				return
			}
			ui.signIn("", func() { ui.notify(ui.sessionLabel()) })
		}},
		{"检查连接", ui.route(), ui.diagnose},
	}
	if login == "切换账户" {
		label := "退出登录"
		if !ui.persist {
			label = "结束本次会话"
		}
		items = append(items, row{label, ui.identity(), func() {
			if ui.pending() != nil {
				ui.notify("请先完成或取消下载任务")
				return
			}
			ui.choose(label, ui.identity(), row{"返回", "", nil}, row{label, "", ui.logout})
		}})
	}
	return items
}

func (ui *app) logout() {
	if ui.persist {
		manager := auth.NewManager(auth.Options{Save: true})
		if _, err := manager.Logout(); err != nil {
			ui.notify("退出失败，请检查账户文件权限")
			return
		}
		ui.user = *manager.Account()
	} else {
		ui.user = config.Account{AppID: ui.user.AppID, AppSecret: ui.user.AppSecret}
	}
	ui.client = nil
	ui.options.Email, ui.options.Password, ui.options.Token = "", "", ""
	ui.persist = ui.options.Save
	ui.current().selected = 0
	ui.notify("已退出登录")
}

func (ui *app) diagnose() {
	manager := ui.manager(ui.options)
	token := ui.user.UserToken
	if ui.options.Token != "" {
		token = ui.options.Token
	}
	ui.wait("正在检查连接", func() func() {
		_, _, err := manager.PrepareDiagnostics()
		report := "应用凭证有效"
		if err == nil && token != "" {
			_, err = manager.ValidateUserToken(token)
			report = "应用凭证和账户均有效"
		}
		return func() {
			if err != nil {
				report = explain(err)
			}
			ui.choose("连接检查", report, row{"完成", "", nil})
		}
	})
}
