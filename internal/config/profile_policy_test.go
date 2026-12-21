package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestProfileFromOptionsNeverPersistsPlaintextPassword(t *testing.T) {
	cfgPath := filepath.Join(t.TempDir(), "profiles.json")
	opts, _, err := Parse([]string{
		"--config", cfgPath,
		"--save-profile", "prod",
		"mongodb://alice:topSecret@db.example.com:27017/app?authSource=admin",
	})
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	p := ProfileFromOptions(opts)
	if p.Password != "" {
		t.Fatalf("ProfileFromOptions stored plaintext Password=%q", p.Password)
	}
	if strings.Contains(p.URI, "topSecret") || p.URI != "mongodb://alice@db.example.com:27017/app?authSource=admin" {
		t.Fatalf("ProfileFromOptions URI not stripped: %q", p.URI)
	}
	if p.Username != "alice" {
		t.Fatalf("expected username alice preserved, got %q", p.Username)
	}
	store := &ProfileStore{Profiles: map[string]Profile{"prod": p}}
	if err := SaveProfileStore(cfgPath, store); err != nil {
		t.Fatalf("SaveProfileStore: %v", err)
	}
	raw, err := os.ReadFile(cfgPath)
	if err != nil {
		t.Fatalf("ReadFile: %v", err)
	}
	text := string(raw)
	if strings.Contains(text, "topSecret") || strings.Contains(text, `"password"`) {
		t.Fatalf("saved profile leaked password:\n%s", text)
	}

	// Flags-based credentials are stripped too.
	opts2, _, err := Parse([]string{
		"--config", cfgPath,
		"--save-profile", "flags",
		"--host", "db2.example.com",
		"-u", "bob",
		"-p", "flagSecret",
		"mydb",
	})
	if err != nil {
		t.Fatalf("Parse flags: %v", err)
	}
	p2 := ProfileFromOptions(opts2)
	if p2.Password != "" || strings.Contains(p2.URI, "flagSecret") {
		t.Fatalf("flags profile leaked password: %+v", p2)
	}
	if !strings.Contains(p2.URI, "bob@") || strings.Contains(p2.URI, ":flagSecret") {
		t.Fatalf("flags profile URI unexpected: %q", p2.URI)
	}
}

func TestLegacyProfileLoadsWithOneTimeWarningAndResaveStripsPassword(t *testing.T) {
	cfgPath := filepath.Join(t.TempDir(), "profiles.json")
	store := &ProfileStore{
		Profiles: map[string]Profile{
			"legacy-host": {
				Host:     "db.example.com",
				Port:     27017,
				Database: "app",
				Username: "alice",
				Password: "oldSecret",
			},
			"legacy-uri": {
				URI: "mongodb://bob:uriSecret@db.example.com:27017/app",
			},
		},
	}
	if err := SaveProfileStore(cfgPath, store); err != nil {
		t.Fatalf("SaveProfileStore: %v", err)
	}

	opts, _, err := Parse([]string{"--config", cfgPath, "--profile", "legacy-host"})
	if err != nil {
		t.Fatalf("Parse legacy-host: %v", err)
	}
	if opts.Username != "alice" || opts.Password != "oldSecret" || opts.PromptPassword {
		t.Fatalf("legacy profile not compatible: user=%q pass=%q prompt=%v", opts.Username, opts.Password, opts.PromptPassword)
	}
	if len(opts.SecurityWarnings) != 1 || !strings.Contains(opts.SecurityWarnings[0], "plaintext password") {
		t.Fatalf("expected one-time plaintext warning, got %#v", opts.SecurityWarnings)
	}
	resaved := ProfileFromOptions(opts)
	if resaved.Password != "" || strings.Contains(resaved.URI, "oldSecret") {
		t.Fatalf("re-save did not strip legacy password: %+v", resaved)
	}

	optsURI, _, err := Parse([]string{"--config", cfgPath, "--profile", "legacy-uri"})
	if err != nil {
		t.Fatalf("Parse legacy-uri: %v", err)
	}
	if !strings.Contains(optsURI.URI, "uriSecret") {
		t.Fatalf("legacy URI password should still load for compatibility: %q", optsURI.URI)
	}
	if len(optsURI.SecurityWarnings) != 1 || !strings.Contains(optsURI.SecurityWarnings[0], "plaintext password") {
		t.Fatalf("expected plaintext warning for legacy URI profile, got %#v", optsURI.SecurityWarnings)
	}
	// Listing still redacts legacy secrets.
	if summary := store.Profiles["legacy-uri"].RedactedSummary(); strings.Contains(summary, "uriSecret") || !strings.Contains(summary, "bob:***@") {
		t.Fatalf("legacy URI summary not redacted: %q", summary)
	}
	if summary := store.Profiles["legacy-host"].RedactedSummary(); strings.Contains(summary, "oldSecret") || !strings.Contains(summary, "alice:***@") {
		t.Fatalf("legacy host summary not redacted: %q", summary)
	}
}

