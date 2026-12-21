package sql

import (
	"strings"
	"testing"

	"go.mongodb.org/mongo-driver/v2/bson"
)

func TestIsSQLQuery(t *testing.T) {
	yes := []string{
		"SELECT * FROM users",
		"select name from users where age > 20;",
		"EXPLAIN SELECT count(*) FROM orders",
		"  -- comment\nSELECT a FROM b",
		"/* block */ explain select * from t",
	}
	for _, q := range yes {
		if !IsSQLQuery(q) {
			t.Fatalf("expected IsSQLQuery(%q) == true", q)
		}
	}

	no := []string{
		"db.users.find()",
		"show dbs",
		"var select = 1",
		"explain()",
	}
	for _, q := range no {
		if IsSQLQuery(q) {
			t.Fatalf("expected IsSQLQuery(%q) == false", q)
		}
	}
}

func TestCompileBasicFind(t *testing.T) {
	q := `SELECT name, age FROM users
	      WHERE age >= 25 AND (role IN ('admin', 'ops') OR name LIKE 'Al%')
	        AND deletedAt IS NULL AND score BETWEEN 10 AND 100
	      ORDER BY age DESC, name ASC
	      LIMIT 10 OFFSET 5;`
	stmt, err := Parse(q)
	if err != nil {
		t.Fatalf("Parse failed: %v", err)
	}
	plan, err := Compile(stmt)
	if err != nil {
		t.Fatalf("Compile failed: %v", err)
	}
	if plan.Kind != PlanFind {
		t.Fatalf("expected PlanFind, got %s", plan.Kind)
	}
	if plan.Collection != "users" {
		t.Fatalf("expected collection users, got %s", plan.Collection)
	}
	if plan.Limit == nil || *plan.Limit != 10 {
		t.Fatalf("expected limit 10, got %v", plan.Limit)
	}
	if plan.Skip == nil || *plan.Skip != 5 {
		t.Fatalf("expected skip 5, got %v", plan.Skip)
	}
	explain := plan.FormatExplain()
	for _, want := range []string{
		"db.users.find(",
		`"$gte":25`,
		`"$in":["admin","ops"]`,
		`"pattern":"^Al.*$"`,
		`"_id":0,"name":1,"age":1`,
		`.sort({"age":-1,"name":1})`,
		`.skip(5).limit(10)`,
	} {
		if !strings.Contains(explain, want) {
			t.Fatalf("expected %q in explain output:\n%s", want, explain)
		}
	}
}

func TestCompileGroupByAndHaving(t *testing.T) {
	q := `EXPLAIN SELECT dept, COUNT(*) AS cnt, COUNT(DISTINCT role) AS roles, SUM(salary) AS total, AVG(salary) AS avg_sal, MIN(salary), MAX(salary)
	      FROM employees
	      WHERE active = true
	      GROUP BY dept
	      HAVING COUNT(*) >= 2 AND total > 1000
	      ORDER BY total DESC
	      LIMIT 5`
	stmt, err := Parse(q)
	if err != nil {
		t.Fatalf("Parse failed: %v", err)
	}
	if !stmt.Explain {
		t.Fatalf("expected Explain == true")
	}
	plan, err := Compile(stmt)
	if err != nil {
		t.Fatalf("Compile failed: %v", err)
	}
	if plan.Kind != PlanAggregate {
		t.Fatalf("expected PlanAggregate, got %s", plan.Kind)
	}
	explain := plan.FormatExplain()
	for _, want := range []string{
		"db.employees.aggregate([",
		`"$match"`,
		`"active": true`,
		`"$group"`,
		`"_id": "$dept"`,
		`"$sum": 1`,
		`"$addToSet": "$role"`,
		`"$sum": "$salary"`,
		`"$avg": "$salary"`,
		`"$min": "$salary"`,
		`"$max": "$salary"`,
		`"$addFields"`,
		`"$size"`,
		`"$gte": 2`,
		`"$gt": 1000`,
		`"$project"`,
		`"$sort"`,
		`"total": -1`,
		`"$limit": 5`,
	} {
		if !strings.Contains(explain, want) {
			t.Fatalf("expected %q in explain output:\n%s", want, explain)
		}
	}
}

func TestCompileJoins(t *testing.T) {
	q := `SELECT u.name, o.amount AS order_amount
	      FROM users u
	      LEFT JOIN orders o ON o.userId = u._id
	      WHERE u.status = 'active'
	      ORDER BY order_amount DESC`
	stmt, err := Parse(q)
	if err != nil {
		t.Fatalf("Parse failed: %v", err)
	}
	plan, err := Compile(stmt)
	if err != nil {
		t.Fatalf("Compile failed: %v", err)
	}
	if plan.Kind != PlanAggregate {
		t.Fatalf("expected PlanAggregate, got %s", plan.Kind)
	}
	explain := plan.FormatExplain()
	for _, want := range []string{
		`"$lookup"`,
		`"from": "orders"`,
		`"localField": "_id"`,
		`"foreignField": "userId"`,
		`"as": "o"`,
		`"$unwind"`,
		`"path": "$o"`,
		`"preserveNullAndEmptyArrays": true`,
		`"status": "active"`,
		`"order_amount": "$o.amount"`,
	} {
		if !strings.Contains(explain, want) {
			t.Fatalf("expected %q in explain output:\n%s", want, explain)
		}
	}

	// INNER JOIN sets preserveNullAndEmptyArrays: false
	innerQ := `SELECT u.name, o.total FROM users u INNER JOIN orders o ON u._id = o.userId`
	innerStmt, err := Parse(innerQ)
	if err != nil {
		t.Fatalf("Parse inner join failed: %v", err)
	}
	innerPlan, err := Compile(innerStmt)
	if err != nil {
		t.Fatalf("Compile inner join failed: %v", err)
	}
	if !strings.Contains(innerPlan.FormatExplain(), `"preserveNullAndEmptyArrays": false`) {
		t.Fatalf("expected preserveNullAndEmptyArrays: false for INNER JOIN:\n%s", innerPlan.FormatExplain())
	}
}

func TestCompileDistinct(t *testing.T) {
	stmt, err := Parse(`SELECT DISTINCT dept FROM employees ORDER BY dept ASC`)
	if err != nil {
		t.Fatalf("Parse failed: %v", err)
	}
	plan, err := Compile(stmt)
	if err != nil {
		t.Fatalf("Compile failed: %v", err)
	}
	if plan.Kind != PlanAggregate {
		t.Fatalf("expected PlanAggregate, got %s", plan.Kind)
	}
	explain := plan.FormatExplain()
	if !strings.Contains(explain, `"$group"`) || !strings.Contains(explain, `"$_id.k0"`) {
		t.Fatalf("unexpected DISTINCT pipeline:\n%s", explain)
	}
}

func TestParseErrors(t *testing.T) {
	bad := []string{
		"SELECT FROM users",
		"SELECT * FROM",
		"SELECT * FROM users WHERE age >",
		"SELECT * FROM users LIMIT -1",
		"SELECT * FROM users GROUP BY dept",
		"INSERT INTO users (a, b) VALUES (1)",
		"UPDATE users SET a = b + 1 WHERE _id = 1",
		"UPDATE users SET score = score * 2 WHERE _id = 1",
		"UPDATE users SET score = score / 2 WHERE _id = 1",
		"UPDATE users SET score = score % 2 WHERE _id = 1",
	}
	for _, q := range bad {
		stmt, err := ParseStmt(q)
		if err == nil {
			_, err = CompileStmt(stmt)
		}
		if err == nil {
			t.Fatalf("expected error for invalid SQL %q", q)
		}
	}
}

func TestCompileDMLAndSafetyGuards(t *testing.T) {
	// IsSQLQuery recognizes DML and ignores JS delete/update calls.
	for _, q := range []string{
		"INSERT INTO users (name) VALUES ('Alice')",
		"UPDATE users SET age = 30 WHERE name = 'Alice'",
		"DELETE FROM users WHERE age < 18",
		"EXPLAIN DELETE FROM users WHERE 1 = 1",
	} {
		if !IsSQLQuery(q) {
			t.Fatalf("expected IsSQLQuery(%q) == true", q)
		}
	}
	for _, q := range []string{
		"delete obj.prop",
		"update()",
		"insert()",
	} {
		if IsSQLQuery(q) {
			t.Fatalf("expected IsSQLQuery(%q) == false", q)
		}
	}

	// Single-row INSERT with ObjectId, ISODate, and nested field
	insStmt, err := ParseStmt(`EXPLAIN INSERT INTO logs (_id, msg, profile.city, createdAt) VALUES (ObjectId('656565656565656565656565'), 'hi', 'BJ', ISODate('2026-01-02T03:04:05Z'))`)
	if err != nil {
		t.Fatalf("ParseStmt insert failed: %v", err)
	}
	insPlan, err := CompileStmt(insStmt)
	if err != nil {
		t.Fatalf("CompileStmt insert failed: %v", err)
	}
	if insPlan.Kind != PlanInsert || len(insPlan.Documents) != 1 {
		t.Fatalf("unexpected insert plan: %#v", insPlan)
	}
	insExplain := insPlan.FormatExplain()
	for _, want := range []string{
		"db.logs.insertOne(",
		`"656565656565656565656565"`,
		`"profile":{"city":"BJ"}`,
		`"$date":"2026-01-02T03:04:05Z"`,
	} {
		if !strings.Contains(insExplain, want) {
			t.Fatalf("expected %q in insert explain:\n%s", want, insExplain)
		}
	}

	// Multi-row INSERT
	multiStmt, err := ParseStmt(`INSERT INTO items (name, qty) VALUES ('a', 1), ('b', -2)`)
	if err != nil {
		t.Fatalf("ParseStmt multi-insert failed: %v", err)
	}
	multiPlan, err := CompileStmt(multiStmt)
	if err != nil {
		t.Fatalf("CompileStmt multi-insert failed: %v", err)
	}
	if len(multiPlan.Documents) != 2 || !strings.Contains(multiPlan.FormatExplain(), "db.items.insertMany([") {
		t.Fatalf("unexpected multi-insert explain:\n%s", multiPlan.FormatExplain())
	}

	// UPDATE with $set and $inc (both + and -)
	updStmt, err := ParseStmt(`EXPLAIN UPDATE users SET role = 'senior', age = age + 1, credits = credits - 5 WHERE name = 'Alice'`)
	if err != nil {
		t.Fatalf("ParseStmt update failed: %v", err)
	}
	updPlan, err := CompileStmt(updStmt)
	if err != nil {
		t.Fatalf("CompileStmt update failed: %v", err)
	}
	updExplain := updPlan.FormatExplain()
	for _, want := range []string{
		`db.users.updateMany({"name":"Alice"}`,
		`"$set":{"role":"senior"}`,
		`"$inc":{"age":1,"credits":-5}`,
	} {
		if !strings.Contains(updExplain, want) {
			t.Fatalf("expected %q in update explain:\n%s", want, updExplain)
		}
	}

	// DELETE without WHERE compiles to an empty filter and is marked Destructive.
	noWhereDel, err := ParseStmt(`DELETE FROM users`)
	if err != nil {
		t.Fatalf("ParseStmt delete failed: %v", err)
	}
	noWherePlan, err := CompileStmt(noWhereDel)
	if err != nil {
		t.Fatalf("CompileStmt delete without WHERE failed: %v", err)
	}
	if len(noWherePlan.Filter) != 0 || !noWherePlan.Destructive {
		t.Fatalf("expected DELETE without WHERE to be empty+Destructive, got filter=%v destructive=%v", noWherePlan.Filter, noWherePlan.Destructive)
	}

	// DELETE with WHERE 1 = 1 compiles to empty filter {}
	allDel, err := ParseStmt(`DELETE FROM users WHERE 1 = 1`)
	if err != nil {
		t.Fatalf("ParseStmt delete all failed: %v", err)
	}
	allDelPlan, err := CompileStmt(allDel)
	if err != nil {
		t.Fatalf("CompileStmt delete all failed: %v", err)
	}
	if allDelPlan.FormatExplain() != "db.users.deleteMany({})" {
		t.Fatalf("unexpected delete all explain: %s", allDelPlan.FormatExplain())
	}
}

