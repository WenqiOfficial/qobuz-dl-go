package tui

import (
	"testing"

	"github.com/gdamore/tcell/v2"
)

func TestWideTextAcrossFrames(t *testing.T) {
	screen := tcell.NewSimulationScreen("UTF-8")
	if err := screen.Init(); err != nil {
		t.Fatal(err)
	}
	defer screen.Fini()
	screen.SetSize(24, 1)
	ui := &app{screen: screen}
	ui.canvas.Resize(24, 1)
	style := paint(snow, ink)
	for _, line := range []string{"  你好，listener", "   应用凭证", "  你好，listener"} {
		ui.canvas.Fill(' ', style)
		ui.text(0, 0, 24, line, style)
		ui.present(24, 1)
		// Windows marks the hidden column clean too. It must not cache
		// the previous frame's glyph while another character covers it.
		for x := 0; x < 24; x++ {
			want, _, _, _ := ui.canvas.GetContent(x, 0)
			if got, _, _, _ := screen.GetContent(x, 0); got != want {
				t.Fatalf("%q column %d: got %q, want %q", line, x, got, want)
			}
		}
	}
	ui.fill(3, 0, 12, 1, tile)
	ui.present(24, 1)
	if r, _, _, _ := screen.GetContent(2, 0); r != ' ' {
		t.Fatalf("wide character %q extends into dialog", r)
	}
}
