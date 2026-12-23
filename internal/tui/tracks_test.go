package tui

import (
	"slices"
	"strings"
	"testing"

	"github.com/gdamore/tcell/v2"

	"github.com/WenqiOfficial/qobuz-dl-go/internal/api"
	"github.com/WenqiOfficial/qobuz-dl-go/internal/engine"
)

func TestSelectQueueAndInspectTracks(t *testing.T) {
	screen := tcell.NewSimulationScreen("UTF-8")
	if err := screen.Init(); err != nil {
		t.Fatal(err)
	}
	defer screen.Fini()
	ui := &app{ctx: t.Context(), screen: screen, client: api.NewClientDirect("test", "test"), language: english, rateLimited: true}
	ui.push(home)
	v := ui.push(download)
	yes, no := true, false
	album := &api.AlbumMetadata{Title: "Album"}
	album.Tracks.Items = []api.TrackMetadata{
		{ID: 10, Title: "Full", Streamable: &yes},
		{ID: 11, Title: "Sample", Streamable: &no, Sampleable: true},
		{ID: 12, Title: "Restricted", Streamable: &no},
	}
	v.target = resource{kind: api.TypeAlbum, id: "123", title: album.Title}
	v.picker = &albumPicker{album: album, selected: make([]bool, 3)}
	key := func(r rune) { ui.key(tcell.NewEventKey(tcell.KeyRune, r, 0)) }
	for _, size := range [][2]int{{26, 9}, {40, 13}, {80, 24}, {124, 32}} {
		screen.SetSize(size[0], size[1])
		ui.language = chinese
		ui.draw()
		ui.language = english
		ui.draw()
		key('p')
		if !slices.Equal(v.picker.positions(), []int{1}) {
			t.Fatal("playable selection included a restricted track")
		}
		key('a')
		key('a')
		key('d')
		if len(ui.jobs) != 0 {
			t.Fatal("empty selection queued")
		}
	}
	key('p')
	v.selected = albumControls + 2
	key(' ')
	key('d')
	if len(ui.jobs) != 1 || ui.current().page != home {
		t.Fatal("selection did not queue")
	}
	task := ui.jobs[0]
	v.picker.toggleAll()
	if !slices.Equal(task.positions, []int{1, 3}) {
		t.Fatalf("selection changed after queueing: %v", task.positions)
	}
	ui.showTasks()
	ui.activate(0)
	task.state = running
	task.finished = make(chan struct{})
	task.cancel = func() {}
	task.latest.Store(&engine.Progress{Total: 2, Percent: 67, Restricted: 1, Tracks: []engine.TrackProgress{
		{Index: 1, FileName: "01. Full", Status: engine.StatusDownloading, Progress: 34},
		{Index: 3, FileName: "03. Restricted", Status: engine.StatusRestricted},
	}})
	ui.draw()
	rows := ui.rows()
	if ui.current().page != trackDetails || len(rows) != 3 || rows[1].detail != "34%" || rows[2].detail != "Restricted" {
		t.Fatal("wrong live track details")
	}
	task.latest.Store(&engine.Progress{Total: 2, Percent: 100, Completed: 1, Restricted: 1, Tracks: []engine.TrackProgress{
		{Index: 1, FileName: "01. Full", Status: engine.StatusComplete},
		{Index: 3, FileName: "03. Restricted", Status: engine.StatusRestricted},
	}})
	ui.finish(task, ui.client, nil)
	ui.language = chinese
	if task.state != limited || ui.rows()[1].detail != "已完成" || !strings.Contains(ui.queueSummary(), "有限制 1") {
		t.Fatal("incomplete album counted as full download")
	}
}

func TestPreviewEscapeDeclinesAndResumes(t *testing.T) {
	ui := &app{language: chinese}
	answer := make(chan bool, 1)
	ui.jobActions(&job{state: running, answer: answer})
	ui.back()
	select {
	case save := <-answer:
		if save {
			t.Fatal("escape approved preview")
		}
	default:
		t.Fatal("worker still waiting")
	}
}
