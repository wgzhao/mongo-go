package config

import (
	"reflect"
	"testing"
)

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
