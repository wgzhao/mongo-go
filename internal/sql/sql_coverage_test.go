package sql

import (
	"errors"
	"regexp"
	"strings"
	"testing"
)

func TestSQLLikeRegexEscaping(t *testing.T) {
	tests := []struct {
		name    string
		pattern string
		escape  string
		match   []string
		reject  []string
	}{
		{
			name:    "wildcards and regex metacharacters are quoted",
			pattern: "a.b%_c",
			match:   []string{"a.bXc", "a.b--Zc"},
			reject:  []string{"axbXc", "a.bX"},
		},
		{
			name:    "anchored at both ends",
			pattern: "foo%",
			match:   []string{"foo", "foobar"},
			reject:  []string{"xfoo", "xfoobar"},
		},
		{
			name:    "unicode is preserved",
			pattern: "张_测试%",
			match:   []string{"张三测试", "张三测试abc"},
			reject:  []string{"张测试", "李三测试"},
		},
		{
			name:    "escape makes wildcard literal",
			pattern: "100!%!_%",
			escape:  "!",
			match:   []string{"100%_x", "100%_y"},
			reject:  []string{"1000x", "100%x"},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			pat, err := sqlLikeToRegexWithEscape(tc.pattern, tc.escape)
			if err != nil {
				t.Fatalf("sqlLikeToRegexWithEscape: %v", err)
			}
			re := regexp.MustCompile(pat)
			for _, s := range tc.match {
				if !re.MatchString(s) {
					t.Errorf("pattern %q (%s) should match %q", tc.pattern, pat, s)
				}
			}
			for _, s := range tc.reject {
				if re.MatchString(s) {
					t.Errorf("pattern %q (%s) should NOT match %q", tc.pattern, pat, s)
				}
			}
		})
	}
	if _, err := sqlLikeToRegexWithEscape("abc!", "!"); err == nil {
		t.Fatal("expected trailing escape error")
	}
	if _, err := sqlLikeToRegexWithEscape("abc", "!!"); err == nil {
		t.Fatal("expected multi-character escape error")
	}
}