func TestCompileObjectIDAutoCoercion(t *testing.T) {
	hexID := "6b0e8c12dfabe30baed00c78"
	hexID2 := "6b0e8c12dfabe30baed00c79"

	// 1. Bare 24-char hex string on _id in SELECT auto-coerces to ObjectId and emits a warning.
	stmt, err := ParseStmt(`SELECT * FROM orders WHERE _id = '` + hexID + `'`)
	if err != nil {
		t.Fatalf("ParseStmt failed: %v", err)
	}
	plan, err := CompileStmt(stmt)
	if err != nil {
		t.Fatalf("CompileStmt failed: %v", err)
	}
	if !strings.Contains(plan.FormatExplain(), `{"$oid":"`+hexID+`"}`) {
		t.Fatalf("expected $oid in explain, got: %s", plan.FormatExplain())
	}
	if len(plan.Warnings) != 1 || !strings.Contains(plan.Warnings[0], "ObjectId('"+hexID+"')") {
		t.Fatalf("expected 1 auto-conversion warning, got: %#v", plan.Warnings)
	}

	// 2. Bare 24-char hex string on _id in UPDATE auto-coerces and warns.
	updStmt, err := ParseStmt(`UPDATE orders SET status = 'done' WHERE _id = '` + hexID + `'`)
	if err != nil {
		t.Fatalf("ParseStmt update failed: %v", err)
	}
	updPlan, err := CompileStmt(updStmt)
	if err != nil {
		t.Fatalf("CompileStmt update failed: %v", err)
	}
	if !strings.Contains(updPlan.FormatExplain(), `{"$oid":"`+hexID+`"}`) || len(updPlan.Warnings) != 1 {
		t.Fatalf("expected update _id coercion + 1 warning, got explain=%s warnings=%#v", updPlan.FormatExplain(), updPlan.Warnings)
	}

	// 3. Bare 24-char hex strings in _id IN (...) auto-coerce and warn for each distinct ID.
	inStmt, err := ParseStmt(`DELETE FROM orders WHERE _id IN ('` + hexID + `', '` + hexID2 + `')`)
	if err != nil {
		t.Fatalf("ParseStmt IN failed: %v", err)
	}
	inPlan, err := CompileStmt(inStmt)
	if err != nil {
		t.Fatalf("CompileStmt IN failed: %v", err)
	}
	if !strings.Contains(inPlan.FormatExplain(), `{"$oid":"`+hexID+`"}`) || !strings.Contains(inPlan.FormatExplain(), `{"$oid":"`+hexID2+`"}`) {
		t.Fatalf("expected $oid list in IN explain, got: %s", inPlan.FormatExplain())
	}
	if len(inPlan.Warnings) != 2 {
		t.Fatalf("expected 2 warnings for IN list, got: %#v", inPlan.Warnings)
	}

	// 4. Explicit ObjectId('...') produces zero warnings.
	expStmt, err := ParseStmt(`SELECT * FROM orders WHERE _id = ObjectId('` + hexID + `')`)
	if err != nil {
		t.Fatalf("ParseStmt explicit ObjectId failed: %v", err)
	}
	expPlan, err := CompileStmt(expStmt)
	if err != nil {
		t.Fatalf("CompileStmt explicit ObjectId failed: %v", err)
	}
	if !strings.Contains(expPlan.FormatExplain(), `{"$oid":"`+hexID+`"}`) || len(expPlan.Warnings) != 0 {
		t.Fatalf("expected $oid with 0 warnings, got explain=%s warnings=%#v", expPlan.FormatExplain(), expPlan.Warnings)
	}

	// 5. Non-24-hex strings, numeric _id, and non-_id fields are left untouched with zero warnings.
	for _, tc := range []struct {
		query string
		want  string
	}{
		{`SELECT * FROM orders WHERE _id = 'user_1001'`, `{"_id":"user_1001"}`},
		{`SELECT * FROM orders WHERE _id = 42`, `{"_id":42}`},
		{`SELECT * FROM orders WHERE ref = '` + hexID + `'`, `{"ref":"` + hexID + `"}`},
	} {
		s, err := ParseStmt(tc.query)
		if err != nil {
			t.Fatalf("ParseStmt(%q) failed: %v", tc.query, err)
		}
		p, err := CompileStmt(s)
		if err != nil {
			t.Fatalf("CompileStmt(%q) failed: %v", tc.query, err)
		}
		if !strings.Contains(p.FormatExplain(), tc.want) || len(p.Warnings) != 0 {
			t.Fatalf("query %q: expected %q with 0 warnings, got explain=%s warnings=%#v", tc.query, tc.want, p.FormatExplain(), p.Warnings)
		}
	}
}

func TestCompileAggregatesDistinctAndIdentifiers(t *testing.T) {
	// #1: EmptyAggregateRow populated for ungrouped aggregates without HAVING
	stmt, err := ParseStmt(`SELECT COUNT(*) AS c, SUM(salary) AS s FROM users WHERE _id > 999`)
	if err != nil {
		t.Fatalf("ParseStmt #1 failed: %v", err)
	}
	plan, err := CompileStmt(stmt)
	if err != nil {
		t.Fatalf("CompileStmt #1 failed: %v", err)
	}
	if len(plan.EmptyAggregateRow) != 2 || plan.EmptyAggregateRow[0].Key != "c" || plan.EmptyAggregateRow[0].Value != int32(0) || plan.EmptyAggregateRow[1].Key != "s" || plan.EmptyAggregateRow[1].Value != nil {
		t.Fatalf("unexpected EmptyAggregateRow: %#v", plan.EmptyAggregateRow)
	}

	// #2: LIMIT 0 sets plan.Limit == 0 and does not emit $limit: 0 in aggregate pipeline
	limStmt, err := ParseStmt(`SELECT dept, COUNT(*) AS c FROM users GROUP BY dept LIMIT 0`)
	if err != nil {
		t.Fatalf("ParseStmt #2 failed: %v", err)
	}
	limPlan, err := CompileStmt(limStmt)
	if err != nil {
		t.Fatalf("CompileStmt #2 failed: %v", err)
	}
	if limPlan.Limit == nil || *limPlan.Limit != 0 || strings.Contains(limPlan.FormatExplain(), `"$limit"`) {
		t.Fatalf("unexpected LIMIT 0 aggregate plan: limit=%v explain=\n%s", limPlan.Limit, limPlan.FormatExplain())
	}

	// #3: ORDER BY projected-away aggregate / group key sorts BEFORE $project
	ordStmt, err := ParseStmt(`SELECT d FROM aggx GROUP BY d ORDER BY COUNT(*) DESC, d ASC`)
	if err != nil {
		t.Fatalf("ParseStmt #3 failed: %v", err)
	}
	ordPlan, err := CompileStmt(ordStmt)
	if err != nil {
		t.Fatalf("CompileStmt #3 failed: %v", err)
	}
	ordExplain := ordPlan.FormatExplain()
	if strings.Index(ordExplain, `"$sort"`) > strings.Index(ordExplain, `"$project"`) {
		t.Fatalf("expected $sort before $project:\n%s", ordExplain)
	}
	if !strings.Contains(ordExplain, `"count": -1`) || !strings.Contains(ordExplain, `"_id": 1`) {
		t.Fatalf("unexpected $sort stage for #3:\n%s", ordExplain)
	}

	// #4: DISTINCT ORDER BY source column of aliased projection resolves to alias
	distOrdStmt, err := ParseStmt(`SELECT DISTINCT dept AS d FROM users ORDER BY dept`)
	if err != nil {
		t.Fatalf("ParseStmt #4 failed: %v", err)
	}
	distOrdPlan, err := CompileStmt(distOrdStmt)
	if err != nil {
		t.Fatalf("CompileStmt #4 failed: %v", err)
	}
	if !strings.Contains(distOrdPlan.FormatExplain(), `"d": 1`) {
		t.Fatalf("expected $sort on alias 'd':\n%s", distOrdPlan.FormatExplain())
	}

	// #5: SUM/AVG/MIN/MAX(DISTINCT ...) use $addToSet + $filter + reduction
	for _, tc := range []struct {
		query string
		op    string
	}{
		{`SELECT SUM(DISTINCT salary) AS s FROM users`, `"$sum"`},
		{`SELECT AVG(DISTINCT salary) AS a FROM users`, `"$avg"`},
		{`SELECT MIN(DISTINCT salary) AS mn FROM users`, `"$min"`},
		{`SELECT MAX(DISTINCT salary) AS mx FROM users`, `"$max"`},
	} {
		s, err := ParseStmt(tc.query)
		if err != nil {
			t.Fatalf("ParseStmt(%q) failed: %v", tc.query, err)
		}
		p, err := CompileStmt(s)
		if err != nil {
			t.Fatalf("CompileStmt(%q) failed: %v", tc.query, err)
		}
		exp := p.FormatExplain()
		if !strings.Contains(exp, `"$addToSet"`) || !strings.Contains(exp, tc.op) {
			t.Fatalf("query %q: expected $addToSet and %s in:\n%s", tc.query, tc.op, exp)
		}
	}

	// #6 & #7: IsIncompleteSQL, IsContinuationLine, SplitStatements
	if !IsIncompleteSQL("SELECT name, age") {
		t.Fatal("expected incomplete single-line SELECT without FROM")
	}
	if !IsIncompleteSQL("SELECT name, age\nFROM users") {
		t.Fatal("expected multi-line SQL without semicolon to be incomplete")
	}
	if IsIncompleteSQL("SELECT name, age\nFROM users;") {
		t.Fatal("expected semicolon-terminated multi-line SQL to be complete")
	}
	if IsIncompleteSQL("SELECT name, age FROM users") {
		t.Fatal("expected valid single-line SQL to be complete")
	}
	if !IsContinuationLine("WHERE age > 25") || IsContinuationLine("SELECT * FROM users") {
		t.Fatal("unexpected IsContinuationLine result")
	}
	stmts := SplitStatements("-- comment;\nSELECT a FROM t;\nSELECT 'a;b' FROM t2;")
	if len(stmts) != 2 {
		t.Fatalf("expected 2 split statements, got %d: %#v", len(stmts), stmts)
	}

	// #9: Constant predicates WHERE FALSE and WHERE 1 = 2
	for _, q := range []string{
		`SELECT d FROM aggx WHERE FALSE`,
		`SELECT d FROM aggx WHERE 1 = 2`,
		`SELECT d FROM aggx WHERE 2 > 5`,
	} {
		s, err := ParseStmt(q)
		if err != nil {
			t.Fatalf("ParseStmt(%q) failed: %v", q, err)
		}
		p, err := CompileStmt(s)
		if err != nil {
			t.Fatalf("CompileStmt(%q) failed: %v", q, err)
		}
		if !strings.Contains(p.FormatExplain(), `"$expr":false`) {
			t.Fatalf("expected $expr:false for %q, got:\n%s", q, p.FormatExplain())
		}
	}

	// #10: Unquoted non-ASCII identifiers
	uniStmt, err := ParseStmt(`SELECT 姓名 FROM uni WHERE 部门 = '研发'`)
	if err != nil {
		t.Fatalf("ParseStmt Unicode ident failed: %v", err)
	}
	uniPlan, err := CompileStmt(uniStmt)
	if err != nil {
		t.Fatalf("CompileStmt Unicode ident failed: %v", err)
	}
	if !strings.Contains(uniPlan.FormatExplain(), `"姓名":1`) || !strings.Contains(uniPlan.FormatExplain(), `"部门":"研发"`) {
		t.Fatalf("unexpected Unicode explain:\n%s", uniPlan.FormatExplain())
	}

	// #11: Duplicate output aliases, INSERT columns, and UPDATE assignments rejected
	for _, bad := range []string{
		`SELECT dept AS x, role AS x FROM users`,
		`SELECT dept, dept FROM users`,
		`SELECT dept AS x, COUNT(*) AS x FROM users GROUP BY dept`,
		`INSERT INTO t (a, a) VALUES (1, 2)`,
		`UPDATE t SET age = 1, age = 2 WHERE _id = 1`,
	} {
		s, err := ParseStmt(bad)
		if err == nil {
			_, err = CompileStmt(s)
		}
		if err == nil {
			t.Fatalf("expected duplicate validation error for %q", bad)
		}
	}

	// #12: Bare 24-hex _id in INSERT auto-coerces to ObjectId with warning
	insHex := "6b0e8c12dfabe30baed00c78"
	insStmt, err := ParseStmt(`INSERT INTO t (_id, name) VALUES ('` + insHex + `', 'x')`)
	if err != nil {
		t.Fatalf("ParseStmt INSERT _id failed: %v", err)
	}
	insPlan, err := CompileStmt(insStmt)
	if err != nil {
		t.Fatalf("CompileStmt INSERT _id failed: %v", err)
	}
	if !strings.Contains(insPlan.FormatExplain(), `{"$oid":"`+insHex+`"}`) || len(insPlan.Warnings) != 1 {
		t.Fatalf("expected INSERT _id $oid + 1 warning, got explain=%s warnings=%#v", insPlan.FormatExplain(), insPlan.Warnings)
	}
}

