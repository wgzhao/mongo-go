package driver

import (
	"context"
	"database/sql"
	sqldriver "database/sql/driver"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/mongo/options"

	"github.com/wgzhao/mongo-go/mongosql"
)

func TestDriverRegistered(t *testing.T) {
	if !slices.Contains(sql.Drivers(), DriverName) {
		t.Fatalf("expected driver %q to be registered in database/sql, got %v", DriverName, sql.Drivers())
	}
}

func TestParseDSN(t *testing.T) {
	t.Run("strips driver params and preserves mongo params", func(t *testing.T) {
		cfg, err := ParseDSN("mongodb://localhost:27017/mydb?authSource=admin&readOnly=true&allowDestructive=false&maxRows=500&starMode=json&schemaSampleSize=50")
		if err != nil {
			t.Fatalf("ParseDSN failed: %v", err)
		}
		if cfg.Database != "mydb" {
			t.Fatalf("expected db mydb, got %q", cfg.Database)
		}
		if !cfg.ReadOnly || cfg.AllowDestructive || cfg.MaxRows != 500 || cfg.StarMode != StarModeJSON || cfg.SchemaSampleSize != 50 {
			t.Fatalf("unexpected parsed config: %+v", cfg)
		}
		if !strings.Contains(cfg.URI, "authSource=admin") {
			t.Fatalf("expected authSource preserved in clean URI: %s", cfg.URI)
		}
		for _, forbidden := range []string{"readOnly", "allowDestructive", "maxRows", "starMode", "schemaSampleSize"} {
			if strings.Contains(cfg.URI, forbidden) {
				t.Fatalf("expected %s stripped from clean URI, got: %s", forbidden, cfg.URI)
			}
		}
	})

	t.Run("database query param fallback", func(t *testing.T) {
		cfg, err := ParseDSN("mongodb+srv://cluster.example.net/?database=analytics&retryWrites=true")
		if err != nil {
			t.Fatalf("ParseDSN failed: %v", err)
		}
		if cfg.Database != "analytics" {
			t.Fatalf("expected db analytics, got %q", cfg.Database)
		}
		if strings.Contains(cfg.URI, "database=") {
			t.Fatalf("expected database param stripped, got %s", cfg.URI)
		}
	})

	t.Run("errors", func(t *testing.T) {
		badDSNs := []string{
			"",
			"http://localhost:27017/mydb",
			"mongodb://localhost:27017/",
			"mongodb://localhost:27017/mydb?readOnly=maybe",
			"mongodb://localhost:27017/mydb?maxRows=-5",
			"mongodb://localhost:27017/mydb?starMode=xml",
			"mongodb://localhost:27017/mydb?schemaSampleSize=0",
		}
		for _, dsn := range badDSNs {
			if _, err := ParseDSN(dsn); err == nil {
				t.Fatalf("expected ParseDSN(%q) to fail", dsn)
			}
		}
	})
}

func TestBSONToDriverValue(t *testing.T) {
	oid := bson.NewObjectID()
	dec, _ := bson.ParseDecimal128("123.45")
	now := time.Date(2026, 6, 15, 8, 30, 0, 0, time.UTC)

	tests := []struct {
		name string
		in   any
		want any
	}{
		{"nil", nil, nil},
		{"bson.Null", bson.Null{}, nil},
		{"string", "hello", "hello"},
		{"bool", true, true},
		{"int32", int32(42), int64(42)},
		{"float32", float32(1.5), float64(1.5)},
		{"DateTime", bson.NewDateTimeFromTime(now), now},
		{"ObjectID", oid, oid.Hex()},
		{"Decimal128", dec, "123.45"},
		{"Regex", bson.Regex{Pattern: "^foo", Options: "i"}, "/^foo/i"},
		{"Timestamp", bson.Timestamp{T: 10, I: 2}, "Timestamp(10, 2)"},
		{"bson.D", bson.D{{Key: "a", Value: int32(1)}}, `{"a":1}`},
		{"bson.A", bson.A{"x", int32(2)}, `["x",2]`},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := bsonToDriverValue(tc.in)
			if err != nil {
				t.Fatalf("bsonToDriverValue(%v) error: %v", tc.in, err)
			}
			if got != tc.want {
				t.Fatalf("got %#v (%T), want %#v (%T)", got, got, tc.want, tc.want)
			}
		})
	}
}

