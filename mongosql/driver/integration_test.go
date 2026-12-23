//go:build integration

package driver_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"testing"
	"time"

	"go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/mongo/options"

	"github.com/wgzhao/mongo-go/mongosql"
	mongodriver "github.com/wgzhao/mongo-go/mongosql/driver"
)

func buildTestDSN(t *testing.T, extraQuery map[string]string) (dsn string, cleanup func()) {
	t.Helper()
	raw := os.Getenv("MONGO_TEST_URI")
	if raw == "" {
		t.Skip("MONGO_TEST_URI not set; skipping integration test")
	}
	u, err := url.Parse(raw)
	if err != nil {
		t.Fatalf("parse MONGO_TEST_URI: %v", err)
	}
	dbName := fmt.Sprintf("mongosql_driver_test_%d", time.Now().UnixNano())
	u.Path = "/" + dbName
	q := u.Query()
	for k, v := range extraQuery {
		q.Set(k, v)
	}
	u.RawQuery = q.Encode()

	cleanup = func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		c, err := mongo.Connect(options.Client().ApplyURI(raw))
		if err == nil {
			_ = c.Database(dbName).Drop(ctx)
			_ = c.Disconnect(ctx)
		}
	}
	return u.String(), cleanup
}

func TestIntegrationDatabaseSQLDriver(t *testing.T) {
	dsn, cleanup := buildTestDSN(t, nil)
	defer cleanup()

	db, err := sql.Open(mongodriver.DriverName, dsn)
	if err != nil {
		t.Fatalf("sql.Open: %v", err)
	}
	defer db.Close()

	ctx := context.Background()
	if err := db.PingContext(ctx); err != nil {
		t.Fatalf("PingContext: %v", err)
	}

	// INSERT via database/sql
	res, err := db.ExecContext(ctx,
		"INSERT INTO items (_id, name, price) VALUES (?, ?, ?), (?, ?, ?)",
		1, "Book", 19.5,
		2, "Pen", 2.5,
	)
	if err != nil {
		t.Fatalf("INSERT failed: %v", err)
	}
	if n, _ := res.RowsAffected(); n != 2 {
		t.Fatalf("expected 2 rows affected, got %d", n)
	}
	if id, err := res.LastInsertId(); err != nil || id != 2 {
		t.Fatalf("expected LastInsertId=2, got %d (%v)", id, err)
	}

	// Prepared SELECT with numbered placeholders
	stmt, err := db.PrepareContext(ctx, "SELECT name, price FROM items WHERE price >= $1 ORDER BY _id ASC")
	if err != nil {
		t.Fatalf("PrepareContext failed: %v", err)
	}
	defer stmt.Close()

	var name string
	var price float64
	if err := stmt.QueryRowContext(ctx, 10).Scan(&name, &price); err != nil {
		t.Fatalf("QueryRowContext.Scan failed: %v", err)
	}
	if name != "Book" || price != 19.5 {
		t.Fatalf("unexpected row: name=%q price=%v", name, price)
	}

	// SELECT * with inferred columns
	rows, err := db.QueryContext(ctx, "SELECT * FROM items ORDER BY _id ASC")
	if err != nil {
		t.Fatalf("SELECT * failed: %v", err)
	}
	cols, err := rows.Columns()
	if err != nil || len(cols) != 3 || cols[0] != "_id" {
		t.Fatalf("unexpected inferred columns: %v (err=%v)", cols, err)
	}
	count := 0
	for rows.Next() {
		var id int64
		var n string
		var p float64
		if err := rows.Scan(&id, &n, &p); err != nil {
			t.Fatalf("Scan failed: %v", err)
		}
		count++
	}
	_ = rows.Close()
	if count != 2 {
		t.Fatalf("expected 2 rows, got %d", count)
	}

	// SELECT * with starMode=json + readOnly=true via DSN
	jsonDSN, cleanupJSON := buildTestDSN(t, map[string]string{"starMode": "json", "readOnly": "true"})
	defer cleanupJSON()
	roDB, err := sql.Open(mongodriver.DriverName, jsonDSN)
	if err != nil {
		t.Fatalf("sql.Open jsonDSN: %v", err)
	}
	defer roDB.Close()

	if _, err := roDB.ExecContext(ctx, "INSERT INTO items (_id) VALUES (?)", 99); !errors.Is(err, mongosql.ErrReadOnly) {
		t.Fatalf("expected ErrReadOnly on readOnly DSN, got %v", err)
	}

	// Test starMode=json against the seeded database using OpenDB wrapper
	raw := os.Getenv("MONGO_TEST_URI")
	mc, err := mongo.Connect(options.Client().ApplyURI(raw))
	if err != nil {
		t.Fatalf("mongo.Connect: %v", err)
	}
	defer mc.Disconnect(ctx)
	u, _ := url.Parse(dsn)
	jsonDB := mongodriver.OpenDB(mc.Database(u.Path[1:]), mongodriver.WithStarMode(mongodriver.StarModeJSON))
	defer jsonDB.Close()

	var docJSON string
	if err := jsonDB.QueryRowContext(ctx, "SELECT * FROM items WHERE _id = ?", 1).Scan(&docJSON); err != nil {
		t.Fatalf("starMode=json Scan failed: %v", err)
	}
	var parsed map[string]any
	if err := json.Unmarshal([]byte(docJSON), &parsed); err != nil || parsed["name"] != "Book" {
		t.Fatalf("expected valid JSON doc with name=Book, got %s (err=%v)", docJSON, err)
	}
}