func TestCompileEmptyHavingAndConstantPredicates(t *testing.T) {
	// JS bare SQL-verb assignment must not be classified as SQL.
	for _, js := range []string{"select = 1;", "update = 2;", "select(1)"} {
		if IsSQLQuery(js) {
			t.Fatalf("expected IsSQLQuery(%q) == false", js)
		}
	}

	// SplitStatements drops trailing comments and comment-only scripts.
	if got := SplitStatements("SELECT name FROM users WHERE _id = 1; -- trailing note\n"); len(got) != 1 {
		t.Fatalf("expected 1 statement, got %d: %#v", len(got), got)
	}
	if got := SplitStatements("-- only a comment\n/* block */\n"); len(got) != 0 {
		t.Fatalf("expected 0 statements for comment-only script, got %#v", got)
	}

	// Empty ungrouped aggregate with HAVING evaluates against synthesized row.
	havTrue, err := ParseStmt(`SELECT COUNT(*) AS c FROM empty_coll HAVING COUNT(*) = 0`)
	if err != nil {
		t.Fatalf("ParseStmt HAVING = 0 failed: %v", err)
	}
	havTruePlan, err := CompileStmt(havTrue)
	if err != nil {
		t.Fatalf("CompileStmt HAVING = 0 failed: %v", err)
	}
	if len(havTruePlan.EmptyAggregateRow) != 1 || havTruePlan.EmptyAggregateRow[0].Value != int32(0) {
		t.Fatalf("expected EmptyAggregateRow for HAVING COUNT(*) = 0, got %#v", havTruePlan.EmptyAggregateRow)
	}

	havFalse, err := ParseStmt(`SELECT COUNT(*) AS c FROM empty_coll HAVING COUNT(*) > 0`)
	if err != nil {
		t.Fatalf("ParseStmt HAVING > 0 failed: %v", err)
	}
	havFalsePlan, err := CompileStmt(havFalse)
	if err != nil {
		t.Fatalf("CompileStmt HAVING > 0 failed: %v", err)
	}
	if len(havFalsePlan.EmptyAggregateRow) != 0 {
		t.Fatalf("expected no EmptyAggregateRow for HAVING COUNT(*) > 0, got %#v", havFalsePlan.EmptyAggregateRow)
	}

	// SQL three-valued NULL logic and exact int64 constant comparison.
	for _, q := range []string{
		`SELECT COUNT(*) FROM users WHERE NULL = NULL`,
		`SELECT COUNT(*) FROM users WHERE 9223372036854775807 = 9223372036854775806`,
	} {
		s, err := ParseStmt(q)
		if err != nil {
			t.Fatalf("ParseStmt(%q) failed: %v", q, err)
		}
		p, err := CompileStmt(s)
		if err != nil {
			t.Fatalf("CompileStmt(%q) failed: %v", q, err)
		}
		if !strings.Contains(p.FormatExplain(), `"$expr": false`) {
			t.Fatalf("expected $expr: false for %q, got:\n%s", q, p.FormatExplain())
		}
	}

	// EXPLAIN Find LIMIT 0 omits misleading .limit(0) and notes short-circuit.
	lim0, err := ParseStmt(`EXPLAIN SELECT name FROM users LIMIT 0`)
	if err != nil {
		t.Fatalf("ParseStmt LIMIT 0 failed: %v", err)
	}
	lim0Plan, err := CompileStmt(lim0)
	if err != nil {
		t.Fatalf("CompileStmt LIMIT 0 failed: %v", err)
	}
	if strings.Contains(lim0Plan.FormatExplain(), ".limit(0)") || !strings.Contains(lim0Plan.FormatExplain(), "LIMIT 0") {
		t.Fatalf("unexpected EXPLAIN LIMIT 0 output: %s", lim0Plan.FormatExplain())
	}
}

func TestCompileCaseWhen(t *testing.T) {
	// 1. Searched CASE WHEN in SELECT
	stmt, err := Parse(`SELECT name, CASE WHEN age < 18 THEN 'minor' WHEN age < 65 THEN 'adult' ELSE 'senior' END AS tier FROM users`)
	if err != nil {
		t.Fatalf("Parse searched CASE failed: %v", err)
	}
	plan, err := Compile(stmt)
	if err != nil {
		t.Fatalf("Compile searched CASE failed: %v", err)
	}
	if plan.Kind != PlanAggregate {
		t.Fatalf("expected PlanAggregate, got %s", plan.Kind)
	}
	exp := plan.FormatExplain()
	for _, want := range []string{`"$switch"`, `"$lt"`, `"minor"`, `"adult"`, `"senior"`, `"tier"`} {
		if !strings.Contains(exp, want) {
			t.Fatalf("expected %s in EXPLAIN:\n%s", want, exp)
		}
	}

	// 2. Simple CASE without ELSE (default null) and $-prefixed string literal
	stmt2, err := Parse(`SELECT CASE status WHEN 'paid' THEN '$ok' WHEN 'pending' THEN 'wait' END AS label FROM orders`)
	if err != nil {
		t.Fatalf("Parse simple CASE failed: %v", err)
	}
	plan2, err := Compile(stmt2)
	if err != nil {
		t.Fatalf("Compile simple CASE failed: %v", err)
	}
	exp2 := plan2.FormatExplain()
	for _, want := range []string{`"$switch"`, `"$eq"`, `"$literal"`, `"$ok"`, `"default": null`} {
		if !strings.Contains(exp2, want) {
			t.Fatalf("expected %s in EXPLAIN:\n%s", want, exp2)
		}
	}

	// 3. Conditional aggregation: SUM(CASE ...) and COUNT(CASE ...)
	stmt3, err := Parse(`SELECT dept, SUM(CASE WHEN status = 'paid' THEN amount ELSE 0 END) AS paid_total, COUNT(CASE WHEN status = 'paid' THEN 1 END) AS paid_cnt FROM orders GROUP BY dept`)
	if err != nil {
		t.Fatalf("Parse conditional agg failed: %v", err)
	}
	plan3, err := Compile(stmt3)
	if err != nil {
		t.Fatalf("Compile conditional agg failed: %v", err)
	}
	exp3 := plan3.FormatExplain()
	for _, want := range []string{`"$group"`, `"$sum"`, `"$switch"`, `"paid_total"`, `"paid_cnt"`} {
		if !strings.Contains(exp3, want) {
			t.Fatalf("expected %s in EXPLAIN:\n%s", want, exp3)
		}
	}

	// 4. CASE wrapping an aggregate function
	stmt4, err := Parse(`SELECT dept, CASE WHEN COUNT(*) >= 2 THEN 'large' ELSE 'small' END AS size FROM users GROUP BY dept`)
	if err != nil {
		t.Fatalf("Parse CASE over aggregate failed: %v", err)
	}
	plan4, err := Compile(stmt4)
	if err != nil {
		t.Fatalf("Compile CASE over aggregate failed: %v", err)
	}
	exp4 := plan4.FormatExplain()
	for _, want := range []string{`"$group"`, `"$switch"`, `"$gte"`, `"large"`, `"small"`} {
		if !strings.Contains(exp4, want) {
			t.Fatalf("expected %s in EXPLAIN:\n%s", want, exp4)
		}
	}
}

