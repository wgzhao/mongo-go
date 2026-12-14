package config

import (
	"strings"
	"testing"
)

func TestParseHostPort(t *testing.T) {
	opts, _, err := Parse([]string{"--host", "10.0.0.1", "--port", "37017", "mydb"})
	if err != nil {
		t.Fatalf("Parse failed: %v", err)
	}
	if opts.Host != "10.0.0.1" || opts.Port != 37017 || opts.Database != "mydb" {
		t.Fatalf("unexpected parsed options: %+v", opts)
	}
	if opts.URI != "mongodb://10.0.0.1:37017/mydb" {
		t.Fatalf("unexpected URI: %s", opts.URI)
	}
}

func TestParseURIRedacted(t *testing.T) {
	opts, _, err := Parse([]string{"mongodb://alice:secret@db.example.com:27017/app?authSource=admin"})
	if err != nil {
		t.Fatalf("Parse failed: %v", err)
	}
	if opts.Database != "app" {
		t.Fatalf("expected db=app, got %s", opts.Database)
	}
	if got := opts.RedactedURI(); got != "mongodb://alice:****@db.example.com:27017/app?authSource=admin" {
		t.Fatalf("unexpected redacted URI: %s", got)
	}
}

func TestPromptPasswordWhenUserOnly(t *testing.T) {
	opts, _, err := Parse([]string{"-u", "admin"})
	if err != nil {
		t.Fatalf("Parse failed: %v", err)
	}
	if !opts.PromptPassword {
		t.Fatal("expected PromptPassword=true when -u is given without -p")
	}
}

func TestParseMaxRows(t *testing.T) {
	opts, _, err := Parse([]string{"--nodb"})
	if err != nil {
		t.Fatalf("Parse default: %v", err)
	}
	if opts.MaxRows != 0 || opts.MaxRowsSet {
		t.Fatalf("expected default MaxRows=0 MaxRowsSet=false, got %d %v", opts.MaxRows, opts.MaxRowsSet)
	}

	opts, _, err = Parse([]string{"--nodb", "--max-rows", "500"})
	if err != nil {
		t.Fatalf("Parse --max-rows 500: %v", err)
	}
	if opts.MaxRows != 500 || !opts.MaxRowsSet {
		t.Fatalf("expected MaxRows=500 MaxRowsSet=true, got %d %v", opts.MaxRows, opts.MaxRowsSet)
	}

	opts, _, err = Parse([]string{"--nodb", "--max-rows", "0"})
	if err != nil {
		t.Fatalf("Parse --max-rows 0: %v", err)
	}
	if opts.MaxRows != 0 || !opts.MaxRowsSet {
		t.Fatalf("expected MaxRows=0 MaxRowsSet=true, got %d %v", opts.MaxRows, opts.MaxRowsSet)
	}

	if _, _, err := Parse([]string{"--nodb", "--max-rows", "-1"}); err == nil {
		t.Fatal("expected error for negative --max-rows")
	}
}

func TestParseIPv6TargetsAndRedactedSummary(t *testing.T) {
	cases := []struct {
		name     string
		args     []string
		wantHost string
		wantPort int
		wantDB   string
		wantURI  string
	}{
		{
			name:     "host_flag_ipv6",
			args:     []string{"--host", "::1", "--port", "27018", "mydb"},
			wantHost: "::1",
			wantPort: 27018,
			wantDB:   "mydb",
			wantURI:  "mongodb://[::1]:27018/mydb",
		},
		{
			name:     "host_flag_bracketed_ipv6",
			args:     []string{"--host", "[::1]", "mydb"},
			wantHost: "[::1]",
			wantPort: 27017,
			wantDB:   "mydb",
			wantURI:  "mongodb://[::1]:27017/mydb",
		},
		{
			name:     "positional_bare_ipv6",
			args:     []string{"::1"},
			wantHost: "::1",
			wantPort: 27017,
			wantDB:   "test",
			wantURI:  "mongodb://[::1]:27017/test",
		},
		{
			name:     "positional_bracketed_ipv6_port_db",
			args:     []string{"[::1]:27019/app"},
			wantHost: "::1",
			wantPort: 27019,
			wantDB:   "app",
			wantURI:  "mongodb://[::1]:27019/app",
		},
		{
			name:     "positional_bracketed_ipv6_db",
			args:     []string{"[::1]/app"},
			wantHost: "::1",
			wantPort: 27017,
			wantDB:   "app",
			wantURI:  "mongodb://[::1]:27017/app",
		},
		{
			name:     "positional_bare_ipv6_db",
			args:     []string{"::1/app"},
			wantHost: "::1",
			wantPort: 27017,
			wantDB:   "app",
			wantURI:  "mongodb://[::1]:27017/app",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			opts, _, err := Parse(tc.args)
			if err != nil {
				t.Fatalf("Parse(%v) failed: %v", tc.args, err)
			}
			if opts.Host != tc.wantHost || opts.Port != tc.wantPort || opts.Database != tc.wantDB || opts.URI != tc.wantURI {
				t.Fatalf("Parse(%v) = host=%q port=%d db=%q uri=%q; want host=%q port=%d db=%q uri=%q",
					tc.args, opts.Host, opts.Port, opts.Database, opts.URI,
					tc.wantHost, tc.wantPort, tc.wantDB, tc.wantURI)
			}
		})
	}

	if _, _, err := Parse([]string{"[::1]:notaport/app"}); err == nil {
		t.Fatal("expected error for invalid IPv6 port")
	}
	if _, _, err := Parse([]string{"::1:27017/app"}); err == nil {
		t.Fatal("expected error for unbracketed IPv6 host:port")
	} else if !strings.Contains(err.Error(), "[<ipv6>]:<port>") || strings.Contains(err.Error(), "[::1:27017]:27017") {
		t.Fatalf("unexpected unbracketed IPv6 error message: %v", err)
	}

	p := Profile{Host: "::1", Port: 27018, Database: "app", Username: "alice", Password: "secret"}
	wantSummary := "mongodb://alice:****@[::1]:27018/app"
	if got := p.RedactedSummary(); got != wantSummary {
		t.Fatalf("Profile.RedactedSummary() = %q, want %q", got, wantSummary)
	}
}
