package tui

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sync/atomic"
	"time"

	"github.com/WenqiOfficial/qobuz-dl-go/internal/api"
	"github.com/WenqiOfficial/qobuz-dl-go/internal/auth"
	"github.com/WenqiOfficial/qobuz-dl-go/internal/config"
	"github.com/WenqiOfficial/qobuz-dl-go/internal/engine"
)

type jobState int

const (
	queued jobState = iota
	running
	stopping
	cancelled
	failed
	completed
	limited
	skipped
)

type job struct {
	resource
	album     *api.AlbumMetadata
	positions []int
	prefs     config.Config
	state     jobState
	problem   string
	failure   error
	cancel    context.CancelFunc
	finished  chan struct{}
	latest    atomic.Pointer[engine.Progress]
	question  transferQuestion
	answer    chan bool
	retried   bool
}

func (task *job) name(lang language) string {
	if progress := task.latest.Load(); progress != nil && progress.Title != "" {
		return progress.Title
	}
	return task.displayTitle(lang)
}

func (task *job) percent() int {
	if task.state == completed || task.state == skipped {
		return 100
	}
	if progress := task.latest.Load(); progress != nil {
		return progress.Percent
	}
	return 0
}

func (task *job) label(lang language) string {
	switch task.state {
	case queued:
		if task.problem != "" {
			return lang.tr(task.problem)
		}
		return lang.tr("排队中")
	case running:
		if task.finished == nil {
			return lang.tr("验证账户")
		}
		if task.answer != nil {
			if task.question.alternative != nil {
				return lang.tr("待确认发行版")
			}
			if task.question.downgrade != nil {
				return lang.tr("待确认降级")
			}
			return lang.tr("待确认试听")
		}
		if progress := task.latest.Load(); progress != nil {
			if task.album == nil {
				return lang.transferStatus(progress.Transfer, progress.Percent)
			}
			return fmt.Sprintf("%d/%d · %d%%", progress.Completed+progress.Skipped+progress.Previews+progress.Restricted+progress.Failed, progress.Total, progress.Percent)
		}
		return fmt.Sprintf("%d%%", task.percent())
	case stopping:
		return lang.tr("正在取消")
	case cancelled:
		return lang.tr("已取消")
	case failed:
		return lang.downloadError(task.failure)
	case skipped:
		if errors.Is(task.failure, api.ErrTrackUnavailable) {
			return lang.tr("受限")
		}
		if errors.Is(task.failure, engine.ErrPreviewSkipped) {
			return lang.tr("已跳过试听")
		}
		return lang.tr("已跳过")
	case limited, completed:
		if progress := task.latest.Load(); progress != nil {
			if task.album == nil && progress.Previews > 0 {
				return withQuality(lang.tr("已保存试听"), progress.Transfer)
			}
			if task.album == nil && progress.Transfer.Quality != "" {
				return withQuality(lang.tr("已完成"), progress.Transfer)
			}
			if report := lang.report(progress); report != "" {
				return report
			}
		}
		return lang.tr("已完成")
	}
	return ""
}

func (ui *app) enqueue(target resource, prefs config.Config, picker *albumPicker) bool {
	task := &job{resource: target, prefs: prefs}
	if picker != nil {
		task.album, task.positions = picker.album, picker.positions()
	}
	for _, existing := range ui.jobs {
		if existing.id == target.id && existing.kind == target.kind && existing.state <= stopping && existing.prefs.Output == prefs.Output && slices.Equal(task.positions, existing.positions) {
			ui.notify(ui.tr("已在下载队列中"))
			return false
		}
	}
	ui.jobs = append(ui.jobs, task)
	ui.notify(ui.tr("已加入队列 · ") + task.name(ui.language))
	ui.startNext()
	return true
}

func (ui *app) pending() *job {
	if ui.active != nil {
		return ui.active
	}
	for _, task := range ui.jobs {
		if task.state == queued {
			return task
		}
	}
	return nil
}