func TestCompileStringScalarFunctions(t *testing.T) {
	q := `SELECT
		LOWER(name) AS l,
		UPPER(name) AS u,
		TRIM(name) AS t1,
		LTRIM(name, '_') AS t2,
		RTRIM(name, '_') AS t3,
		LENGTH(name) AS len,
		CONCAT(UPPER(first), ' ', LOWER(last)) AS full,
		SUBSTR(name, 2, 3) AS sub3,
		SUBSTRING(name, 2) AS sub2,
		LEFT(name, 2) AS lf,
		RIGHT(name, 2) AS rt,
		REPLACE(name, 'a', 'b') AS rep,
		SPLIT(tags, ',') AS sp,
		STRPOS(name, 'li') AS pos
	FROM users`
	stmt, err := Parse(q)
	if err != nil {
		t.Fatalf("Parse string funcs failed: %v", err)
	}
	plan, err := Compile(stmt)
	if err != nil {
		t.Fatalf("Compile string funcs failed: %v", err)
	}
	exp := plan.FormatExplain()
	for _, want := range []string{
		`"$toLower"`, `"$toUpper"`, `"$trim"`, `"$ltrim"`, `"$rtrim"`,
		`"$strLenCP"`, `"$concat"`, `"$substrCP"`, `"$replaceAll"`,
		`"$split"`, `"$indexOfCP"`,
	} {
		if !strings.Contains(exp, want) {
			t.Fatalf("expected %s in EXPLAIN:\n%s", want, exp)
		}
	}
}

func TestCompileDateScalarFunctions(t *testing.T) {
	q := `SELECT
		YEAR(ts) AS y,
		MONTH(ts) AS m,
		DAY(ts) AS d,
		DAYOFWEEK(ts) AS dow,
		DAYOFYEAR(ts) AS doy,
		WEEK(ts) AS wk,
		HOUR(ts) AS hh,
		MINUTE(ts) AS mm,
		SECOND(ts) AS ss,
		DATE_FORMAT(ts, '%Y-%m-%d', 'UTC') AS fmt,
		DATE_TRUNC('month', ts) AS tr,
		DATE_ADD(ts, 7, 'day') AS added,
		DATE_SUB(ts, 1, 'hour') AS subbed,
		DATE_DIFF(endTs, ts, 'day') AS diff,
		NOW() AS nowTs,
		TO_DATE(tsStr) AS parsed
	FROM events`
	stmt, err := Parse(q)
	if err != nil {
		t.Fatalf("Parse date funcs failed: %v", err)
	}
	plan, err := Compile(stmt)
	if err != nil {
		t.Fatalf("Compile date funcs failed: %v", err)
	}
	exp := plan.FormatExplain()
	for _, want := range []string{
		`"$year"`, `"$month"`, `"$dayOfMonth"`, `"$dayOfWeek"`, `"$dayOfYear"`,
		`"$week"`, `"$hour"`, `"$minute"`, `"$second"`,
		`"$dateToString"`, `"$dateTrunc"`, `"$dateAdd"`, `"$dateSubtract"`, `"$dateDiff"`,
		`"$$NOW"`, `"$toDate"`,
	} {
		if !strings.Contains(exp, want) {
			t.Fatalf("expected %s in EXPLAIN:\n%s", want, exp)
		}
	}
}

func TestCompileNullMathWhereAndGroupByExpr(t *testing.T) {
	// 1. WHERE mixes index-friendly field filter with $expr scalar predicates.
	stmt, err := Parse(`SELECT COALESCE(nick, name, 'anon') AS display, ROUND(score, 1) AS rscore, ABS(delta) AS adelta FROM users WHERE dept = 'eng' AND LOWER(name) = 'alice' AND YEAR(createdAt) = 2026 ORDER BY display ASC`)
	if err != nil {
		t.Fatalf("Parse mixed WHERE/SELECT failed: %v", err)
	}
	plan, err := Compile(stmt)
	if err != nil {
		t.Fatalf("Compile mixed WHERE/SELECT failed: %v", err)
	}
	exp := plan.FormatExplain()
	for _, want := range []string{`"$ifNull"`, `"$round"`, `"$abs"`, `"dept": "eng"`, `"$expr"`, `"$toLower"`, `"$year"`, `"$addFields"`, `"$sort"`} {
		if !strings.Contains(exp, want) {
			t.Fatalf("expected %s in EXPLAIN:\n%s", want, exp)
		}
	}

	// 2. GROUP BY expression and GROUP BY SELECT alias
	for _, q := range []string{
		`SELECT YEAR(createdAt) AS yr, COUNT(*) AS cnt FROM orders GROUP BY YEAR(createdAt) ORDER BY yr DESC`,
		`SELECT YEAR(createdAt) AS yr, COUNT(*) AS cnt FROM orders GROUP BY yr ORDER BY yr DESC`,
	} {
		s, err := Parse(q)
		if err != nil {
			t.Fatalf("Parse(%q) failed: %v", q, err)
		}
		p, err := Compile(s)
		if err != nil {
			t.Fatalf("Compile(%q) failed: %v", q, err)
		}
		e := p.FormatExplain()
		if !strings.Contains(e, `"$year"`) || !strings.Contains(e, `"$group"`) || !strings.Contains(e, `"$sort"`) {
			t.Fatalf("unexpected GROUP BY expr plan for %q:\n%s", q, e)
		}
	}

	// 3. Error cases
	badQueries := []string{
		`SELECT UNKNOWN_FN(name) FROM users`,
		`SELECT LOWER(name, 'extra') FROM users`,
		`SELECT DATE_TRUNC('decade', ts) FROM events`,
		`SELECT UPPER(name), COUNT(*) FROM users GROUP BY dept`,
	}
	for _, bq := range badQueries {
		s, err := Parse(bq)
		if err != nil {
			continue
		}
		if _, err := Compile(s); err == nil {
			t.Fatalf("expected Compile(%q) to fail, but succeeded", bq)
		}
	}
}

func TestCompileSelectStarAndAliasOrderBy(t *testing.T) {
	// 1. SELECT *, <expr> must emit $addFields (not an empty pipeline) and clear Plan.Columns.
	stmt, err := Parse(`SELECT *, LOWER(name) AS lname FROM users`)
	if err != nil {
		t.Fatalf("Parse(SELECT *, LOWER(name)): %v", err)
	}
	plan, err := Compile(stmt)
	if err != nil {
		t.Fatalf("Compile(SELECT *, LOWER(name)): %v", err)
	}
	exp := plan.FormatExplain()
	if !strings.Contains(exp, `"$addFields"`) || !strings.Contains(exp, `"lname"`) || !strings.Contains(exp, `"$toLower"`) {
		t.Fatalf("expected $addFields with lname in EXPLAIN:\n%s", exp)
	}
	if len(plan.Columns) != 0 {
		t.Fatalf("expected empty Plan.Columns for SELECT *, <expr>, got %v", plan.Columns)
	}

	// 2. ORDER BY expression referencing a SELECT alias must substitute the alias expression,
	// not sort on a non-existent "$l" field.
	stmt2, err := Parse(`SELECT name, LOWER(name) AS l FROM users ORDER BY UPPER(l) DESC`)
	if err != nil {
		t.Fatalf("Parse(ORDER BY UPPER(l)): %v", err)
	}
	plan2, err := Compile(stmt2)
	if err != nil {
		t.Fatalf("Compile(ORDER BY UPPER(l)): %v", err)
	}
	exp2 := plan2.FormatExplain()
	if strings.Contains(exp2, `"$l"`) {
		t.Fatalf("ORDER BY UPPER(l) must not reference non-existent field \"$l\":\n%s", exp2)
	}
	if !strings.Contains(exp2, `"$toUpper"`) || !strings.Contains(exp2, `"$toLower"`) || !strings.Contains(exp2, `"__sort_0"`) {
		t.Fatalf("expected expanded $toUpper($toLower($name)) sort key in EXPLAIN:\n%s", exp2)
	}

	// 3. Bare boolean-valued CASE expression as WHERE/HAVING root must compile via $expr.
	for _, q := range []string{
		`SELECT dept, COUNT(*) AS cnt FROM orders GROUP BY dept HAVING CASE WHEN COUNT(*) > 1 THEN true ELSE false END`,
		`SELECT name FROM users WHERE CASE WHEN age >= 18 THEN true ELSE false END`,
	} {
		s, err := Parse(q)
		if err != nil {
			t.Fatalf("Parse(%q): %v", q, err)
		}
		p, err := Compile(s)
		if err != nil {
			t.Fatalf("Compile(%q): %v", q, err)
		}
		e := p.FormatExplain()
		if !strings.Contains(e, `"$expr"`) || !strings.Contains(e, `"$switch"`) {
			t.Fatalf("expected $expr with $switch for %q:\n%s", q, e)
		}
	}
}

