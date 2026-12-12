package sql

import (
	"strings"
	"testing"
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
		"UPDATE users SET age = 1",
		"DELETE FROM users",
		"INSERT INTO users (a, b) VALUES (1)",
		"UPDATE users SET a = b + 1 WHERE _id = 1",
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

	// DELETE without WHERE is blocked by default
	noWhereDel, err := ParseStmt(`DELETE FROM users`)
	if err != nil {
		t.Fatalf("ParseStmt delete failed: %v", err)
	}
	if _, err := CompileStmt(noWhereDel); err == nil || !strings.Contains(err.Error(), "WHERE 1 = 1") {
		t.Fatalf("expected no-WHERE guard error, got: %v", err)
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
