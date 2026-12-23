//go:build integration

package mongosql_test

import (
	"context"
	"errors"
	"fmt"
	"os"
	"testing"
	"time"

	"go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/mongo/options"

	"github.com/wgzhao/mongo-go/mongosql"
)

func setupIntegrationDB(t *testing.T) *mongo.Database {
	t.Helper()
	uri := os.Getenv("MONGO_TEST_URI")
	if uri == "" {
		t.Skip("MONGO_TEST_URI not set; skipping integration test")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	client, err := mongo.Connect(options.Client().ApplyURI(uri))
	if err != nil {
		t.Fatalf("mongo.Connect: %v", err)
	}
	if err := client.Ping(ctx, nil); err != nil {
		_ = client.Disconnect(ctx)
		t.Fatalf("mongo ping: %v", err)
	}

	dbName := fmt.Sprintf("mongosql_sdk_test_%d", time.Now().UnixNano())
	db := client.Database(dbName)
	t.Cleanup(func() {
		cleanCtx, cleanCancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cleanCancel()
		_ = db.Drop(cleanCtx)
		_ = client.Disconnect(cleanCtx)
	})
	return db
}

func TestIntegrationMongoSQLCRUDAndGuardrails(t *testing.T) {
	ctx := context.Background()
	db := setupIntegrationDB(t)
	exec := mongosql.New(db)

	// INSERT with positional placeholders
	insRes, err := exec.Exec(ctx,
		"INSERT INTO users (_id, name, dept, age) VALUES (?, ?, ?, ?), (?, ?, ?, ?), (?, ?, ?, ?)",
		1, "Alice", "eng", 30,
		2, "Bob", "eng", 25,
		3, "Charlie", "sales", 35,
	)
	if err != nil {
		t.Fatalf("INSERT failed: %v", err)
	}
	if len(insRes.InsertedIDs) != 3 {
		t.Fatalf("expected 3 inserted IDs, got %d", len(insRes.InsertedIDs))
	}

	// SELECT with numbered placeholders + MaxRows truncation
	res, err := exec.WithOptions(mongosql.WithMaxRows(1)).Query(ctx,
		"SELECT name, age FROM users WHERE dept = $1 ORDER BY age ASC", "eng",
	)
	if err != nil {
		t.Fatalf("SELECT failed: %v", err)
	}
	if !res.Truncated || len(res.Rows) != 1 {
		t.Fatalf("expected Truncated=true and 1 row, got Truncated=%v rows=%d", res.Truncated, len(res.Rows))
	}

	// Empty aggregate row synthesis
	aggRes, err := exec.Query(ctx, "SELECT COUNT(*) AS cnt, SUM(age) AS total FROM users WHERE dept = ?", "nonexistent")
	if err != nil {
		t.Fatalf("empty aggregate failed: %v", err)
	}
	if len(aggRes.Rows) != 1 {
		t.Fatalf("expected 1 synthesized aggregate row, got %d", len(aggRes.Rows))
	}

	// ON CONFLICT upsert
	upRes, err := exec.Exec(ctx,
		"INSERT INTO users (_id, name, dept, age) VALUES (?, ?, ?, ?) ON CONFLICT (_id) DO UPDATE SET age = ?",
		1, "Alice", "eng", 31, 31,
	)
	if err != nil {
		t.Fatalf("UPSERT failed: %v", err)
	}
	if upRes.MatchedCount != 1 || upRes.ModifiedCount != 1 {
		t.Fatalf("expected matched=1 modified=1, got %+v", upRes)
	}

	// Streaming Cursor with Decode
	cur, err := exec.OpenCursor(ctx, "SELECT _id, name, age FROM users WHERE _id = ?", 1)
	if err != nil {
		t.Fatalf("OpenCursor failed: %v", err)
	}
	defer cur.Close(ctx)
	if !cur.Next(ctx) {
		t.Fatalf("expected 1 row from cursor, err=%v", cur.Err())
	}
	var user struct {
		ID   int64  `bson:"_id"`
		Name string `bson:"name"`
		Age  int64  `bson:"age"`
	}
	if err := cur.Decode(&user); err != nil {
		t.Fatalf("cur.Decode failed: %v", err)
	}
	if user.Name != "Alice" || user.Age != 31 {
		t.Fatalf("unexpected decoded user: %+v", user)
	}

	// ReadOnly guardrail
	ro := exec.WithOptions(mongosql.WithReadOnly(true))
	if _, err := ro.Exec(ctx, "DELETE FROM users WHERE _id = ?", 3); !errors.Is(err, mongosql.ErrReadOnly) {
		t.Fatalf("expected ErrReadOnly, got %v", err)
	}

	// Destructive DELETE guardrail
	if _, err := exec.Exec(ctx, "DELETE FROM users"); !errors.Is(err, mongosql.ErrDestructiveWrite) {
		t.Fatalf("expected ErrDestructiveWrite, got %v", err)
	}

	// Explicit allowDestructive DELETE
	delRes, err := exec.WithOptions(mongosql.WithAllowDestructive(true)).Exec(ctx, "DELETE FROM users")
	if err != nil {
		t.Fatalf("destructive DELETE failed: %v", err)
	}
	if delRes.DeletedCount != 3 {
		t.Fatalf("expected deletedCount=3, got %d", delRes.DeletedCount)
	}
}
