package tui

import (
	"fmt"
	"os"
	"strings"
	"time"
	"unicode"

	"github.com/gdamore/tcell/v2"
	"github.com/mattn/go-runewidth"

	"github.com/WenqiOfficial/qobuz-dl-go/internal/version"
)

var (
	ink       = tcell.NewHexColor(0x0a101c)
	panel     = tcell.NewHexColor(0x111d2e)
	tile      = tcell.NewHexColor(0x17263a)
	teal      = tcell.NewHexColor(0x58e7c5)
	blue      = tcell.NewHexColor(0x86baff)
	lilac     = tcell.NewHexColor(0xb2a6ff)
	snow      = tcell.NewHexColor(0xf1f6fc)
	muted     = tcell.NewHexColor(0xa2b6ce)
	dim       = tcell.NewHexColor(0x35506a)
	amber     = tcell.NewHexColor(0xffc875)
	coral     = tcell.NewHexColor(0xff908a)
	mono      = os.Getenv("NO_COLOR") != ""
	cellWidth = &runewidth.Condition{EastAsianWidth: false}
)

type hit struct {
	left, top, right, bottom int
	action                   func()
}

func paint(foreground, background tcell.Color) tcell.Style {
	if mono {
		return tcell.StyleDefault.Reverse(background == teal)
	}
	return tcell.StyleDefault.Foreground(foreground).Background(background)
}

func (ui *app) fill(left, top, width, height int, background tcell.Color) {
	style := paint(snow, background)
	for line := top; line < top+height; line++ {
		// A dialog can start in the second column of a wide glyph.
		if left > 0 && width > 0 {
			if _, _, previous, size := ui.canvas.GetContent(left-1, line); size == 2 {
				ui.canvas.SetContent(left-1, line, ' ', nil, previous)
			}
		}
		for column := left; column < left+width; column++ {
			ui.canvas.SetContent(column, line, ' ', nil, style)
		}
	}
}

func (ui *app) text(left, top, width int, value string, style tcell.Style) {
	if width <= 0 {
		return
	}
	value = cellWidth.Truncate(value, width, "…")
	for _, symbol := range value {
		size := cellWidth.RuneWidth(symbol)
		if !unicode.IsPrint(symbol) || size < 1 {
			continue
		}
		if size > width {
			return
		}
		ui.canvas.SetContent(left, top, symbol, nil, style)
		left += size
		width -= size
	}
}

func (ui *app) bind(left, top, width, height int, action func()) {
	ui.hits = append(ui.hits, hit{left, top, left + width, top + height, action})
}

func (ui *app) layout() (int, int, int) {
	width, height := ui.screen.Size()
	rail := 0
	if width >= 108 && height >= 16 && ui.current().page != tasks && ui.current().page != trackDetails {
		rail = min(40, width/3)
	}
	return width - rail, height, rail
}

func (ui *app) columns() int {
	width, height, _ := ui.layout()
	if width >= 69 && height >= 12 {
		return 3
	}
	if width >= 46 && height >= 12 {
		return 2
	}
	return 1
}

func (ui *app) draw() {
	mainWidth, height, rail := ui.layout()
	width := mainWidth + rail
	ui.canvas.Resize(width, height)
	ui.canvas.Fill(' ', paint(snow, ink))
	if ui.popup == nil || ui.popup.field == nil || width < 26 || height < 9 {
		ui.screen.HideCursor()
	}
	defer ui.present(width, height)
	ui.hits = ui.hits[:0]
	if width < 26 || height < 9 {
		ui.text(0, height/2, width, ui.tr("请扩大窗口 · 26 × 9"), paint(amber, ink))
		return
	}
	ui.header(width)
	if rail > 0 {
		ui.sidebar(mainWidth, rail, height)
	}
	rows := ui.rows()
	current := ui.current()
	current.selected = max(0, min(current.selected, len(rows)-1))
	if current.page == home {
		ui.dashboard(mainWidth, height, rows)
	} else {
		ui.list(mainWidth, height, rows)
	}
	ui.footer(width, height)
	if ui.popup != nil {
		ui.overlay(width, height)
	}
}

