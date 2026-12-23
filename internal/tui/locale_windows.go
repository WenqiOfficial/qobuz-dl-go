package tui

import "golang.org/x/sys/windows"

func systemLocale() string {
	if names, err := windows.GetUserPreferredUILanguages(windows.MUI_LANGUAGE_NAME); err == nil && len(names) > 0 {
		return names[0]
	}
	return environmentLocale()
}