func TestInferColumnsAndLookup(t *testing.T) {
	docs := []bson.D{
		{{Key: "name", Value: "Alice"}, {Key: "_id", Value: int64(1)}},
		{{Key: "_id", Value: int64(2)}, {Key: "age", Value: int64(30)}, {Key: "name", Value: "Bob"}},
	}
	cols := inferColumns(docs)
	want := []string{"_id", "name", "age"}
	if !slices.Equal(cols, want) {
		t.Fatalf("inferColumns = %v, want %v", cols, want)
	}

	nested := bson.D{
		{Key: "addr", Value: bson.D{{Key: "city", Value: "Tokyo"}}},
		{Key: "flat.key", Value: "exact"},
	}
	if v, ok := lookupDocValue(nested, "addr.city"); !ok || v != "Tokyo" {
		t.Fatalf("expected addr.city=Tokyo, got %v (%v)", v, ok)
	}
	if v, ok := lookupDocValue(nested, "flat.key"); !ok || v != "exact" {
		t.Fatalf("expected flat.key=exact, got %v (%v)", v, ok)
	}
}

func TestSQLDBGuardrailsAndPrepareOffline(t *testing.T) {
	client, err := mongo.Connect(options.Client().ApplyURI("mongodb://127.0.0.1:27017"))
	if err != nil {
		t.Fatalf("mongo.Connect: %v", err)
	}
	defer client.Disconnect(context.Background())

	db := OpenDB(client.Database("driver_unit_test"), WithReadOnly(true))
	defer db.Close()

	ctx := context.Background()

	// Transactions are unsupported.
	if _, err := db.BeginTx(ctx, nil); !errors.Is(err, ErrTransactionsNotSupported) {
		t.Fatalf("expected ErrTransactionsNotSupported, got %v", err)
	}

	// Prepare & NumInput check.
	stmt, err := db.PrepareContext(ctx, "SELECT name FROM users WHERE age >= ? AND status = ? LIMIT 0")
	if err != nil {
		t.Fatalf("PrepareContext failed: %v", err)
	}
	defer stmt.Close()

	// LIMIT 0 short-circuits without hitting MongoDB.
	rows, err := stmt.QueryContext(ctx, 18, "active")
	if err != nil {
		t.Fatalf("QueryContext LIMIT 0 failed: %v", err)
	}
	cols, err := rows.Columns()
	if err != nil || !slices.Equal(cols, []string{"name"}) {
		t.Fatalf("expected columns [name], got %v (err=%v)", cols, err)
	}
	if rows.Next() {
		t.Fatalf("expected 0 rows for LIMIT 0")
	}
	_ = rows.Close()

	// ReadOnly guardrail surfaces mongosql.ErrReadOnly.
	if _, err := db.ExecContext(ctx, "INSERT INTO users (name) VALUES (?)", "Alice"); !errors.Is(err, mongosql.ErrReadOnly) {
		t.Fatalf("expected ErrReadOnly, got %v", err)
	}

	// ExecResult helper checks.
	resInt := &execResult{
		kind: mongosql.PlanInsert,
		res:  &mongosql.ExecResult{InsertedIDs: []any{int64(7)}},
	}
	if id, err := resInt.LastInsertId(); err != nil || id != 7 {
		t.Fatalf("expected LastInsertId=7, got %d (%v)", id, err)
	}
	if n, err := resInt.RowsAffected(); err != nil || n != 1 {
		t.Fatalf("expected RowsAffected=1, got %d (%v)", n, err)
	}

	resOID := &execResult{
		kind: mongosql.PlanInsert,
		res:  &mongosql.ExecResult{InsertedIDs: []any{bson.NewObjectID()}},
	}
	if _, err := resOID.LastInsertId(); !errors.Is(err, ErrLastInsertIDNotSupported) {
		t.Fatalf("expected ErrLastInsertIDNotSupported, got %v", err)
	}

	// Named parameter rejection.
	if _, err := namedValuesToArgs([]sqldriver.NamedValue{{Name: "id", Ordinal: 1, Value: 1}}); err == nil {
		t.Fatalf("expected error for named parameter")
	}
}
