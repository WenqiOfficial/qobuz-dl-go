package tui

import (
	"os"
	"strings"

	"github.com/WenqiOfficial/qobuz-dl-go/internal/config"
)

type language string

const (
	chinese language = "zh-CN"
	english language = "en"
)

func environmentLocale() string {
	for _, name := range []string{"LC_ALL", "LC_MESSAGES", "LANGUAGE", "LANG"} {
		if value := strings.TrimSpace(os.Getenv(name)); value != "" {
			return value
		}
	}
	return ""
}

func resolveLanguage(preference string, system func() string) language {
	switch language(preference) {
	case chinese, english:
		return language(preference)
	}
	locale := strings.ToLower(strings.TrimSpace(system()))
	if i := strings.IndexAny(locale, "-_.:@"); i >= 0 {
		locale = locale[:i]
	}
	switch locale {
	case "zh", "yue", "cmn":
		return chinese
	}
	return english
}

func (ui *app) languageName() string {
	switch language(ui.prefs.Language) {
	case chinese:
		return "简体中文"
	case english:
		return "English"
	}
	return ui.tr("跟随系统")
}

func (ui *app) pickLanguage() {
	choices := []row{}
	selected := 0
	for _, option := range []struct{ label, value string }{
		{ui.tr("跟随系统"), "auto"}, {"简体中文", string(chinese)}, {"English", string(english)},
	} {
		if option.value == ui.prefs.Language {
			selected = len(choices)
		}
		choices = append(choices, row{option.label, "", func() {
			ui.prefs.Language = option.value
			ui.language = resolveLanguage(option.value, systemLocale)
			ui.syncPending = true
			if err := config.SaveLanguage(option.value); err != nil {
				ui.notify(ui.tr("语言仅在本次会话生效，无法保存设置"))
				return
			}
			ui.notify(ui.tr("语言设置已保存"))
		}})
	}
	ui.choose("Language / 语言", "", choices...)
	ui.popup.selected = selected
}

// Translate UI strings at their source, never user input, names or paths.
func (lang language) tr(key string) string {
	if lang == english {
		if value, ok := en[key]; ok {
			return value
		}
	}
	return key
}
