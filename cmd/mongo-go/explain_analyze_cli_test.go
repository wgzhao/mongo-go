package main

import (
	"bytes"
	"strings"
	"testing"
)

func TestExplainAnalyzeCLIRejectionsAndFlags(t *testing.T) {
	t.Run("unsupported_write_statement_exit1", func(t *testing.T) {
		var out, errOut bytes.Buffer
		eng := newCLIEngine(t, []string{"--nodb", "--dry-run"}, &out, &errOut)
		code, done := evalExprsTo(eng, []string{`EXPLAIN ANALYZE UPDATE users SET age = 1 WHERE _id = 1`}, &errOut)
		if code != 1 || !done {
			t.Fatalf("got (%d,%v), want (1,true); stderr=%q", code, done, errOut.String())
		}
		if !strings.Contains(errOut.String(), "only supports SELECT") || !strings.Contains(errOut.String(), "not supported") {
			t.Fatalf("stderr=%q", errOut.String())
		}
		if strings.Contains(errOut.String(), "[dry-run] NOT EXECUTED") {
			t.Fatalf("unsupported statement must not be previewed as a write: %q", errOut.String())
		}
		if out.Len() != 0 {
			t.Fatalf("stdout=%q, want empty", out.String())
		}
	})

	t.Run("syntax_error_reports_line_column", func(t *testing.T) {
		var out, errOut bytes.Buffer
		eng := newCLIEngine(t, []string{"--nodb"}, &out, &errOut)
		_, err := eng.EvalAt("EXPLAIN ANALYZE SELECT *\nFORM users", 1, 1)
		if err == nil || !strings.Contains(err.Error(), "line 2, column 1") {
			t.Fatalf("expected line:col syntax error, got %v", err)
		}
	})

	for _, flag := range []string{"--readonly", "--dry-run"} {
		t.Run("readonly_select_passes_guard_"+flag, func(t *testing.T) {
			var out, errOut bytes.Buffer
			eng := newCLIEngine(t, []string{"--nodb", flag}, &out, &errOut)
			// Guard allows the read-only analysis; --nodb then fails at the connection check.
			code, done := evalExprsTo(eng, []string{`EXPLAIN ANALYZE SELECT name FROM users WHERE age = 30`}, &errOut)
			if code != 1 || !done {
				t.Fatalf("got (%d,%v), want (1,true); stderr=%q", code, done, errOut.String())
			}
			if !strings.Contains(errOut.String(), "not connected") {
				t.Fatalf("stderr=%q", errOut.String())
			}
			if strings.Contains(errOut.String(), "write blocked") || strings.Contains(errOut.String(), "[dry-run] NOT EXECUTED") {
				t.Fatalf("EXPLAIN ANALYZE SELECT must be allowed as read-only: %q", errOut.String())
			}
		})
	}
}
