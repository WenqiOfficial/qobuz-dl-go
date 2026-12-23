package tui

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"

	"github.com/WenqiOfficial/qobuz-dl-go/internal/api"
	"github.com/WenqiOfficial/qobuz-dl-go/internal/engine"
)

func withQuality(label string, transfer engine.Transfer) string {
	if transfer.Quality == "" {
		return label
	}
	return label + " · " + transfer.Quality
}

func (lang language) transferStatus(t engine.Transfer, percent int) string {
	if t.Err != nil {
		return fmt.Sprintf(lang.tr("重试 %d/%d"), t.Attempt, t.MaxAttempts) + " · " + lang.transferReason(t.Err)
	}
	if t.Attempt > 0 && t.Total <= 0 {
		return withQuality(fmt.Sprintf("%d B", t.Received), t)
	}
	return withQuality(fmt.Sprintf("%d%%", percent), t)
}

func hasTransferError(err error) bool {
	var failure *engine.TransferError
	return errors.As(err, &failure)
}

func (lang language) transferReason(err error) string {
	cause := engine.TransferCause(err)
	switch cause {
	case engine.ErrTagging:
		return lang.tr("标签写入失败")
	case engine.ErrInvalidRange:
		return lang.tr("续传范围不符")
	case engine.ErrInvalidMedia:
		return lang.tr("音频数据无效")
	case engine.ErrMediaChanged:
		return lang.tr("音频内容已变更")
	case io.ErrUnexpectedEOF:
		return lang.tr("音频提前中断")
	case context.DeadlineExceeded:
		return lang.tr("传输超时")
	case context.Canceled:
		return lang.tr("已取消")
	case engine.ErrMediaWrite:
		return lang.tr("文件写入失败")
	case api.ErrTrackUnavailable, api.ErrInvalidResponse:
		return lang.downloadError(cause)
	}
	if status, ok := cause.(*api.StatusError); ok {
		return fmt.Sprintf("HTTP %d", status.Code)
	}
	return lang.tr("网络传输失败")
}

type transferPanel struct {
	task  *job
	index int // Index in the selected album tracks, or -1 for a single.
}

func (ui *app) showTransfer(task *job, index int, title string) {
	ui.choose(ui.tr("传输详情"), title, row{ui.tr("返回"), "", nil},
		row{ui.tr("任务操作"), "", func() { ui.jobActions(task) }})
	ui.popup.transfer = &transferPanel{task: task, index: index}
}

// Read a fresh snapshot on every frame. A confirmation instead shows
// the exact failed attempt, even while other tracks are still downloading.
func (p *transferPanel) snapshot(lang language) (engine.Transfer, string) {
	var t engine.Transfer
	task := p.task
	if d := task.question.downgrade; d != nil {
		if d.Failure != nil {
			t = d.Failure.Transfer
		}
		return t, d.From + " → " + d.To
	}
	if a := task.question.alternative; a != nil {
		if a.Failure != nil {
			t = a.Failure.Transfer
		}
		t.Source = a.Album
		return t, a.Quality + " · " + lang.tr("保留原专辑标签")
	}
	label, err := task.label(lang), task.failure
	runningTransfer := task.state == running
	if progress := task.latest.Load(); progress != nil {
		t = progress.Transfer
		if p.index >= 0 && p.index < len(progress.Tracks) {
			track := progress.Tracks[p.index]
			t, err, label = track.Transfer, track.Err, lang.trackStatus(track)
			runningTransfer = track.Status == engine.StatusDownloading
		}
	}
	var failure *engine.TransferError
	if errors.As(err, &failure) {
		t = failure.Transfer
	}
	if errors.Is(err, context.Canceled) {
		t.Err = nil
		label = withQuality(lang.tr("已取消"), t)
	} else if err != nil {
		t.Err = err
		label = withQuality(lang.tr("下载失败"), t)
	} else if runningTransfer && t.Err != nil {
		label = withQuality(lang.tr("重试中"), t)
	} else if runningTransfer && t.Total <= 0 {
		label = withQuality(lang.tr("下载中"), t)
	}
	return t, label
}

func (ui *app) transferOverlay(width, height int) {
	popup := ui.popup
	t, label := popup.transfer.snapshot(ui.language)
	// Keep exact byte counts on separate lines. At 26 × 9 a long song title
	// can share the header, leaving the source and actions visible.
	box := min(62, width)
	pad := min(2, (box-26)/2)
	lines := 6 + len(popup.choices)
	var source []string
	if t.Source != "" {
		rest := ui.tr("来源专辑") + " · " + t.Source
		if cellWidth.StringWidth(rest) > box-2*pad {
			rest = ui.tr("来源") + " " + t.Source
		}
		for len(source) < 2 && lines < height && cellWidth.StringWidth(rest) > box-2*pad {
			first := cellWidth.Truncate(rest, box-2*pad, "")
			source = append(source, first)
			rest = strings.TrimSpace(strings.TrimPrefix(rest, first))
			lines++
		}
		source = append(source, rest)
		lines++
	}
	compact := lines > height
	if compact {
		lines--
	}
	gap := 0
	if height >= lines+5 {
		gap = 1
		lines += 4
	}
	left, top := (width-box)/2, (height-lines)/2
	ui.fill(left, top, box, lines, tile)
	if gap > 0 {
		ui.text(left, top, box, strings.Repeat("─", box), paint(teal, tile))
		top++
	}
	left, box = left+pad, box-2*pad
	title := popup.title
	if compact {
		title += " · " + popup.note
	}
	ui.text(left, top, box-4, title, paint(snow, tile).Bold(true))
	ui.text(left+box-3, top, 3, "Esc", paint(muted, tile))
	ui.bind(left+box-4, top, 4, 1, ui.back)
	line := top + 1 + gap
	if !compact {
		ui.text(left, top+1, box, popup.note, paint(muted, tile))
		line++
	}
	for _, text := range source {
		ui.text(left, line, box, text, paint(snow, tile))
		line++
	}
	if cellWidth.StringWidth(label) > box {
		label = strings.ReplaceAll(strings.ReplaceAll(label, " → ", "→"), " · ", " ")
		if a := popup.transfer.task.question.alternative; a != nil && cellWidth.StringWidth(label) > box {
			label = a.Quality + " " + ui.tr("保留原标签")
		}
	}
	ui.text(left, line, box, label, paint(teal, tile).Bold(true))
	cause, color := ui.tr("尝试次数"), muted
	count := fmt.Sprintf("%d/%d", t.Attempt, t.MaxAttempts)
	if t.MaxAttempts == 0 {
		count = "—"
	}
	if t.Err != nil {
		cause, color = ui.transferReason(t.Err), amber
		if full := ui.tr("尝试次数") + " " + count; cellWidth.StringWidth(cause+full)+1 <= box {
			count = full
		}
	}
	ui.pair(left, line+1, box, cause, count, tile, color)
	total := ui.tr("未知")
	if t.Total > 0 {
		total = fmt.Sprintf("%dB", t.Total)
	}
	received, size := ui.tr("已接收"), fmt.Sprintf("%dB", t.Received)
	if cellWidth.StringWidth(received+size)+1 > box {
		received = ui.tr("已收")
	}
	ui.pair(left, line+2, box, received, size, tile, snow)
	ui.pair(left, line+3, box, ui.tr("总计"), total, tile, snow)
	ui.drawChoices(left, line+4+gap, box)
}
