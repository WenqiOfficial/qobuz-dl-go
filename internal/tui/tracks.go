package tui

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"

	"github.com/WenqiOfficial/qobuz-dl-go/internal/api"
	"github.com/WenqiOfficial/qobuz-dl-go/internal/engine"
	"github.com/gdamore/tcell/v2"
)

type albumPicker struct {
	album    *api.AlbumMetadata
	selected []bool
}

func (p *albumPicker) positions() []int {
	out := make([]int, 0, len(p.selected))
	for i, yes := range p.selected {
		if yes {
			out = append(out, i+1)
		}
	}
	return out
}

func (p *albumPicker) toggleAll() {
	selectAll := len(p.positions()) != len(p.selected)
	for i := range p.selected {
		p.selected[i] = selectAll
	}
}

func (ui *app) setTarget(target resource) {
	v := ui.current()
	if v.cancel != nil {
		v.cancel()
	}
	v.target, v.picker, v.loading, v.selected = target, nil, false, 3
	if target.kind == api.TypeAlbum {
		ui.withLogin(func() { ui.loadTracks(v, true) })
	}
}

func (ui *app) loadTracks(v *view, retry bool) {
	ctx, cancel := context.WithCancel(ui.ctx)
	v.loading, v.cancel = true, cancel
	client, id := ui.client, v.target.id
	ui.clientUsed = true
	go func() {
		album, err := client.WithContext(ctx).GetAlbum(id)
		ui.post(func() {
			if ctx.Err() != nil {
				return
			}
			cancel()
			v.loading = false
			if err != nil {
				if errors.Is(err, api.ErrTokenInvalid) && ui.client == client {
					ui.check.token = expiredToken
					if retry && ui.current() == v && ui.popup == nil {
						ui.client = nil
						ui.withLogin(func() { ui.loadTracks(v, false) })
						return
					}
				}
				ui.notify(ui.explain(err))
				return
			}
			if len(album.Tracks.Items) == 0 {
				ui.notify(ui.tr("专辑没有曲目"))
				return
			}
			v.picker = &albumPicker{album: album, selected: make([]bool, len(album.Tracks.Items))}
			v.picker.toggleAll()
			v.target.title = album.Title
			v.target.detail = album.Artist.Name
		})
	}()
}

func (ui *app) queueTarget(v *view) {
	if v.target.id == "" {
		ui.editTarget()
		return
	}
	if v.loading {
		return
	}
	if v.target.kind == api.TypeAlbum && v.picker == nil {
		ui.withLogin(func() { ui.loadTracks(v, true) })
		return
	}
	if v.picker != nil && len(v.picker.positions()) == 0 {
		ui.notify(ui.tr("请至少选择一首曲目"))
		return
	}
	ui.withLogin(func() {
		if ui.enqueue(v.target, ui.prefs, v.picker) {
			ui.back()
		}
	})
}

const albumControls = 5

func (ui *app) downloadRows(v *view) []row {
	title := v.target.displayTitle(ui.language)
	if title == "" {
		title = ui.tr("链接或单曲 ID")
	}
	queue := ui.tr("加入下载队列")
	if v.target.kind == api.TypeAlbum && v.picker == nil {
		queue = ui.tr("加载曲目")
		if v.loading {
			queue = ui.tr("正在加载")
		}
	}
	rows := []row{
		{ui.tr("曲目 / 专辑"), title, ui.editTarget},
		{ui.tr("音质"), qualityName(ui.prefs.Quality), ui.pickQuality},
		{ui.tr("目录"), ui.prefs.Output, ui.pickDirectory},
		{queue, "", func() { ui.queueTarget(v) }},
	}
	p := v.picker
	if p == nil {
		return rows
	}
	count := len(p.positions())
	rows[0].detail = p.album.Artist.Name
	rows[3].detail = fmt.Sprintf(ui.tr("已选 %d/%d"), count, len(p.selected))
	toggle := ui.tr("全选")
	if count == len(p.selected) {
		toggle = ui.tr("清空选择")
	}
	rows = append(rows, row{toggle, "A", p.toggleAll})
	for i, track := range p.album.Tracks.Items {
		check := "[ ]"
		if p.selected[i] {
			check = "[✓]"
		}
		title := fmt.Sprintf("%s  %02d  %s", check, i+1, track.Title)
		if track.Version != "" {
			title += " (" + track.Version + ")"
		}
		detail := fmt.Sprintf("%d:%02d", track.Duration/60, track.Duration%60)
		if track.Streamable != nil && !*track.Streamable {
			reason := ui.tr("受限")
			if track.Sampleable {
				reason = ui.tr("仅试听")
			}
			detail = reason
		}
		rows = append(rows, row{title, detail, func() { p.selected[i] = !p.selected[i] }})
	}
	return rows
}

