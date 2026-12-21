package main

import (
	"errors"
	"fmt"
	"os"

	"github.com/ergochat/readline"

	"github.com/wgzhao/mongo-go/internal/config"
)

// promptPassword reads a password from the terminal without echoing it,
// writing the prompt to stderr so stdout stays clean for redirected output.
func promptPassword(prompt string) (string, error) {
	return promptPasswordWithConfig(prompt, &readline.Config{
		Stdin:  os.Stdin,
		Stdout: os.Stderr,
		Stderr: os.Stderr,
	})
}

func promptPasswordWithConfig(prompt string, base *readline.Config) (string, error) {
	cfg := *base
	cfg.Prompt = prompt
	cfg.EnableMask = true
	cfg.MaskRune = 0
	cfg.InterruptPrompt = "\n"
	cfg.EOFPrompt = "\n"
	cfg.HistoryLimit = -1
	rl, err := readline.NewFromConfig(&cfg)
	if err != nil {
		return "", err
	}
	defer func() { _ = rl.Close() }()
	pw, err := rl.ReadLine()
	if err != nil {
		return "", err
	}
	return pw, nil
}

// resolveAuth selects the authentication password according to the frozen
// priority order:
//  1. explicit -p <value> / --password=<value> (or legacy profile password)
//  2. bare -p (explicit interactive prompt)
//  3. MONGO_GO_PASSWORD environment variable
//  4. interactive prompt on a TTY; non-TTY returns an error without connecting
//
// getenv, prompt and isTTY are injectable so all four sources can be unit
// tested without a real terminal.
func resolveAuth(opts *config.Options, getenv func(string) string, prompt func(string) (string, error), isTTY bool) error {
	if opts.NoDB {
		return nil
	}

	// Priority 1: explicit password value via -p <val>, --password=<val>, or a
	// legacy profile that still stores a plaintext password.
	if opts.PasswordExplicit || opts.PasswordFromProfile {
		if opts.Password != "" {
			opts.ApplyResolvedPassword(opts.Password)
		}
		return nil
	}
	if opts.Password != "" {
		opts.ApplyResolvedPassword(opts.Password)
		return nil
	}

	// Priority 2: bare -p explicitly requests interactive input, even when
	// MONGO_GO_PASSWORD is set.
	if opts.PasswordPromptExplicit {
		if !isTTY {
			return errors.New("password prompt requested with -p, but stdin is not a terminal; pass -p <password> or set MONGO_GO_PASSWORD")
		}
		if prompt == nil {
			return errors.New("password prompt is unavailable")
		}
		pw, err := prompt("Enter password: ")
		if err != nil {
			return fmt.Errorf("read password: %w", err)
		}
		opts.ApplyResolvedPassword(pw)
		return nil
	}

	if !opts.NeedsPassword() && !opts.PromptPassword {
		return nil
	}

	// Priority 3: MONGO_GO_PASSWORD environment variable.
	if getenv != nil {
		if pw := getenv("MONGO_GO_PASSWORD"); pw != "" {
			opts.ApplyResolvedPassword(pw)
			return nil
		}
	}

	// Priority 4: interactive prompt on a TTY, otherwise fail before connecting.
	if isTTY {
		if prompt == nil {
			return errors.New("password prompt is unavailable")
		}
		pw, err := prompt("Enter password: ")
		if err != nil {
			return fmt.Errorf("read password: %w", err)
		}
		opts.ApplyResolvedPassword(pw)
		return nil
	}

	user := opts.Username
	if user == "" {
		user = config.URIUsername(opts.URI)
	}
	if user != "" {
		return fmt.Errorf("password required for user %q: set MONGO_GO_PASSWORD, pass -p <password>, or run interactively", user)
	}
	return errors.New("password required: set MONGO_GO_PASSWORD, pass -p <password>, or run interactively")
}
