package config

import "testing"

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
