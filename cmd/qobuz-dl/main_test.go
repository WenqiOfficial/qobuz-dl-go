package main

import (
	"bytes"
	"io"
	"strings"
	"testing"

	"github.com/WenqiOfficial/qobuz-dl-go/internal/auth"
	"github.com/WenqiOfficial/qobuz-dl-go/internal/version"
)

func TestHelpAndCompletionSkipVersionFooter(t *testing.T) {
	original := version.Version
	version.Version = "dev"
	t.Cleanup(func() { version.Version = original })
	for _, args := range [][]string{{"dl", "--help"}, {"help", "search"}, {"__complete", "lo"}} {
		var out bytes.Buffer
		root := newRootCommand()
		root.SetArgs(args)
		root.SetOut(&out)
		root.SetErr(io.Discard)
		if err := executeCLI(root); err != nil {
			t.Fatalf("%v: %v", args, err)
		}
		if out.Len() == 0 || strings.Contains(out.String(), "Qobuz DL Go v") {
			t.Errorf("%v returned empty output or a version footer", args)
		}
	}
}

func TestInvalidInputRejectedBeforeAuthentication(t *testing.T) {
	original := newAuthManager
	t.Cleanup(func() { newAuthManager = original })
	for _, args := range [][]string{
		{"dl", "0"}, {"dl", "abc"}, {"dl", "https://play.qobuz.com/artist/42"},
		{"dl", "https://example.test/track/123"}, {"dl", "123", "--token="},
		{"dl", "123", "-q", "9"}, {"search", "test", "-n", "11"},
		{"search", "test", "--type", "unknown"}, {"search", "test", "--email= "},
		{"serve", "--port", "65536"}, {"auth", "doctor", "--token=", "--json"},
	} {
		t.Run(strings.Join(args, " "), func(t *testing.T) {
			newAuthManager = func(auth.Options) *auth.Manager {
				t.Fatal("invalid input reached authentication")
				return nil
			}
			root := newRootCommand()
			root.SetArgs(args)
			root.SetOut(io.Discard)
			root.SetErr(io.Discard)
			if err := executeCLI(root); err == nil {
				t.Fatal("expected a validation error")
			}
		})
	}
}
