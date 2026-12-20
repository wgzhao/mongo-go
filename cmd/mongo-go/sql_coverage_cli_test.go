package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSQLCoverageUnsupportedSyntaxExitCodesAndStderr(t *testing.T) {
	cases := []struct {
		name     string
		expr     string
		wantPart string
	}{
		{"window", `SELECT COUNT(*) OVER (PARTITION BY dept) FROM users`, "window functions"},
		{"union", `SELECT * FROM a UNION SELECT * FROM b`, "UNION"},
		{"right_join", `SELECT * FROM a RIGHT JOIN b ON a.x = b.x`, "RIGHT OUTER JOIN"},
		{"non_equi_join", `SELECT * FROM a JOIN b ON a.age > b.age`, "non-equi JOIN"},
		{"cross_db_join", `SELECT * FROM db1.a JOIN db2.b ON a.x = b.x`, "cross-database"},
		{"stored_proc", `CALL my_proc(1)`, "stored procedures"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var out, errOut bytes.Buffer
			eng := newTestNoDBEngine(t, &out)
			code, done := evalExprsTo(eng, []string{tc.expr}, &errOut)
			if code != 1 || !done {
				t.Fatalf("evalExprsTo(%q) = (code %d, done %v), want (1, true); stderr=%q", tc.expr, code, done, errOut.String())
			}
			if out.Len() != 0 {
				t.Fatalf("stdout should be empty on unsupported syntax, got %q", out.String())
			}
			msg := errOut.String()
			for _, want := range []string{"Error: SQL syntax error at line 1, column ", tc.wantPart, "docs/sql-support.md", "查看 SQL 支持矩阵"} {
				if !strings.Contains(msg, want) {
					t.Fatalf("stderr %q missing %q", msg, want)
				}
			}
		})
	}
}

func TestSQLCoverageNewSyntaxEvalAndFile(t *testing.T) {
	// EXPLAIN works offline with new condition syntax.
	var out, errOut bytes.Buffer
	eng := newTestNoDBEngine(t, &out)
	code, done := evalExprsTo(eng, []string{`EXPLAIN SELECT name FROM users WHERE role NOT IN ('admin', NULL) AND name LIKE 'A!%' ESCAPE '!'`}, &errOut)
	if code != 0 || done || errOut.Len() != 0 {
		t.Fatalf("EXPLAIN new syntax = (code %d, done %v) stderr=%q", code, done, errOut.String())
	}
	exp := out.String()
	if !strings.Contains(exp, `"$expr":false`) || !strings.Contains(exp, `^A%$`) {
		t.Fatalf("unexpected EXPLAIN output:\n%s", exp)
	}

	// Script file unsupported syntax exits non-zero and writes stderr only.
	badSQL := filepath.Join(t.TempDir(), "unsupported.sql")
	if err := os.WriteFile(badSQL, []byte("SELECT name FROM users WHERE x IN (SELECT a, b FROM other);\n"), 0600); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	out.Reset()
	errOut.Reset()
	code, exited := evalFilesTo(eng, []string{badSQL}, &errOut)
	if code != 1 || !exited {
		t.Fatalf("evalFilesTo = (code %d, exited %v), stderr=%q", code, exited, errOut.String())
	}
	if out.Len() != 0 {
		t.Fatalf("stdout should be empty on compile error, got %q", out.String())
	}
	if !strings.Contains(errOut.String(), "IN subquery must return exactly 1 column") ||
		!strings.Contains(errOut.String(), "docs/sql-support.md") {
		t.Fatalf("unexpected stderr: %q", errOut.String())
	}
}
