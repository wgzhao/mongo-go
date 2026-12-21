package main

import (
	"strings"
	"testing"
)

func TestWatchDiffCLIParameterAndNonTTYErrors(t *testing.T) {
	cases := []struct {
		name string
		eval string
		want []string
	}{
		{
			name: "mutually_exclusive",
			eval: `EXPLAIN SELECT name FROM users; \watch --diff --no-diff 0.01 1`,
			want: []string{"Error:", "mutually exclusive", "--diff", "--no-diff", "--diff-only"},
		},
		{
			name: "duplicate_option",
			eval: `EXPLAIN SELECT name FROM users; \watch --diff-only --diff-only 0.01 1`,
			want: []string{"Error:", "duplicate", "--diff-only"},
		},
		{
			name: "unknown_option",
			eval: `EXPLAIN SELECT name FROM users; \watch --wat 0.01 1`,
			want: []string{"Error:", "unknown", "--wat", "--diff"},
		},
		{
			name: "non_tty_explicit_diff",
			eval: `EXPLAIN SELECT name FROM users; \watch --diff 0.01 1`,
			want: []string{"Error:", "--diff", "interactive TTY", "non-TTY", "--no-diff"},
		},
		{
			name: "non_tty_explicit_diff_only",
			eval: `EXPLAIN SELECT name FROM users; \watch 0.01 1 --diff-only`,
			want: []string{"Error:", "--diff-only", "interactive TTY", "--no-diff"},
		},
		{
			name: "non_tty_explicit_diff_missing_count",
			eval: `EXPLAIN SELECT name FROM users; \watch --diff 0.01`,
			want: []string{"Error:", "--diff", "interactive TTY"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, eng, _, out, errOut := newShellTestSession(t)
			code, done := evalExprsTo(eng, []string{tc.eval}, errOut)
			if !done || code == 0 {
				t.Fatalf("eval = (code %d, done %v), want non-zero stop; out=%q stderr=%q", code, done, out.String(), errOut.String())
			}
			for _, want := range tc.want {
				if !strings.Contains(errOut.String(), want) {
					t.Fatalf("stderr = %q, missing %q", errOut.String(), want)
				}
			}
		})
	}
}

func TestWatchDiffCLINonTTYPlainCompatibleAndNoDiffOption(t *testing.T) {
	for _, expr := range []string{
		`EXPLAIN SELECT name FROM users; \watch 0.01 2`,
		`EXPLAIN SELECT name FROM users; \watch --no-diff 0.01 2`,
	} {
		t.Run(expr, func(t *testing.T) {
			_, eng, _, out, errOut := newShellTestSession(t)
			code, done := evalExprsTo(eng, []string{expr}, errOut)
			if code != 0 || done {
				t.Fatalf("eval = (code %d, done %v), stderr=%q", code, done, errOut.String())
			}
			got := out.String()
			if strings.Contains(got, "\x1b[") {
				t.Fatalf("non-TTY watch emitted ANSI: %q", got)
			}
			if strings.Contains(got, "Added ") || strings.Contains(got, "Removed:") || strings.Contains(got, "No changes.") {
				t.Fatalf("non-TTY watch emitted diff text: %q", got)
			}
			if strings.Count(got, "[watch] interval=0.01s |") != 2 {
				t.Fatalf("expected two headers:\n%s", got)
			}
		})
	}
}
