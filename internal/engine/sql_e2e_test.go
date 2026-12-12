//go:build integration

package engine

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestIntegrationIssue4SQLE2E verifies all 12 findings reported in GitHub Issue #4
// end-to-end against a real MongoDB instance.
func TestIntegrationIssue4SQLE2E(t *testing.T) {
	_, eng, buf, _ := setupIntegrationEngine(t)

	// Seed the exact collections from Issue #4.
	mustEval(t, eng, buf, `db.users.insertMany([
		{_id:1, name:"Alice", dept:"eng", role:"admin", age:30, salary:120, active:true},
		{_id:2, name:"bob", dept:"eng", role:"dev", age:25, salary:100, active:true},
		{_id:3, name:"Charlie", dept:"sales", role:"dev", age:35, salary:90, active:false},
		{_id:4, name:"Diana", dept:"ops", role:"admin", age:28, salary:110, active:true},
		{_id:5, name:"Eve", dept:"ops", role:null, age:null, salary:null, active:false}
	])`)
	mustEval(t, eng, buf, `db.orders.insertMany([
		{_id:101, userId:1, amount:50, status:"paid"},
		{_id:102, userId:1, amount:75, status:"paid"},
		{_id:103, userId:2, amount:40, status:"pending"},
		{_id:104, userId:2, amount:60, status:"paid"}
	])`)
	mustEval(t, eng, buf, `db.aggx.insertMany([{d:"eng"},{d:"eng"},{d:"ops"},{d:"ops"},{d:"zzz"},{d:"aaa"}])`)
	mustEval(t, eng, buf, `db.uni.insertOne({姓名:"张三", 部门:"研发"})`)

	// #1: Aggregates without GROUP BY return one row on empty input (COUNT=0, SUM=null)
	out := mustEval(t, eng, buf, `SELECT COUNT(*) AS c FROM users WHERE _id > 999`)
	if !strings.Contains(out, "| 0") || !strings.Contains(out, "(1 row)") {
		t.Fatalf("#1 empty COUNT expected 1 row with 0, got:\n%s", out)
	}
	out = mustEval(t, eng, buf, `SELECT COUNT(*) AS c, SUM(x) AS s FROM empty_coll`)
	if !strings.Contains(out, "| 0") || !strings.Contains(out, "(1 row)") {
		t.Fatalf("#1 empty_coll COUNT/SUM expected 1 row, got:\n%s", out)
	}

	// #2: LIMIT 0 returns (0 rows) for both Find and Aggregate
	out = mustEval(t, eng, buf, `SELECT name FROM users LIMIT 0`)
	if strings.TrimSpace(out) != "(0 rows)" {
		t.Fatalf("#2 Find LIMIT 0 expected (0 rows), got:\n%s", out)
	}
	out = mustEval(t, eng, buf, `SELECT dept, COUNT(*) AS c FROM users GROUP BY dept LIMIT 0`)
	if strings.TrimSpace(out) != "(0 rows)" {
		t.Fatalf("#2 Aggregate LIMIT 0 expected (0 rows), got:\n%s", out)
	}

	// #3: ORDER BY projected-away aggregate / group key is respected
	out = mustEval(t, eng, buf, `SELECT d FROM aggx GROUP BY d ORDER BY COUNT(*) DESC, d ASC`)
	idxEng := strings.Index(out, "| eng")
	idxOps := strings.Index(out, "| ops")
	idxAaa := strings.Index(out, "| aaa")
	idxZzz := strings.Index(out, "| zzz")
	if !(idxEng >= 0 && idxOps > idxEng && idxAaa > idxOps && idxZzz > idxAaa) {
		t.Fatalf("#3 ORDER BY COUNT(*) DESC, d ASC wrong order:\n%s", out)
	}

	out = mustEval(t, eng, buf, `SELECT COUNT(*) AS c FROM users GROUP BY dept ORDER BY dept`)
	lines := strings.Split(strings.TrimSpace(out), "\n")
	var counts []string
	for _, l := range lines {
		if strings.HasPrefix(l, "| ") && !strings.Contains(l, "| c") {
			counts = append(counts, strings.TrimSpace(strings.Trim(l, "|")))
		}
	}
	if strings.Join(counts, ",") != "2,2,1" {
		t.Fatalf("#3 ORDER BY projected-away dept expected 2,2,1, got %v\n%s", counts, out)
	}

	// #4: ORDER BY source column of aliased DISTINCT projection
	out = mustEval(t, eng, buf, `SELECT DISTINCT dept AS d FROM users ORDER BY dept`)
	iEng := strings.Index(out, "| eng")
	iOps := strings.Index(out, "| ops")
	iSales := strings.Index(out, "| sales")
	if !(iEng >= 0 && iOps > iEng && iSales > iOps) {
		t.Fatalf("#4 DISTINCT ORDER BY source column wrong order:\n%s", out)
	}

	// #5: SUM/AVG/MIN/MAX(DISTINCT ...)
	out = mustEval(t, eng, buf, `SELECT SUM(DISTINCT salary) AS s, AVG(DISTINCT salary) AS a, MIN(DISTINCT salary) AS mn, MAX(DISTINCT salary) AS mx FROM users`)
	if !strings.Contains(out, "| 420") || !strings.Contains(out, "| 105") || !strings.Contains(out, "| 90") || !strings.Contains(out, "| 120") {
		t.Fatalf("#5 DISTINCT aggregates unexpected output:\n%s", out)
	}

	// #6 & #7: Multi-line SQL in EvalFile (.sql script)
	sqlFile := filepath.Join(t.TempDir(), "q.sql")
	if err := os.WriteFile(sqlFile, []byte("SELECT name, age\nFROM users\nWHERE age > 25\nORDER BY age ASC;\n"), 0600); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	buf.Reset()
	if err := eng.EvalFile(sqlFile); err != nil {
		t.Fatalf("#7 EvalFile(q.sql) failed: %v", err)
	}
	out = buf.String()
	if !strings.Contains(out, "| Diana") || !strings.Contains(out, "| Alice") || !strings.Contains(out, "| Charlie") || !strings.Contains(out, "(3 rows)") {
		t.Fatalf("#7 EvalFile(q.sql) unexpected output:\n%s", out)
	}

	// #8: \format json emits valid machine-readable JSON for SELECT & DML, and sends warnings to stderr
	mustEval(t, eng, buf, `\format json`)
	out = mustEval(t, eng, buf, `SELECT name FROM users ORDER BY _id LIMIT 1`)
	var rows []map[string]any
	if err := json.Unmarshal([]byte(strings.TrimSpace(out)), &rows); err != nil || len(rows) != 1 || rows[0]["name"] != "Alice" {
		t.Fatalf("#8 \\format json SELECT not valid JSON: err=%v out=\n%s", err, out)
	}
	out = mustEval(t, eng, buf, `UPDATE users SET x = 1 WHERE _id = 1`)
	var upd map[string]any
	if err := json.Unmarshal([]byte(strings.TrimSpace(out)), &upd); err != nil || upd["acknowledged"] != true {
		t.Fatalf("#8 \\format json UPDATE not valid JSON: err=%v out=\n%s", err, out)
	}
	out = mustEval(t, eng, buf, `SELECT name FROM users WHERE _id = '6b0e8c12dfabe30baed00c78'`)
	if strings.TrimSpace(out) != "[]" {
		t.Fatalf("#8 \\format json warning leaked to stdout: %q", out)
	}
	mustEval(t, eng, buf, `\format table`)

	// #9: Constant predicates WHERE FALSE and WHERE 1 = 2
	out = mustEval(t, eng, buf, `SELECT d FROM aggx WHERE FALSE`)
	if strings.TrimSpace(out) != "(0 rows)" {
		t.Fatalf("#9 WHERE FALSE expected (0 rows), got:\n%s", out)
	}
	out = mustEval(t, eng, buf, `SELECT d FROM aggx WHERE 1 = 2`)
	if strings.TrimSpace(out) != "(0 rows)" {
		t.Fatalf("#9 WHERE 1 = 2 expected (0 rows), got:\n%s", out)
	}

	// #10: Unquoted non-ASCII identifiers
	out = mustEval(t, eng, buf, `SELECT 姓名 FROM uni WHERE 部门 = '研发'`)
	if !strings.Contains(out, "| 张三") || !strings.Contains(out, "(1 row)") {
		t.Fatalf("#10 unquoted Unicode identifier unexpected output:\n%s", out)
	}

	// #11: Duplicate aliases, INSERT columns, and UPDATE assignments return compile errors
	for _, bad := range []string{
		`SELECT dept AS x, role AS x FROM users`,
		`INSERT INTO dup_t (a, a) VALUES (1, 2)`,
		`UPDATE users SET age = 1, age = 2 WHERE _id = 1`,
	} {
		if _, err := eng.Eval(bad); err == nil {
			t.Fatalf("#11 expected compile error for %q", bad)
		}
	}

	// #12: Bare 24-hex _id in INSERT auto-coerces to ObjectId (with warning) and matches ObjectId()
	oidHex := "6b0e8c12dfabe30baed00c78"
	out = mustEval(t, eng, buf, `INSERT INTO ins_oid (_id, name) VALUES ('`+oidHex+`', 'x')`)
	if !strings.Contains(out, "ObjectId('"+oidHex+"')") || !strings.Contains(out, "Warning: auto-converted 24-char hex string") {
		t.Fatalf("#12 INSERT _id expected ObjectId + warning, got:\n%s", out)
	}
	out = mustEval(t, eng, buf, `SELECT name FROM ins_oid WHERE _id = ObjectId('`+oidHex+`')`)
	if !strings.Contains(out, "| x") || !strings.Contains(out, "(1 row)") || strings.Contains(out, "Warning:") {
		t.Fatalf("#12 SELECT by ObjectId() expected 1 row without warning, got:\n%s", out)
	}

	// PR #5 review edge cases:
	// Empty ungrouped aggregate with HAVING
	out = mustEval(t, eng, buf, `SELECT COUNT(*) AS c FROM empty_coll HAVING COUNT(*) = 0`)
	if !strings.Contains(out, "| 0") || !strings.Contains(out, "(1 row)") {
		t.Fatalf("empty_coll HAVING COUNT(*) = 0 expected 1 row with 0, got:\n%s", out)
	}
	out = mustEval(t, eng, buf, `SELECT COUNT(*) AS c FROM empty_coll HAVING COUNT(*) > 0`)
	if strings.TrimSpace(out) != "(0 rows)" {
		t.Fatalf("empty_coll HAVING COUNT(*) > 0 expected (0 rows), got:\n%s", out)
	}

	// Constant predicates: SQL 3-valued NULL logic and exact int64 comparison
	out = mustEval(t, eng, buf, `SELECT name FROM users WHERE NULL = NULL`)
	if strings.TrimSpace(out) != "(0 rows)" {
		t.Fatalf("WHERE NULL = NULL expected (0 rows), got:\n%s", out)
	}
	out = mustEval(t, eng, buf, `SELECT name FROM users WHERE 9223372036854775807 = 9223372036854775806`)
	if strings.TrimSpace(out) != "(0 rows)" {
		t.Fatalf("WHERE int64 max = max-1 expected (0 rows), got:\n%s", out)
	}

	// EvalFile: .js starting with SQL keyword assignment and .sql with trailing comment
	jsFile := filepath.Join(t.TempDir(), "leading-select.js")
	if err := os.WriteFile(jsFile, []byte("select = 1;\nprint(\"JS_OK=\" + select);\n"), 0600); err != nil {
		t.Fatalf("WriteFile js: %v", err)
	}
	buf.Reset()
	if err := eng.EvalFile(jsFile); err != nil {
		t.Fatalf("EvalFile(leading-select.js) failed: %v", err)
	}
	if !strings.Contains(buf.String(), "JS_OK=1") {
		t.Fatalf("EvalFile(leading-select.js) expected JS_OK=1, got:\n%s", buf.String())
	}

	trailingSQL := filepath.Join(t.TempDir(), "trailing.sql")
	if err := os.WriteFile(trailingSQL, []byte("SELECT COUNT(*) AS c FROM users;\n-- trailing comment\n"), 0600); err != nil {
		t.Fatalf("WriteFile trailing.sql: %v", err)
	}
	buf.Reset()
	if err := eng.EvalFile(trailingSQL); err != nil {
		t.Fatalf("EvalFile(trailing.sql) failed: %v", err)
	}
	if !strings.Contains(buf.String(), "(1 row)") {
		t.Fatalf("EvalFile(trailing.sql) expected (1 row), got:\n%s", buf.String())
	}

	// CLI polish: \format csv/tsv/markdown, \out <file>, and \timing on
	csvExport := filepath.Join(t.TempDir(), "users.csv")
	mustEval(t, eng, buf, `\timing on`)
	mustEval(t, eng, buf, `\format csv`)
	mustEval(t, eng, buf, `\out `+csvExport)
	consoleOut := mustEval(t, eng, buf, `SELECT name, dept FROM users WHERE _id <= 2 ORDER BY _id ASC`)
	mustEval(t, eng, buf, `\out`)
	mustEval(t, eng, buf, `\timing off`)
	if !strings.Contains(consoleOut, "Time: ") {
		t.Fatalf("expected Time: on console during \\out export, got:\n%s", consoleOut)
	}
	exported, err := os.ReadFile(csvExport)
	if err != nil {
		t.Fatalf("ReadFile(%s): %v", csvExport, err)
	}
	wantCSV := "name,dept\nAlice,eng\nbob,eng"
	if strings.TrimSpace(string(exported)) != wantCSV {
		t.Fatalf("exported CSV mismatch:\ngot:\n%s\nwant:\n%s", string(exported), wantCSV)
	}

	mustEval(t, eng, buf, `\format markdown`)
	mdOut := mustEval(t, eng, buf, `SELECT name, dept FROM users WHERE _id = 1`)
	if !strings.Contains(mdOut, "| name | dept |\n| --- | --- |\n| Alice | eng |") {
		t.Fatalf("unexpected markdown SQL output:\n%s", mdOut)
	}
	mustEval(t, eng, buf, `\format table`)
}
