package tui

import (
	"context"
	"os/exec"
	"strings"
	"time"
)

func systemLocale() string {
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if data, err := exec.CommandContext(ctx, "/usr/bin/defaults", "read", "-g", "AppleLanguages").Output(); err == nil {
		first, _, _ := strings.Cut(string(data), ",")
		if name := strings.Trim(first, "() \t\r\n\""); name != "" {
			return name
		}
	}
	return environmentLocale()
}
