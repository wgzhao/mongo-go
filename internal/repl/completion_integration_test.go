//go:build integration

package repl

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"reflect"
	"testing"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"

	"github.com/wgzhao/mongo-go/internal/client"
	"github.com/wgzhao/mongo-go/internal/config"
	"github.com/wgzhao/mongo-go/internal/engine"
	"github.com/wgzhao/mongo-go/internal/output"
)

func TestIntegrationCompletionRealMongoDB(t *testing.T) {
	uri := os.Getenv("MONGO_TEST_URI")
	if uri == "" {
		t.Skip("MONGO_TEST_URI not set; skipping integration test")
	}
	opts, _, err := config.Parse([]string{uri})
	if err != nil {
		t.Fatalf("config.Parse(%q): %v", uri, err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	sess, err := client.Connect(ctx, opts)
	if err != nil {
		t.Fatalf("client.Connect: %v", err)
	}

	base := fmt.Sprintf("mongo_go_completion_it_%d", time.Now().UnixNano())
	db1 := base + "_one"
	db2 := base + "_two"
	sess.UseDB(db1)
	t.Cleanup(func() {
		cleanupCtx, cleanupCancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cleanupCancel()
		_ = sess.SiblingDB(db1).Drop(cleanupCtx)
		_ = sess.SiblingDB(db2).Drop(cleanupCtx)
		_ = sess.Close(cleanupCtx)
	})

	if _, err := sess.SiblingDB(db1).Collection("users").InsertMany(ctx, []any{
		bson.D{{Key: "name", Value: "Alice"}, {Key: "age", Value: 30}, {Key: "profile", Value: bson.D{{Key: "city", Value: "Paris"}}}},
		bson.D{{Key: "name", Value: "Bob"}, {Key: "age", Value: 25}},
	}); err != nil {
		t.Fatalf("insert users: %v", err)
	}
	if _, err := sess.SiblingDB(db1).Collection("users").Indexes().CreateOne(ctx, indexModelName()); err != nil {
		t.Fatalf("create index: %v", err)
	}
	if _, err := sess.SiblingDB(db2).Collection("orders").InsertOne(ctx, bson.D{{Key: "total", Value: 10}}); err != nil {
		t.Fatalf("insert orders: %v", err)
	}

	var buf bytes.Buffer
	eng := engine.New(sess, output.New(&buf, "", false))
	eng.SetConnectBase(opts)
	t.Cleanup(func() { _ = eng.Close() })
	eng.SetSafetyPolicy(engine.SafetyPolicy{ReadOnly: true})

	c := newCompleter(eng)

	run := func(line string) ([]string, int, time.Duration) {
		start := time.Now()
		got, length := c.Do([]rune(line), len([]rune(line)))
		return toSortedStrings(got), length, time.Since(start)
	}

	// Collection completion.
	got, _, elapsed := run("SELECT * FROM ")
	if elapsed > time.Second {
		t.Fatalf("collection completion took %v", elapsed)
	}
	if !containsString(got, "users") {
		t.Fatalf("collection completion missing users in %v", got)
	}

	// Field completion from bounded indexes/sample.
	got, _, elapsed = run("SELECT * FROM users WHERE ")
	if elapsed > time.Second {
		t.Fatalf("field completion took %v", elapsed)
	}
	for _, want := range []string{"name", "age"} {
		if !containsString(got, want) {
			t.Fatalf("field completion missing %q in %v", want, got)
		}
	}

	// JS db/collection/method and db catalog completion.
	got, _, _ = run("db.")
	if !containsString(got, "users") {
		t.Fatalf("db. completion missing users in %v", got)
	}
	got, length, _ := run("db.users.fi")
	if length != len("fi") || !containsString(got, "nd(") {
		t.Fatalf("db.users.fi completion = %v len=%d", got, length)
	}
	got, _, _ = run("use ")
	if !containsString(got, db1) {
		t.Fatalf("use completion missing %q in %v", db1, got)
	}

	// use switches cache to the new database within the TTL window.
	if _, err := eng.Eval("use " + db2); err != nil {
		t.Fatalf("use %s: %v", db2, err)
	}
	got, _, _ = run("SELECT * FROM ")
	if !reflect.DeepEqual(got, []string{"orders"}) {
		t.Fatalf("after use completion = %v, want [orders]", got)
	}
	// Switching back also rebuilds instead of reusing stale cache.
	if _, err := eng.Eval("use " + db1); err != nil {
		t.Fatalf("use %s: %v", db1, err)
	}
	got, _, _ = run("SELECT * FROM ")
	if !containsString(got, "users") || containsString(got, "orders") {
		t.Fatalf("after switching back completion = %v", got)
	}

	// Completion must not alter data.
	count, err := sess.SiblingDB(db1).Collection("users").CountDocuments(ctx, bson.D{})
	if err != nil {
		t.Fatalf("count users: %v", err)
	}
	if count != 2 {
		t.Fatalf("completion changed users count = %d, want 2", count)
	}
}

func containsString(values []string, want string) bool {
	for _, v := range values {
		if v == want {
			return true
		}
	}
	return false
}

func indexModelName() mongo.IndexModel {
	return mongo.IndexModel{Keys: bson.D{{Key: "name", Value: 1}}}
}