func (ui *app) present(width, height int) {
	for line := 0; line < height; line++ {
		for column := 0; column < width; {
			symbol, combining, style, size := ui.canvas.GetContent(column, line)
			// The Windows console marks both columns clean when it draws a
			// wide glyph. Clear any old character before it becomes hidden,
			// or tcell can skip it when it reappears on a later frame.
			if size == 2 {
				if _, _, _, previous := ui.screen.GetContent(column, line); previous != 2 {
					ui.screen.SetContent(column+1, line, ' ', nil, style)
				}
			}
			ui.screen.SetContent(column, line, symbol, combining, style)
			column += size
		}
	}
	if ui.syncPending {
		ui.syncPending = false
		ui.screen.Sync()
	} else {
		ui.screen.Show()
	}
}

func (ui *app) header(width int) {
	ui.fill(0, 0, width, 1, panel)
	label := "●  QOBUZ DL"
	if width < 44 {
		label = "●  QDL"
	}
	name := ui.sessionLabel()
	right := min(width/2, cellWidth.StringWidth(name))
	ui.text(2, 0, width-right-4, label, paint(teal, panel).Bold(true))
	if width >= 58 {
		ui.text(17, 0, width-right-21, ui.route()+"   /   "+qualityName(ui.prefs.Quality), paint(muted, panel))
	}
	color := muted
	if ui.check.token == expiredToken {
		color = amber
	} else if ui.client != nil {
		color = teal
	}
	ui.text(width-right-2, 0, right, name, paint(color, panel).Bold(true))
	ui.bind(0, 0, 14, 1, func() {
		for len(ui.stack) > 1 {
			ui.back()
		}
	})
	ui.bind(width-right-2, 0, right+2, 1, func() {
		if ui.current().page != account {
			ui.push(account)
		}
	})
}

func (ui *app) dashboard(width, height int, rows []row) {
	columns := ui.columns()
	lines := (len(rows) + columns - 1) / columns
	padding := max(2, (width-104)/2)
	content := width - 2*padding
	top := 3
	bottom := height - 3
	if height >= 22 && content >= 53 {
		logo := []string{
			"█▀▀█  █▀▀█  █▀▀▄  █  █  ▀▀▀█",
			"█  █  █  █  █▀▀▄  █  █   ▄▀ ",
			"▀▀▀▄  ▀▀▀▀  ▀▀▀   ▀▀▀▀  █▄▄▄",
		}
		top = 2 + max(0, (height-29)/5)
		for index, segment := range logo {
			ui.text(padding, top+index, 31, segment, paint(snow, ink).Bold(true))
		}
		ui.wave(padding+34, top+1, content-34)
		top += 5
	}
	heading := ui.tr("音乐中心")
	if ui.client != nil && ui.check.token != expiredToken {
		heading = ui.tr("你好，") + ui.identity()
	}
	if bottom-top > lines {
		ui.text(padding, top, content, heading, paint(snow, ink).Bold(true))
		top++
		if bottom-top > lines+1 {
			top++
		}
	} else {
		top = 1
	}
	available := bottom - top
	if columns == 1 || available < lines*2 {
		ui.rowList(padding, top, content, available, rows, 1)
		return
	}
	gap := 0
	if available >= 3*lines-1 {
		gap = 1
	}
	rowHeight := min(5, (available+gap)/lines-gap)
	cell := (content + 1) / columns
	for index, item := range rows {
		left := padding + index%columns*cell
		line := top + index/columns*(rowHeight+gap)
		span := cell - 1
		background, foreground, secondary := tile, snow, muted
		if index == ui.current().selected {
			background, foreground, secondary = teal, ink, panel
		}
		ui.fill(left, line, span, rowHeight, background)
		anchor := line + (rowHeight-2)/2
		ui.text(left+2, anchor, span-3, fmt.Sprintf("%d  %s", index+1, item.title), paint(foreground, background).Bold(true))
		ui.text(left+2, anchor+1, span-3, item.detail, paint(secondary, background))
		ui.bind(left, line, span, rowHeight, func() { ui.activate(index) })
	}
}