func TestCompileUnnest(t *testing.T) {
	// 1. Comma-separated UNNEST with alias
	stmt, err := Parse(`SELECT o.id, item.sku, item.qty FROM orders o, UNNEST(o.items) AS item WHERE item.qty > 1 ORDER BY item.sku ASC`)
	if err != nil {
		t.Fatalf("Parse comma UNNEST failed: %v", err)
	}
	plan, err := Compile(stmt)
	if err != nil {
		t.Fatalf("Compile comma UNNEST failed: %v", err)
	}
	if plan.Kind != PlanAggregate {
		t.Fatalf("expected PlanAggregate, got %s", plan.Kind)
	}
	exp := plan.FormatExplain()
	for _, want := range []string{
		`"$addFields"`,
		`"item": "$items"`,
		`"$unwind"`,
		`"path": "$item"`,
		`"preserveNullAndEmptyArrays": false`,
		`"item.qty"`,
		`"$gt": 1`,
	} {
		if !strings.Contains(exp, want) {
			t.Fatalf("expected %s in EXPLAIN:\n%s", want, exp)
		}
	}

	// 2. UNNEST without alias matching base field name skips redundant $addFields
	stmtSame, err := Parse(`SELECT id, tags FROM posts, UNNEST(tags)`)
	if err != nil {
		t.Fatalf("Parse UNNEST default alias failed: %v", err)
	}
	planSame, err := Compile(stmtSame)
	if err != nil {
		t.Fatalf("Compile UNNEST default alias failed: %v", err)
	}
	expSame := planSame.FormatExplain()
	if strings.Contains(expSame, `"$addFields"`) || !strings.Contains(expSame, `"path": "$tags"`) {
		t.Fatalf("expected direct $unwind on $tags without $addFields:\n%s", expSame)
	}

	// 3. LEFT JOIN UNNEST ... ON true sets preserveNullAndEmptyArrays: true
	stmtLeft, err := Parse(`SELECT o.id, tag FROM orders o LEFT JOIN UNNEST(o.tags) AS tag ON true`)
	if err != nil {
		t.Fatalf("Parse LEFT JOIN UNNEST failed: %v", err)
	}
	planLeft, err := Compile(stmtLeft)
	if err != nil {
		t.Fatalf("Compile LEFT JOIN UNNEST failed: %v", err)
	}
	if !strings.Contains(planLeft.FormatExplain(), `"preserveNullAndEmptyArrays": true`) {
		t.Fatalf("expected preserveNullAndEmptyArrays: true:\n%s", planLeft.FormatExplain())
	}

	// 4. CROSS JOIN UNNEST with WITH ORDINALITY AS t(tag, pos) (1-based, null-safe)
	stmtOrd, err := Parse(`SELECT o.id, t.tag, t.pos FROM orders o CROSS JOIN UNNEST(o.tags) WITH ORDINALITY AS t(tag, pos)`)
	if err != nil {
		t.Fatalf("Parse WITH ORDINALITY failed: %v", err)
	}
	planOrd, err := Compile(stmtOrd)
	if err != nil {
		t.Fatalf("Compile WITH ORDINALITY failed: %v", err)
	}
	expOrd := planOrd.FormatExplain()
	for _, want := range []string{
		`"includeArrayIndex": "pos"`,
		`"$ifNull"`,
		`"$add"`,
		`"tag": 1`,
		`"pos": 1`,
	} {
		if !strings.Contains(expOrd, want) {
			t.Fatalf("expected %s in WITH ORDINALITY EXPLAIN:\n%s", want, expOrd)
		}
	}

	// 5. WITH OFFSET AS idx (0-based, no +1 $addFields)
	stmtOff, err := Parse(`SELECT o.id, tag, idx FROM orders o LEFT JOIN UNNEST(o.tags) AS tag WITH OFFSET AS idx`)
	if err != nil {
		t.Fatalf("Parse WITH OFFSET failed: %v", err)
	}
	planOff, err := Compile(stmtOff)
	if err != nil {
		t.Fatalf("Compile WITH OFFSET failed: %v", err)
	}
	expOff := planOff.FormatExplain()
	if !strings.Contains(expOff, `"includeArrayIndex": "idx"`) || strings.Contains(expOff, `"$add"`) {
		t.Fatalf("expected 0-based includeArrayIndex without $add:\n%s", expOff)
	}

	// 6. UNNEST(SPLIT(...)) expression
	stmtSplit, err := Parse(`SELECT name, part FROM users, UNNEST(SPLIT(csv, ',')) AS part`)
	if err != nil {
		t.Fatalf("Parse UNNEST(SPLIT) failed: %v", err)
	}
	planSplit, err := Compile(stmtSplit)
	if err != nil {
		t.Fatalf("Compile UNNEST(SPLIT) failed: %v", err)
	}
	expSplit := planSplit.FormatExplain()
	if !strings.Contains(expSplit, `"$split"`) || !strings.Contains(expSplit, `"path": "$part"`) {
		t.Fatalf("expected $split + $unwind on $part:\n%s", expSplit)
	}

	// 7. Chained UNNEST + JOIN + GROUP BY + CASE WHEN
	stmtChain, err := Parse(`SELECT u.name, tag, COUNT(*) AS cnt, SUM(CASE WHEN item.qty >= 2 THEN item.qty ELSE 0 END) AS bulk_qty
		FROM orders o
		INNER JOIN users u ON o.userId = u._id
		CROSS JOIN UNNEST(o.items) AS item
		CROSS JOIN UNNEST(item.tags) AS tag
		GROUP BY u.name, tag`)
	if err != nil {
		t.Fatalf("Parse chained UNNEST + JOIN failed: %v", err)
	}
	planChain, err := Compile(stmtChain)
	if err != nil {
		t.Fatalf("Compile chained UNNEST + JOIN failed: %v", err)
	}
	expChain := planChain.FormatExplain()
	for _, want := range []string{`"$lookup"`, `"path": "$item"`, `"path": "$tag"`, `"$group"`, `"$switch"`} {
		if !strings.Contains(expChain, want) {
			t.Fatalf("expected %s in chained EXPLAIN:\n%s", want, expChain)
		}
	}

	// 8. Error cases
	for _, bad := range []string{
		`SELECT * FROM orders o LEFT JOIN UNNEST(o.tags) AS tag ON tag = 'a'`,
		`SELECT * FROM users, UNNEST(SPLIT(csv, ','))`,
		`SELECT * FROM users CROSS JOIN orders`,
	} {
		s, err := Parse(bad)
		if err == nil {
			_, err = Compile(s)
		}
		if err == nil {
			t.Fatalf("expected error for invalid UNNEST SQL %q", bad)
		}
	}
}

func TestCompileUpsert(t *testing.T) {
	// 1. Single-row ON CONFLICT (_id) DO NOTHING
	stmt, err := ParseStmt(`EXPLAIN INSERT INTO users (_id, name, role) VALUES (1, 'Alice', 'member') ON CONFLICT (_id) DO NOTHING`)
	if err != nil {
		t.Fatalf("ParseStmt DO NOTHING failed: %v", err)
	}
	plan, err := CompileStmt(stmt)
	if err != nil {
		t.Fatalf("CompileStmt DO NOTHING failed: %v", err)
	}
	if plan.Kind != PlanUpsert || len(plan.UpsertOps) != 1 {
		t.Fatalf("unexpected DO NOTHING plan: %#v", plan)
	}
	exp := plan.FormatExplain()
	for _, want := range []string{
		`db.users.updateOne(`,
		`{"_id":1}`,
		`"$setOnInsert":{"_id":1,"name":"Alice","role":"member"}`,
		`{"upsert":true}`,
	} {
		if !strings.Contains(exp, want) {
			t.Fatalf("expected %s in DO NOTHING explain:\n%s", want, exp)
		}
	}

	// 2. Shorthand ON CONFLICT DO NOTHING defaults target to _id
	stmtShort, err := ParseStmt(`INSERT INTO users (_id, name) VALUES (1, 'Alice') ON CONFLICT DO NOTHING`)
	if err != nil {
		t.Fatalf("ParseStmt shorthand DO NOTHING failed: %v", err)
	}
	planShort, err := CompileStmt(stmtShort)
	if err != nil {
		t.Fatalf("CompileStmt shorthand DO NOTHING failed: %v", err)
	}
	if !strings.Contains(planShort.FormatExplain(), `{"_id":1}`) {
		t.Fatalf("expected default _id conflict filter:\n%s", planShort.FormatExplain())
	}

	// 3. Single-row DO UPDATE SET with EXCLUDED.<col>, $inc, and $setOnInsert (classic operators)
	stmtUpd, err := ParseStmt(`INSERT INTO users (_id, name, role, visits) VALUES (1, 'Alice', 'member', 1) ON CONFLICT (_id) DO UPDATE SET name = EXCLUDED.name, visits = visits + EXCLUDED.visits`)
	if err != nil {
		t.Fatalf("ParseStmt DO UPDATE failed: %v", err)
	}
	planUpd, err := CompileStmt(stmtUpd)
	if err != nil {
		t.Fatalf("CompileStmt DO UPDATE failed: %v", err)
	}
	expUpd := planUpd.FormatExplain()
	for _, want := range []string{
		`db.users.updateOne({"_id":1}`,
		`"$set":{"name":"Alice"}`,
		`"$inc":{"visits":1}`,
		`"$setOnInsert":{"role":"member"}`,
		`{"upsert":true}`,
	} {
		if !strings.Contains(expUpd, want) {
			t.Fatalf("expected %s in DO UPDATE explain:\n%s", want, expUpd)
		}
	}

	// 4. Exact two-phase insert-or-update for ON CONFLICT (_id) DO UPDATE when VALUES differs from SET:
	//    avoids misclassifying existing _id-only documents via $objectToArray size heuristic.
	stmtPipe, err := ParseStmt(`INSERT INTO counters (_id, hits, role) VALUES ('home', 10, 'member') ON CONFLICT (_id) DO UPDATE SET hits = hits + 1, role = 'admin', status = 'updated'`)
	if err != nil {
		t.Fatalf("ParseStmt _id conflict upsert failed: %v", err)
	}
	planPipe, err := CompileStmt(stmtPipe)
	if err != nil {
		t.Fatalf("CompileStmt _id conflict upsert failed: %v", err)
	}
	if len(planPipe.UpsertOps) != 1 || len(planPipe.UpsertOps[0].InsertDoc) != 3 {
		t.Fatalf("expected InsertDoc for _id conflict upsert, got %#v", planPipe.UpsertOps)
	}
	expPipe := planPipe.FormatExplain()
	if strings.Contains(expPipe, "$objectToArray") {
		t.Fatalf("_id conflict upsert must not rely on fragile $objectToArray heuristic:\n%s", expPipe)
	}
	for _, want := range []string{`db.counters.updateOne({"_id":"home"}`, `[{"$set":`, `"admin"`, `"updated"`, `"$add"`, `db.counters.insertOne({"_id":"home","hits":10,"role":"member"})`} {
		if !strings.Contains(expPipe, want) {
			t.Fatalf("expected %s in _id conflict upsert explain:\n%s", want, expPipe)
		}
	}

	// 4b. Non-_id conflict target still uses exact single-op pipeline checking $_id missing.
	stmtNonIDPipe, err := ParseStmt(`INSERT INTO counters (slug, hits, role) VALUES ('home', 10, 'member') ON CONFLICT (slug) DO UPDATE SET hits = hits + 1, role = 'admin', status = 'updated'`)
	if err != nil {
		t.Fatalf("ParseStmt non-_id pipeline upsert failed: %v", err)
	}
	planNonIDPipe, err := CompileStmt(stmtNonIDPipe)
	if err != nil {
		t.Fatalf("CompileStmt non-_id pipeline upsert failed: %v", err)
	}
	if len(planNonIDPipe.UpsertOps) != 1 || len(planNonIDPipe.UpsertOps[0].InsertDoc) != 0 {
		t.Fatalf("expected single-op pipeline for non-_id conflict target, got %#v", planNonIDPipe.UpsertOps)
	}
	expNonID := planNonIDPipe.FormatExplain()
	for _, want := range []string{`[{"$set":`, `"$type":"$_id"`, `"missing"`, `"member"`, `"admin"`, `"$$REMOVE"`, `"updated"`, `10`, `"$add"`} {
		if !strings.Contains(expNonID, want) {
			t.Fatalf("expected %s in non-_id pipeline upsert explain:\n%s", want, expNonID)
		}
	}

	// 5. Multi-row batch UPSERT compiles to bulkWrite with composite conflict key
	stmtBatch, err := ParseStmt(`INSERT INTO memberships (tenantId, email, role) VALUES ('t1', 'a@x.io', 'admin'), ('t1', 'b@x.io', 'user') ON CONFLICT (tenantId, email) DO UPDATE SET role = EXCLUDED.role`)
	if err != nil {
		t.Fatalf("ParseStmt batch upsert failed: %v", err)
	}
	planBatch, err := CompileStmt(stmtBatch)
	if err != nil {
		t.Fatalf("CompileStmt batch upsert failed: %v", err)
	}
	if planBatch.Kind != PlanUpsert || len(planBatch.UpsertOps) != 2 {
		t.Fatalf("expected 2 upsert ops, got %#v", planBatch)
	}
	expBatch := planBatch.FormatExplain()
	for _, want := range []string{
		`db.memberships.bulkWrite([`,
		`"tenantId":"t1","email":"a@x.io"`,
		`"tenantId":"t1","email":"b@x.io"`,
		`"role":"admin"`,
		`"role":"user"`,
	} {
		if !strings.Contains(expBatch, want) {
			t.Fatalf("expected %s in batch upsert explain:\n%s", want, expBatch)
		}
	}

	// 6. Error cases (including NULL conflict target and immutable _id in DO UPDATE SET)
	for _, bad := range []string{
		`INSERT INTO users (name) VALUES ('Alice') ON CONFLICT DO NOTHING`,
		`INSERT INTO users (name) VALUES ('Alice') ON CONFLICT (email) DO NOTHING`,
		`INSERT INTO users (_id, email) VALUES (2, NULL) ON CONFLICT (email) DO NOTHING`,
		`INSERT INTO users (_id, name) VALUES (1, 'Alice') ON CONFLICT (_id) DO UPDATE SET _id = 2`,
		`INSERT INTO users (_id, name) VALUES (1, 'Alice') ON CONFLICT (_id, _id) DO NOTHING`,
		`INSERT INTO users (_id, name) VALUES (1, 'Alice') ON CONFLICT (_id) DO UPDATE SET name = EXCLUDED.missing`,
		`INSERT INTO users (_id, name) VALUES (1, 'Alice') ON CONFLICT (_id) DO UPDATE SET name = 'a', name = 'b'`,
		`INSERT INTO users (_id, name) VALUES (1, 'Alice') ON CONFLICT (_id) DO UPDATE SET visits = other + 1`,
	} {
		s, err := ParseStmt(bad)
		if err == nil {
			_, err = CompileStmt(s)
		}
		if err == nil {
			t.Fatalf("expected error for invalid UPSERT SQL %q", bad)
		}
	}
}