func TestProfileResolvedPasswordAuthConfig(t *testing.T) {
	cfgPath := filepath.Join(t.TempDir(), "profiles.json")
	opts, _, err := Parse([]string{
		"--config", cfgPath,
		"--save-profile", "prod",
		"mongodb://alice:Secret123@db.example.com:27017/app?authSource=admin",
	})
	if err != nil {
		t.Fatalf("Parse save: %v", err)
	}
	store := &ProfileStore{Profiles: map[string]Profile{"prod": ProfileFromOptions(opts)}}
	if err := SaveProfileStore(cfgPath, store); err != nil {
		t.Fatalf("SaveProfileStore: %v", err)
	}

	loaded, _, err := Parse([]string{"--config", cfgPath, "--profile", "prod"})
	if err != nil {
		t.Fatalf("Parse profile: %v", err)
	}
	if loaded.Username != "alice" || loaded.Password != "" || !loaded.NeedsPassword() {
		t.Fatalf("profile load state unexpected: user=%q pass=%q needs=%v uri=%q", loaded.Username, loaded.Password, loaded.NeedsPassword(), loaded.URI)
	}
	loaded.ApplyResolvedPassword("envSecret")
	if loaded.Password != "envSecret" || loaded.PromptPassword || loaded.NeedsPassword() {
		t.Fatalf("ApplyResolvedPassword did not fill credentials: %+v", loaded)
	}
	if loaded.AuthDB != "admin" {
		t.Fatalf("expected authSource from profile URI query 'admin', got %q", loaded.AuthDB)
	}
}

func TestNeedsPasswordEdgeCases(t *testing.T) {
	if (&Options{NoDB: true, Username: "a"}).NeedsPassword() {
		t.Fatal("--nodb must never need a password")
	}
	if (&Options{URI: "mongodb://alice:secret@h/db"}).NeedsPassword() {
		t.Fatal("URI with embedded password must not need another password")
	}
	if (&Options{URI: "mongodb://u@h/db"}).NeedsPassword() != true {
		t.Fatal("username-only URI should need a password")
	}
	if (&Options{URI: "mongodb://CN=client@h/$external?authMechanism=MONGODB-X509"}).NeedsPassword() {
		t.Fatal("X.509 username-only URI must not prompt for password")
	}
	if (&Options{Username: "alice", AuthMech: "MONGODB-X509"}).NeedsPassword() {
		t.Fatal("X.509 credentials must not need a password")
	}
}

func TestOptionsHasPasswordToStrip(t *testing.T) {
	noPw, _, err := Parse([]string{"--config", t.TempDir() + "/profiles.json", "--save-profile", "local", "--host", "db.example.com", "app"})
	if err != nil {
		t.Fatalf("Parse no password: %v", err)
	}
	if noPw.HasPasswordToStrip() {
		t.Fatalf("password-free options should not report a password to strip: uri=%q", noPw.URI)
	}
	uriPw, _, err := Parse([]string{"mongodb://alice:secret@db.example.com:27017/app"})
	if err != nil {
		t.Fatalf("Parse URI password: %v", err)
	}
	if !uriPw.HasPasswordToStrip() {
		t.Fatal("URI with password should report a password to strip")
	}
	flagPw, _, err := Parse([]string{"-u", "alice", "-p", "secret", "--host", "db.example.com"})
	if err != nil {
		t.Fatalf("Parse flag password: %v", err)
	}
	if !flagPw.HasPasswordToStrip() {
		t.Fatal("explicit -p should report a password to strip")
	}
	bareP, _, err := Parse([]string{"-u", "alice", "-p"})
	if err != nil {
		t.Fatalf("Parse bare -p: %v", err)
	}
	if bareP.HasPasswordToStrip() {
		t.Fatal("bare -p without a password value should not report a password to strip")
	}
}