func (ui *app) wave(left, center, width int) {
	peaks := []int{1, 3, 2, 4, 8, 5, 3, 7, 11, 14, 9, 5, 7, 4, 2, 3, 7, 10, 6, 13, 16, 12, 8, 4, 2, 5, 7, 4, 2, 1}
	blocks := []rune(" ▁▂▃▄▅▆▇█")
	for offset := 0; offset < width; offset += 2 {
		level := peaks[offset*len(peaks)/width]
		color := teal
		if offset*3 >= width {
			color = blue
		}
		if offset*3 >= width*2 {
			color = lilac
		}
		if level > 8 {
			ui.canvas.SetContent(left+offset, center-1, blocks[level-8], nil, paint(color, ink))
		}
		ui.canvas.SetContent(left+offset, center, blocks[min(8, level)], nil, paint(color, ink))
		ui.canvas.SetContent(left+offset, center+1, blocks[8-level/3], nil, paint(ink, dim))
	}
}

func (ui *app) list(width, height int, rows []row) {
	current := ui.current()
	heading := ui.tr([]string{"首页", "下载", "搜索", "专辑", "账户中心", "设置", "应用更新", "任务中心", "曲目详情"}[current.page])
	pad := max(2, (width-102)/2)
	top := 2
	if height < 14 {
		top = 1
	}
	text := "‹  " + heading
	if current.picker != nil {
		text += "   /   " + current.target.title
	}
	if current.title != "" {
		text += "   /   " + current.title
	}
	if current.loading {
		text += " " + ui.spinner()
	}
	ui.text(pad, top, width-2*pad, text, paint(teal, ink).Bold(true))
	ui.bind(pad, top, min(width-2*pad, 3+cellWidth.StringWidth(heading)), 1, ui.back)
	top++
	if current.picker != nil || current.page == trackDetails {
		ui.trackList(pad, top, width-2*pad, height-3-top, rows)
		return
	}
	if current.page == account {
		top = ui.accountPanel(pad, top, width-2*pad, height-3-top, len(rows))
	} else if height >= 15 {
		top++
		var caption string
		switch current.page {
		case download:
			caption = current.target.detail
		case updates:
			caption = "Qobuz DL Go  " + version.Short()
		case tasks:
			caption = ui.queueSummary()
		}
		if caption != "" {
			ui.text(pad, top, width-2*pad, caption, paint(muted, ink))
			top += 2
		}
	}
	room := height - 3 - top
	if len(rows) == 0 {
		note := ui.tr("暂无任务")
		if current.page == albums {
			note = ui.tr("没有专辑")
		}
		if current.loading {
			note = ui.spinner() + ui.tr("  正在加载")
		}
		ui.text(pad, top, width-2*pad, note, paint(muted, ink))
		return
	}
	stride := 1
	if room >= len(rows)*2 && height >= 17 {
		stride = 2
	}
	if current.page == tasks && room >= 6 {
		stride = 3
	}
	ui.rowList(pad, top, width-2*pad, room, rows, stride)
}

func (ui *app) rowList(left, top, width, room int, rows []row, stride int) {
	selected := ui.current().selected
	visible := max(1, room/stride)
	start := max(0, min(selected-visible/2, len(rows)-visible))
	for index := start; index < min(len(rows), start+visible); index++ {
		item := rows[index]
		line := top + (index-start)*stride
		background, foreground, detail := ink, snow, muted
		if index%2 == 0 {
			background = panel
		}
		if index == selected {
			background, foreground, detail = teal, ink, panel
		}
		ui.fill(left, line, width, 1, background)
		prefix := fmt.Sprintf("%2d  ", index+1)
		if width < 32 {
			prefix = fmt.Sprintf("%d ", index+1)
		}
		right := min(width/2, cellWidth.StringWidth(item.detail))
		// Keep menu actions readable even when a translated setting or a
		// long account name competes with the label on a narrow screen.
		if p := ui.current().page; p == home || p == settings {
			space := width - cellWidth.StringWidth(prefix+item.title) - 4
			if right > space && space < 5 {
				right = 0
			} else {
				right = min(right, space)
			}
		}
		if right == 0 && ui.current().page != tasks {
			item.detail = "›"
			right = 1
		}
		ui.text(left+1, line, width-right-4, prefix+item.title, paint(foreground, background).Bold(index == selected))
		ui.text(left+width-right-1, line, right, item.detail, paint(detail, background))
		if ui.current().page == tasks && stride == 3 {
			task := ui.jobs[index]
			ui.bar(left+1, line+1, width-2, task, ink)
		}
		ui.bind(left, line, width, stride, func() { ui.activate(index) })
	}
}

