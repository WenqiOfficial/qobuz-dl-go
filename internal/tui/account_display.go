package tui

import (
	"fmt"
	"strings"

	"github.com/gdamore/tcell/v2"
)

func (ui *app) maskedAppID(value string) string {
	digits := []rune(strings.TrimSpace(value))
	if len(digits) == 0 {
		return ui.tr("自动获取")
	}
	if len(digits) < 7 {
		return "••••••"
	}
	return string(digits[:3]) + "•••" + string(digits[len(digits)-3:])
}

func (ui *app) connectionLabel() string {
	route := ui.route()
	if ui.options.ProxyURL != "" {
		route += ui.tr(" + 传输代理")
	}
	return route
}

func (ui *app) pair(left, line, width int, label, value string, background, foreground tcell.Color) {
	right := min(width-1, cellWidth.StringWidth(value))
	ui.text(left, line, width-right-1, label, paint(muted, background))
	ui.text(left+width-right, line, right, value, paint(foreground, background).Bold(true))
}

func checkColor(status string) tcell.Color {
	switch status {
	case "有效":
		return teal
	case expiredToken, "密钥无效", "ID 被拒绝", "应用不匹配":
		return coral
	case "未确认":
		return amber
	}
	return muted
}

func (ui *app) accountPanel(left, top, width, room, actions int) int {
	token, application := ui.check.token, ui.check.application
	appID := ui.check.appID
	if appID == "" {
		appID = ui.options.AppID
	}
	if appID == "" && ui.options.AppSecret == "" && !ui.hasAccount() {
		appID, _ = ui.pendingApp()
	}
	if appID == "" {
		appID = ui.user.AppID
	}
	if token == "" {
		token = "未提供"
		if ui.options.Token != "" || ui.user.UserToken != "" && ui.options.Email == "" {
			token = "待验证"
		}
	}
	if application == "" {
		application = "自动获取"
		if appID != "" {
			application = "待验证"
		}
	}
	space := max(2, room-actions)
	if space < 4 {
		if space == 3 {
			ui.text(left, top, width, ui.sessionLabel(), paint(snow, ink).Bold(true))
			top++
		}
		ui.pair(left, top, width, "Token "+ui.tr(token), ui.tr("应用 ")+ui.tr(application), ink, checkColor(application))
		ui.pair(left, top+1, width, ui.maskedAppID(appID), ui.connectionLabel(), ink, blue)
		return top + 2
	}
	if space >= 5 {
		name, status := ui.user.Email, ui.tr("已保存")
		switch {
		case ui.options.Token != "":
			name, status = ui.tr("Token 登录"), ui.tr("待登录")
		case ui.options.Email != "":
			name, status = ui.options.Email, ui.tr("待登录")
		case ui.readError:
			status = ui.tr("仅本次使用")
		case !ui.hasAccount():
			name, status = "Qobuz", ui.tr("未登录")
		case !ui.persist:
			status = ui.tr("仅本次使用")
		}
		if name == "" {
			name = ui.identity()
		}
		color := muted
		if ui.client != nil {
			color = teal
		}
		if token == expiredToken {
			color = amber
		}
		ui.fill(left, top, width, 1, panel)
		ui.text(left+1, top, 2, "●", paint(color, panel))
		ui.pair(left+3, top, width-4, name, status, panel, color)
		top++
	}
	if space >= 8 {
		check := ui.tr("尚未验证")
		if !ui.check.checkedAt.IsZero() {
			check = fmt.Sprintf(ui.tr("检查于 %s"), ui.check.checkedAt.Format("15:04:05"))
		}
		ui.pair(left, top+1, width, ui.tr("会话"), check, ink, muted)
		top += 2
	}
	ui.pair(left+1, top, width-2, ui.tr("Token 状态"), ui.tr(token), ink, checkColor(token))
	ui.pair(left+1, top+1, width-2, ui.tr("应用凭证"), ui.tr(application), ink, checkColor(application))
	ui.pair(left+1, top+2, width-2, "App ID", ui.maskedAppID(appID), ink, snow)
	ui.pair(left+1, top+3, width-2, ui.tr("连接方式"), ui.connectionLabel(), ink, blue)
	top += 4
	if space >= 6 {
		if space >= 9 && room-8 != actions*2 {
			top++
		}
		section := ui.tr("管理  ")
		ui.text(left, top, width, section+strings.Repeat("─", max(0, width-cellWidth.StringWidth(section))), paint(muted, ink))
		top++
	}
	return top
}

