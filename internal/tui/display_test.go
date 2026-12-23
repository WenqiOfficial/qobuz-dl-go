package tui

import (
	"strings"
	"testing"

	"github.com/gdamore/tcell/v2"
)

func TestLanguageSelection(t *testing.T) {
	for _, test := range []struct {
		preference, system string
		want               language
	}{
		{"", "zh_CN.UTF-8", chinese},
		{"auto", "zh-Hant-TW", chinese},
		{"auto", "en-GB", english},
		{"auto", "fr_CA", english},
		{"auto", "", english},
		{"en", "zh-CN", english},
		{"zh-CN", "en-US", chinese},
	} {
		got := resolveLanguage(test.preference, func() string { return test.system })
		if got != test.want {
			t.Errorf("preference %q, system %q: got %s, want %s", test.preference, test.system, got, test.want)
		}
	}
}

func TestSearchTabsFitAndSwitch(t *testing.T) {
	screen := tcell.NewSimulationScreen("UTF-8")
	if err := screen.Init(); err != nil {
		t.Fatal(err)
	}
	defer screen.Fini()
	ui := &app{screen: screen}
	ui.push(home)
	for _, lang := range []language{chinese, english} {
		ui.language = lang
		for _, w := range []int{26, 80, 120} {
			screen.SetSize(w, 16)
			ui.openSearch()
			for _, category := range searchTypes {
				ui.draw()
				var text strings.Builder
				for x := 0; x < w; {
					r, _, _, size := screen.GetContent(x, 6)
					text.WriteRune(r)
					x += size
				}
				if ui.popup.note != category || !strings.Contains(text.String(), lang.tr(category)) {
					t.Fatalf("%s/%d: missing search tab %s in %q", lang, w, category, text.String())
				}
				ui.key(tcell.NewEventKey(tcell.KeyTab, 0, tcell.ModNone))
			}
			ui.back()
		}
	}
}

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
