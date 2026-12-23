package tui

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/signal"
	"strings"
	"time"
	"unicode"

	"github.com/gdamore/tcell/v2"

	"github.com/WenqiOfficial/qobuz-dl-go/internal/api"
	"github.com/WenqiOfficial/qobuz-dl-go/internal/auth"
	"github.com/WenqiOfficial/qobuz-dl-go/internal/config"
	"github.com/WenqiOfficial/qobuz-dl-go/internal/updater"
)

type page int

const (
	home page = iota
	download
	search
	albums
	account
	settings
	updates
	tasks
	trackDetails
)

type row struct {
	title, detail string
	selectRow     func()
}

type view struct {
	page     page
	selected int
	title    string
	results  []resource
	target   resource
	picker   *albumPicker
	job      *job
	loading  bool
	cancel   context.CancelFunc
}

type dialog struct {
	title, note string
	choices     []row
	selected    int
	field       *editor
	form        *credentialForm
	transfer    *transferPanel
	onBack      func()
	waiting     bool
	cancel      context.CancelFunc
	deadline    time.Time
}

type editor struct {
	text     []rune
	cursor   int
	hidden   bool
	selected bool
	submit   func(string)
	tab      func(int)
}

type app struct {
	language
	canvas                   tcell.CellBuffer
	screen                   tcell.Screen
	syncPending              bool
	ctx                      context.Context
	events                   chan func()
	stack                    []*view
	popup                    *dialog
	hits                     []hit
	mouseDown, pasting, done bool
	message                  string
	expires                  time.Time
	frame                    int

	options          auth.Options
	user             config.Account
	temporaryApp     *appDraft
	client           *api.Client
	clientUsed       bool
	check            accountCheck
	persist          bool
	readError        bool
	prefs            config.Config
	query            string
	searchType       int
	jobs             []*job
	active           *job
	rateLimited      bool
	retryAt          time.Time
	installing       bool
	updateProxyError error
	release          *updater.UpdateResult
	updateStatus     string
}

func Run(options auth.Options) error {
	if strings.TrimSpace(options.Email) != "" && strings.TrimSpace(options.Token) != "" {
		return errors.New("--email and --token are mutually exclusive")
	}
	screen, err := tcell.NewScreen()
	if err != nil {
		return err
	}
	if err := screen.Init(); err != nil {
		return err
	}
	defer screen.Fini()
	screen.EnablePaste()
	screen.EnableMouse(tcell.MouseButtonEvents)
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	ui := &app{screen: screen, ctx: ctx, options: options, events: make(chan func(), 64)}
	ui.push(home)
	ui.load()
	return ui.run()
}

func (ui *app) load() {
	prefs, err := config.LoadConfig()
	if err != nil {
		prefs = &config.Config{}
	}
	ui.language = resolveLanguage(prefs.Language, systemLocale)
	if err != nil {
		ui.notify(ui.tr("配置读取失败，已使用默认设置"))
	}
	if prefs.Output == "" {
		prefs.Output = "."
	}
	if prefs.Threads < 1 || prefs.Threads > 10 {
		prefs.Threads = 3
	}
	if qualityName(prefs.Quality) == "" {
		prefs.Quality = 6
	}
	ui.prefs = *prefs
	if ui.options.ProxyURL == "" {
		ui.options.ProxyURL = prefs.Proxy
	}
	ui.updateProxyError = updater.SetProxy(ui.options.ProxyURL)
	ui.options.Save = ui.options.Save && !prefs.NoSave
	ui.persist = ui.options.Save
	ui.options.AllowPrompt = false
	ui.options.Quiet = true
	saved, err := config.LoadAccount()
	if err != nil {
		ui.readError = true
		ui.notify(ui.tr("账户文件读取失败，仅可临时登录"))
	} else {
		ui.user = *saved
	}
}

func (ui *app) run() error {
	input := make(chan tcell.Event, 32)
	stop := make(chan struct{})
	defer close(stop)
	go ui.screen.ChannelEvents(input, stop)
	ticker := time.NewTicker(100 * time.Millisecond)
	defer ticker.Stop()
	defer func() {
		if ui.active != nil {
			ui.active.cancel()
			if ui.active.finished != nil {
				<-ui.active.finished
			}
		}
	}()
	ui.draw()
	for !ui.done {
		select {
		case <-ui.ctx.Done():
			return nil
		case event, open := <-input:
			if !open {
				return nil
			}
			switch event := event.(type) {
			case *tcell.EventKey:
				ui.key(event)
			case *tcell.EventMouse:
				ui.mouse(event)
			case *tcell.EventPaste:
				ui.pasting = event.Start()
			case *tcell.EventResize:
				// Repaint the new layout, not the old buffer at the new size.
				ui.syncPending = true
			case *tcell.EventError:
				return event
			}
		case apply := <-ui.events:
			apply()
		case now := <-ticker.C:
			expired := ui.message != "" && !now.Before(ui.expires)
			if expired {
				ui.message = ""
			}
			if !expired && ui.active == nil && !ui.current().loading && (ui.popup == nil || (!ui.popup.waiting && ui.popup.deadline.IsZero())) && !ui.installing {
				continue
			}
			ui.frame++
		}
		if !ui.pasting && !ui.done && (len(input) == 0 || ui.popup == nil || ui.popup.field == nil) {
			ui.draw()
		}
	}
	return nil
}