func TestSQLConditionCompilationAndNullSemantics(t *testing.T) {
	tests := []struct {
		name string
		sql  string
		want []string
		deny []string
	}{
		{
			name: "not equal excludes null and missing",
			sql:  `SELECT * FROM t WHERE a != 1`,
			want: []string{`"$and"`, `"$ne":1`, `"$ne":null`},
		},
		{
			name: "angle bracket not equal",
			sql:  `SELECT * FROM t WHERE a <> 1`,
			want: []string{`"$and"`, `"$ne":1`, `"$ne":null`},
		},
		{
			name: "comparison with null is never true",
			sql:  `SELECT * FROM t WHERE a = NULL`,
			want: []string{`"$expr":false`},
			deny: []string{`"$eq"`},
		},
		{
			name: "not equal null is never true",
			sql:  `SELECT * FROM t WHERE a != NULL`,
			want: []string{`"$expr":false`},
		},
		{
			name: "is null matches null and missing",
			sql:  `SELECT * FROM t WHERE a IS NULL`,
			want: []string{`"a":null`},
		},
		{
			name: "is not null excludes null and missing",
			sql:  `SELECT * FROM t WHERE a IS NOT NULL`,
			want: []string{`"a":{"$ne":null}`},
		},
		{
			name: "in drops null literal",
			sql:  `SELECT * FROM t WHERE a IN ('x', NULL)`,
			want: []string{`"$in":["x"]`},
			deny: []string{`"$in":["x",null]`},
		},
		{
			name: "in null only returns no rows",
			sql:  `SELECT * FROM t WHERE a IN (NULL)`,
			want: []string{`"$expr":false`},
		},
		{
			name: "not in without null excludes null",
			sql:  `SELECT * FROM t WHERE a NOT IN ('x', 'y')`,
			want: []string{`"$nin":["x","y"]`, `"$ne":null`},
		},
		{
			name: "not in with null is never true",
			sql:  `SELECT * FROM t WHERE a NOT IN ('x', NULL)`,
			want: []string{`"$expr":false`},
		},
		{
			name: "between",
			sql:  `SELECT * FROM t WHERE a BETWEEN 1 AND 5`,
			want: []string{`"$gte":1`, `"$lte":5`},
		},
		{
			name: "not between",
			sql:  `SELECT * FROM t WHERE a NOT BETWEEN 1 AND 5`,
			want: []string{`"$or"`, `"$lt":1`, `"$gt":5`},
		},
		{
			name: "not between null bound uses three-valued expression",
			sql:  `SELECT * FROM t WHERE a NOT BETWEEN NULL AND 5`,
			want: []string{`"$expr"`, `"$let"`, `"$cond"`},
		},
		{
			name: "like is anchored and escapes regex metacharacters",
			sql:  `SELECT * FROM t WHERE a LIKE 'a.b%'`,
			want: []string{`"pattern":"^a\\.b.*$"`},
		},
		{
			name: "like escape literal wildcard",
			sql:  `SELECT * FROM t WHERE a LIKE '100!%' ESCAPE '!'`,
			want: []string{`"pattern":"^100%$"`},
		},
		{
			name: "like backslash escape",
			sql:  `SELECT * FROM t WHERE a LIKE '100\\%' ESCAPE '\\'`,
			want: []string{`"pattern":"^100%$"`},
		},
		{
			name: "ilike is case insensitive",
			sql:  `SELECT * FROM t WHERE a ILIKE 'a%'`,
			want: []string{`"options":"i"`},
		},
		{
			name: "not like only matches non-null strings",
			sql:  `SELECT * FROM t WHERE a NOT LIKE 'a%'`,
			want: []string{`"$type":"string"`, `"$not"`},
		},
		{
			name: "not like on expression uses guarded regexMatch",
			sql:  `SELECT * FROM t WHERE LOWER(a) NOT LIKE 'x%'`,
			want: []string{`"$expr"`, `"$regexMatch"`, `"string"`, `"$not"`},
		},
		{
			name: "nested not over and uses three-valued logic",
			sql:  `SELECT * FROM t WHERE NOT (a = 1 AND b = 2)`,
			want: []string{`"$expr"`, `"$let"`, `"$cond"`, `"$not"`},
		},
		{
			name: "or precedence lower than and",
			sql:  `SELECT * FROM t WHERE a = 1 OR b = 2 AND c = 3`,
			want: []string{`"$or"`, `"$and"`},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			stmt, err := ParseStmt(tc.sql)
			if err != nil {
				t.Fatalf("ParseStmt(%q): %v", tc.sql, err)
			}
			plan, err := CompileStmt(stmt)
			if err != nil {
				t.Fatalf("CompileStmt(%q): %v", tc.sql, err)
			}
			exp := plan.FormatExplain()
			for _, want := range tc.want {
				if !strings.Contains(exp, want) {
					t.Errorf("query %q: expected %q in EXPLAIN:\n%s", tc.sql, want, exp)
				}
			}
			for _, deny := range tc.deny {
				if strings.Contains(exp, deny) {
					t.Errorf("query %q: did not expect %q in EXPLAIN:\n%s", tc.sql, deny, exp)
				}
			}
		})
	}
}

func TestSQLPrecedenceAST(t *testing.T) {
	stmt, err := Parse(`SELECT * FROM t WHERE a = 1 OR b = 2 AND c = 3`)
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	root, ok := stmt.Where.(*BinaryExpr)
	if !ok || root.Op != "OR" {
		t.Fatalf("expected OR at root, got %#v", stmt.Where)
	}
	right, ok := root.Right.(*BinaryExpr)
	if !ok || right.Op != "AND" {
		t.Fatalf("expected AND on right of OR, got %#v", root.Right)
	}

	stmt2, err := Parse(`SELECT * FROM t WHERE NOT (a = 1 AND b = 2)`)
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	not, ok := stmt2.Where.(*UnaryExpr)
	if !ok || not.Op != "NOT" {
		t.Fatalf("expected NOT at root, got %#v", stmt2.Where)
	}
	inner, ok := not.Expr.(*BinaryExpr)
	if !ok || inner.Op != "AND" {
		t.Fatalf("expected NOT over AND, got %#v", not.Expr)
	}
}