func (ui *app) startNext() {
	if ui.active != nil || ui.done {
		return
	}
	task := ui.pending()
	if task == nil {
		return
	}
	if ui.rateLimited {
		task.problem = "队列已暂停 · 请求过于频繁"
		return
	}
	if ui.client == nil {
		task.problem = "等待登录"
		return
	}
	ui.active = task
	task.state, task.problem, task.finished, task.failure = running, "", nil, nil
	ctx, cancel := context.WithCancel(ui.ctx)
	task.cancel = cancel
	if !ui.clientUsed {
		ui.beginTransfer(ctx, task)
		return
	}
	manager := ui.manager(ui.options)
	previous := ui.client
	go func() {
		_, _, err := manager.PrepareContext(ctx)
		ui.post(func() {
			if ctx.Err() != nil {
				return
			}
			if ui.client != previous {
				task.cancel()
				task.state, ui.active = queued, nil
				ui.startNext()
				return
			}
			if err != nil {
				ui.check = checkResult(manager, err)
				ui.finish(task, previous, err)
				return
			}
			save := ui.persist
			ui.useSession(manager, save)
			if save && !ui.persist {
				ui.notify(ui.tr("保存失败，本次登录仅在当前窗口有效"))
			}
			ui.beginTransfer(ctx, task)
		})
	}()
}

func (ui *app) beginTransfer(ctx context.Context, task *job) {
	ui.clientUsed = true
	client := ui.client
	task.finished = make(chan struct{})
	go func() {
		err := ui.transfer(ctx, task, client)
		close(task.finished)
		ui.post(func() { ui.finish(task, client, err) })
	}()
}

func (ui *app) transfer(ctx context.Context, task *job, client *api.Client) error {
	worker := engine.New(client.WithContext(ctx))
	worker.SetConcurrency(task.prefs.Threads)
	worker.OnProgress = func(progress engine.Progress) { task.latest.Store(&progress) }
	worker.ConfirmPreview = func(title string) bool {
		return ui.confirmTransfer(ctx, task, transferQuestion{title: title})
	}
	worker.ConfirmAlternative = func(request engine.Alternative) bool {
		return ui.confirmTransfer(ctx, task, transferQuestion{title: request.Title, alternative: &request})
	}
	worker.ConfirmDowngrade = func(request engine.Downgrade) bool {
		return ui.confirmTransfer(ctx, task, transferQuestion{title: request.Title, downgrade: &request})
	}
	if task.kind == api.TypeAlbum {
		return worker.DownloadSelection(ctx, task.album, task.prefs.Quality, task.prefs.Output, task.positions)
	}
	return worker.DownloadTrack(ctx, task.id, task.prefs.Quality, task.prefs.Output, nil)
}

type transferQuestion struct {
	title       string
	alternative *engine.Alternative
	downgrade   *engine.Downgrade
}

// Album workers serialize questions. Only the event loop owns the visible
// prompt, and cancellation unblocks a worker waiting on any question.
func (ui *app) confirmTransfer(ctx context.Context, task *job, question transferQuestion) bool {
	answer := make(chan bool, 1)
	select {
	case ui.events <- func() {
		if task.state != running || ctx.Err() != nil {
			answer <- false
			return
		}
		task.question, task.answer = question, answer
		inQueue := ui.popup == nil && (ui.current().job == task || ui.current().page == tasks)
		inDetails := ui.popup != nil && ui.popup.transfer != nil && ui.popup.transfer.task == task
		if inQueue || inDetails {
			ui.jobActions(task)
		}
	}:
	case <-ctx.Done():
		return false
	}
	select {
	case allowed := <-answer:
		return allowed
	case <-ctx.Done():
		return false
	}
}

func (ui *app) finish(task *job, client *api.Client, err error) {
	task.cancel()
	task.answer, task.question = nil, transferQuestion{}
	ui.active = nil
	switch {
	case err == nil:
		task.state = completed
		if p := task.latest.Load(); p != nil && p.Previews+p.Restricted > 0 {
			task.state = limited
		}
	case task.state == stopping || errors.Is(err, context.Canceled):
		task.state = cancelled
	case errors.Is(err, engine.ErrPreviewSkipped), errors.Is(err, api.ErrTrackUnavailable):
		task.state, task.failure = skipped, err
	default:
		task.state, task.failure = failed, err
		if errors.Is(err, api.ErrRateLimited) {
			ui.rateLimited = true
			ui.retryAt = time.Now()
			var response *api.StatusError
			if errors.As(err, &response) && response.RetryAfter != nil {
				ui.retryAt = ui.retryAt.Add(*response.RetryAfter)
			}
		}
		expired := errors.Is(err, api.ErrTokenInvalid)
		missing := errors.Is(err, auth.ErrLoginRequired) || errors.Is(err, api.ErrBadCredentials)
		if client == ui.client && (expired || missing) {
			ui.check.token = expiredToken
		}
		if (expired || missing) && !task.retried && !ui.rateLimited {
			task.retried, task.state = true, queued
			if client == ui.client {
				ui.client = nil
				task.problem = "等待登录"
				if ui.popup == nil {
					if missing {
						ui.signIn(ui.tr("登录后继续下载"), ui.startNext)
					} else {
						ui.withLogin(ui.startNext)
					}
				}
				return
			}
		}
	}
	ui.notify(task.label(ui.language) + " · " + task.name(ui.language))
	ui.startNext()
}

