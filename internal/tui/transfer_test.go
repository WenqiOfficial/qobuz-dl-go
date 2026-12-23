package tui

import (
	"context"
	"fmt"
	"io"
	"math"
	"strings"
	"testing"
	"time"

	"github.com/gdamore/tcell/v2"

	"github.com/WenqiOfficial/qobuz-dl-go/internal/api"
	"github.com/WenqiOfficial/qobuz-dl-go/internal/engine"
)

func TestTransferQuestions(t *testing.T) {
	screen := tcell.NewSimulationScreen("UTF-8")
	if err := screen.Init(); err != nil {
		t.Fatal(err)
	}
	defer screen.Fini()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	task := &job{state: running, cancel: cancel, finished: make(chan struct{})}
	ui := &app{screen: screen, events: make(chan func()), active: task, jobs: []*job{task}}
	ui.push(tasks)
	request := &engine.Downgrade{
		Title: strings.Repeat("Long title ", 10), From: "FLAC 24/96", To: "FLAC 16/44.1",
		Failure: &engine.TransferError{Transfer: engine.Transfer{
			Attempt: 3, MaxAttempts: 3, Received: math.MaxInt64 - 1, Total: math.MaxInt64,
			Err: fmt.Errorf("private-signed-url: %w", io.ErrUnexpectedEOF),
		}},
	}
	lower := transferQuestion{title: request.Title, downgrade: request}
	other := transferQuestion{title: request.Title, alternative: &engine.Alternative{
		Title: request.Title, Album: "New album", Quality: request.From, Failure: request.Failure,
	}}
	ask := func(q transferQuestion, key tcell.Key, want bool) {
		t.Helper()
		result := make(chan bool, 1)
		go func() { result <- ui.confirmTransfer(ctx, task, q) }()
		select {
		case apply := <-ui.events:
			apply()
		case <-time.After(time.Second):
			t.Fatal("question did not reach the event loop")
		}
		if q.downgrade == nil && q.alternative == nil {
			if ui.popup.transfer != nil || ui.popup.title != ui.tr("试听片段 · 非完整曲目") {
				t.Fatal("preview reused a downgrade question")
			}
		} else {
			for _, size := range [][2]int{{26, 9}, {40, 13}, {80, 24}} {
				screen.SetSize(size[0], size[1])
				ui.draw()
				var frame strings.Builder
				for y := 0; y < size[1]; y++ {
					for x := 0; x < size[0]; {
						r, _, _, width := screen.GetContent(x, y)
						frame.WriteRune(r)
						x += width
					}
					frame.WriteByte('\n')
				}
				want := []string{request.From, "3/3", "9223372036854775806B", "9223372036854775807B",
					ui.tr("音频提前中断"), ui.tr("取消任务")}
				if q.downgrade != nil {
					want = append(want, request.To, ui.tr("不降级"))
				} else {
					want = append(want, "New album", ui.tr("不更换"), ui.tr("从头下载"))
					if !strings.Contains(frame.String(), ui.tr("保留原专辑标签")) && !strings.Contains(frame.String(), ui.tr("保留原标签")) {
						t.Fatalf("missing tag policy at %v\n%s", size, frame.String())
					}
				}
				for _, value := range want {
					if !strings.Contains(frame.String(), value) || strings.Contains(frame.String(), "private") {
						t.Fatalf("missing %q or unsafe error at %v\n%s", value, size, frame.String())
					}
				}
			}
		}
		ui.key(tcell.NewEventKey(key, 0, 0))
		if key == tcell.KeyUp || key == tcell.KeyDown {
			ui.key(tcell.NewEventKey(tcell.KeyEnter, 0, 0))
		}
		select {
		case ok := <-result:
			if ok != want || task.answer != nil || task.question != (transferQuestion{}) {
				t.Fatal("wrong answer or stale pending question")
			}
		case <-time.After(time.Second):
			t.Fatal("worker still waiting")
		}
	}
	ui.language = chinese
	ask(lower, tcell.KeyEnter, false)
	ask(other, tcell.KeyEscape, false)
	ui.language = english
	ask(other, tcell.KeyDown, true)
	ask(lower, tcell.KeyEscape, false)
	ask(transferQuestion{title: "Preview"}, tcell.KeyEnter, false)
	ask(lower, tcell.KeyDown, true)
	ask(lower, tcell.KeyUp, false)
	if task.state != stopping || ctx.Err() == nil {
		t.Fatal("cancel did not stop the transfer")
	}
}

func TestLiveTransferDetails(t *testing.T) {
	transfer := engine.Transfer{Quality: "FLAC 24/96", Received: 720, Total: -1, Attempt: 2, MaxAttempts: 3, Err: io.EOF}
	task := &job{state: running, finished: make(chan struct{})}
	task.latest.Store(&engine.Progress{Transfer: transfer})
	ui := &app{language: english, jobs: []*job{task}}
	ui.push(tasks)
	ui.activate(0)
	if got := task.label(english); !strings.Contains(got, "Retry 2/3") || !strings.Contains(got, "Unexpected EOF") {
		t.Fatalf("retry progress = %q", got)
	}
	if got, _ := ui.popup.transfer.snapshot(english); got.Received != 720 || got.Total > 0 {
		t.Fatal("missing live byte count with unknown total")
	}
	transfer.Quality, transfer.Err, transfer.Received, transfer.Total = "FLAC 16/44.1", nil, 900, 900
	transfer.Source = "Alternate album"
	task.latest.Store(&engine.Progress{Transfer: transfer, Percent: 100, Completed: 1})
	task.state = completed
	if got, label := ui.popup.transfer.snapshot(english); got.Received != 900 || got.Source != transfer.Source || !strings.Contains(label, transfer.Quality) {
		t.Fatal("open detail panel lost the actual source or quality")
	}
	ui.back()
	task.album = &api.AlbumMetadata{}
	task.state = failed
	transfer.Err = &api.StatusError{Code: 503, Message: "private"}
	task.latest.Store(&engine.Progress{Tracks: []engine.TrackProgress{
		{Index: 7, FileName: "song", Status: engine.StatusFailed, Err: &engine.TransferError{Transfer: transfer}},
	}})
	ui.activate(0)
	ui.activate(1)
	got, _ := ui.popup.transfer.snapshot(english)
	if got.Received != 900 || ui.transferReason(got.Err) != "HTTP 503" {
		t.Fatal("album details did not use the selected track failure")
	}
}
