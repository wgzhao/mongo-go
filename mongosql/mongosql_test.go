package mongosql_test

import (
	"context"
	"errors"
	"strings"
	"testing"

	"go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/mongo/options"

	"github.com/wgzhao/mongo-go/mongosql"
)

func dummyDB(t *testing.T) *mongo.Database {
	t.Helper()
	client, err := mongo.Connect(options.Client().ApplyURI("mongodb://127.0.0.1:27017"))
	if err != nil {
		t.Fatalf("mongo.Connect: %v", err)
	}
	t.Cleanup(func() { _ = client.Disconnect(context.Background()) })
	return client.Database("mongosql_unit_test")
}

func TestCompileAndExplainOffline(t *testing.T) {
	plan, err := mongosql.Compile("SELECT name, age FROM users WHERE status = ? AND age >= ? ORDER BY age DESC LIMIT ?", "active", 21, 10)
	if err != nil {
		t.Fatalf("Compile failed: %v", err)
	}
	if plan.Kind != mongosql.PlanFind {
		t.Fatalf("expected PlanFind, got %s", plan.Kind)
	}
	if plan.Collection != "users" {
		t.Fatalf("expected collection users, got %s", plan.Collection)
	}
	if plan.IsWrite() {
		t.Fatalf("SELECT plan should not be a write")
	}
	if len(plan.Columns) != 2 || plan.Columns[0] != "name" || plan.Columns[1] != "age" {
		t.Fatalf("unexpected columns: %v", plan.Columns)
	}
	if plan.Limit == nil || *plan.Limit != 10 {
		t.Fatalf("expected limit 10, got %v", plan.Limit)
	}

	explain, err := mongosql.Explain("SELECT name FROM users WHERE status = $1", "active")
	if err != nil {
		t.Fatalf("Explain failed: %v", err)
	}
	if !strings.Contains(explain, `db.users.find(`) || !strings.Contains(explain, `"active"`) {
		t.Fatalf("unexpected explain output: %s", explain)
	}
}

func TestCountParams(t *testing.T) {
	tests := []struct {
		sql  string
		want int
	}{
		{"SELECT * FROM users", 0},
		{"SELECT * FROM users WHERE a = ? AND b = ?", 2},
		{"SELECT * FROM users WHERE (a = $1 OR b = $1) AND c = $2 LIMIT $3", 3},
		{"INSERT INTO users (a, b) VALUES (?, ?)", 2},
	}
	for _, tc := range tests {
		got, err := mongosql.CountParams(tc.sql)
		if err != nil {
			t.Fatalf("CountParams(%q) failed: %v", tc.sql, err)
		}
		if got != tc.want {
			t.Fatalf("CountParams(%q) = %d, want %d", tc.sql, got, tc.want)
		}
	}
}

