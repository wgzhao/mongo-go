package config

import (
	"reflect"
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
	if got := opts.RedactedURI(); got != "mongodb://alice:***@db.example.com:27017/app?authSource=admin" {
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
	wantSummary := "mongodb://alice:***@[::1]:27018/app"
	if got := p.RedactedSummary(); got != wantSummary {
		t.Fatalf("Profile.RedactedSummary() = %q, want %q", got, wantSummary)
	}
}

func TestParseWriteSafetyFlags(t *testing.T) {
	opts, _, err := Parse([]string{"--nodb"})
	if err != nil {
		t.Fatalf("Parse defaults: %v", err)
	}
	if opts.ReadOnly || opts.DryRun || opts.Yes {
		t.Fatalf("expected write-safety flags default false, got %+v", opts)
	}

	opts, _, err = Parse([]string{"--nodb", "--readonly", "--dry-run", "--yes"})
	if err != nil {
		t.Fatalf("Parse flags: %v", err)
	}
	if !opts.ReadOnly || !opts.DryRun || !opts.Yes {
		t.Fatalf("expected all flags true, got %+v", opts)
	}

	opts, _, err = Parse([]string{"--nodb", "-y"})
	if err != nil {
		t.Fatalf("Parse -y: %v", err)
	}
	if !opts.Yes {
		t.Fatalf("expected -y to set Yes")
	}

	if _, _, err := Parse([]string{"--nodb", "--unknown-flag"}); err == nil {
		t.Fatal("expected unknown flag to return a usage error")
	}
}

func TestParseJSONSpaceValue(t *testing.T) {
	opts, _, err := Parse([]string{"--nodb", "--json", "canonical", "shop"})
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if opts.JSON != "canonical" {
		t.Fatalf("opts.JSON = %q, want canonical", opts.JSON)
	}
	if opts.Database != "shop" {
		t.Fatalf("opts.Database = %q, want shop", opts.Database)
	}
	if len(opts.Files) != 0 {
		t.Fatalf("opts.Files = %#v, want none", opts.Files)
	}
}

func TestCompletionCommandArgs(t *testing.T) {
	cases := []struct {
		name string
		args []string
		want []string
		ok   bool
	}{
		{"direct", []string{"completion", "bash"}, []string{"bash"}, true},
		{"with_nodb", []string{"--nodb", "completion", "zsh"}, []string{"zsh"}, true},
		{"with_connection_flags", []string{"--host", "127.0.0.1", "--port", "1", "completion", "fish"}, []string{"fish"}, true},
		{"missing_profile_not_loaded", []string{"--profile", "missing", "completion", "bash"}, []string{"bash"}, true},
		{"missing_shell", []string{"completion"}, []string{}, true},
		{"eval_value_not_subcommand", []string{"--eval", "completion", "bash"}, nil, false},
		{"target_not_subcommand", []string{"shop", "completion", "bash"}, nil, false},
		{"unknown_flag_falls_back", []string{"--bogus", "completion", "bash"}, nil, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, ok := CompletionCommandArgs(tc.args)
			if ok != tc.ok {
				t.Fatalf("CompletionCommandArgs(%v) ok = %v, want %v (args=%v)", tc.args, ok, tc.ok, got)
			}
			if ok && !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("CompletionCommandArgs(%v) = %#v, want %#v", tc.args, got, tc.want)
			}
		})
	}
}
