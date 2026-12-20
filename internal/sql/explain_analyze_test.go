package sql

import (
	"errors"
	"strings"
	"testing"
)

func TestParseExplainAnalyze(t *testing.T) {
	stmt, err := ParseStmt(`EXPLAIN ANALYZE SELECT name FROM users WHERE age = 30`)
	if err != nil {
		t.Fatalf("ParseStmt: %v", err)
	}
	if !stmt.IsExplain() || !stmt.IsExplainAnalyze() {
		t.Fatalf("expected Explain and ExplainAnalyze, got explain=%v analyze=%v", stmt.IsExplain(), stmt.IsExplainAnalyze())
	}
	sel, ok := stmt.(*SelectStmt)
	if !ok || !sel.Analyze || !sel.Explain {
		t.Fatalf("unexpected SelectStmt flags: %#v", stmt)
	}

	// Plain EXPLAIN must not set Analyze.
	plain, err := ParseStmt(`EXPLAIN SELECT name FROM users`)
	if err != nil {
		t.Fatalf("ParseStmt plain: %v", err)
	}
	if plain.IsExplainAnalyze() {
		t.Fatal("plain EXPLAIN must not set ExplainAnalyze")
	}

	// EXPLAIN ANALYZE is parsed for DML too so the engine can reject it explicitly.
	upd, err := ParseStmt(`EXPLAIN ANALYZE UPDATE users SET age = 1 WHERE _id = 1`)
	if err != nil {
		t.Fatalf("ParseStmt update: %v", err)
	}
	if !upd.IsExplainAnalyze() || upd.IsExplain() == false {
		t.Fatal("expected EXPLAIN ANALYZE UPDATE flags to be recorded")
	}

	// Syntax errors preserve line:col coordinates.
	_, err = ParseStmtAt("EXPLAIN ANALYZE SELECT * FORM users", 3, 1)
	var se *SyntaxError
	if !errors.As(err, &se) {
		t.Fatalf("expected SyntaxError, got %v", err)
	}
	if se.Line != 3 || se.Column != 26 {
		t.Fatalf("expected line=3 col=30, got line=%d col=%d err=%v", se.Line, se.Column, err)
	}
	if !strings.Contains(err.Error(), "EXPLAIN ANALYZE") && !strings.Contains(err.Error(), "FORM") {
		t.Fatalf("unexpected syntax error: %v", err)
	}
}

func TestIsSQLQueryExplainAnalyze(t *testing.T) {
	for _, q := range []string{
		"EXPLAIN ANALYZE SELECT * FROM users",
		"explain analyze select name from users where age > 1",
		"EXPLAIN ANALYZE WITH x AS (SELECT 1 AS a) SELECT * FROM x",
		"EXPLAIN ANALYZE UPDATE users SET age = 1",
	} {
		if !IsSQLQuery(q) {
			t.Fatalf("expected IsSQLQuery(%q) == true", q)
		}
	}
	if !IsSQLQuery("EXPLAIN ANALYZE") {
		t.Fatal("expected bare EXPLAIN ANALYZE to route to SQL parser for a line:col error")
	}
}

func TestPlanFilterFields(t *testing.T) {
	tests := []struct {
		name  string
		query string
		want  []string
	}{
		{
			name:  "find equality and range exclude projection and sort",
			query: `SELECT name, age FROM users WHERE age >= 25 AND status = 'active' ORDER BY name`,
			want:  []string{"age", "status"},
		},
		{
			name:  "find in and between",
			query: `SELECT * FROM users WHERE role IN ('admin', 'ops') AND score BETWEEN 10 AND 100`,
			want:  []string{"role", "score"},
		},
		{
			name:  "regex and ne unsupported",
			query: `SELECT * FROM users WHERE name LIKE 'A%' AND age != 5`,
			want:  nil,
		},
		{
			name:  "or branches are not merged into one compound suggestion",
			query: `SELECT name FROM users WHERE age = 30 OR name = 'x'`,
			want:  nil,
		},
		{
			name:  "or nested inside and yields no suggestion",
			query: `SELECT name FROM users WHERE active = true AND (age = 30 OR name = 'x')`,
			want:  nil,
		},
		{
			name:  "no where",
			query: `SELECT name FROM users ORDER BY age`,
			want:  nil,
		},
		{
			name:  "aggregate base match not having",
			query: `SELECT dept, COUNT(*) AS c FROM users WHERE active = true GROUP BY dept HAVING COUNT(*) > 1`,
			want:  []string{"active"},
		},
		{
			name:  "join only base fields",
			query: `SELECT u.name, o.amount FROM users u INNER JOIN orders o ON u._id = o.userId WHERE u.role = 'member' AND o.status = 'paid'`,
			want:  []string{"role"},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			stmt, err := ParseStmt(tc.query)
			if err != nil {
				t.Fatalf("ParseStmt: %v", err)
			}
			plan, err := CompileStmt(stmt)
			if err != nil {
				t.Fatalf("CompileStmt: %v", err)
			}
			if strings.Join(plan.FilterFields, ",") != strings.Join(tc.want, ",") {
				t.Fatalf("FilterFields = %#v, want %#v (explain=%s)", plan.FilterFields, tc.want, plan.FormatExplain())
			}
		})
	}
}
