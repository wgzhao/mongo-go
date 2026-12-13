package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestProfileStoreSaveLoadAndRedaction(t *testing.T) {
	cfgPath := filepath.Join(t.TempDir(), "profiles.json")

	// Empty load on non-existent file returns empty store.
	store, err := LoadProfileStore(cfgPath)
	if err != nil {
		t.Fatalf("LoadProfileStore missing file: %v", err)
	}
	if len(store.Profiles) != 0 {
		t.Fatalf("expected empty store, got %d", len(store.Profiles))
	}

	direct := true
	store.Profiles["prod"] = Profile{
		URI:              "mongodb+srv://admin:s3cr3t@cluster.example.com/app",
		DirectConnection: &direct,
		Timeout:          "15s",
		ConnectTimeout:   "5s",
		SlowQuery:        "500ms",
	}
	store.Profiles["local"] = Profile{
		Host:     "127.0.0.1",
		Port:     27018,
		Database: "dev",
	}

	if err := SaveProfileStore(cfgPath, store); err != nil {
		t.Fatalf("SaveProfileStore: %v", err)
	}

	fi, err := os.Stat(cfgPath)
	if err != nil {
		t.Fatalf("Stat(%s): %v", cfgPath, err)
	}
	if perm := fi.Mode().Perm(); perm != 0600 {
		t.Fatalf("expected file mode 0600, got %o", perm)
	}

	loaded, err := LoadProfileStore(cfgPath)
	if err != nil {
		t.Fatalf("LoadProfileStore: %v", err)
	}
	if names := loaded.Names(); strings.Join(names, ",") != "local,prod" {
		t.Fatalf("unexpected sorted names: %v", names)
	}
	summary := loaded.Profiles["prod"].RedactedSummary()
	if strings.Contains(summary, "s3cr3t") || !strings.Contains(summary, "admin:****@") {
		t.Fatalf("expected redacted password in summary, got %q", summary)
	}
}

func TestParseWithProfileAndOverrides(t *testing.T) {
	cfgPath := filepath.Join(t.TempDir(), "profiles.json")
	store := &ProfileStore{
		Profiles: map[string]Profile{
			"staging": {
				URI:            "mongodb://user:pw@db.staging.local:27018/stage_db",
				Timeout:        "45s",
				ConnectTimeout: "7s",
				SlowQuery:      "250ms",
			},
		},
	}
	if err := SaveProfileStore(cfgPath, store); err != nil {
		t.Fatalf("SaveProfileStore: %v", err)
	}

	// Load profile as-is.
	opts, _, err := Parse([]string{"--config", cfgPath, "--profile", "staging"})
	if err != nil {
		t.Fatalf("Parse(--profile staging): %v", err)
	}
	if opts.URI != "mongodb://user:pw@db.staging.local:27018/stage_db" {
		t.Fatalf("unexpected URI: %q", opts.URI)
	}
	if opts.Database != "stage_db" {
		t.Fatalf("expected database stage_db, got %q", opts.Database)
	}
	if opts.Timeout != 45*time.Second || opts.ConnTimout != 7*time.Second || opts.SlowQuery != 250*time.Millisecond {
		t.Fatalf("unexpected durations: timeout=%v conn=%v slow=%v", opts.Timeout, opts.ConnTimout, opts.SlowQuery)
	}

	// CLI flags override profile values.
	opts2, _, err := Parse([]string{
		"--config", cfgPath,
		"--profile", "staging",
		"--connect-timeout", "3s",
		"--slow-query", "1s",
		"analytics",
	})
	if err != nil {
		t.Fatalf("Parse with overrides: %v", err)
	}
	if opts2.Database != "analytics" {
		t.Fatalf("expected positional database override analytics, got %q", opts2.Database)
	}
	if opts2.ConnTimout != 3*time.Second || opts2.SlowQuery != time.Second {
		t.Fatalf("expected overridden durations, got conn=%v slow=%v", opts2.ConnTimout, opts2.SlowQuery)
	}
	if opts2.URI != "mongodb://user:pw@db.staging.local:27018/stage_db" {
		t.Fatalf("expected profile URI preserved when only db overridden, got %q", opts2.URI)
	}

	// Missing profile returns a clear error.
	if _, _, err := Parse([]string{"--config", cfgPath, "--profile", "nonexistent"}); err == nil {
		t.Fatal("expected error for nonexistent profile")
	}
}

func TestValidateProfileName(t *testing.T) {
	for _, bad := range []string{"", " ", "my prod", "a/b", "a\\b"} {
		if err := ValidateProfileName(bad); err == nil {
			t.Errorf("expected ValidateProfileName(%q) to fail", bad)
		}
	}
	for _, good := range []string{"prod", "dev-local", "stage_1", "cluster.eu"} {
		if err := ValidateProfileName(good); err != nil {
			t.Errorf("expected ValidateProfileName(%q) to pass, got %v", good, err)
		}
	}
}