func (ui *app) trackKey(event *tcell.EventKey) bool {
	v := ui.current()
	if v.picker == nil && v.page != trackDetails {
		return false
	}
	_, h := ui.screen.Size()
	switch event.Key() {
	case tcell.KeyHome:
		v.selected = 0
	case tcell.KeyEnd:
		v.selected = len(ui.rows()) - 1
	case tcell.KeyPgUp:
		v.selected = max(0, v.selected-max(1, h-10))
	case tcell.KeyPgDn:
		v.selected = min(len(ui.rows())-1, v.selected+max(1, h-10))
	default:
		if v.picker == nil {
			return false
		}
		if event.Rune() >= '1' && event.Rune() <= '9' {
			ui.activate(albumControls + int(event.Rune()-'1'))
			return true
		}
		switch event.Rune() {
		case 'a', 'A':
			v.picker.toggleAll()
		case 'p', 'P':
			for i, track := range v.picker.album.Tracks.Items {
				v.picker.selected[i] = track.Streamable == nil || *track.Streamable
			}
		case 'd', 'D':
			ui.queueTarget(v)
		case ' ':
			if v.selected >= albumControls-1 {
				ui.activate(v.selected)
			}
		default:
			return false
		}
	}
	return true
}

func (lang language) trackStatus(track engine.TrackProgress) string {
	switch track.Status {
	case engine.StatusComplete:
		return withQuality(lang.tr("已完成"), track.Transfer)
	case engine.StatusExisting:
		return lang.tr("已存在")
	case engine.StatusDownloading:
		return lang.transferStatus(track.Transfer, track.Progress)
	case engine.StatusConfirming:
		return lang.tr("待确认试听")
	case engine.StatusDowngrade:
		return lang.tr("待确认降级")
	case engine.StatusAlternative:
		return lang.tr("待确认发行版")
	case engine.StatusRestricted:
		return lang.tr("受限")
	case engine.StatusPreviewSkipped:
		return lang.tr("已跳过试听")
	case engine.StatusPreviewSaved:
		return withQuality(lang.tr("已保存试听"), track.Transfer)
	case engine.StatusInterrupted:
		return lang.tr("已中断")
	case engine.StatusFailed:
		return lang.downloadError(track.Err)
	default:
		return lang.tr("排队中")
	}
}

func (lang language) downloadError(err error) string {
	switch {
	case errors.Is(err, os.ErrExist):
		return lang.tr("目标文件冲突")
	case errors.Is(err, api.ErrTrackUnavailable):
		return lang.tr("无完整播放权限")
	case hasTransferError(err), errors.Is(err, engine.ErrTagging), errors.Is(err, engine.ErrMediaChanged),
		errors.Is(err, engine.ErrInvalidMedia), errors.Is(err, engine.ErrInvalidRange):
		return lang.transferReason(err)
	default:
		return lang.explain(err)
	}
}

func (lang language) report(p *engine.Progress) string {
	var parts []string
	for _, part := range []struct {
		n     int
		label string
	}{
		{p.Restricted, "受限 %d"}, {p.Previews, "试听 %d"}, {p.Completed, "完成 %d"}, {p.Skipped, "已存在 %d"}, {p.Failed, "失败 %d"},
	} {
		if lang == english && part.n == 1 && part.label == "试听 %d" {
			parts = append(parts, "1 preview")
			continue
		}
		if part.n != 0 {
			parts = append(parts, fmt.Sprintf(lang.tr(part.label), part.n))
		}
	}
	return strings.Join(parts, " · ")
}