func TestCompileCTEAndSubqueries(t *testing.T) {
	// 1. IsSQLQuery recognizes WITH ... AS (...) and EXPLAIN WITH ..., while ignoring JS `with (obj) {}`
	for _, q := range []string{
		`WITH cte AS (SELECT * FROM users) SELECT * FROM cte`,
		`EXPLAIN WITH a AS (SELECT _id FROM users) SELECT * FROM a`,
	} {
		if !IsSQLQuery(q) {
			t.Fatalf("expected IsSQLQuery(%q) == true", q)
		}
	}
	if IsSQLQuery(`with (obj) { x = 1; }`) {
		t.Fatal("expected JS with (obj) statement to return IsSQLQuery == false")
	}

	// 2. Chained CTEs in FROM
	stmt, err := Parse(`
		WITH paid AS (SELECT userId, amount FROM orders WHERE status = 'paid'),
		     totals AS (SELECT userId, SUM(amount) AS total FROM paid GROUP BY userId)
		SELECT userId, total FROM totals WHERE total >= 100 ORDER BY total DESC
	`)
	if err != nil {
		t.Fatalf("Parse chained CTE failed: %v", err)
	}
	plan, err := Compile(stmt)
	if err != nil {
		t.Fatalf("Compile chained CTE failed: %v", err)
	}
	if plan.Kind != PlanAggregate || plan.Collection != "orders" {
		t.Fatalf("expected PlanAggregate on orders, got %s on %s", plan.Kind, plan.Collection)
	}
	exp := plan.FormatExplain()
	for _, want := range []string{`db.orders.aggregate([`, `"status": "paid"`, `"$group"`, `"$gte": 100`, `"total": -1`} {
		if !strings.Contains(exp, want) {
			t.Fatalf("expected %s in chained CTE explain:\n%s", want, exp)
		}
	}

	// 3. CTE in JOIN compiles to pipeline $lookup + $unwind
	stmtJoinCTE, err := Parse(`
		WITH dept_avg AS (SELECT dept, AVG(salary) AS avg_sal FROM employees GROUP BY dept)
		SELECT e.name, d.avg_sal
		FROM employees e
		LEFT JOIN dept_avg d ON e.dept = d.dept
	`)
	if err != nil {
		t.Fatalf("Parse JOIN CTE failed: %v", err)
	}
	planJoinCTE, err := Compile(stmtJoinCTE)
	if err != nil {
		t.Fatalf("Compile JOIN CTE failed: %v", err)
	}
	expJoinCTE := planJoinCTE.FormatExplain()
	for _, want := range []string{`"$lookup"`, `"from": "employees"`, `"let"`, `"pipeline"`, `"$group"`, `"preserveNullAndEmptyArrays": true`} {
		if !strings.Contains(expJoinCTE, want) {
			t.Fatalf("expected %s in JOIN CTE explain:\n%s", want, expJoinCTE)
		}
	}

	// 4. Derived table in FROM and JOIN
	stmtDerived, err := Parse(`
		SELECT sub.dept, sub.cnt
		FROM (SELECT dept, COUNT(*) AS cnt FROM employees GROUP BY dept) AS sub
		WHERE sub.cnt > 1
	`)
	if err != nil {
		t.Fatalf("Parse FROM derived table failed: %v", err)
	}
	planDerived, err := Compile(stmtDerived)
	if err != nil {
		t.Fatalf("Compile FROM derived table failed: %v", err)
	}
	if planDerived.Collection != "employees" || !strings.Contains(planDerived.FormatExplain(), `"$gt": 1`) {
		t.Fatalf("unexpected FROM derived table plan:\n%s", planDerived.FormatExplain())
	}

	// 5. WHERE IN (SELECT ...) and NOT IN (SELECT ...) with SELECT * unsetting temp fields,
	//    and verifying MongoDB-valid lowercase-prefixed $lookup let variable names.
	stmtIn, err := Parse(`
		SELECT * FROM users
		WHERE _id IN (SELECT userId FROM orders WHERE status = 'paid')
		  AND _id NOT IN (SELECT userId FROM banned)
	`)
	if err != nil {
		t.Fatalf("Parse IN/NOT IN subquery failed: %v", err)
	}
	planIn, err := Compile(stmtIn)
	if err != nil {
		t.Fatalf("Compile IN/NOT IN subquery failed: %v", err)
	}
	expIn := planIn.FormatExplain()
	for _, want := range []string{`"$lookup"`, `"from": "orders"`, `"from": "banned"`, `"mgIn0"`, `"mgIn1"`, `"__sub_0.0"`, `"$exists": true`, `"$size": "$__sub_1"`, `"$unset"`} {
		if !strings.Contains(expIn, want) {
			t.Fatalf("expected %s in IN/NOT IN subquery explain:\n%s", want, expIn)
		}
	}
	if strings.Contains(expIn, `"__in_`) || strings.Contains(expIn, `"__join_`) {
		t.Fatalf("$lookup let variable names must start with a lowercase letter:\n%s", expIn)
	}

	// 6. Ungrouped aggregate inside CTE/derived table wraps with $facet + $replaceWith to preserve empty-input row
	stmtEmptyAgg, err := Parse(`WITH c AS (SELECT COUNT(*) AS cnt FROM orders WHERE _id = 999) SELECT * FROM c`)
	if err != nil {
		t.Fatalf("Parse empty-agg CTE failed: %v", err)
	}
	planEmptyAgg, err := Compile(stmtEmptyAgg)
	if err != nil {
		t.Fatalf("Compile empty-agg CTE failed: %v", err)
	}
	expEmptyAgg := planEmptyAgg.FormatExplain()
	for _, want := range []string{`"$facet"`, `"$replaceWith"`, `"$arrayElemAt"`, `"cnt": 0`} {
		if !strings.Contains(expEmptyAgg, want) {
			t.Fatalf("expected %s in empty-agg CTE explain:\n%s", want, expEmptyAgg)
		}
	}

	// 7. Error cases (including forward/self-referencing CTEs, correlated subqueries, and UPDATE/DELETE IN subqueries)
	for _, bad := range []string{
		`WITH RECURSIVE r AS (SELECT * FROM t) SELECT * FROM r`,
		`WITH a AS (SELECT * FROM t), a AS (SELECT * FROM t) SELECT * FROM a`,
		`WITH a AS (SELECT * FROM b), b AS (SELECT * FROM t) SELECT * FROM a`,
		`WITH x AS (SELECT * FROM x) SELECT * FROM x`,
		`SELECT * FROM t1 WHERE _id IN (SELECT v FROM t2 WHERE t2._id = t1._id)`,
		`SELECT * FROM users u JOIN (SELECT userId FROM orders) ON u._id = userId`,
		`SELECT name FROM users WHERE _id IN (SELECT userId, status FROM orders)`,
		`SELECT name FROM users WHERE _id IN (SELECT * FROM orders)`,
		`DELETE FROM users WHERE _id IN (SELECT userId FROM banned)`,
	} {
		s, err := ParseStmt(bad)
		if err == nil {
			_, err = CompileStmt(s)
		}
		if err == nil {
			t.Fatalf("expected error for invalid CTE/subquery SQL %q", bad)
		}
	}
}