func (ui *app) bar(left, line, width int, task *job, background tcell.Color) {
	color := teal
	switch task.state {
	case failed:
		color = coral
	case limited:
		color = amber
	case cancelled, skipped:
		color = muted
	case running:
		color = blue
	}
	if task.answer != nil {
		color = amber
	}
	filled := max(0, min(100, task.percent())) * width / 100
	ui.text(left, line, width, strings.Repeat("━", width), paint(dim, background))
	ui.text(left, line, width, strings.Repeat("━", filled), paint(color, background))
}

func (ui *app) queueSummary() string {
	waiting, complete, failedCount, limitedCount := 0, 0, 0, 0
	for _, task := range ui.jobs {
		switch task.state {
		case queued:
			waiting++
		case completed:
			complete++
		case limited, skipped:
			limitedCount++
		case failed:
			failedCount++
		}
	}
	summary := fmt.Sprintf(ui.tr("排队 %d · 完成 %d"), waiting, complete)
	if limitedCount > 0 {
		summary += " · " + fmt.Sprintf(ui.tr("有限制 %d"), limitedCount)
	}
	if failedCount > 0 {
		summary += " · " + fmt.Sprintf(ui.tr("失败 %d"), failedCount)
	}
	return summary
}

func (ui *app) sidebar(left, width, height int) {
	ui.fill(left, 1, width, height-4, panel)
	ui.text(left+2, 2, width-4, ui.tr("下载队列"), paint(snow, panel).Bold(true))
	ui.text(left+width-5, 2, 3, "F2", paint(teal, panel))
	ui.bind(left, 1, width, 3, ui.showTasks)
	ui.text(left+2, 4, width-4, ui.queueSummary(), paint(muted, panel))
	if len(ui.jobs) == 0 {
		ui.text(left+2, 6, width-4, ui.tr("暂无任务"), paint(muted, panel))
		return
	}
	line := 6
	draw := func(task *job) {
		if line+2 >= height-3 {
			return
		}
		ui.text(left+2, line, width-4, task.name(ui.language), paint(snow, panel).Bold(true))
		color := blue
		if task.state == failed {
			color = coral
		}
		if task.answer != nil || task.state == limited {
			color = amber
		}
		ui.text(left+2, line+1, width-4, task.label(ui.language), paint(color, panel))
		ui.bar(left+2, line+2, width-4, task, panel)
		ui.bind(left+1, line, width-2, 3, func() { ui.openJob(task) })
		line += 4
	}
	if ui.active != nil {
		draw(ui.active)
	}
	for _, task := range ui.jobs {
		if task.state == queued {
			draw(task)
		}
	}
	for index := len(ui.jobs) - 1; index >= 0; index-- {
		if task := ui.jobs[index]; task.state > stopping {
			draw(task)
		}
	}
}

func (ui *app) footer(width, height int) {
	line := height - 3
	ui.fill(0, line, width, 2, panel)
	status, color := ui.queueSummary(), muted
	if len(ui.jobs) == 0 {
		status = ui.tr("下载队列")
	}
	if task := ui.active; task != nil {
		status, color = ui.spinner()+" "+task.label(ui.language)+"  "+task.name(ui.language), teal
		if task.answer != nil {
			status, color = task.label(ui.language)+" · "+task.question.title, amber
		}
	} else if task := ui.pending(); task != nil {
		status, color = task.label(ui.language)+" · "+task.name(ui.language), amber
	}
	ui.text(2, line, width-4, "F2  "+status, paint(color, panel).Bold(true))
	if ui.active != nil {
		ui.bar(0, line+1, width, ui.active, panel)
	} else if ui.message != "" {
		ui.text(2, line+1, width-4, ui.message, paint(amber, panel))
	}
	ui.bind(0, line, width, 2, ui.showTasks)
	hints := ui.tr("↑↓ 选择   Enter 确认   / 搜索   Esc 返回   Q 退出")
	if width < 59 {
		hints = ui.tr("↵ 确认  / 搜索  Esc 返回")
	}
	if ui.current().picker != nil {
		hints = ui.tr("Space 勾选   A 全选/清空   P 仅可播放   D 下载   Esc 返回")
		if width < 68 {
			hints = ui.tr("空格 选   A 全选   D 下载")
		}
	}
	if ui.message != "" && ui.active != nil {
		hints = ui.message
	}
	ver := version.Short()
	if ui.installing {
		ver = ui.tr("更新中 ") + ui.updateStatus
	}
	if ui.release != nil && ui.release.HasUpdate && !ui.installing {
		ver = ui.tr("更新 ") + ui.release.LatestVersion
	}
	right := min(width/3, cellWidth.StringWidth(ver))
	if width < 40 {
		right = 0
	}
	ui.text(2, height-1, width-right-4, hints, paint(muted, ink))
	ui.text(width-right-2, height-1, right, ver, paint(blue, ink))
}