func (ui *app) openJob(task *job) {
	if task.answer != nil {
		ui.jobActions(task)
		return
	}
	if task.album == nil {
		p := task.latest.Load()
		if p != nil && p.Transfer.Attempt > 0 || task.state == failed && hasTransferError(task.failure) {
			ui.showTransfer(task, -1, task.name(ui.language))
		} else {
			ui.jobActions(task)
		}
		return
	}
	v := ui.push(trackDetails)
	v.job = task
	v.title = task.name(ui.language)
}

// Keep the controls visible while scrolling through an album. On very short
// terminals the whole list scrolls, so each control remains reachable.
func (ui *app) trackList(left, top, width, room int, rows []row) {
	v := ui.current()
	controls := 1
	if v.picker != nil {
		controls = albumControls
	}
	pinned := controls
	if room < controls+2 {
		pinned = 0
	}
	gap := 0
	if pinned > 0 && room >= controls+4 {
		gap = 1
	}
	visible := max(1, room-pinned-gap)
	start := max(pinned, min(v.selected-visible/2, len(rows)-visible))
	draw := func(index, y int) {
		item := rows[index]
		bg, fg, shade := ink, snow, muted
		if index%2 == 0 {
			bg = panel
		}
		if index < controls {
			shade = blue
			if (v.picker != nil && index == 3) || v.job != nil {
				fg = teal
			}
		} else {
			switch {
			case strings.HasPrefix(item.detail, ui.tr("已完成")) || strings.HasSuffix(item.detail, "%"):
				shade = teal
			case strings.HasPrefix(item.detail, ui.tr("受限")) || strings.HasPrefix(item.detail, ui.tr("仅试听")) ||
				item.detail == ui.tr("已跳过试听") || strings.HasPrefix(item.detail, ui.tr("已保存试听")) ||
				item.detail == ui.tr("待确认降级") || item.detail == ui.tr("待确认发行版") || strings.HasPrefix(item.detail, ui.tr("重试")):
				shade = amber
			case item.detail == ui.tr("已存在"):
				shade = blue
			}
		}
		if index == v.selected {
			bg, fg, shade = teal, ink, panel
		}
		ui.fill(left, y, width, 1, bg)
		limit := width / 2
		if index < controls && width > 35 {
			limit = width - cellWidth.StringWidth(item.title) - 4
		}
		right := min(limit, cellWidth.StringWidth(item.detail))
		ui.text(left+1, y, width-right-3, item.title, paint(fg, bg).Bold(index == v.selected || index < controls))
		ui.text(left+width-right-1, y, right, item.detail, paint(shade, bg))
		ui.bind(left, y, width, 1, func() { ui.activate(index) })
	}
	for i := 0; i < pinned; i++ {
		draw(i, top+i)
	}
	if gap > 0 {
		y := top + pinned
		if v.job != nil {
			ui.bar(left, y, width, v.job, ink)
		} else {
			ui.text(left, y, width, strings.Repeat("─", width), paint(dim, ink))
		}
	}
	for i := start; i < min(len(rows), start+visible); i++ {
		draw(i, top+pinned+gap+i-start)
	}
}

func (ui *app) detailRows(task *job) []row {
	rows := []row{{ui.tr("任务操作"), task.label(ui.language), func() { ui.jobActions(task) }}}
	p := task.latest.Load()
	if p == nil || len(p.Tracks) == 0 {
		for _, index := range task.positions {
			track := task.album.Tracks.Items[index-1]
			rows = append(rows, row{fmt.Sprintf("%02d. %s", index, track.Title), task.label(ui.language), func() { ui.jobActions(task) }})
		}
		return rows
	}
	for index, track := range p.Tracks {
		status := ui.trackStatus(track)
		rows = append(rows, row{track.FileName, status, func() {
			if task.answer != nil {
				ui.jobActions(task)
				return
			}
			if track.Transfer.Attempt > 0 || hasTransferError(track.Err) {
				ui.showTransfer(task, index, track.FileName)
				return
			}
			detail := status
			switch track.Status {
			case engine.StatusRestricted:
				detail = ui.tr("无完整播放权限")
			case engine.StatusFailed:
				if errors.Is(track.Err, os.ErrExist) {
					detail = ui.tr("请先移走空文件或同名目录")
				}
			}
			ui.choose(track.FileName, detail, row{ui.tr("返回"), "", nil}, row{ui.tr("任务操作"), "", func() { ui.jobActions(task) }})
		}})
	}
	return rows
}
