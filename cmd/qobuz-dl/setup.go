package main

import (
	"bufio"
	"fmt"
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
	if file, ok := input.(*os.File); ok && term.IsTerminal(int(file.Fd())) {
		options.Input = file
	}
	client, _, err := newAuthManager(options).Prepare()
	if err != nil {
		return nil, nil, err
	}
	worker := engine.New(client)
	if flagThreads > 0 {
		worker.SetConcurrency(flagThreads)
	}
	worker.ConfirmPreview = func(title string) bool {
		fmt.Fprintf(output, "\n%q may be a preview. Download it? [y/N] ", title)
		answer, err := reader.ReadString('\n')
		if err != nil {
			return false
		}
		answer = strings.ToLower(strings.TrimSpace(answer))
		return answer == "y" || answer == "yes"
	}
	return worker, reader, nil
}