func (ui *app) resume() bool {
	if delay := time.Until(ui.retryAt); delay > 0 {
		ui.notify(fmt.Sprintf(ui.tr("请在 %d 秒后重试"), int64(delay/time.Second)+1))
		return false
	}
	ui.rateLimited = false
	return true
}

func (ui *app) jobActions(task *job) {
	if task.answer != nil {
		answer := task.answer
		respond := func(allow bool) {
			if task.answer == answer {
				task.answer, task.question = nil, transferQuestion{}
				answer <- allow
			}
		}
		title, decline, accept := ui.tr("试听片段 · 非完整曲目"), ui.tr("跳过"), ui.tr("另存为 [Preview]")
		if d := task.question.downgrade; d != nil {
			title, decline, accept = ui.tr("降低音质？"), ui.tr("不降级"), fmt.Sprintf(ui.tr("改用 %s"), d.To)
		} else if task.question.alternative != nil {
			title, decline, accept = ui.tr("换用其他发行版？"), ui.tr("不更换"), ui.tr("从头下载")
		}
		ui.choose(title, task.question.title,
			row{decline, "", func() { respond(false) }},
			row{accept, "", func() { respond(true) }},
			row{ui.tr("取消任务"), "", func() {
				task.state = stopping
				task.cancel()
				respond(false)
			}})
		if task.question.downgrade != nil || task.question.alternative != nil {
			ui.popup.transfer = &transferPanel{task: task, index: -1}
		}
		ui.popup.onBack = func() { respond(false) }
		return
	}
	if task.state == stopping {
		return
	}
	if task.state == queued || task.state == running {
		defaultAction := row{ui.tr("返回"), "", nil}
		if task.state == queued && ui.rateLimited {
			defaultAction = row{ui.tr("继续队列"), "", func() {
				if ui.resume() {
					ui.startNext()
				}
			}}
		}
		if task.state == queued && ui.client == nil {
			defaultAction = row{ui.tr("登录并继续"), "", func() { ui.withLogin(ui.startNext) }}
		}
		ui.choose(task.name(ui.language), task.label(ui.language), defaultAction, row{ui.tr("取消任务"), "", func() {
			switch task.state {
			case running:
				task.state = stopping
				task.cancel()
				if task.finished == nil {
					ui.finish(task, ui.client, context.Canceled)
				}
			case queued:
				task.state = cancelled
				ui.startNext()
			}
		}})
		return
	}
	var options []row
	if task.album != nil {
		options = append(options, row{ui.tr("重新选曲"), "", func() {
			v := ui.push(download)
			v.target, v.selected = task.resource, 3
			v.picker = &albumPicker{album: task.album, selected: make([]bool, len(task.album.Tracks.Items))}
			for _, pos := range task.positions {
				v.picker.selected[pos-1] = true
			}
		}})
	}
	if task.state != completed && task.state != limited {
		options = append(options, row{ui.tr("重试"), "", func() {
			if !ui.resume() {
				return
			}
			ui.withLogin(func() {
				task.state, task.retried, task.problem = queued, false, ""
				task.latest.Store(nil)
				ui.startNext()
			})
		}})
	}
	options = append(options, row{ui.tr("移除记录"), "", func() {
		if ui.current().job == task {
			ui.back()
		}
		for index, item := range ui.jobs {
			if item == task {
				ui.jobs = append(ui.jobs[:index], ui.jobs[index+1:]...)
				break
			}
		}
	}})
	ui.choose(task.name(ui.language), task.label(ui.language)+" · "+task.prefs.Output, options...)
}