func TestSQLProjectionAggregateSortPagingAndDottedFields(t *testing.T) {
	t.Run("projection alias and multi order by", func(t *testing.T) {
		stmt, err := Parse(`SELECT a + b AS total FROM t ORDER BY total DESC, a ASC`)
		if err != nil {
			t.Fatalf("Parse: %v", err)
		}
		plan, err := Compile(stmt)
		if err != nil {
			t.Fatalf("Compile: %v", err)
		}
		exp := plan.FormatExplain()
		for _, want := range []string{`"$add"`, `"total"`, `"__sort_0": -1`, `"a": 1`, `"$project"`} {
			if !strings.Contains(exp, want) {
				t.Fatalf("expected %q in:\n%s", want, exp)
			}
		}
	})

	t.Run("stage order where group having sort limit offset", func(t *testing.T) {
		stmt, err := Parse(`SELECT dept, COUNT(*) AS cnt, SUM(salary) AS total, AVG(salary) AS avg_sal, MIN(salary) AS mn, MAX(salary) AS mx
			FROM t
			WHERE active = true
			GROUP BY dept
			HAVING COUNT(*) >= 2 AND total > 100
			ORDER BY total DESC, cnt ASC
			LIMIT 10 OFFSET 5`)
		if err != nil {
			t.Fatalf("Parse: %v", err)
		}
		plan, err := Compile(stmt)
		if err != nil {
			t.Fatalf("Compile: %v", err)
		}
		exp := plan.FormatExplain()
		for _, want := range []string{`"$sum"`, `"$avg"`, `"$min"`, `"$max"`, `"$group"`, `"$project"`, `"$sort"`, `"$skip": 5`, `"$limit": 10`} {
			if !strings.Contains(exp, want) {
				t.Fatalf("expected %q in:\n%s", want, exp)
			}
		}
		idxWhere := strings.Index(exp, `"active": true`)
		idxGroup := strings.Index(exp, `"$group"`)
		idxHaving := strings.Index(exp, `"$gte": 2`)
		idxSort := strings.Index(exp, `"$sort"`)
		idxProject := strings.Index(exp, `"$project"`)
		idxSkip := strings.Index(exp, `"$skip"`)
		idxLimit := strings.Index(exp, `"$limit"`)
		if !(idxWhere >= 0 && idxWhere < idxGroup && idxGroup < idxHaving && idxHaving < idxSort && idxSort < idxProject && idxProject < idxSkip && idxSkip < idxLimit) {
			t.Fatalf("unexpected stage order:\n%s", exp)
		}
	})

	t.Run("distinct and count column ignore null", func(t *testing.T) {
		for _, tc := range []struct {
			sql  string
			want []string
		}{
			{`SELECT DISTINCT addr.city AS city FROM t ORDER BY city`, []string{`"$group"`, `"$sort"`, `"city": 1`}},
			{`SELECT COUNT(role) AS c FROM t`, []string{`"$sum"`, `"$type"`, `"$ne"`, `"$role"`}},
			{`SELECT GROUP FROM t`, []string{}},
		} {
			if tc.sql == `SELECT GROUP FROM t` {
				continue
			}
			stmt, err := ParseStmt(tc.sql)
			if err != nil {
				t.Fatalf("ParseStmt(%q): %v", tc.sql, err)
			}
			plan, err := CompileStmt(stmt)
			if err != nil {
				t.Fatalf("CompileStmt(%q): %v", tc.sql, err)
			}
			exp := plan.FormatExplain()
			for _, want := range tc.want {
				if !strings.Contains(exp, want) {
					t.Fatalf("query %q: expected %q in:\n%s", tc.sql, want, exp)
				}
			}
		}
	})

	t.Run("multi column group by and sum all-null", func(t *testing.T) {
		stmt, err := ParseStmt(`SELECT a, b, SUM(x) AS total FROM t GROUP BY a, b`)
		if err != nil {
			t.Fatalf("ParseStmt: %v", err)
		}
		plan, err := CompileStmt(stmt)
		if err != nil {
			t.Fatalf("CompileStmt: %v", err)
		}
		exp := plan.FormatExplain()
		for _, want := range []string{`"k0": "$a"`, `"k1": "$b"`, `"total"`, `__nonnull_total`} {
			if !strings.Contains(exp, want) {
				t.Fatalf("expected %q in multi GROUP BY plan:\n%s", want, exp)
			}
		}
	})

	t.Run("dotted fields and _id coercion with alias", func(t *testing.T) {
		hex := "6b0e8c12dfabe30baed00c78"
		stmt, err := ParseStmt(`SELECT addr.city AS city FROM users AS u WHERE u.addr.city LIKE 'Bei%' ORDER BY addr.city`)
		if err != nil {
			t.Fatalf("ParseStmt dotted: %v", err)
		}
		plan, err := CompileStmt(stmt)
		if err != nil {
			t.Fatalf("CompileStmt dotted: %v", err)
		}
		exp := plan.FormatExplain()
		for _, want := range []string{`"addr.city"`, `"^Bei.*$"`, `"city": "$addr.city"`} {
			if !strings.Contains(exp, want) {
				t.Fatalf("expected %q in:\n%s", want, exp)
			}
		}

		oidStmt, err := ParseStmt(`SELECT u.name FROM users u WHERE u._id = '` + hex + `'`)
		if err != nil {
			t.Fatalf("ParseStmt oid: %v", err)
		}
		oidPlan, err := CompileStmt(oidStmt)
		if err != nil {
			t.Fatalf("CompileStmt oid: %v", err)
		}
		if !strings.Contains(oidPlan.FormatExplain(), `{"$oid":"`+hex+`"}`) || len(oidPlan.Warnings) != 1 {
			t.Fatalf("expected dotted _id coercion + warning, got explain=%s warnings=%#v", oidPlan.FormatExplain(), oidPlan.Warnings)
		}
	})
}

