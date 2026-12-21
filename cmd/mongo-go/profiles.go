package main

import (
	"fmt"
	"io"
	"os"

	"github.com/wgzhao/mongo-go/internal/config"
)

func handleProfileActions(opts *config.Options) (bool, int) {
	return handleProfileActionsWithPrompt(opts, os.Stdout, os.Stderr, promptPassword, isTerminal(os.Stdin))
}

func handleProfileActionsTo(opts *config.Options, stdout, stderr io.Writer) (bool, int) {
	return handleProfileActionsWithPrompt(opts, stdout, stderr, nil, false)
}

func handleProfileActionsWithPrompt(
	opts *config.Options,
	stdout, stderr io.Writer,
	prompt func(string) (string, error),
	isTTY bool,
) (bool, int) {
	if !opts.ListProfiles && opts.SaveProfile == "" && opts.DeleteProfile == "" {
		return false, 0
	}

	cfgPath, err := config.ResolveProfilePath(opts.ConfigFile)
	if err != nil {
		fmt.Fprintf(stderr, "Error: %s\n", config.RedactText(err.Error()))
		return true, 1
	}

	if opts.ListProfiles {
		store, err := config.LoadProfileStore(cfgPath)
		if err != nil {
			fmt.Fprintf(stderr, "Error: %s\n", config.RedactText(err.Error()))
			return true, 1
		}
		names := store.Names()
		if len(names) == 0 {
			fmt.Fprintf(stdout, "No saved profiles in %s\n", cfgPath)
			return true, 0
		}
		maxLen := 0
		for _, n := range names {
			if len(n) > maxLen {
				maxLen = len(n)
			}
		}
		for _, n := range names {
			p := store.Profiles[n]
			suffix := ""
			if p.PasswordEnc != "" {
				suffix = " [password saved]"
			}
			fmt.Fprintf(stdout, "%-*s  %s%s\n", maxLen, n, p.RedactedSummary(), suffix)
		}
		return true, 0
	}

	if opts.SaveProfile != "" {
		if err := config.ValidateProfileName(opts.SaveProfile); err != nil {
			fmt.Fprintf(stderr, "Error: %s\n", config.RedactText(err.Error()))
			return true, 2
		}
		store, err := config.LoadProfileStore(cfgPath)
		if err != nil {
			fmt.Fprintf(stderr, "Error: %s\n", config.RedactText(err.Error()))
			return true, 1
		}
		p := config.ProfileFromOptions(opts)
		if opts.SavePassword {
			pw := opts.ExtractPassword()
			if pw == "" {
				if !isTTY {
					fmt.Fprintln(stderr, "Error: --save-password requires a password value (-p <password> or URI password) or an interactive terminal")
					return true, 1
				}
				if prompt == nil {
					fmt.Fprintln(stderr, "Error: password prompt is unavailable")
					return true, 1
				}
				pw, err = prompt("Enter password: ")
				if err != nil {
					fmt.Fprintf(stderr, "Error: read password: %s\n", config.RedactText(err.Error()))
					return true, 1
				}
				if pw == "" {
					fmt.Fprintln(stderr, "Error: password cannot be empty when using --save-password")
					return true, 1
				}
			}
			enc, err := config.EncryptProfilePassword(pw)
			if err != nil {
				fmt.Fprintf(stderr, "Error: encrypt password: %s\n", config.RedactText(err.Error()))
				return true, 1
			}
			p.PasswordEnc = enc
		}
		store.Profiles[opts.SaveProfile] = p
		if err := config.SaveProfileStore(cfgPath, store); err != nil {
			fmt.Fprintf(stderr, "Error: %s\n", config.RedactText(err.Error()))
			return true, 1
		}
		if p.PasswordEnc != "" {
			fmt.Fprintf(stdout, "Saved profile %q (%s) to %s (password saved, encrypted for this machine)\n", opts.SaveProfile, p.RedactedSummary(), cfgPath)
		} else {
			fmt.Fprintf(stdout, "Saved profile %q (%s) to %s\n", opts.SaveProfile, p.RedactedSummary(), cfgPath)
			if opts.HasPasswordToStrip() {
				fmt.Fprintln(stderr, "Warning: password was not saved to profile; pass --save-password to store it encrypted, set MONGO_GO_PASSWORD, or pass -p when connecting.")
			}
		}
		return true, 0
	}

	if opts.DeleteProfile != "" {
		store, err := config.LoadProfileStore(cfgPath)
		if err != nil {
			fmt.Fprintf(stderr, "Error: %s\n", config.RedactText(err.Error()))
			return true, 1
		}
		if _, ok := store.Profiles[opts.DeleteProfile]; !ok {
			fmt.Fprintf(stderr, "Error: profile %q not found in %s\n", opts.DeleteProfile, cfgPath)
			return true, 1
		}
		delete(store.Profiles, opts.DeleteProfile)
		if err := config.SaveProfileStore(cfgPath, store); err != nil {
			fmt.Fprintf(stderr, "Error: %s\n", config.RedactText(err.Error()))
			return true, 1
		}
		fmt.Fprintf(stdout, "Deleted profile %q from %s\n", opts.DeleteProfile, cfgPath)
		return true, 0
	}

	return false, 0
}
