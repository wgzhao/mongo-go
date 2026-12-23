package mongosql

import (
	"context"

	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"

	"github.com/wgzhao/mongo-go/internal/sqlexec"
)

// QueryResult holds the materialized result of a read-only SELECT SQL query.
type QueryResult struct {
	Columns   []string // Explicit projection column order (empty for SELECT *)
	Rows      []bson.D // Returned documents
	Truncated bool     // True if additional rows existed beyond WithMaxRows
	Warnings  []string // Non-fatal compiler advisories
}

// ExecResult holds the outcome of a DML SQL statement (INSERT, UPSERT, UPDATE, DELETE).
type ExecResult struct {
	Acknowledged  bool
	MatchedCount  int64
	ModifiedCount int64
	DeletedCount  int64
	UpsertedCount int64
	InsertedIDs   []any
	UpsertedIDs   map[int64]any
	Warnings      []string
}

// Query compiles and executes a read-only SELECT SQL statement against db.
func Query(ctx context.Context, db *mongo.Database, query string, args []any, opts ...Option) (*QueryResult, error) {
	plan, err := Compile(query, args...)
	if err != nil {
		return nil, err
	}
	return QueryPlan(ctx, db, plan, opts...)
}

// OpenCursor compiles and executes a read-only SELECT SQL statement, returning
// a streaming Cursor. Callers must call Close on the returned cursor.
func OpenCursor(ctx context.Context, db *mongo.Database, query string, args []any, opts ...Option) (*Cursor, error) {
	plan, err := Compile(query, args...)
	if err != nil {
		return nil, err
	}
	return OpenPlanCursor(ctx, db, plan, opts...)
}

// Exec compiles and executes a DML SQL statement (INSERT, UPSERT, UPDATE, DELETE)
// against db, enforcing execution safety guardrails.
func Exec(ctx context.Context, db *mongo.Database, query string, args []any, opts ...Option) (*ExecResult, error) {
	plan, err := Compile(query, args...)
	if err != nil {
		return nil, err
	}
	return ExecPlan(ctx, db, plan, opts...)
}

// QueryPlan executes a pre-compiled SELECT Plan and materializes all rows into a QueryResult.
func QueryPlan(ctx context.Context, db *mongo.Database, plan *Plan, opts ...Option) (*QueryResult, error) {
	return queryPlan(ctx, db, plan, applyOptions(sqlexec.Options{}, opts))
}

// OpenPlanCursor executes a pre-compiled SELECT Plan and returns a streaming Cursor.
func OpenPlanCursor(ctx context.Context, db *mongo.Database, plan *Plan, opts ...Option) (*Cursor, error) {
	return openPlanCursor(ctx, db, plan, applyOptions(sqlexec.Options{}, opts))
}

// ExecPlan executes a pre-compiled DML Plan against db, enforcing safety guardrails.
func ExecPlan(ctx context.Context, db *mongo.Database, plan *Plan, opts ...Option) (*ExecResult, error) {
	return execPlan(ctx, db, plan, applyOptions(sqlexec.Options{}, opts))
}

func queryPlan(ctx context.Context, db *mongo.Database, plan *Plan, opts sqlexec.Options) (*QueryResult, error) {
	cur, err := openPlanCursor(ctx, db, plan, opts)
	if err != nil {
		return nil, err
	}
	defer cur.Close(ctx)

	rows := make([]bson.D, 0)
	for cur.Next(ctx) {
		rows = append(rows, cur.Doc())
	}
	if err := cur.Err(); err != nil {
		return nil, err
	}
	return &QueryResult{
		Columns:   cur.Columns(),
		Rows:      rows,
		Truncated: cur.Truncated(),
		Warnings:  cur.Warnings(),
	}, nil
}

func execPlan(ctx context.Context, db *mongo.Database, plan *Plan, opts sqlexec.Options) (*ExecResult, error) {
	if plan == nil {
		return nil, ErrNilPlan
	}
	res, err := sqlexec.Exec(ctx, db, plan.internalPlan(), opts)
	if err != nil {
		return nil, err
	}
	return &ExecResult{
		Acknowledged:  res.Acknowledged,
		MatchedCount:  res.MatchedCount,
		ModifiedCount: res.ModifiedCount,
		DeletedCount:  res.DeletedCount,
		UpsertedCount: res.UpsertedCount,
		InsertedIDs:   res.InsertedIDs,
		UpsertedIDs:   res.UpsertedIDs,
		Warnings:      res.Warnings,
	}, nil
}