func (ui *app) post(apply func()) {
	select {
	case ui.events <- apply:
	case <-ui.ctx.Done():
	}
}

func (ui *app) notify(message string) {
	ui.message = message
	ui.expires = time.Now().Add(5 * time.Second)
}

func (ui *app) current() *view {
	return ui.stack[len(ui.stack)-1]
}

func (ui *app) push(target page) *view {
	next := &view{page: target}
	ui.stack = append(ui.stack, next)
	return next
}

func (ui *app) back() {
	if popup := ui.popup; popup != nil {
		ui.popup = nil
		if popup.cancel != nil {
			popup.cancel()
		}
		if popup.onBack != nil {
			popup.onBack()
		}
		return
	}
	if len(ui.stack) > 1 {
		if cancel := ui.current().cancel; cancel != nil {
			cancel()
		}
		ui.stack = ui.stack[:len(ui.stack)-1]
	}
}

func (ui *app) showTasks() {
	if ui.active != nil && ui.active.answer != nil {
		ui.jobActions(ui.active)
		return
	}
	if ui.current().page == tasks {
		ui.back()
		return
	}
	if ui.current().page == trackDetails {
		ui.back()
		if ui.current().page == tasks {
			return
		}
	}
	page := ui.push(tasks)
	pending := ui.pending()
	for index, job := range ui.jobs {
		if job == pending {
			page.selected = index
		}
	}
}

func (ui *app) quit() {
	if ui.installing {
		ui.notify(ui.tr("更新安装中"))
		return
	}
	if ui.popup != nil && ui.popup.cancel != nil {
		ui.back()
	}
	pending := ui.pending()
	if pending == nil {
		ui.done = true
		return
	}
	ui.choose(ui.tr("还有下载任务"), pending.name(ui.language), row{ui.tr("继续下载"), "", nil},
		row{ui.tr("取消任务并退出"), "", func() { ui.done = true }})
}

func (ui *app) choose(title, note string, choices ...row) {
	ui.popup = &dialog{title: title, note: note, choices: choices}
}

func (ui *app) prompt(title, note, initial string, hidden bool, submit func(string)) {
	field := newEditor(initial, hidden)
	field.submit = submit
	ui.popup = &dialog{title: title, note: note, field: field}
}

func newEditor(initial string, hidden bool) *editor {
	content := []rune(initial)
	return &editor{text: content, cursor: len(content), selected: len(content) > 0, hidden: hidden}
}

func (ui *app) activate(index int) {
	if ui.popup != nil {
		popup := ui.popup
		if index < 0 || index >= len(popup.choices) {
			return
		}
		ui.popup = nil
		if action := popup.choices[index].selectRow; action != nil {
			action()
		}
		return
	}
	rows := ui.rows()
	if index >= 0 && index < len(rows) {
		ui.current().selected = index
		if rows[index].selectRow != nil {
			rows[index].selectRow()
		}
	}
}

func (ui *app) move(delta int) {
	if ui.popup != nil {
		if ui.popup.form != nil {
			ui.popup.moveControl(delta)
			return
		}
		count := len(ui.popup.choices)
		if count > 0 {
			ui.popup.selected = (ui.popup.selected + delta + count) % count
		}
		return
	}
	count := len(ui.rows())
	if count > 0 {
		ui.current().selected = (ui.current().selected + delta + count) % count
	}
}

