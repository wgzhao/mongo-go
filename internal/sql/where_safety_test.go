package sql

import (
	"strings"
	"testing"
)

func TestDMLNoWhereCompilesDestructive(t *testing.T) {
	for _, q := range []string{
		`UPDATE users SET age = 1`,
		`DELETE FROM users`,
	} {
		stmt, err := ParseStmt(q)
		if err != nil {
			t.Fatalf("ParseStmt(%q): %v", q, err)
		}
		plan, err := CompileStmt(stmt)
		if err != nil {
			t.Fatalf("CompileStmt(%q): %v", q, err)
		}
		if !plan.Destructive {
			t.Errorf("%q: expected Destructive=true", q)
		}
		if len(plan.Filter) != 0 {
			t.Errorf("%q: expected empty filter, got %v", q, plan.Filter)
		}
	}
}

func TestDMLTautologicalWhereIsDestructive(t *testing.T) {
	tautologies := []string{
		`TRUE`,
		`true`,
		`1`,
		`1 = 1`,
		`1=1`,
		`(1 = 1)`,
		`((1 = 1))`,
		`(TRUE)`,
		`TRUE AND 1 = 1`,
		`1 = 1 AND TRUE`,
		`(1 = 1) AND (TRUE) AND 1`,
		`1=1 AND 1=1`,
	}
	for _, where := range tautologies {
		for _, q := range []string{
			`DELETE FROM users WHERE ` + where,
			`UPDATE users SET age = 1 WHERE ` + where,
		} {
			stmt, err := ParseStmt(q)
			if err != nil {
				t.Fatalf("ParseStmt(%q): %v", q, err)
			}
			plan, err := CompileStmt(stmt)
			if err != nil {
				t.Fatalf("CompileStmt(%q): %v", q, err)
			}
			if !plan.Destructive {
				t.Errorf("%q: expected Destructive=true", q)
			}
			if len(plan.Filter) != 0 {
				t.Errorf("%q: expected empty filter, got %v", q, plan.Filter)
			}
		}
	}
}

func TestDMLNonTautologicalWhereIsPlainWrite(t *testing.T) {
	queries := []string{
		`DELETE FROM users WHERE _id != null`,
		`DELETE FROM users WHERE a = a`,
		`DELETE FROM users WHERE 1 OR 0`,
		`UPDATE users SET age = 1 WHERE _id != null`,
		`UPDATE users SET age = 1 WHERE a = a`,
		`UPDATE users SET age = 1 WHERE 1 OR 0`,
		`DELETE FROM users WHERE 1 = 2`,
		`DELETE FROM users WHERE FALSE`,
		`DELETE FROM users WHERE name = 'x'`,
	}
	for _, q := range queries {
		stmt, err := ParseStmt(q)
		if err != nil {
			t.Fatalf("ParseStmt(%q): %v", q, err)
		}
		plan, err := CompileStmt(stmt)
		if err != nil {
			t.Fatalf("CompileStmt(%q): %v", q, err)
		}
		if plan.Destructive {
			t.Errorf("%q: expected Destructive=false (plain write)", q)
		}
	}
}

func TestBuildSQLLabelsUseCompiledCommand(t *testing.T) {
	stmt, err := ParseStmt(`DELETE FROM users`)
	if err != nil {
		t.Fatalf("ParseStmt: %v", err)
	}
	plan, err := CompileStmt(stmt)
	if err != nil {
		t.Fatalf("CompileStmt: %v", err)
	}
	if got := strings.Join(strings.Fields(plan.FormatExplain()), " "); got != "db.users.deleteMany({})" {
		t.Fatalf("unexpected FormatExplain: %q", got)
	}
	if !strings.HasPrefix(plan.FormatExplain(), "db.users.deleteMany(") {
		t.Fatalf("unexpected delete explain: %s", plan.FormatExplain())
	}
}