func TestCompileWherePredicatePushdown(t *testing.T) {
	stageKey := func(stage bson.D) string {
		if len(stage) == 0 {
			return ""
		}
		return stage[0].Key
	}

	// 1. INNER JOIN with base-only WHERE pushes $match before $lookup and omits post-join $match.
	t.Run("inner_join_base_only", func(t *testing.T) {
		stmt, err := Parse(`SELECT u.name, o.amount FROM users u INNER JOIN orders o ON u._id = o.userId WHERE u.status = 'active' AND u.age >= 21`)
		if err != nil {
			t.Fatalf("Parse: %v", err)
		}
		plan, err := Compile(stmt)
		if err != nil {
			t.Fatalf("Compile: %v", err)
		}
		if len(plan.Pipeline) < 3 || stageKey(plan.Pipeline[0]) != "$match" || stageKey(plan.Pipeline[1]) != "$lookup" {
			t.Fatalf("expected leading $match before $lookup, got:\n%s", plan.FormatExplain())
		}
		exp := plan.FormatExplain()
		if strings.Count(exp, `"$match"`) != 1 {
			t.Fatalf("expected single pushed $match stage, got:\n%s", exp)
		}
		if !strings.Contains(exp, `"status": "active"`) || !strings.Contains(exp, `"$gte": 21`) {
			t.Fatalf("expected pushed base predicates in EXPLAIN:\n%s", exp)
		}
	})

	// 2. LEFT JOIN with mixed base + joined predicates splits top-level AND conjuncts.
	t.Run("left_join_mixed_and", func(t *testing.T) {
		stmt, err := Parse(`SELECT u.name, o.amount FROM users u LEFT JOIN orders o ON u._id = o.userId WHERE u.status = 'active' AND o.amount > 100`)
		if err != nil {
			t.Fatalf("Parse: %v", err)
		}
		plan, err := Compile(stmt)
		if err != nil {
			t.Fatalf("Compile: %v", err)
		}
		exp := plan.FormatExplain()
		idxStatus := strings.Index(exp, `"status": "active"`)
		idxLookup := strings.Index(exp, `"$lookup"`)
		idxUnwind := strings.Index(exp, `"$unwind"`)
		idxAmount := strings.Index(exp, `"o.amount"`)
		if !(idxStatus >= 0 && idxStatus < idxLookup && idxLookup < idxUnwind && idxUnwind < idxAmount) {
			t.Fatalf("expected status match before $lookup and o.amount match after $unwind:\n%s", exp)
		}
	})

	// 3. LEFT JOIN anti-join (IS NULL on joined field or bare join alias) stays after $unwind.
	t.Run("left_join_anti_join", func(t *testing.T) {
		for _, q := range []string{
			`SELECT u.name FROM users u LEFT JOIN orders o ON u._id = o.userId WHERE u.status = 'active' AND o._id IS NULL`,
			`SELECT u.name FROM users u LEFT JOIN orders o ON u._id = o.userId WHERE u.status = 'active' AND o IS NULL`,
		} {
			stmt, err := Parse(q)
			if err != nil {
				t.Fatalf("Parse(%q): %v", q, err)
			}
			plan, err := Compile(stmt)
			if err != nil {
				t.Fatalf("Compile(%q): %v", q, err)
			}
			exp := plan.FormatExplain()
			if stageKey(plan.Pipeline[0]) != "$match" || strings.Count(exp, `"$match"`) != 2 {
				t.Fatalf("expected 1 pushed $match + 1 post-join $match for %q:\n%s", q, exp)
			}
			if strings.Index(exp, `"status": "active"`) > strings.Index(exp, `"$lookup"`) {
				t.Fatalf("expected u.status pushed before $lookup for %q:\n%s", q, exp)
			}
		}
	})

	// 4. Cross-table OR must NOT be pushed down; base-only OR inside AND IS pushed down.
	t.Run("or_semantics", func(t *testing.T) {
		stmtNoPush, err := Parse(`SELECT u.name, o.amount FROM users u LEFT JOIN orders o ON u._id = o.userId WHERE u.status = 'active' OR o.amount > 100`)
		if err != nil {
			t.Fatalf("Parse cross-table OR: %v", err)
		}
		planNoPush, err := Compile(stmtNoPush)
		if err != nil {
			t.Fatalf("Compile cross-table OR: %v", err)
		}
		if stageKey(planNoPush.Pipeline[0]) != "$lookup" {
			t.Fatalf("cross-table OR must not push $match before $lookup:\n%s", planNoPush.FormatExplain())
		}

		stmtPushOr, err := Parse(`SELECT u.name, o.amount FROM users u LEFT JOIN orders o ON u._id = o.userId WHERE (u.role = 'admin' OR u.age >= 30) AND o.amount > 100`)
		if err != nil {
			t.Fatalf("Parse base-only OR: %v", err)
		}
		planPushOr, err := Compile(stmtPushOr)
		if err != nil {
			t.Fatalf("Compile base-only OR: %v", err)
		}
		exp := planPushOr.FormatExplain()
		if stageKey(planPushOr.Pipeline[0]) != "$match" || strings.Index(exp, `"$or"`) > strings.Index(exp, `"$lookup"`) {
			t.Fatalf("expected base-only OR pushed before $lookup:\n%s", exp)
		}
		if strings.Index(exp, `"o.amount"`) < strings.Index(exp, `"$unwind"`) {
			t.Fatalf("expected o.amount to stay after $unwind:\n%s", exp)
		}
	})

	// 5. UNNEST: base fields push before $addFields/$unwind; unwound alias, default-name field, and ordinality stay after.
	t.Run("unnest_pushdown_safety", func(t *testing.T) {
		stmt1, err := Parse(`SELECT o.id, item.sku FROM orders o, UNNEST(o.items) AS item WHERE o.status = 'paid' AND item.qty > 1`)
		if err != nil {
			t.Fatalf("Parse UNNEST: %v", err)
		}
		plan1, err := Compile(stmt1)
		if err != nil {
			t.Fatalf("Compile UNNEST: %v", err)
		}
		exp1 := plan1.FormatExplain()
		if stageKey(plan1.Pipeline[0]) != "$match" || strings.Index(exp1, `"status": "paid"`) > strings.Index(exp1, `"$unwind"`) {
			t.Fatalf("expected o.status pushed before $unwind:\n%s", exp1)
		}
		if strings.Index(exp1, `"item.qty"`) < strings.Index(exp1, `"$unwind"`) {
			t.Fatalf("expected item.qty to stay after $unwind:\n%s", exp1)
		}

		// Default alias UNNEST(tags): `tags` is overwritten by $unwind, so `tags = 'go'` must NOT be pushed!
		stmt2, err := Parse(`SELECT id, tags FROM posts, UNNEST(tags) WHERE published = true AND tags = 'go'`)
		if err != nil {
			t.Fatalf("Parse default UNNEST: %v", err)
		}
		plan2, err := Compile(stmt2)
		if err != nil {
			t.Fatalf("Compile default UNNEST: %v", err)
		}
		exp2 := plan2.FormatExplain()
		idxPub := strings.Index(exp2, `"published": true`)
		idxUnw := strings.Index(exp2, `"$unwind"`)
		idxTags := strings.Index(exp2, `"tags": "go"`)
		if !(idxPub >= 0 && idxPub < idxUnw && idxUnw < idxTags) {
			t.Fatalf("expected published before $unwind and tags='go' after $unwind:\n%s", exp2)
		}

		// WITH ORDINALITY AS t(tag, pos): neither t.tag nor pos may be pushed.
		stmt3, err := Parse(`SELECT o.id, t.tag, t.pos FROM orders o CROSS JOIN UNNEST(o.tags) WITH ORDINALITY AS t(tag, pos) WHERE o.status = 'paid' AND t.tag = 'vip' AND pos = 1`)
		if err != nil {
			t.Fatalf("Parse ordinality UNNEST: %v", err)
		}
		plan3, err := Compile(stmt3)
		if err != nil {
			t.Fatalf("Compile ordinality UNNEST: %v", err)
		}
		exp3 := plan3.FormatExplain()
		idxSt := strings.Index(exp3, `"status": "paid"`)
		idxU3 := strings.Index(exp3, `"$unwind"`)
		idxTag := strings.Index(exp3, `"tag": "vip"`)
		idxPos := strings.Index(exp3, `"pos": 1`)
		if !(idxSt >= 0 && idxSt < idxU3 && idxU3 < idxTag && idxU3 < idxPos) {
			t.Fatalf("expected only o.status before $unwind for WITH ORDINALITY:\n%s", exp3)
		}
	})

	// 6. WHERE ... IN (SELECT ...): base predicates push before the hoisted $lookup.
	t.Run("where_in_subquery_pushdown", func(t *testing.T) {
		stmt, err := Parse(`SELECT name FROM users WHERE status = 'active' AND _id IN (SELECT userId FROM orders WHERE paid = true)`)
		if err != nil {
			t.Fatalf("Parse IN subquery: %v", err)
		}
		plan, err := Compile(stmt)
		if err != nil {
			t.Fatalf("Compile IN subquery: %v", err)
		}
		exp := plan.FormatExplain()
		if stageKey(plan.Pipeline[0]) != "$match" || strings.Index(exp, `"status": "active"`) > strings.Index(exp, `"$lookup"`) {
			t.Fatalf("expected status='active' pushed before IN-subquery $lookup:\n%s", exp)
		}
		if strings.Index(exp, `"__sub_0.0"`) < strings.Index(exp, `"$lookup"`) {
			t.Fatalf("expected subquery match after $lookup:\n%s", exp)
		}
	})

	// 7. Self-join and computed/CASE predicates.
	t.Run("self_join_and_computed_predicates", func(t *testing.T) {
		stmt, err := Parse(`SELECT e.name, m.name AS mgr FROM employees e JOIN employees m ON e.managerId = m._id WHERE LOWER(e.dept) = 'eng' AND m.role = 'vp' AND CASE WHEN e.vip = true THEN m.bonus ELSE 0 END > 10`)
		if err != nil {
			t.Fatalf("Parse self-join: %v", err)
		}
		plan, err := Compile(stmt)
		if err != nil {
			t.Fatalf("Compile self-join: %v", err)
		}
		exp := plan.FormatExplain()
		idxLower := strings.Index(exp, `"$toLower"`)
		idxLookup := strings.Index(exp, `"$lookup"`)
		idxMgrRole := strings.Index(exp, `"m.role"`)
		idxSwitch := strings.Index(exp, `"$switch"`)
		if !(idxLower >= 0 && idxLower < idxLookup && idxLookup < idxMgrRole && idxLookup < idxSwitch) {
			t.Fatalf("expected LOWER(e.dept) pushed before $lookup and m.role/CASE after $lookup:\n%s", exp)
		}
	})

	// 8. CTE in FROM + JOIN: base predicate pushes after CTE pipeline and before $lookup.
	t.Run("cte_from_with_join_pushdown", func(t *testing.T) {
		stmt, err := Parse(`
			WITH active_u AS (SELECT _id, name, dept FROM users WHERE active = true)
			SELECT a.name, o.amount
			FROM active_u a
			LEFT JOIN orders o ON a._id = o.userId
			WHERE a.dept = 'eng' AND o.amount > 50
		`)
		if err != nil {
			t.Fatalf("Parse CTE+JOIN: %v", err)
		}
		plan, err := Compile(stmt)
		if err != nil {
			t.Fatalf("Compile CTE+JOIN: %v", err)
		}
		exp := plan.FormatExplain()
		idxDept := strings.Index(exp, `"dept": "eng"`)
		idxLookup := strings.Index(exp, `"$lookup"`)
		idxAmt := strings.Index(exp, `"o.amount"`)
		if !(idxDept >= 0 && idxDept < idxLookup && idxLookup < idxAmt) {
			t.Fatalf("expected a.dept pushed before $lookup and o.amount after $lookup:\n%s", exp)
		}
	})
}

func TestUnifiedScannerSplitStatements(t *testing.T) {
	// Escaped single quotes (''), block comments, line comments, and unbalanced parens.
	src := `
		-- header; comment
		SELECT 'it''s; fine' AS txt /* block ; comment */ FROM t1;
		SELECT a FROM t2 WHERE x IN (1, 2);
		-- trailing comment;
	`
	stmts := SplitStatements(src)
	if len(stmts) != 2 {
		t.Fatalf("expected 2 statements, got %d: %#v", len(stmts), stmts)
	}
	if !strings.Contains(stmts[0], "it''s; fine") || !strings.Contains(stmts[1], "FROM t2") {
		t.Fatalf("unexpected split statements: %#v", stmts)
	}

	// Extra closing paren must not swallow subsequent semicolons.
	unbal := SplitStatements(`SELECT 1); SELECT 2;`)
	if len(unbal) != 2 {
		t.Fatalf("expected 2 statements despite stray ')', got %#v", unbal)
	}
}