func TestSavePasswordFlagValidationAndEncryptedRoundTrip(t *testing.T) {
	// --save-password without --save-profile must fail.
	if _, _, err := Parse([]string{"--save-password", "--host", "db.example.com"}); err == nil {
		t.Fatal("expected error when --save-password is used without --save-profile")
	}

	origSeed := profileKeySeedFunc
	t.Cleanup(func() { profileKeySeedFunc = origSeed })
	profileKeySeedFunc = func() ([]string, error) {
		return []string{"darwin", "machine-A", "501", "alice"}, nil
	}

	cfgPath := filepath.Join(t.TempDir(), "profiles.json")
	opts, _, err := Parse([]string{
		"--config", cfgPath,
		"--save-profile", "prod",
		"--save-password",
		"mongodb://alice:Secret%2142@db.example.com:27017/app?authSource=admin",
	})
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if !opts.SavePassword {
		t.Fatal("expected SavePassword=true")
	}
	pw := opts.ExtractPassword()
	if pw != "Secret!42" {
		t.Fatalf("ExtractPassword() = %q, want %q", pw, "Secret!42")
	}
	enc, err := EncryptProfilePassword(pw)
	if err != nil {
		t.Fatalf("EncryptProfilePassword: %v", err)
	}
	p := ProfileFromOptions(opts)
	p.PasswordEnc = enc
	if err := SaveProfileStore(cfgPath, &ProfileStore{Profiles: map[string]Profile{"prod": p}}); err != nil {
		t.Fatalf("SaveProfileStore: %v", err)
	}

	raw, err := os.ReadFile(cfgPath)
	if err != nil {
		t.Fatalf("ReadFile: %v", err)
	}
	text := string(raw)
	if strings.Contains(text, "Secret!42") || strings.Contains(text, "Secret%2142") || strings.Contains(text, `"password"`) {
		t.Fatalf("saved profile leaked plaintext password:\n%s", text)
	}
	if !strings.Contains(text, `"password_enc": "v1:`) {
		t.Fatalf("expected encrypted password_enc field in profiles.json:\n%s", text)
	}

	// Load on same machine: decrypts cleanly with zero security warnings.
	loaded, _, err := Parse([]string{"--config", cfgPath, "--profile", "prod"})
	if err != nil {
		t.Fatalf("Parse profile: %v", err)
	}
	if len(loaded.SecurityWarnings) != 0 {
		t.Fatalf("expected no plaintext warnings for encrypted profile, got %#v", loaded.SecurityWarnings)
	}
	if loaded.Password != "Secret!42" || !loaded.PasswordFromProfile || loaded.PromptPassword {
		t.Fatalf("decrypted profile password unexpected: pw=%q fromProfile=%v prompt=%v", loaded.Password, loaded.PasswordFromProfile, loaded.PromptPassword)
	}

	// Bare -p overrides saved encrypted password and requests interactive prompt.
	overrideBare, _, err := Parse([]string{"--config", cfgPath, "--profile", "prod", "-p"})
	if err != nil {
		t.Fatalf("Parse profile with bare -p: %v", err)
	}
	if overrideBare.Password != "" || overrideBare.PasswordFromProfile || !overrideBare.PasswordPromptExplicit {
		t.Fatalf("bare -p did not override saved encrypted password: %+v", overrideBare)
	}

	// Explicit -p <val> overrides saved encrypted password.
	overrideVal, _, err := Parse([]string{"--config", cfgPath, "--profile", "prod", "-p", "newSecret"})
	if err != nil {
		t.Fatalf("Parse profile with -p val: %v", err)
	}
	if overrideVal.PasswordFromProfile || !overrideVal.PasswordExplicit {
		t.Fatalf("explicit -p did not override saved encrypted password: %+v", overrideVal)
	}

	// Loading on a different machine fails with an actionable error.
	profileKeySeedFunc = func() ([]string, error) {
		return []string{"linux", "machine-B", "1000", "bob"}, nil
	}
	if _, _, err := Parse([]string{"--config", cfgPath, "--profile", "prod"}); err == nil {
		t.Fatal("expected error loading encrypted profile on another machine")
	} else if !strings.Contains(err.Error(), "bound to the machine") {
		t.Fatalf("unexpected cross-machine error: %v", err)
	}
}
