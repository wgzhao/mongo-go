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
	if opts.Timeout != 45*time.Second || opts.ConnTimeout != 7*time.Second || opts.SlowQuery != 250*time.Millisecond {
		t.Fatalf("unexpected durations: timeout=%v conn=%v slow=%v", opts.Timeout, opts.ConnTimeout, opts.SlowQuery)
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
	if opts2.ConnTimeout != 3*time.Second || opts2.SlowQuery != time.Second {
		t.Fatalf("expected overridden durations, got conn=%v slow=%v", opts2.ConnTimeout, opts2.SlowQuery)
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

func TestURIBackedProfilePreservesAuthSemantics(t *testing.T) {
	cfgPath := filepath.Join(t.TempDir(), "profiles.json")

	appDBURI := (&url.URL{
		Scheme: "mongodb",
		User:   url.UserPassword("alice", "pw"),
		Host:   "db.local",
		Path:   "/mydb",
	}).String()
	x509URI := (&url.URL{
		Scheme:   "mongodb",
		User:     url.User("CN=client"),
		Host:     "db.local",
		Path:     "/$external",
		RawQuery: "authMechanism=MONGODB-X509",
	}).String()

	store := &ProfileStore{
		Profiles: map[string]Profile{
			"appdb": {URI: appDBURI},
			"x509":  {URI: x509URI},
		},
	}
	if err := SaveProfileStore(cfgPath, store); err != nil {
		t.Fatalf("SaveProfileStore: %v", err)
	}

	// URI with credentials and no authSource must keep Username/AuthDB empty so ApplyURI
	// uses the path database ("mydb") rather than client.Connect forcing authSource=admin.
	opts, _, err := Parse([]string{"--config", cfgPath, "--profile", "appdb"})
	if err != nil {
		t.Fatalf("Parse(--profile appdb): %v", err)
	}
	if opts.Username != "" || opts.Password != "" || opts.AuthDB != "" {
		t.Fatalf("expected URI auth kept authoritative, got user=%q authDB=%q", opts.Username, opts.AuthDB)
	}
	if opts.PromptPassword {
		t.Fatal("expected PromptPassword=false for URI with embedded password")
	}
	if opts.Database != "mydb" || opts.URI != appDBURI {
		t.Fatalf("unexpected db=%q uri=%q", opts.Database, opts.URI)
	}

	// Passwordless X.509 URI must not trigger PromptPassword or override authSource to admin.
	optsX509, _, err := Parse([]string{"--config", cfgPath, "--profile", "x509"})
	if err != nil {
		t.Fatalf("Parse(--profile x509): %v", err)
	}
	if optsX509.Username != "" || optsX509.AuthDB != "" || optsX509.PromptPassword {
		t.Fatalf("expected X.509 URI left to ApplyURI without prompt, got user=%q authDB=%q prompt=%v",
			optsX509.Username, optsX509.AuthDB, optsX509.PromptPassword)
	}
	if optsX509.URI != x509URI {
		t.Fatalf("expected X.509 URI preserved verbatim, got %q", optsX509.URI)
	}
}

func TestURIBackedProfileMultiHostOverrides(t *testing.T) {
	cfgPath := filepath.Join(t.TempDir(), "profiles.json")
	rsURI := (&url.URL{
		Scheme:   "mongodb",
		User:     url.UserPassword("alice", "pw"),
		Host:     "h1:27017,h2:27018",
		Path:     "/app",
		RawQuery: "replicaSet=rs0&authSource=admin",
	}).String()
	store := &ProfileStore{
		Profiles: map[string]Profile{
			"rs": {URI: rsURI},
		},
	}
	if err := SaveProfileStore(cfgPath, store); err != nil {
		t.Fatalf("SaveProfileStore: %v", err)
	}

	// --port override on a multi-host seed list must update every seed's port cleanly.
	opts, _, err := Parse([]string{"--config", cfgPath, "--profile", "rs", "--port", "27019"})
	if err != nil {
		t.Fatalf("Parse(multi-host --port): %v", err)
	}
	u, err := url.Parse(opts.URI)
	if err != nil {
		t.Fatalf("url.Parse(%q): %v", opts.URI, err)
	}
	if u.Host != "h1:27019,h2:27019" || !strings.Contains(opts.URI, "h1:27019,h2:27019") {
		t.Fatalf("expected every seed updated to port 27019, got host=%q uri=%q", u.Host, opts.URI)
	}
	if u.User == nil || u.User.Username() != "alice" {
		t.Fatalf("expected credentials preserved, got %v", u.User)
	}
	if u.Query().Get("replicaSet") != "rs0" || u.Query().Get("authSource") != "admin" {
		t.Fatalf("expected query options preserved, got %q", u.RawQuery)
	}

	// --host override on a multi-host seed list must replace the seed list with host:27017
	// instead of inheriting the last seed's port (27018).
	opts2, _, err := Parse([]string{"--config", cfgPath, "--profile", "rs", "--host", "h3"})
	if err != nil {
		t.Fatalf("Parse(multi-host --host): %v", err)
	}
	u2, err := url.Parse(opts2.URI)
	if err != nil {
		t.Fatalf("url.Parse(%q): %v", opts2.URI, err)
	}
	if u2.Host != "h3:27017" {
		t.Fatalf("expected host replaced with h3:27017, got %q", u2.Host)
	}
	if u2.User == nil || u2.User.Username() != "alice" {
		t.Fatalf("expected credentials preserved, got %v", u2.User)
	}
	if u2.Query().Get("replicaSet") != "rs0" || u2.Query().Get("authSource") != "admin" {
		t.Fatalf("expected query options preserved, got %q", u2.RawQuery)
	}
}

func TestURIBackedProfileOptionsUsernamePreservesAuthSource(t *testing.T) {
	cfgPath := filepath.Join(t.TempDir(), "profiles.json")

	plainURI := (&url.URL{
		Scheme: "mongodb",
		Host:   "db.local",
		Path:   "/mydb",
	}).String()
	credURI := (&url.URL{
		Scheme: "mongodb",
		User:   url.UserPassword("alice", "pw"),
		Host:   "db.local",
		Path:   "/mydb",
	}).String()
	customSrcURI := (&url.URL{
		Scheme:   "mongodb",
		User:     url.User("alice"),
		Host:     "db.local",
		Path:     "/mydb",
		RawQuery: "authSource=custom&authMechanism=SCRAM-SHA-256",
	}).String()

	store := &ProfileStore{
		Profiles: map[string]Profile{
			"saveduser": {URI: plainURI, Username: "alice"},
			"creduri":   {URI: credURI},
			"customsrc": {URI: customSrcURI},
		},
	}
	if err := SaveProfileStore(cfgPath, store); err != nil {
		t.Fatalf("SaveProfileStore: %v", err)
	}

	// 1. Profile saved with -u alice + URI without authSource: AuthDB must resolve to "mydb".
	opts1, _, err := Parse([]string{"--config", cfgPath, "--profile", "saveduser"})
	if err != nil {
		t.Fatalf("Parse(saveduser): %v", err)
	}
	if opts1.Username != "alice" || opts1.AuthDB != "mydb" || !opts1.PromptPassword {
		t.Fatalf("expected user=alice authDB=mydb prompt=true, got user=%q authDB=%q prompt=%v",
			opts1.Username, opts1.AuthDB, opts1.PromptPassword)
	}

	// 2. --profile creduri --username bob: AuthDB must resolve to "mydb", not "admin".
	opts2, _, err := Parse([]string{"--config", cfgPath, "--profile", "creduri", "--username", "bob"})
	if err != nil {
		t.Fatalf("Parse(creduri --username bob): %v", err)
	}
	if opts2.Username != "bob" || opts2.AuthDB != "mydb" || !opts2.PromptPassword {
		t.Fatalf("expected user=bob authDB=mydb prompt=true, got user=%q authDB=%q prompt=%v",
			opts2.Username, opts2.AuthDB, opts2.PromptPassword)
	}

	// 3. --profile customsrc --password (prompt): explicit authSource=custom & authMechanism preserved.
	opts3, _, err := Parse([]string{"--config", cfgPath, "--profile", "customsrc", "--password"})
	if err != nil {
		t.Fatalf("Parse(customsrc --password): %v", err)
	}
	if opts3.Username != "alice" || opts3.AuthDB != "custom" || opts3.AuthMech != "SCRAM-SHA-256" || !opts3.PromptPassword {
		t.Fatalf("expected user=alice authDB=custom mech=SCRAM-SHA-256 prompt=true, got user=%q authDB=%q mech=%q prompt=%v",
			opts3.Username, opts3.AuthDB, opts3.AuthMech, opts3.PromptPassword)
	}
}

func TestProfileWithPositionalHostPortOverride(t *testing.T) {
	cfgPath := filepath.Join(t.TempDir(), "profiles.json")
	store := &ProfileStore{
		Profiles: map[string]Profile{
			"staging": {
				URI: "mongodb://user:pw@db.staging.local:27018/stage_db?authSource=admin&tls=true",
			},
			"srv": {
				URI: "mongodb+srv://user:pw@cluster.example.com/app?authSource=admin",
			},
			"hostonly": {
				Host:     "10.0.0.1",
				Port:     27017,
				Database: "olddb",
				Username: "bob",
				Password: "pw",
			},
		},
	}
	if err := SaveProfileStore(cfgPath, store); err != nil {
		t.Fatalf("SaveProfileStore: %v", err)
	}

	// 1. URI-backed profile + positional host:port/db overrides host, port, and db while preserving auth & query.
	opts1, _, err := Parse([]string{"--config", cfgPath, "--profile", "staging", "db2.local:27019/override_db"})
	if err != nil {
		t.Fatalf("Parse(staging + host:port/db): %v", err)
	}
	u1, err := url.Parse(opts1.URI)
	if err != nil {
		t.Fatalf("url.Parse(%q): %v", opts1.URI, err)
	}
	if u1.Host != "db2.local:27019" || opts1.Database != "override_db" {
		t.Fatalf("expected db2.local:27019 / override_db, got host=%q db=%q uri=%q", u1.Host, opts1.Database, opts1.URI)
	}
	if u1.User == nil || u1.User.Username() != "user" || u1.Query().Get("tls") != "true" || u1.Query().Get("authSource") != "admin" {
		t.Fatalf("expected credentials and query options preserved, got %q", opts1.URI)
	}

	// 2. URI-backed profile + positional IPv6 [::1]:27020 updates URI host cleanly.
	opts2, _, err := Parse([]string{"--config", cfgPath, "--profile", "staging", "[::1]:27020"})
	if err != nil {
		t.Fatalf("Parse(staging + [::1]:27020): %v", err)
	}
	u2, err := url.Parse(opts2.URI)
	if err != nil {
		t.Fatalf("url.Parse(%q): %v", opts2.URI, err)
	}
	if u2.Host != "[::1]:27020" || opts2.Database != "stage_db" {
		t.Fatalf("expected [::1]:27020 / stage_db, got host=%q db=%q uri=%q", u2.Host, opts2.Database, opts2.URI)
	}

	// 3. SRV profile + positional host:port switches scheme to mongodb.
	opts3, _, err := Parse([]string{"--config", cfgPath, "--profile", "srv", "local.dev:27017/devdb"})
	if err != nil {
		t.Fatalf("Parse(srv + host:port/db): %v", err)
	}
	u3, err := url.Parse(opts3.URI)
	if err != nil {
		t.Fatalf("url.Parse(%q): %v", opts3.URI, err)
	}
	if u3.Scheme != "mongodb" || u3.Host != "local.dev:27017" || opts3.Database != "devdb" {
		t.Fatalf("expected mongodb://...@local.dev:27017 + devdb, got %q / %q", opts3.URI, opts3.Database)
	}

	// 4. Host/port profile + positional IPv6/db builds proper IPv6 URI.
	opts4, _, err := Parse([]string{"--config", cfgPath, "--profile", "hostonly", "[::1]:27021/newdb"})
	if err != nil {
		t.Fatalf("Parse(hostonly + [::1]:27021/newdb): %v", err)
	}
	if opts4.URI != "mongodb://bob:pw@[::1]:27021/newdb" {
		t.Fatalf("unexpected URI: %q", opts4.URI)
	}
}
