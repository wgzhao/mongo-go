package config

import (
	"net/url"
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

func TestSaveProfileStoreTightensExistingPermissions(t *testing.T) {
	cfgPath := filepath.Join(t.TempDir(), "profiles.json")
	if err := os.WriteFile(cfgPath, []byte(`{"profiles":{}}`), 0644); err != nil {
		t.Fatalf("WriteFile 0644: %v", err)
	}
	if err := os.Chmod(cfgPath, 0644); err != nil {
		t.Fatalf("Chmod 0644: %v", err)
	}

	store := &ProfileStore{
		Profiles: map[string]Profile{
			"prod": {Host: "localhost", Port: 27017, Database: "app"},
		},
	}
	if err := SaveProfileStore(cfgPath, store); err != nil {
		t.Fatalf("SaveProfileStore: %v", err)
	}

	fi, err := os.Stat(cfgPath)
	if err != nil {
		t.Fatalf("Stat(%s): %v", cfgPath, err)
	}
	if perm := fi.Mode().Perm(); perm != 0600 {
		t.Fatalf("expected existing 0644 file to be tightened to 0600, got %o", perm)
	}
}

func TestURIBackedProfileHostPortAndFlagOverrides(t *testing.T) {
	cfgPath := filepath.Join(t.TempDir(), "profiles.json")
	uInit := &url.URL{
		Scheme:   "mongodb+srv",
		Host:     "db1.local",
		Path:     "/app",
		RawQuery: "authSource=admin&tls=true",
	}
	uInit.User = url.UserPassword("alice", "pw")
	store := &ProfileStore{
		Profiles: map[string]Profile{
			"prod": {URI: uInit.String()},
		},
	}
	if err := SaveProfileStore(cfgPath, store); err != nil {
		t.Fatalf("SaveProfileStore: %v", err)
	}

	opts, _, err := Parse([]string{"--config", cfgPath, "--profile", "prod", "--port", "27019"})
	if err != nil {
		t.Fatalf("Parse(--port override): %v", err)
	}
	u, err := url.Parse(opts.URI)
	if err != nil {
		t.Fatalf("url.Parse(%q): %v", opts.URI, err)
	}
	if u.Scheme != "mongodb" || u.Host != "db1.local:27019" {
		t.Fatalf("expected mongodb db1.local:27019, got %s %s", u.Scheme, u.Host)
	}
	if u.User == nil || u.User.Username() != "alice" {
		t.Fatalf("expected username alice preserved, got %v", u.User)
	}
	if pw, ok := u.User.Password(); !ok || pw != "pw" {
		t.Fatalf("expected password preserved, got ok=%v pw=%q", ok, pw)
	}
	if u.Query().Get("authSource") != "admin" || u.Query().Get("tls") != "true" {
		t.Fatalf("expected authSource=admin and tls=true preserved, got %q", u.RawQuery)
	}
	if opts.Database != "app" {
		t.Fatalf("expected database app preserved, got %q", opts.Database)
	}

	opts2, _, err := Parse([]string{
		"--config", cfgPath,
		"--profile", "prod",
		"--host", "db2.local",
		"--authenticationDatabase", "custom",
	})
	if err != nil {
		t.Fatalf("Parse(--host + --authenticationDatabase override): %v", err)
	}
	u2, err := url.Parse(opts2.URI)
	if err != nil {
		t.Fatalf("url.Parse(%q): %v", opts2.URI, err)
	}
	if u2.Scheme != "mongodb+srv" || u2.Host != "db2.local" {
		t.Fatalf("expected mongodb+srv db2.local, got %s %s", u2.Scheme, u2.Host)
	}
	if u2.User == nil || u2.User.Username() != "alice" {
		t.Fatalf("expected username alice preserved, got %v", u2.User)
	}
	if u2.Query().Get("authSource") != "custom" || u2.Query().Get("tls") != "true" {
		t.Fatalf("expected authSource=custom and tls=true, got %q", u2.RawQuery)
	}
}
