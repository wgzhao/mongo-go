package config

import "testing"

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
