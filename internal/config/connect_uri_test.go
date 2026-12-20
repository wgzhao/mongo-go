package config

import (
	"strings"
	"testing"
	"time"
)

func TestParseConnectURIReusesStartupParsing(t *testing.T) {
	t.Run("standard_uri_explicit_db", func(t *testing.T) {
		opts, err := ParseConnectURI("mongodb://alice:secret@db.example.com:27018/shop?authSource=admin&authMechanism=SCRAM-SHA-256&tls=true&directConnection=true", nil)
		if err != nil {
			t.Fatalf("ParseConnectURI: %v", err)
		}
		if opts.URI != "mongodb://alice:secret@db.example.com:27018/shop?authSource=admin&authMechanism=SCRAM-SHA-256&tls=true&directConnection=true" {
			t.Fatalf("URI = %q", opts.URI)
		}
		if opts.Database != "shop" {
			t.Fatalf("Database = %q, want shop", opts.Database)
		}
		if opts.Username != "" || opts.Password != "" {
			t.Fatalf("credentials should stay in URI only: user=%q pass=%q", opts.Username, opts.Password)
		}
		if got := opts.RedactedURI(); got != "mongodb://alice:***@db.example.com:27018/shop?authSource=admin&authMechanism=SCRAM-SHA-256&tls=true&directConnection=true" {
			t.Fatalf("RedactedURI = %q", got)
		}
	})

	t.Run("missing_db_defaults_to_test", func(t *testing.T) {
		opts, err := ParseConnectURI("mongodb://localhost:27017", nil)
		if err != nil {
			t.Fatalf("ParseConnectURI: %v", err)
		}
		if opts.Database != "test" {
			t.Fatalf("Database = %q, want test", opts.Database)
		}
	})

	t.Run("srv_uri_supported", func(t *testing.T) {
		opts, err := ParseConnectURI("mongodb+srv://cluster.example.net/app?retryWrites=true", nil)
		if err != nil {
			t.Fatalf("ParseConnectURI SRV: %v", err)
		}
		if opts.Database != "app" {
			t.Fatalf("Database = %q, want app", opts.Database)
		}
	})

	t.Run("rejects_other_forms", func(t *testing.T) {
		for _, raw := range []string{
			"",
			"   ",
			"http://localhost:27017/db",
			"localhost:27017/db",
			"mydb",
			"prod-profile",
			"mongodb://localhost:27017/db extra",
		} {
			if _, err := ParseConnectURI(raw, nil); err == nil {
				t.Fatalf("ParseConnectURI(%q) expected error", raw)
			}
		}
		if _, err := ParseConnectURI("prod-profile", nil); err == nil || !strings.Contains(err.Error(), "mongodb://") {
			t.Fatalf("profile error should explain URI-only support, got %v", err)
		}
	})

	t.Run("overlays_process_timeouts_and_tls_defaults", func(t *testing.T) {
		base := &Options{
			Timeout:                  45 * time.Second,
			ConnTimeout:              7 * time.Second,
			SlowQuery:                2 * time.Second,
			TLS:                      true,
			TLSCAFile:                "/tmp/ca.pem",
			TLSCertKeyFile:           "/tmp/client.pem",
			TLSAllowInvalidCerts:     true,
			TLSAllowInvalidHostnames: true,
			Database:                 "olddb",
			Username:                 "olduser",
			Password:                 "oldsecret",
		}

		// Explicit URI tls=false overrides all startup TLS settings, including
		// CA/cert/allow-invalid helper fields (they must not force TLS on).
		for _, uri := range []string{
			"mongodb://newhost:27017/newdb?tls=false",
			"mongodb://newhost:27017/newdb?ssl=false",
			"mongodb://newhost:27017/newdb?tls=true",
		} {
			opts, err := ParseConnectURI(uri, base)
			if err != nil {
				t.Fatalf("ParseConnectURI(%q): %v", uri, err)
			}
			if opts.TLS || opts.TLSCAFile != "" || opts.TLSCertKeyFile != "" ||
				opts.TLSAllowInvalidCerts || opts.TLSAllowInvalidHostnames {
				t.Fatalf("explicit URI tls/ssl must clear inherited TLS config for %q: %+v", uri, opts)
			}
			if opts.Timeout != base.Timeout || opts.ConnTimeout != base.ConnTimeout || opts.SlowQuery != base.SlowQuery {
				t.Fatalf("timeouts not inherited for %q: %+v", uri, opts)
			}
			if opts.Database != "newdb" || opts.Username != "" || opts.Password != "" {
				t.Fatalf("connection identity leaked from base for %q: db=%q user=%q pass=%q", uri, opts.Database, opts.Username, opts.Password)
			}
		}

		// Explicit URI allow-invalid flag is also overridden by ?tls=false.
		allowBase := &Options{TLS: true, TLSAllowInvalidCerts: true, TLSAllowInvalidHostnames: true}
		opts, err := ParseConnectURI("mongodb://newhost:27017/db?tls=false", allowBase)
		if err != nil {
			t.Fatalf("ParseConnectURI allow-invalid override: %v", err)
		}
		if opts.TLS || opts.TLSAllowInvalidCerts || opts.TLSAllowInvalidHostnames {
			t.Fatalf("URI ?tls=false must disable inherited allow-invalid flags: %+v", opts)
		}

		// Without an explicit URI tls/ssl switch, startup TLS configuration
		// continues to be inherited.
		opts, err = ParseConnectURI("mongodb://newhost:27017/other", base)
		if err != nil {
			t.Fatalf("ParseConnectURI inherit: %v", err)
		}
		if !opts.TLS || opts.TLSCAFile != base.TLSCAFile || opts.TLSCertKeyFile != base.TLSCertKeyFile ||
			!opts.TLSAllowInvalidCerts || !opts.TLSAllowInvalidHostnames {
			t.Fatalf("startup TLS config should be inherited when URI has no tls/ssl key: %+v", opts)
		}

		// A URI TLS file parameter without a tls/ssl switch overrides only that
		// file and keeps the other inherited TLS defaults.
		opts, err = ParseConnectURI("mongodb://newhost:27017/other?tlsCAFile=/tmp/uri-ca.pem", base)
		if err != nil {
			t.Fatalf("ParseConnectURI tlsCAFile override: %v", err)
		}
		if opts.TLSCAFile != "" || !opts.TLS || opts.TLSCertKeyFile != base.TLSCertKeyFile ||
			!opts.TLSAllowInvalidCerts || !opts.TLSAllowInvalidHostnames {
			t.Fatalf("URI tlsCAFile should override only the CA file: %+v", opts)
		}
	})
}