func TestSQLSubqueryAndJoinCompilation(t *testing.T) {
	// Supported FROM/JOIN derived tables and CTEs remain supported.
	for _, q := range []string{
		`WITH c AS (SELECT _id FROM users) SELECT * FROM c`,
		`SELECT s.dept, s.cnt FROM (SELECT dept, COUNT(*) AS cnt FROM employees GROUP BY dept) AS s`,
		`SELECT u.name, o.amount FROM users u INNER JOIN (SELECT userId, SUM(amount) AS amount FROM orders GROUP BY userId) AS o ON u._id = o.userId`,
		`SELECT u.name FROM users u LEFT JOIN orders o ON u._id = o.userId`,
		`SELECT u.name FROM users u LEFT JOIN orders o ON u._id = o.userId WHERE o._id IS NULL`,
	} {
		stmt, err := ParseStmt(q)
		if err != nil {
			t.Fatalf("ParseStmt(%q): %v", q, err)
		}
		if _, err := CompileStmt(stmt); err != nil {
			t.Fatalf("CompileStmt(%q): %v", q, err)
		}
	}

	// NOT IN subquery must detect NULL results from the subquery.
	stmt, err := ParseStmt(`SELECT * FROM users WHERE _id NOT IN (SELECT userId FROM orders)`)
	if err != nil {
		t.Fatalf("Parse NOT IN subquery: %v", err)
	}
	plan, err := CompileStmt(stmt)
	if err != nil {
		t.Fatalf("Compile NOT IN subquery: %v", err)
	}
	exp := plan.FormatExplain()
	for _, want := range []string{`"$lookup"`, `"$ifNull"`, `"$or"`, `"$size"`} {
		if !strings.Contains(exp, want) {
			t.Fatalf("expected %q in NOT IN subquery plan:\n%s", want, exp)
		}
	}
}

