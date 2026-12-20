package main

import (
	"os"
	"path/filepath"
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

func TestWatchDiffHelpAndDocsCoverage(t *testing.T) {
	var out strings.Builder
	eng := newTestNoDBEngine(t, &out)
	defer eng.Close()
	for _, expr := range []string{`\?`, `help("watch")`, `help("shell")`} {
		out.Reset()
		if _, err := eng.Eval(expr); err != nil {
			t.Fatalf("Eval(%q): %v", expr, err)
		}
		got := out.String()
		flat := strings.Join(strings.Fields(got), " ")
		for _, want := range []string{
			"--diff", "--no-diff", "--diff-only", "auto", "table", "vertical",
			"Added X, Changed Y, Removed Z", "No changes.", "diff disabled: result too large",
			"10,000", "mutually exclusive",
		} {
			if !strings.Contains(flat, want) {
				t.Fatalf("%s output missing %q", expr, want)
			}
		}
		checkNoControlChars(t, expr, got)
	}

	root := filepath.Join("..", "..")
	docs := map[string][]string{
		"README.md": {
			"\\watch [--diff|--no-diff|--diff-only] [interval] [count]",
			"docs/guides/en/watch.md",
		},
		"README_zh.md": {
			"\\watch [--diff|--no-diff|--diff-only] [interval] [count]",
			"docs/guides/zh/watch.md",
		},
		"docs/guides/en/watch.md": {
			"\\watch [--diff|--no-diff|--diff-only] [interval] [count]",
			"--diff", "--no-diff", "--diff-only", "auto", "table", "vertical",
			"Added X, Changed Y, Removed Z", "No changes.", "diff disabled: result too large",
			"10,000", "8 MiB", "removed", "green", "yellow", "mutually exclusive",
			"non-TTY", "--no-color", "NO_COLOR", "`json`/`csv`/`tsv`/`markdown`",
		},
		"docs/guides/zh/watch.md": {
			"\\watch [--diff|--no-diff|--diff-only] [interval] [count]",
			"--diff", "--no-diff", "--diff-only", "auto", "table", "vertical",
			"Added X, Changed Y, Removed Z", "No changes.", "diff disabled: result too large",
			"10,000", "8 MiB", "绿色", "黄色", "互斥", "非 TTY", "NO_COLOR", "机读",
		},
		"CHANGELOG.md": {
			"\\watch [--diff|--no-diff|--diff-only] [interval] [count]",
			"--diff", "--no-diff", "--diff-only", "auto", "table", "vertical",
			"Added X, Changed Y, Removed Z", "No changes.", "diff disabled: result too large",
			"10,000", "8 MiB", "green", "yellow", "mutually exclusive",
		},
		"docs/mongosh-compat.md": {
			"\\watch [--diff|--no-diff|--diff-only] [interval] [count]",
			"auto", "table", "vertical", "Added X, Changed Y, Removed Z", "No changes.",
			"diff disabled: result too large", "10,000", "8 MiB",
		},
	}
	for name, wants := range docs {
		b, err := os.ReadFile(filepath.Join(root, name))
		if err != nil {
			t.Fatalf("read %s: %v", name, err)
		}
		text := string(b)
		for _, want := range wants {
			if !strings.Contains(text, want) {
				t.Fatalf("%s missing %q", name, want)
			}
		}
		checkNoControlChars(t, name, text)
	}
}