func (ui *app) key(event *tcell.EventKey) {
	key := event.Key()
	if width, height := ui.screen.Size(); width < 26 || height < 9 {
		if key == tcell.KeyCtrlC || (ui.popup == nil && event.Rune() == 'q') {
			ui.quit()
		}
		return
	}
	if ui.pasting {
		if ui.popup != nil && ui.popup.field != nil && key == tcell.KeyRune {
			if ui.popup.form != nil {
				ui.popup.note = ""
			}
			ui.popup.field.insert(event.Rune())
		}
		return
	}
	if key == tcell.KeyCtrlC {
		ui.quit()
		return
	}
	if key == tcell.KeyCtrlL {
		ui.syncPending = true
		return
	}
	if key == tcell.KeyEscape {
		ui.back()
		return
	}
	if ui.popup != nil && ui.popup.form != nil {
		ui.credentialKey(event)
		return
	}
	if ui.popup != nil && ui.popup.field != nil {
		ui.edit(event)
		return
	}
	if ui.popup != nil && ui.popup.waiting {
		return
	}
	selection := ui.current().selected
	if ui.popup == nil && ui.trackKey(event) {
		return
	}
	step := 1
	if ui.popup != nil {
		selection = ui.popup.selected
	} else if ui.current().page == home {
		step = ui.columns()
	}
	switch key {
	case tcell.KeyUp:
		ui.move(-step)
	case tcell.KeyDown:
		ui.move(step)
	case tcell.KeyLeft, tcell.KeyBacktab:
		ui.move(-1)
	case tcell.KeyRight, tcell.KeyTab:
		ui.move(1)
	case tcell.KeyEnter:
		ui.activate(selection)
	case tcell.KeyRune:
		if event.Rune() >= '1' && event.Rune() <= '9' {
			ui.activate(int(event.Rune() - '1'))
			return
		}
	}
	if ui.popup != nil {
		return
	}
	switch key {
	case tcell.KeyF1:
		for len(ui.stack) > 1 {
			ui.back()
		}
	case tcell.KeyF2:
		ui.showTasks()
	case tcell.KeyRune:
		switch event.Rune() {
		case 'q', 'Q':
			ui.quit()
		case '/':
			ui.openSearch()
		}
	}
}

func (field *editor) insert(value rune) {
	if !unicode.IsPrint(value) {
		return
	}
	if field.selected {
		field.text, field.cursor, field.selected = nil, 0, false
	}
	if len(field.text) >= 4096 {
		return
	}
	field.text = append(field.text, 0)
	copy(field.text[field.cursor+1:], field.text[field.cursor:])
	field.text[field.cursor] = value
	field.cursor++
}

func (ui *app) edit(event *tcell.EventKey) {
	field := ui.popup.field
	if field.selected {
		switch event.Key() {
		case tcell.KeyDelete, tcell.KeyBackspace, tcell.KeyBackspace2:
			field.text, field.cursor, field.selected = nil, 0, false
			return
		case tcell.KeyTab, tcell.KeyRune:
		default:
			field.selected = false
		}
	}
	switch event.Key() {
	case tcell.KeyRune:
		field.insert(event.Rune())
	case tcell.KeyCtrlA:
		field.selected = true
	case tcell.KeyHome:
		field.cursor = 0
	case tcell.KeyEnd, tcell.KeyCtrlE:
		field.cursor = len(field.text)
	case tcell.KeyLeft:
		field.cursor = max(0, field.cursor-1)
	case tcell.KeyRight:
		field.cursor = min(len(field.text), field.cursor+1)
	case tcell.KeyBackspace, tcell.KeyBackspace2:
		if field.cursor > 0 {
			field.cursor--
			field.text = append(field.text[:field.cursor], field.text[field.cursor+1:]...)
		}
	case tcell.KeyDelete:
		if field.cursor < len(field.text) {
			field.text = append(field.text[:field.cursor], field.text[field.cursor+1:]...)
		}
	case tcell.KeyCtrlU:
		field.cursor, field.text = 0, nil
	case tcell.KeyTab:
		if field.tab != nil {
			field.tab(-1)
		}
	case tcell.KeyEnter:
		if len(field.text) == 0 || (!field.hidden && strings.TrimSpace(string(field.text)) == "") {
			if field.tab == nil {
				ui.popup.note = ui.tr("请输入内容")
			}
			return
		}
		ui.popup = nil
		field.submit(string(field.text))
	}
}

func (ui *app) mouse(event *tcell.EventMouse) {
	buttons := event.Buttons()
	pressed := buttons&tcell.Button1 != 0
	click := pressed && !ui.mouseDown
	ui.mouseDown = pressed
	switch {
	case buttons&tcell.WheelUp != 0:
		ui.move(-1)
	case buttons&tcell.WheelDown != 0:
		ui.move(1)
	case click:
		column, line := event.Position()
		for _, hit := range ui.hits {
			if column >= hit.left && column < hit.right && line >= hit.top && line < hit.bottom {
				hit.action()
				break
			}
		}
	}
}

func (ui *app) spinner() string {
	frames := []rune("⠋⠙⠹⠸⠼⠴⠦⠧⠇⠏")
	return string(frames[ui.frame%len(frames)])
}

func qualityName(id int) string {
	switch id {
	case 5:
		return "MP3 320 kbps"
	case 6:
		return "FLAC 16/44.1"
	case 7:
		return "FLAC 24/96"
	case 27:
		return "FLAC 24/192"
	}
	return ""
}

func (ui *app) route() string {
	if ui.options.DisableProxySite || ui.prefs.NoCDN {
		return ui.tr("直连")
	}
	return ui.tr("内置反代")
}

func (ui *app) identity() string {
	if email, _, found := strings.Cut(ui.user.Email, "@"); found && email != "" {
		return email
	}
	if ui.user.UserID > 0 {
		return fmt.Sprintf(ui.tr("用户 %d"), ui.user.UserID)
	}
	return "Qobuz"
}
