package sql

import (
	"strings"
	"testing"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"
)

func TestParamsPositionalSelect(t *testing.T) {
	oid := bson.NewObjectID()
	ts := time.Date(2026, 5, 1, 12, 0, 0, 0, time.UTC)

	plan, err := ParseAndCompile(
		"SELECT name, age FROM users WHERE _id = ? AND age >= ? AND createdAt > ? AND status IN (?, ?) LIMIT ? OFFSET ?",
		oid, 18, ts, "active", "pending", 10, 5,
	)
	if err != nil {
		t.Fatalf("ParseAndCompile failed: %v", err)
	}
	if plan.Kind != PlanFind {
		t.Fatalf("expected PlanFind, got %s", plan.Kind)
	}
	if plan.Limit == nil || *plan.Limit != 10 {
		t.Fatalf("expected limit 10, got %v", plan.Limit)
	}
	if plan.Skip == nil || *plan.Skip != 5 {
		t.Fatalf("expected skip 5, got %v", plan.Skip)
	}
	if len(plan.Warnings) != 0 {
		t.Fatalf("expected no warnings for typed ObjectID, got %v", plan.Warnings)
	}
}

func TestParamsNumberedAndReuse(t *testing.T) {
	plan, err := ParseAndCompile(
		"SELECT name FROM users WHERE (first = $1 OR last = $1) AND age > $2 LIMIT $3",
		"Alice", 21, 5,
	)
	if err != nil {
		t.Fatalf("ParseAndCompile failed: %v", err)
	}
	if plan.Kind != PlanFind {
		t.Fatalf("expected PlanFind, got %s", plan.Kind)
	}
	if plan.Limit == nil || *plan.Limit != 5 {
		t.Fatalf("expected limit 5, got %v", plan.Limit)
	}
	explain := plan.FormatExplain()
	if strings.Count(explain, "Alice") != 2 {
		t.Fatalf("expected $1 to be reused twice in explain, got: %s", explain)
	}
}

func TestParamsDML(t *testing.T) {
	t.Run("INSERT", func(t *testing.T) {
		plan, err := ParseAndCompile(
			"INSERT INTO users (name, age, tags) VALUES (?, ?, ?)",
			"Bob", 30, bson.A{"go", "mongo"},
		)
		if err != nil {
			t.Fatalf("INSERT failed: %v", err)
		}
		if plan.Kind != PlanInsert || len(plan.Documents) != 1 {
			t.Fatalf("unexpected plan: %+v", plan)
		}
	})

	t.Run("UPSERT", func(t *testing.T) {
		plan, err := ParseAndCompile(
			"INSERT INTO users (_id, name, score) VALUES ($1, $2, $3) ON CONFLICT (_id) DO UPDATE SET name = $2, score = $4",
			"u1", "Bob", 10, 20,
		)
		if err != nil {
			t.Fatalf("UPSERT failed: %v", err)
		}
		if plan.Kind != PlanUpsert || len(plan.UpsertOps) != 1 {
			t.Fatalf("unexpected plan: %+v", plan)
		}
	})

	t.Run("UPDATE", func(t *testing.T) {
		plan, err := ParseAndCompile(
			"UPDATE users SET active = ?, age = age + ? WHERE name = ?",
			false, 1, "Bob",
		)
		if err != nil {
			t.Fatalf("UPDATE failed: %v", err)
		}
		if plan.Kind != PlanUpdate || plan.Destructive {
			t.Fatalf("unexpected plan: %+v", plan)
		}
	})

	t.Run("DELETE", func(t *testing.T) {
		plan, err := ParseAndCompile("DELETE FROM users WHERE age < ?", 18)
		if err != nil {
			t.Fatalf("DELETE failed: %v", err)
		}
		if plan.Kind != PlanDelete || plan.Destructive {
			t.Fatalf("unexpected plan: %+v", plan)
		}
	})
}

func TestParamsArithmeticSubtractionAfterPlaceholder(t *testing.T) {
	plan, err := ParseAndCompile("SELECT price - ? AS net FROM orders WHERE qty > ? - 1", 5, 10)
	if err != nil {
		t.Fatalf("subtraction after placeholder failed: %v", err)
	}
	if plan.Kind != PlanAggregate {
		t.Fatalf("expected PlanAggregate, got %s", plan.Kind)
	}
}