func (ui *app) credentialOverlay(width, height int) {
	popup := ui.popup
	form := popup.form
	controls := form.controls()
	fields := 0
	for _, control := range controls {
		if form.input(control) != nil {
			fields++
		}
	}
	box := min(58, width-2)
	lines := len(controls) + 3
	stacked := height >= lines+fields+3
	if stacked {
		lines += fields + 2
	}
	spacious := height >= lines+len(controls)+4
	if spacious {
		lines += len(controls)
	}
	left, top := (width-box)/2, max(0, (height-2-lines)/2)
	ui.fill(left, top, box, lines, tile)
	padding := 1
	if stacked {
		padding = 2
		ui.text(left, top, box, strings.Repeat("─", box), paint(teal, tile))
		top++
	}
	left, box = left+padding, box-2*padding
	ui.text(left, top, box-4, popup.title, paint(snow, tile).Bold(true))
	ui.text(left+box-3, top, 3, "Esc", paint(muted, tile))
	ui.bind(left+box-4, top, 5, 1, ui.back)
	top++
	if spacious {
		top++
	}
	status := popup.formStatus(ui.language)
	for _, control := range controls {
		focused := form.focus == control
		switch control {
		case advancedOptions:
			label, detail := ui.tr("▸ 高级选项"), ui.tr("自动获取")
			if form.expanded {
				label, detail = ui.tr("▾ 高级选项"), ""
			} else if form.appID.value() != "" || form.secret.value() != "" {
				detail = ui.tr("自定义")
			}
			color := blue
			if focused {
				color = teal
			}
			ui.text(left, top, box, label, paint(color, tile).Bold(focused).Underline(focused))
			right := cellWidth.StringWidth(detail)
			ui.text(left+box-right, top, right, detail, paint(muted, tile))
			ui.bind(left, top, box, 1, popup.toggleAdvanced)
			top++
		case submitForm:
			ui.pair(left, top, box, ui.tr("连接方式"), ui.connectionLabel(), tile, blue)
			top++
			if status != "" {
				ui.text(left, top, box, status, paint(amber, tile).Bold(true))
			}
			top++
			label := ui.tr("验证并登录")
			switch form.mode {
			case manageApp:
				label = ui.tr("验证并应用")
			case browserLogin:
				label = ui.tr("在浏览器中授权")
			}
			background, foreground := panel, teal
			if !popup.deadline.IsZero() {
				foreground = muted
			} else if focused {
				background, foreground = teal, ink
			}
			ui.fill(left, top, box, 1, background)
			ui.text(left+(box-cellWidth.StringWidth(label))/2, top, box, label, paint(foreground, background).Bold(true).Underline(focused))
			ui.bind(left, top, box, 1, ui.submitCredentials)
			top++
		default:
			ui.credentialInput(control, left, top, box, stacked)
			top++
			if stacked {
				top++
			}
		}
		if spacious && control != submitForm {
			top++
		}
	}
	if stacked {
		hints := ui.tr("Tab 切换   Enter 确认   Ctrl U 清空")
		if box < cellWidth.StringWidth(hints) {
			hints = ui.tr("Tab 切换  Enter 确认")
		}
		ui.text(left, top, box, hints, paint(muted, tile))
	}
}

func (ui *app) credentialInput(control credentialControl, left, top, width int, stacked bool) {
	popup := ui.popup
	form := popup.form
	label, placeholder := "User Token", ""
	switch control {
	case emailField:
		label = ui.tr("邮箱")
	case passwordField:
		label = ui.tr("密码")
		if form.canReusePassword() {
			placeholder = ui.tr("使用已保存的密码")
			if form.options.Password != "" {
				placeholder = ui.tr("使用启动参数中的密码")
			}
		}
	case appIDField:
		label, placeholder = "App ID", ui.maskedAppID(ui.user.AppID)
		if form.mode == browserLogin {
			placeholder = ui.tr("已注册的 App ID")
		}
	case secretField:
		label, placeholder = "App Secret", ui.tr("自动获取")
		if form.mode == browserLogin {
			placeholder = ui.tr("已注册应用的密钥")
		}
		appID := form.appID.value()
		if (appID == ui.user.AppID || appID == "" && form.mode != browserLogin) && ui.user.AppSecret != "" {
			placeholder = ui.tr("使用已有密钥")
		}
	}
	color := muted
	if control == form.focus {
		color = teal
	}
	ui.text(left, top, 10, label, paint(color, tile).Bold(control == form.focus))
	field := form.input(control)
	if stacked {
		ui.drawEditor(field, left, top+1, width, placeholder)
		ui.bind(left, top, width, 2, func() { popup.focusControl(control) })
	} else {
		ui.drawEditor(field, left+11, top, width-11, placeholder)
		ui.bind(left, top, width, 1, func() { popup.focusControl(control) })
	}
}
