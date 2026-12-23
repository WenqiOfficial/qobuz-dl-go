package main

import (
	"bufio"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/spf13/cobra"
	"golang.org/x/term"

	"github.com/WenqiOfficial/qobuz-dl-go/internal/api"
	"github.com/WenqiOfficial/qobuz-dl-go/internal/auth"
	"github.com/WenqiOfficial/qobuz-dl-go/internal/config"
	"github.com/WenqiOfficial/qobuz-dl-go/internal/engine"
)

var newAuthManager = func(options auth.Options) *auth.Manager {
	return auth.NewManager(options)
}

func authOptions(isServer, quiet bool) auth.Options {
	return auth.Options{
		AppID:            flagAppID,
		AppSecret:        flagAppSecret,
		Email:            flagEmail,
		Password:         flagPassword,
		Token:            flagToken,
		ProxyURL:         flagProxy,
		DisableProxySite: flagNoCDN,
		Server:           isServer,
		AllowPrompt:      !isServer,
		Quiet:            quiet,
		Save:             !flagNoSave,
		Input:            os.Stdin,
		Output:           os.Stdout,
	}
}

func setupClient(isServer bool) (*api.Client, *config.Account, error) {
	return newAuthManager(authOptions(isServer, false)).Prepare()
}

func setupDownload(cmd *cobra.Command) (*engine.Engine, *bufio.Reader, error) {
	input, output := cmd.InOrStdin(), cmd.OutOrStdout()
	reader := bufio.NewReader(input)
	options := authOptions(false, false)
	options.Input, options.Output = reader, output
	// Keep terminal password entry hidden. Piped input must share the reader
	// so login cannot buffer and discard selections or preview answers.
	if file, ok := input.(*os.File); ok && term.IsTerminal(int(file.Fd())) {
		options.Input = file
	}
	client, _, err := newAuthManager(options).Prepare()
	if err != nil {
		return nil, nil, err
	}
	eng := engine.New(client)
	if flagThreads > 0 {
		eng.SetConcurrency(flagThreads)
	}
	setDownloadPrompts(eng, reader, output)
	return eng, reader, nil
}

func setDownloadPrompts(eng *engine.Engine, reader *bufio.Reader, output io.Writer) {
	confirm := func(failure *engine.TransferError, question string) bool {
		if failure != nil {
			question = failure.Error() + "\n" + question
		}
		fmt.Fprintf(output, "\n%s [y/N] ", question)
		answer, err := reader.ReadString('\n')
		if err != nil {
			return false
		}
		answer = strings.TrimSpace(answer)
		return strings.EqualFold(answer, "y") || strings.EqualFold(answer, "yes")
	}
	eng.ConfirmPreview = func(title string) bool {
		return confirm(nil, fmt.Sprintf("%q may be a preview. Save it with [Preview] in the filename?", title))
	}
	eng.ConfirmAlternative = func(other engine.Alternative) bool {
		return confirm(other.Failure, fmt.Sprintf(
			"The same recording of %q is available on %q at %s.\nStart over with that release and keep the original destination and album tags?",
			other.Title, other.Album, other.Quality))
	}
	eng.ConfirmDowngrade = func(change engine.Downgrade) bool {
		return confirm(change.Failure, fmt.Sprintf("Try %q at %s instead of %s?", change.Title, change.To, change.From))
	}
}