func TestParamsErrors(t *testing.T) {
	t.Run("mix positional and numbered", func(t *testing.T) {
		_, err := ParseAndCompile("SELECT * FROM users WHERE a = ? AND b = $1", 1, 2)
		if err == nil || !strings.Contains(err.Error(), "cannot mix") {
			t.Fatalf("expected mix error, got %v", err)
		}
	})

	t.Run("zero numbered placeholder", func(t *testing.T) {
		_, err := ParseAndCompile("SELECT * FROM users WHERE a = $0", 1)
		if err == nil || !strings.Contains(err.Error(), "invalid parameter placeholder") {
			t.Fatalf("expected $0 error, got %v", err)
		}
	})

	t.Run("too few args", func(t *testing.T) {
		_, err := ParseAndCompile("SELECT * FROM users WHERE a = ? AND b = ?", 1)
		if err == nil || !strings.Contains(err.Error(), "not enough arguments") {
			t.Fatalf("expected not enough arguments error, got %v", err)
		}
	})

	t.Run("too many args", func(t *testing.T) {
		_, err := ParseAndCompile("SELECT * FROM users WHERE a = ?", 1, 2)
		if err == nil || !strings.Contains(err.Error(), "too many arguments") {
			t.Fatalf("expected too many arguments error, got %v", err)
		}
	})

	t.Run("unbound in CompileStmt", func(t *testing.T) {
		stmt, err := ParseStmt("SELECT * FROM users WHERE a = ?")
		if err != nil {
			t.Fatalf("ParseStmt failed: %v", err)
		}
		if n := CountParams(stmt); n != 1 {
			t.Fatalf("expected CountParams=1, got %d", n)
		}
		_, err = CompileStmt(stmt)
		if err == nil || !strings.Contains(err.Error(), "unbound parameter") {
			t.Fatalf("expected unbound parameter error, got %v", err)
		}
	})

	t.Run("negative limit param", func(t *testing.T) {
		_, err := ParseAndCompile("SELECT * FROM users LIMIT ?", -1)
		if err == nil || !strings.Contains(err.Error(), "non-negative") {
			t.Fatalf("expected non-negative error, got %v", err)
		}
	})

	t.Run("non-int limit param", func(t *testing.T) {
		_, err := ParseAndCompile("SELECT * FROM users LIMIT ?", "ten")
		if err == nil || !strings.Contains(err.Error(), "non-negative integer") {
			t.Fatalf("expected integer error, got %v", err)
		}
	})

	t.Run("injection safety", func(t *testing.T) {
		plan, err := ParseAndCompile("SELECT * FROM users WHERE name = ?", "' OR 1=1 --")
		if err != nil {
			t.Fatalf("ParseAndCompile failed: %v", err)
		}
		if len(plan.Filter) != 1 || plan.Filter[0].Key != "name" || plan.Filter[0].Value != "' OR 1=1 --" {
			t.Fatalf("expected literal string filter, got %+v", plan.Filter)
		}
	})

	t.Run("operator injection via document/map rejected", func(t *testing.T) {
		badArgs := []any{
			bson.D{{Key: "$ne", Value: nil}},
			bson.M{"$exists": true},
			map[string]any{"$gt": ""},
			bson.A{bson.M{"$ne": 1}},
			struct{ X int }{X: 1},
		}
		for _, arg := range badArgs {
			if _, err := ParseAndCompile("DELETE FROM users WHERE id = ?", arg); err == nil || !strings.Contains(err.Error(), "unsupported parameter type") {
				t.Fatalf("expected unsupported parameter type error for %T, got %v", arg, err)
			}
		}
	})

	t.Run("numbered placeholder gap rejected", func(t *testing.T) {
		_, err := ParseAndCompile("SELECT * FROM users WHERE a = $2", 1, 2)
		if err == nil || !strings.Contains(err.Error(), "gap in numbered parameter placeholders") {
			t.Fatalf("expected gap error, got %v", err)
		}
	})

	t.Run("subquery parameter error propagated", func(t *testing.T) {
		_, err := ParseAndCompile("SELECT * FROM users WHERE dept IN (SELECT name FROM depts LIMIT ?)", -5)
		if err == nil || !strings.Contains(err.Error(), "non-negative") {
			t.Fatalf("expected subquery LIMIT error, got %v", err)
		}
	})

	t.Run("parameterized tautology DELETE is destructive", func(t *testing.T) {
		plan, err := ParseAndCompile("DELETE FROM users WHERE ? = ?", 1, 1)
		if err != nil {
			t.Fatalf("ParseAndCompile failed: %v", err)
		}
		if !plan.Destructive {
			t.Fatalf("expected DELETE WHERE ? = ? with equal args to be Destructive=true")
		}
	})
}
