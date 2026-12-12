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
	}
	for _, q := range bad {
		stmt, err := Parse(q)
		if err == nil {
			_, err = Compile(stmt)
		}
		if err == nil {
			t.Fatalf("expected error for invalid SQL %q", q)
		}
	}
}
