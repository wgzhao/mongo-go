package main

import (
	"bytes"
	"net/url"
	"strings"
	"testing"

	"github.com/wgzhao/mongo-go/internal/config"
)

func saveTestProfile(t *testing.T, cfgPath, name, uri string) {
	t.Helper()
	opts, _, err := config.Parse([]string{"--config", cfgPath, "--save-profile", name, uri})
	if err != nil {
		t.Fatalf("Parse save profile: %v", err)
	}
	var out, errOut bytes.Buffer
	if handled, code := handleProfileActionsTo(opts, &out, &errOut); !handled || code != 0 {
		t.Fatalf("save profile failed: handled=%v code=%d stderr=%q", handled, code, errOut.String())
	}
}

func TestResolveAuthPriorityFourLevels(t *testing.T) {
	cfgPath := t.TempDir() + "/profiles.json"
	saveTestProfile(t, cfgPath, "prod", "mongodb://alice:Secret123@db.example.com:27017/app?authSource=app")

	t.Run("profile_plus_env_fills_auth", func(t *testing.T) {
		opts, _, err := config.Parse([]string{"--config", cfgPath, "--profile", "prod"})
		if err != nil {
			t.Fatalf("Parse: %v", err)
		}
		if opts.Username != "alice" || opts.Password != "" || !opts.NeedsPassword() {
			t.Fatalf("unexpected pre-resolution state: %+v", opts)
		}
		env := func(k string) string {
			if k == "MONGO_GO_PASSWORD" {
				return "envSecret"
			}
			return ""
		}
		promptCalled := false
		prompt := func(string) (string, error) {
			promptCalled = true
			return "promptSecret", nil
		}
		if err := resolveAuth(opts, env, prompt, false); err != nil {
			t.Fatalf("resolveAuth: %v", err)
		}
		if promptCalled {
			t.Fatal("prompt must not be called when MONGO_GO_PASSWORD is set")
		}
		if opts.Username != "alice" || opts.Password != "envSecret" || opts.PromptPassword {
			t.Fatalf("env password not applied: user=%q pass=%q prompt=%v", opts.Username, opts.Password, opts.PromptPassword)
		}
		if opts.AuthDB != "app" || opts.AuthMech != "" {
			t.Fatalf("unexpected auth config: authDB=%q mech=%q", opts.AuthDB, opts.AuthMech)
		}
	})

	t.Run("explicit_p_flag_beats_env", func(t *testing.T) {
		opts, _, err := config.Parse([]string{"--config", cfgPath, "--profile", "prod", "-p", "flagSecret"})
		if err != nil {
			t.Fatalf("Parse: %v", err)
		}
		if !opts.PasswordExplicit {
			t.Fatal("expected PasswordExplicit=true")
		}
		env := func(string) string { return "envSecret" }
		if err := resolveAuth(opts, env, func(string) (string, error) {
			t.Fatal("prompt must not be called")
			return "", nil
		}, true); err != nil {
			t.Fatalf("resolveAuth: %v", err)
		}
		u, err := url.Parse(opts.URI)
		if err != nil {
			t.Fatalf("url.Parse(%q): %v", opts.URI, err)
		}
		if u.User == nil {
			t.Fatalf("expected URI credentials, got %q", opts.URI)
		}
		pw, ok := u.User.Password()
		if !ok || pw != "flagSecret" || u.User.Username() != "alice" {
			t.Fatalf("explicit -p did not win: uri=%q user=%v pw=%q ok=%v", opts.URI, u.User, pw, ok)
		}
		if strings.Contains(opts.URI, "envSecret") {
			t.Fatalf("env password leaked into URI: %q", opts.URI)
		}
	})

	t.Run("explicit_p_flag_without_profile_beats_env", func(t *testing.T) {
		opts, _, err := config.Parse([]string{"--host", "db.example.com", "-u", "alice", "-p", "flagSecret", "app"})
		if err != nil {
			t.Fatalf("Parse: %v", err)
		}
		if !opts.PasswordExplicit || opts.Password != "flagSecret" || opts.Database != "app" {
			t.Fatalf("explicit -p parse unexpected: %+v", opts)
		}
		if err := resolveAuth(opts, func(string) string { return "envSecret" }, nil, false); err != nil {
			t.Fatalf("resolveAuth: %v", err)
		}
		if opts.Password != "flagSecret" {
			t.Fatalf("explicit -p should beat env, got %q", opts.Password)
		}
	})

	t.Run("bare_p_flag_prompts_beats_env", func(t *testing.T) {
		opts, _, err := config.Parse([]string{"--config", cfgPath, "--profile", "prod", "-p"})
		if err != nil {
			t.Fatalf("Parse: %v", err)
		}
		if !opts.PasswordPromptExplicit || !opts.PromptPassword {
			t.Fatalf("expected explicit prompt flags, got %+v", opts)
		}
		env := func(string) string { return "envSecret" }
		promptCalls := 0
		prompt := func(p string) (string, error) {
			promptCalls++
			if !strings.Contains(p, "password") {
				t.Fatalf("unexpected prompt: %q", p)
			}
			return "promptSecret", nil
		}
		if err := resolveAuth(opts, env, prompt, true); err != nil {
			t.Fatalf("resolveAuth: %v", err)
		}
		if promptCalls != 1 {
			t.Fatalf("prompt calls = %d, want 1", promptCalls)
		}
		if opts.Password != "promptSecret" {
			t.Fatalf("prompted password = %q, want promptSecret", opts.Password)
		}
		if opts.Password == "envSecret" {
			t.Fatal("env password must not override explicit bare -p prompt")
		}
	})

	t.Run("non_tty_no_source_errors_without_connecting", func(t *testing.T) {
		opts, _, err := config.Parse([]string{"--config", cfgPath, "--profile", "prod"})
		if err != nil {
			t.Fatalf("Parse: %v", err)
		}
		uriBefore := opts.URI
		err = resolveAuth(opts, func(string) string { return "" }, func(string) (string, error) {
			t.Fatal("prompt must not be called on non-TTY")
			return "", nil
		}, false)
		if err == nil {
			t.Fatal("expected error when no password source exists on non-TTY")
		}
		msg := err.Error()
		for _, want := range []string{"password required", "alice", "MONGO_GO_PASSWORD", "-p"} {
			if !strings.Contains(msg, want) {
				t.Fatalf("error %q missing %q", msg, want)
			}
		}
		if opts.URI != uriBefore || opts.Password != "" {
			t.Fatalf("failed resolution must not mutate connection credentials: %+v", opts)
		}
	})

	t.Run("non_tty_with_user_flag_and_no_source_errors", func(t *testing.T) {
		opts, _, err := config.Parse([]string{"-u", "alice", "--host", "db.example.com"})
		if err != nil {
			t.Fatalf("Parse: %v", err)
		}
		err = resolveAuth(opts, func(string) string { return "" }, nil, false)
		if err == nil || !strings.Contains(err.Error(), "password required") {
			t.Fatalf("expected password required error, got %v", err)
		}
	})

	t.Run("tty_prompts_when_no_env", func(t *testing.T) {
		opts, _, err := config.Parse([]string{"-u", "alice", "--host", "db.example.com"})
		if err != nil {
			t.Fatalf("Parse: %v", err)
		}
		if err := resolveAuth(opts, func(string) string { return "" }, func(string) (string, error) {
			return "ttySecret", nil
		}, true); err != nil {
			t.Fatalf("resolveAuth: %v", err)
		}
		if opts.Password != "ttySecret" {
			t.Fatalf("prompted password not applied: %q", opts.Password)
		}
	})

	t.Run("bare_p_non_tty_errors", func(t *testing.T) {
		opts, _, err := config.Parse([]string{"-u", "alice", "-p"})
		if err != nil {
			t.Fatalf("Parse: %v", err)
		}
		if err := resolveAuth(opts, func(string) string { return "envSecret" }, nil, false); err == nil {
			t.Fatal("bare -p on non-TTY must error")
		}
	})

	t.Run("nodb_skips_auth", func(t *testing.T) {
		opts, _, err := config.Parse([]string{"--nodb", "-u", "alice"})
		if err != nil {
			t.Fatalf("Parse: %v", err)
		}
		if err := resolveAuth(opts, func(string) string { return "" }, nil, false); err != nil {
			t.Fatalf("--nodb must skip auth resolution: %v", err)
		}
	})
}

func TestIsTerminalTreatsDevNullAsNonTTY(t *testing.T) {
	f, err := openDevNullForTest()
	if err != nil {
		t.Skipf("cannot open %s: %v", "/dev/null", err)
	}
	defer f.Close()
	if isTerminal(f) {
		t.Fatalf("%s must not be treated as an interactive TTY", f.Name())
	}
}