func TestCompileEmptyAggregateExpressionsAndSubqueries(t *testing.T) {
	// 1. Compound expressions in EmptyAggregateRow and HAVING on empty collections.
	stmt, err := ParseStmt(`SELECT COUNT(*) AS c, COUNT(*) + 1 AS c1, COALESCE(SUM(x), 0) AS s0, SUM(x) + 10 AS s_null, CASE WHEN COUNT(*) = 0 THEN 'empty' ELSE 'has_rows' END AS lbl FROM empty_coll`)
	if err != nil {
		t.Fatalf("ParseStmt compound empty agg: %v", err)
	}
	plan, err := CompileStmt(stmt)
	if err != nil {
		t.Fatalf("CompileStmt compound empty agg: %v", err)
	}
	if len(plan.EmptyAggregateRow) != 5 {
		t.Fatalf("expected 5 columns in EmptyAggregateRow, got %#v", plan.EmptyAggregateRow)
	}
	wantRow := []struct {
		key string
		val any
	}{
		{"c", int32(0)},
		{"c1", int64(1)},
		{"s0", int64(0)},
		{"s_null", nil},
		{"lbl", "empty"},
	}
	for i, w := range wantRow {
		if plan.EmptyAggregateRow[i].Key != w.key || plan.EmptyAggregateRow[i].Value != w.val {
			t.Fatalf("EmptyAggregateRow[%d] = (%q, %#v), want (%q, %#v)",
				i, plan.EmptyAggregateRow[i].Key, plan.EmptyAggregateRow[i].Value, w.key, w.val)
		}
	}

	// HAVING with compound empty aggregate expressions.
	havStmt, err := ParseStmt(`SELECT COUNT(*) + 1 AS c1 FROM empty_coll HAVING COALESCE(SUM(x), 0) = 0 AND COUNT(*) + 1 = 1`)
	if err != nil {
		t.Fatalf("ParseStmt compound empty HAVING: %v", err)
	}
	havPlan, err := CompileStmt(havStmt)
	if err != nil {
		t.Fatalf("CompileStmt compound empty HAVING: %v", err)
	}
	if len(havPlan.EmptyAggregateRow) != 1 || havPlan.EmptyAggregateRow[0].Value != int64(1) {
		t.Fatalf("expected synthesized row c1=1, got %#v", havPlan.EmptyAggregateRow)
	}

	// 2. Subquery inside CASE WHEN in WHERE (containsSubquery + hoistWhereSubqueries + compileAggExprWith).
	caseSubStmt, err := ParseStmt(`SELECT name FROM users WHERE CASE WHEN _id IN (SELECT userId FROM vip) THEN true ELSE false END`)
	if err != nil {
		t.Fatalf("ParseStmt CASE IN subquery: %v", err)
	}
	caseSubPlan, err := CompileStmt(caseSubStmt)
	if err != nil {
		t.Fatalf("CompileStmt CASE IN subquery: %v", err)
	}
	if caseSubPlan.Kind != PlanAggregate {
		t.Fatalf("expected PlanAggregate for CASE IN subquery, got %s", caseSubPlan.Kind)
	}
	caseSubExp := caseSubPlan.FormatExplain()
	for _, want := range []string{`"$lookup"`, `"from": "vip"`, `"$switch"`, `"$size"`, `"$__sub_0"`} {
		if !strings.Contains(caseSubExp, want) {
			t.Fatalf("expected %s in CASE IN subquery explain:\n%s", want, caseSubExp)
		}
	}

	// 3. INSERT VALUES parsed with parseValueExpr() supports constant arithmetic expressions.
	insArith, err := ParseStmt(`INSERT INTO items (name, qty, score) VALUES ('a', 10 + 5, 3 * 4 - 2)`)
	if err != nil {
		t.Fatalf("ParseStmt INSERT arithmetic VALUES: %v", err)
	}
	insPlan, err := CompileStmt(insArith)
	if err != nil {
		t.Fatalf("CompileStmt INSERT arithmetic VALUES: %v", err)
	}
	if len(insPlan.Documents) != 1 || insPlan.Documents[0][1].Value != int64(15) || insPlan.Documents[0][2].Value != int64(10) {
		t.Fatalf("unexpected INSERT arithmetic VALUES doc: %#v", insPlan.Documents)
	}

	// Non-constant expression in INSERT VALUES parses cleanly and fails at compile time.
	insNonConst, err := ParseStmt(`INSERT INTO items (name, qty) VALUES ('a', x + 1)`)
	if err != nil {
		t.Fatalf("expected non-constant VALUES expr to parse, got %v", err)
	}
	if _, err := CompileStmt(insNonConst); err == nil {
		t.Fatal("expected compile error for non-constant expression in INSERT VALUES")
	}

	// 4. EmptyAggregateRow scalar functions (LCASE/UCASE/LENGTH/TRIM/SUBSTR/ROUND) and 3-valued HAVING/CASE.
	fnStmt, err := ParseStmt(`
		SELECT
			LCASE('HeLLo') AS lc,
			UCASE('HeLLo') AS uc,
			LENGTH('héllo') AS ln,
			TRIM('  hi  ') AS tr,
			SUBSTR('abcdef', 2, 3) AS sb,
			ROUND(2.5) AS r_even,
			ROUND(3.5) AS r_odd,
			ROUND(1234, -2) AS r_neg,
			CASE WHEN SUM(x) > 0 THEN 'pos' ELSE 'none' END AS null_cond_case,
			COUNT(*) AS cnt
		FROM empty_coll
	`)
	if err != nil {
		t.Fatalf("ParseStmt scalar empty agg: %v", err)
	}
	fnPlan, err := CompileStmt(fnStmt)
	if err != nil {
		t.Fatalf("CompileStmt scalar empty agg: %v", err)
	}
	wantScalars := []struct {
		key string
		val any
	}{
		{"lc", "hello"},
		{"uc", "HELLO"},
		{"ln", int64(5)},
		{"tr", "hi"},
		{"sb", "bcd"},
		{"r_even", float64(2)},
		{"r_odd", float64(4)},
		{"r_neg", float64(1200)},
		{"null_cond_case", "none"},
		{"cnt", int32(0)},
	}
	if len(fnPlan.EmptyAggregateRow) != len(wantScalars) {
		t.Fatalf("expected %d columns in EmptyAggregateRow, got %#v", len(wantScalars), fnPlan.EmptyAggregateRow)
	}
	for i, w := range wantScalars {
		if fnPlan.EmptyAggregateRow[i].Key != w.key || fnPlan.EmptyAggregateRow[i].Value != w.val {
			t.Fatalf("EmptyAggregateRow[%d] = (%q, %#v), want (%q, %#v)",
				i, fnPlan.EmptyAggregateRow[i].Key, fnPlan.EmptyAggregateRow[i].Value, w.key, w.val)
		}
	}

	// Unevaluable expression in HAVING IS NULL must NOT be misclassified as NULL.
	unEvalStmt, err := ParseStmt(`SELECT COUNT(*) AS cnt FROM empty_coll HAVING NOW() IS NULL`)
	if err != nil {
		t.Fatalf("ParseStmt HAVING NOW() IS NULL: %v", err)
	}
	unEvalPlan, err := CompileStmt(unEvalStmt)
	if err != nil {
		t.Fatalf("CompileStmt HAVING NOW() IS NULL: %v", err)
	}
	if len(unEvalPlan.EmptyAggregateRow) != 0 {
		t.Fatalf("expected no synthesized empty row for HAVING NOW() IS NULL, got %#v", unEvalPlan.EmptyAggregateRow)
	}

	// Known NULL aggregate in HAVING IS NULL synthesizes empty row; NOT (NULL > 0) stays UNKNOWN (no row).
	nullIsNullStmt, err := ParseStmt(`SELECT COUNT(*) AS cnt FROM empty_coll HAVING SUM(x) IS NULL`)
	if err != nil {
		t.Fatalf("ParseStmt HAVING SUM(x) IS NULL: %v", err)
	}
	nullIsNullPlan, err := CompileStmt(nullIsNullStmt)
	if err != nil {
		t.Fatalf("CompileStmt HAVING SUM(x) IS NULL: %v", err)
	}
	if len(nullIsNullPlan.EmptyAggregateRow) != 1 || nullIsNullPlan.EmptyAggregateRow[0].Value != int32(0) {
		t.Fatalf("expected synthesized empty row for HAVING SUM(x) IS NULL, got %#v", nullIsNullPlan.EmptyAggregateRow)
	}

	notNullCmpStmt, err := ParseStmt(`SELECT COUNT(*) AS cnt FROM empty_coll HAVING NOT (SUM(x) > 0)`)
	if err != nil {
		t.Fatalf("ParseStmt HAVING NOT (SUM(x) > 0): %v", err)
	}
	notNullCmpPlan, err := CompileStmt(notNullCmpStmt)
	if err != nil {
		t.Fatalf("CompileStmt HAVING NOT (SUM(x) > 0): %v", err)
	}
	if len(notNullCmpPlan.EmptyAggregateRow) != 0 {
		t.Fatalf("expected no synthesized empty row for HAVING NOT (SUM(x) > 0), got %#v", notNullCmpPlan.EmptyAggregateRow)
	}
}

func TestParserRecursionDepthLimit(t *testing.T) {
	t.Run("deeply nested parentheses", func(t *testing.T) {
		depth := maxParseDepth + 20
		q := "SELECT 1 FROM t WHERE " + strings.Repeat("(", depth) + "a = 1" + strings.Repeat(")", depth)
		_, err := Parse(q)
		if err == nil || !strings.Contains(err.Error(), "nesting depth exceeds limit") {
			t.Fatalf("expected nesting depth error, got %v", err)
		}
	})

	t.Run("deeply nested NOT", func(t *testing.T) {
		depth := maxParseDepth + 20
		q := "SELECT 1 FROM t WHERE " + strings.Repeat("NOT ", depth) + "a = 1"
		_, err := Parse(q)
		if err == nil || !strings.Contains(err.Error(), "nesting depth exceeds limit") {
			t.Fatalf("expected nesting depth error, got %v", err)
		}
	})

	t.Run("deeply nested subqueries", func(t *testing.T) {
		depth := maxParseDepth + 20
		q := strings.Repeat("SELECT * FROM (", depth) + "t" + strings.Repeat(")", depth)
		_, err := Parse(q)
		if err == nil || !strings.Contains(err.Error(), "nesting depth exceeds limit") {
			t.Fatalf("expected nesting depth error, got %v", err)
		}
	})

	t.Run("moderate nesting still succeeds", func(t *testing.T) {
		q := "SELECT 1 FROM t WHERE " + strings.Repeat("(", 10) + "a = 1" + strings.Repeat(")", 10)
		if _, err := Parse(q); err != nil {
			t.Fatalf("expected moderate nesting to parse, got %v", err)
		}
	})
}
