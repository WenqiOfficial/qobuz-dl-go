//go:build !windows && !darwin

package tui

func systemLocale() string {
	return environmentLocale()
}