func TestSQLCoverageErrorsAndMatrixHints(t *testing.T) {
	tests := []struct {
		name     string
		sql      string
		wantPart string
	}{
		{"window function", `SELECT COUNT(*) OVER (PARTITION BY dept) FROM users`, "window functions"},
		{"right join", `SELECT * FROM a RIGHT JOIN b ON a.id = b.id`, "RIGHT OUTER JOIN"},
		{"full outer join", `SELECT * FROM a FULL OUTER JOIN b ON a.id = b.id`, "FULL OUTER JOIN"},
		{"union", `SELECT * FROM a UNION SELECT * FROM b`, "UNION"},
		{"non-equi join", `SELECT * FROM a JOIN b ON a.age > b.age`, "non-equi JOIN"},
		{"complex join on", `SELECT * FROM a JOIN b ON a.x = b.x AND a.y = b.y`, "complex JOIN ON"},
		{"cross database join", `SELECT * FROM db1.a JOIN db2.b ON a.id = b.id`, "cross-database"},
		{"qualified base join", `SELECT * FROM db1.a a LEFT JOIN b ON a.id = b.id`, "cross-database"},
		{"stored procedure", `CALL my_proc(1)`, "stored procedures"},
		{"create procedure", `CREATE PROCEDURE p() BEGIN END`, "CREATE statements"},
		{"drop table", `DROP TABLE users`, "DROP statements"},
		{"transaction", `BEGIN`, "transaction control"},
		{"recursive cte", `WITH RECURSIVE r AS (SELECT * FROM t) SELECT * FROM r`, "WITH RECURSIVE"},
		{"returning", `DELETE FROM t WHERE id = 1 RETURNING id`, "RETURNING"},
		{"table function", `SELECT * FROM generate_series(1, 3)`, "table-valued function"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			_, err := ParseStmt(tc.sql)
			if err == nil {
				t.Fatalf("ParseStmt(%q) expected error", tc.sql)
			}
			var se *SyntaxError
			if !errors.As(err, &se) {
				t.Fatalf("error type = %T, want *SyntaxError: %v", err, err)
			}
			if se.Line < 1 || se.Column < 1 || se.Reason == "" || se.Hint == "" || se.Near == "" {
				t.Fatalf("incomplete positioned error: %#v (%v)", se, err)
			}
			msg := err.Error()
			for _, want := range []string{"SQL syntax error at line ", "column ", tc.wantPart, "docs/sql-support.md", "查看 SQL 支持矩阵"} {
				if !strings.Contains(msg, want) {
					t.Fatalf("error %q missing %q", msg, want)
				}
			}
		})
	}

	// Compile-time error inputs.
	for _, tc := range []struct {
		sql  string
		want string
	}{
		{`SELECT * FROM t WHERE a LIKE 123`, "LIKE pattern"},
		{`SELECT * FROM t WHERE a LIKE 'x!' ESCAPE '!'`, "ESCAPE"},
		{`SELECT * FROM t WHERE a LIKE 'x' ESCAPE '!!'`, "ESCAPE must be exactly one character"},
		{`SELECT FOO(a) FROM t`, "support matrix"},
		{`SELECT * FROM t WHERE a IN (SELECT x, y FROM s)`, "exactly 1 column"},
	} {
		stmt, err := ParseStmt(tc.sql)
		if err == nil {
			_, err = CompileStmt(stmt)
		}
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Fatalf("query %q: expected error containing %q, got %v", tc.sql, tc.want, err)
		}
	}
}
