package main

import (
	"fmt"
	"strings"

	"github.com/spf13/cobra"

	"github.com/WenqiOfficial/qobuz-dl-go/internal/auth"
	"github.com/WenqiOfficial/qobuz-dl-go/internal/config"
)

func addAccountCommands(root *cobra.Command) {
	for _, command := range []*cobra.Command{
		{Use: "login", Short: "Sign in to Qobuz", RunE: runLogin},
		{Use: "status", Short: "Show the locally saved login state", RunE: runStatus},
		{Use: "logout", Short: "Remove the saved login from this device", RunE: runLogout},
	} {
		command.Args = cobra.ExactArgs(0)
		command.SilenceUsage = true
		command.SilenceErrors = true
		root.AddCommand(command)
	}
}

func runLogin(cmd *cobra.Command, _ []string) error {
	options := authOptions(false, true)
	options.Input = cmd.InOrStdin()
	options.Output = cmd.OutOrStdout()
	if cmd.Flags().Changed("email") && strings.TrimSpace(options.Email) == "" {
		return fmt.Errorf("--email requires an email address")
	}
	if cmd.Flags().Changed("token") && strings.TrimSpace(options.Token) == "" {
		return fmt.Errorf("--token requires a token")
	}
	if _, _, err := newAuthManager(options).Prepare(); err != nil {
		return err
	}
	message := "Signed in. Session saved."
	if !options.Save {
		message = "Signed in for this run only."
	}
	_, err := fmt.Fprintln(options.Output, message)
	return err
}

func runStatus(cmd *cobra.Command, _ []string) error {
	manager := newAuthManager(auth.Options{})
	if err := manager.LoadAccount(); err != nil {
		return fmt.Errorf("load account %s: %w", config.GetAccountPath(), err)
	}
	account := manager.Account()
	state := "signed out"
	switch {
	case strings.TrimSpace(account.UserToken) != "":
		state = "token saved"
	case strings.TrimSpace(account.Email) != "" && account.Password != "":
		state = "saved password available"
	}
	_, err := fmt.Fprintf(cmd.OutOrStdout(), "Local session: %s.\n", state)
	return err
}

func runLogout(cmd *cobra.Command, _ []string) error {
	manager := newAuthManager(auth.Options{Save: !flagNoSave})
	changed, err := manager.Logout()
	if err != nil {
		return err
	}
	message := "No saved login."
	if changed {
		message = "Signed out on this device."
	}
	_, err = fmt.Fprintln(cmd.OutOrStdout(), message)
	return err
}