func TestGuardrailsAndValidation(t *testing.T) {
	ctx := context.Background()
	db := dummyDB(t)

	t.Run("nil database", func(t *testing.T) {
		_, err := mongosql.Query(ctx, nil, "SELECT * FROM users", nil)
		if !errors.Is(err, mongosql.ErrNilDatabase) {
			t.Fatalf("expected ErrNilDatabase, got %v", err)
		}
		_, err = mongosql.Exec(ctx, nil, "DELETE FROM users WHERE _id = ?", []any{1})
		if !errors.Is(err, mongosql.ErrNilDatabase) {
			t.Fatalf("expected ErrNilDatabase, got %v", err)
		}
	})

	t.Run("nil plan", func(t *testing.T) {
		_, err := mongosql.QueryPlan(ctx, db, nil)
		if !errors.Is(err, mongosql.ErrNilPlan) {
			t.Fatalf("expected ErrNilPlan, got %v", err)
		}
		_, err = mongosql.ExecPlan(ctx, db, nil)
		if !errors.Is(err, mongosql.ErrNilPlan) {
			t.Fatalf("expected ErrNilPlan, got %v", err)
		}
	})

	t.Run("Query rejects DML", func(t *testing.T) {
		_, err := mongosql.Query(ctx, db, "DELETE FROM users WHERE _id = ?", []any{1})
		if !errors.Is(err, mongosql.ErrNotQuery) {
			t.Fatalf("expected ErrNotQuery, got %v", err)
		}
	})

	t.Run("Exec rejects SELECT", func(t *testing.T) {
		_, err := mongosql.Exec(ctx, db, "SELECT * FROM users", nil)
		if !errors.Is(err, mongosql.ErrNotDML) {
			t.Fatalf("expected ErrNotDML, got %v", err)
		}
	})

	t.Run("WithReadOnly rejects writes", func(t *testing.T) {
		_, err := mongosql.Exec(ctx, db, "INSERT INTO users (name) VALUES (?)", []any{"Alice"}, mongosql.WithReadOnly(true))
		if !errors.Is(err, mongosql.ErrReadOnly) {
			t.Fatalf("expected ErrReadOnly, got %v", err)
		}
	})

	t.Run("Destructive write rejected by default", func(t *testing.T) {
		_, err := mongosql.Exec(ctx, db, "DELETE FROM users", nil)
		if !errors.Is(err, mongosql.ErrDestructiveWrite) {
			t.Fatalf("expected ErrDestructiveWrite, got %v", err)
		}
		_, err = mongosql.Exec(ctx, db, "UPDATE users SET active = false WHERE 1 = 1", nil)
		if !errors.Is(err, mongosql.ErrDestructiveWrite) {
			t.Fatalf("expected ErrDestructiveWrite for tautological WHERE, got %v", err)
		}
		_, err = mongosql.Exec(ctx, db, "DELETE FROM users WHERE 2 > 1", nil)
		if !errors.Is(err, mongosql.ErrDestructiveWrite) {
			t.Fatalf("expected ErrDestructiveWrite for 2 > 1, got %v", err)
		}
		// Hand-constructed Plan with Destructive=false and empty Filter must still be rejected.
		handPlan := &mongosql.Plan{Kind: mongosql.PlanDelete, Collection: "users"}
		_, err = mongosql.ExecPlan(ctx, db, handPlan)
		if !errors.Is(err, mongosql.ErrDestructiveWrite) {
			t.Fatalf("expected ErrDestructiveWrite for hand-constructed empty-filter Plan, got %v", err)
		}
	})

	t.Run("nil executor returns ErrNilExecutor", func(t *testing.T) {
		var nilExec *mongosql.Executor
		if _, err := nilExec.Query(ctx, "SELECT * FROM users"); !errors.Is(err, mongosql.ErrNilExecutor) {
			t.Fatalf("expected ErrNilExecutor, got %v", err)
		}
		if _, err := nilExec.Exec(ctx, "DELETE FROM users WHERE _id = 1"); !errors.Is(err, mongosql.ErrNilExecutor) {
			t.Fatalf("expected ErrNilExecutor, got %v", err)
		}
	})

	t.Run("LIMIT 0 short-circuits without network", func(t *testing.T) {
		res, err := mongosql.Query(ctx, db, "SELECT name FROM users LIMIT 0", nil)
		if err != nil {
			t.Fatalf("LIMIT 0 should short-circuit offline, got %v", err)
		}
		if len(res.Rows) != 0 || res.Truncated {
			t.Fatalf("expected 0 rows and Truncated=false, got %+v", res)
		}
		if len(res.Columns) != 1 || res.Columns[0] != "name" {
			t.Fatalf("expected columns [name], got %v", res.Columns)
		}
	})
}

func TestExecutorOptionsImmutability(t *testing.T) {
	ctx := context.Background()
	db := dummyDB(t)

	base := mongosql.New(db)
	ro := base.WithOptions(mongosql.WithReadOnly(true))

	if base.Database() != db || ro.Database() != db {
		t.Fatalf("expected Database() to return bound db")
	}

	// ro rejects INSERT; base should not be affected (and should reject destructive DELETE
	// with ErrDestructiveWrite, not ErrReadOnly).
	if _, err := ro.Exec(ctx, "INSERT INTO users (name) VALUES (?)", "Alice"); !errors.Is(err, mongosql.ErrReadOnly) {
		t.Fatalf("expected ErrReadOnly on ro executor, got %v", err)
	}
	if _, err := base.Exec(ctx, "DELETE FROM users"); !errors.Is(err, mongosql.ErrDestructiveWrite) {
		t.Fatalf("expected ErrDestructiveWrite on base executor, got %v", err)
	}

	// LIMIT 0 works through Executor.Query
	res, err := ro.Query(ctx, "SELECT name FROM users LIMIT ?", 0)
	if err != nil {
		t.Fatalf("ro.Query LIMIT 0 failed: %v", err)
	}
	if len(res.Rows) != 0 {
		t.Fatalf("expected 0 rows, got %d", len(res.Rows))
	}
}