func (ui *app) overlay(width, height int) {
	popup := ui.popup
	ui.hits = ui.hits[:0]
	if popup.form != nil {
		ui.credentialOverlay(width, height)
		return
	}
	if popup.transfer != nil {
		ui.transferOverlay(width, height)
		return
	}
	box := min(60, width-2)
	lines := min(height-1, 6+max(1, len(popup.choices)))
	top, left := (height-lines)/2, (width-box)/2
	ui.fill(left, top, box, lines, tile)
	ui.text(left, top, box, strings.Repeat("─", box), paint(teal, tile))
	ui.text(left+2, top+1, box-8, popup.title, paint(snow, tile).Bold(true))
	if popup.field != nil && popup.field.tab != nil {
		x := left + 2
		pad := " "
		if box < 30 {
			pad = ""
		}
		for index, name := range searchTypes {
			background, foreground := tile, muted
			if popup.note == name {
				background, foreground = teal, ink
			}
			label := pad + ui.tr(name) + pad
			span := cellWidth.StringWidth(label)
			ui.text(x, top+2, span, label, paint(foreground, background))
			ui.bind(x, top+2, span, 1, func() { popup.field.tab(index) })
			x += span + 1
		}
		if x+11 <= left+box {
			ui.text(x+1, top+2, 9, ui.tr("Tab 切换"), paint(muted, tile))
		}
	} else {
		ui.text(left+2, top+2, box-4, popup.note, paint(muted, tile))
	}
	ui.text(left+box-5, top+1, 4, "Esc", paint(muted, tile))
	ui.bind(left+box-6, top+1, 6, 1, ui.back)
	line := top + 3
	if popup.waiting {
		status := ui.route()
		if !popup.deadline.IsZero() {
			seconds := max(0, int(time.Until(popup.deadline).Round(time.Second)/time.Second))
			status = fmt.Sprintf(ui.tr("%d:%02d  ·  Esc 取消"), seconds/60, seconds%60)
		}
		ui.text(left+2, line, box-4, ui.spinner()+"  "+status, paint(teal, tile))
		return
	}
	if field := popup.field; field != nil {
		ui.drawEditor(field, left+2, line, box-4, "")
		ui.text(left+2, line+2, box-4, ui.tr("Enter 确认  ·  Ctrl U 清空"), paint(teal, tile))
		ui.bind(left+2, line+2, 11, 1, func() { ui.edit(tcell.NewEventKey(tcell.KeyEnter, 0, tcell.ModNone)) })
		return
	}
	ui.drawChoices(left+2, line, box-4)
}

func (ui *app) drawChoices(left, line, width int) {
	popup := ui.popup
	for index, choice := range popup.choices {
		bg, fg := tile, snow
		if index == popup.selected {
			bg, fg = teal, ink
		}
		ui.fill(left, line+index, width, 1, bg)
		ui.text(left+1, line+index, width-2, fmt.Sprintf("%d   %s", index+1, choice.title), paint(fg, bg).Bold(true))
		ui.bind(left, line+index, width, 1, func() { ui.activate(index) })
	}
}

func (ui *app) drawEditor(field *editor, left, line, width int, placeholder string) {
	value := field.text
	if field.hidden {
		value = []rune(strings.Repeat("•", len(value)))
	}
	span := width - 2
	start, offset := field.cursor, 0
	for start > 0 {
		size := cellWidth.RuneWidth(value[start-1])
		if offset+size >= span {
			break
		}
		offset += size
		start--
	}
	ui.fill(left, line, width, 1, ink)
	focused := field == ui.popup.field
	style := paint(snow, ink)
	if focused && field.selected {
		style = paint(ink, teal)
	}
	if len(value) == 0 {
		ui.text(left+1, line, span, placeholder, paint(muted, ink))
	} else {
		ui.text(left+1, line, span, string(value[start:]), style)
	}
	if focused {
		ui.screen.ShowCursor(left+1+offset, line)
	}
}
