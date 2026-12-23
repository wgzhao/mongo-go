package mongosql_test

import (
	"context"
	"errors"
	"strings"
	"testing"

	"go.mongodb.org/mongo-driver/v2/bson"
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

type fakeUpsertColl struct {
	updateCalls int
	insertCalls int
	updateFn    func(call int) (*mongo.UpdateResult, error)
	insertFn    func(call int) (*mongo.InsertOneResult, error)
}

func (f *fakeUpsertColl) UpdateOne(_ context.Context, _ any, _ any, _ ...options.Lister[options.UpdateOneOptions]) (*mongo.UpdateResult, error) {
	f.updateCalls++
	return f.updateFn(f.updateCalls)
}

func (f *fakeUpsertColl) InsertOne(_ context.Context, _ any, _ ...options.Lister[options.InsertOneOptions]) (*mongo.InsertOneResult, error) {
	f.insertCalls++
	return f.insertFn(f.insertCalls)
}

func TestExecuteSingleUpsertTwoPhase(t *testing.T) {
	ctx := context.Background()
	op := mongosql.UpsertOp{
		Filter:    bson.D{{Key: "_id", Value: "u1"}},
		Update:    bson.D{{Key: "$set", Value: bson.D{{Key: "name", Value: "Alice"}}}},
		InsertDoc: bson.D{{Key: "_id", Value: "u1"}, {Key: "name", Value: "Alice"}},
	}

	t.Run("insert fallback on zero match", func(t *testing.T) {
		fc := &fakeUpsertColl{
			updateFn: func(int) (*mongo.UpdateResult, error) {
				return &mongo.UpdateResult{Acknowledged: true, MatchedCount: 0}, nil
			},
			insertFn: func(int) (*mongo.InsertOneResult, error) {
				return &mongo.InsertOneResult{Acknowledged: true, InsertedID: "u1"}, nil
			},
		}
		res, err := mongosql.ExecuteSingleUpsert(ctx, fc, op)
		if err != nil {
			t.Fatalf("ExecuteSingleUpsert failed: %v", err)
		}
		if res.UpsertedCount != 1 || res.UpsertedID != "u1" {
			t.Fatalf("unexpected result: %+v", res)
		}
		if fc.updateCalls != 1 || fc.insertCalls != 1 {
			t.Fatalf("expected 1 update and 1 insert, got %d/%d", fc.updateCalls, fc.insertCalls)
		}
	})

	t.Run("duplicate key race retries update", func(t *testing.T) {
		fc := &fakeUpsertColl{
			updateFn: func(call int) (*mongo.UpdateResult, error) {
				if call == 1 {
					return &mongo.UpdateResult{Acknowledged: true, MatchedCount: 0}, nil
				}
				return &mongo.UpdateResult{Acknowledged: true, MatchedCount: 1, ModifiedCount: 1}, nil
			},
			insertFn: func(int) (*mongo.InsertOneResult, error) {
				return nil, mongo.WriteException{
					WriteErrors: mongo.WriteErrors{{Code: 11000, Message: "duplicate key"}},
				}
			},
		}
		res, err := mongosql.ExecuteSingleUpsert(ctx, fc, op)
		if err != nil {
			t.Fatalf("ExecuteSingleUpsert retry failed: %v", err)
		}
		if res.MatchedCount != 1 || res.ModifiedCount != 1 {
			t.Fatalf("unexpected retry result: %+v", res)
		}
		if fc.updateCalls != 2 || fc.insertCalls != 1 {
			t.Fatalf("expected 2 updates and 1 insert, got %d/%d", fc.updateCalls, fc.insertCalls)
		}
	})
}
