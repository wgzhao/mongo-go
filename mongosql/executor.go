package mongosql

import (
	"context"

	"go.mongodb.org/mongo-driver/v2/mongo"

	"github.com/wgzhao/mongo-go/internal/sqlexec"
)

// Executor binds a *mongo.Database and default execution options so callers can
// run multiple SQL statements cleanly with variadic argument syntax.
// An Executor is safe for concurrent use by multiple goroutines.
type Executor struct {
	db   *mongo.Database
	opts sqlexec.Options
}

// New creates an Executor bound to db with the provided default options.
func New(db *mongo.Database, opts ...Option) *Executor {
	return &Executor{
		db:   db,
		opts: applyOptions(sqlexec.Options{}, opts),
	}
}

// WithOptions returns a shallow copy of the Executor with additional or
// overridden options, leaving the original Executor unchanged.
func (e *Executor) WithOptions(opts ...Option) *Executor {
	if e == nil {
		return New(nil, opts...)
	}
	return &Executor{
		db:   e.db,
		opts: applyOptions(e.opts, opts),
	}
}

// Database returns the underlying *mongo.Database bound to this Executor.
func (e *Executor) Database() *mongo.Database {
	if e == nil {
		return nil
	}
	return e.db
}

// Query compiles and executes a read-only SELECT SQL statement.
func (e *Executor) Query(ctx context.Context, query string, args ...any) (*QueryResult, error) {
	if e == nil {
		return nil, ErrNilExecutor
	}
	plan, err := Compile(query, args...)
	if err != nil {
		return nil, err
	}
	return queryPlan(ctx, e.db, plan, e.opts)
}

// OpenCursor compiles and executes a read-only SELECT SQL statement and
// returns a streaming Cursor.
func (e *Executor) OpenCursor(ctx context.Context, query string, args ...any) (*Cursor, error) {
	if e == nil {
		return nil, ErrNilExecutor
	}
	plan, err := Compile(query, args...)
	if err != nil {
		return nil, err
	}
	return openPlanCursor(ctx, e.db, plan, e.opts)
}

// Exec compiles and executes a DML SQL statement (INSERT, UPSERT, UPDATE, DELETE).
func (e *Executor) Exec(ctx context.Context, query string, args ...any) (*ExecResult, error) {
	if e == nil {
		return nil, ErrNilExecutor
	}
	plan, err := Compile(query, args...)
	if err != nil {
		return nil, err
	}
	return execPlan(ctx, e.db, plan, e.opts)
}

// QueryPlan executes a pre-compiled SELECT Plan.
func (e *Executor) QueryPlan(ctx context.Context, plan *Plan) (*QueryResult, error) {
	if e == nil {
		return nil, ErrNilExecutor
	}
	return queryPlan(ctx, e.db, plan, e.opts)
}

// OpenPlanCursor executes a pre-compiled SELECT Plan and returns a streaming Cursor.
func (e *Executor) OpenPlanCursor(ctx context.Context, plan *Plan) (*Cursor, error) {
	if e == nil {
		return nil, ErrNilExecutor
	}
	return openPlanCursor(ctx, e.db, plan, e.opts)
}

// ExecPlan executes a pre-compiled DML Plan.
func (e *Executor) ExecPlan(ctx context.Context, plan *Plan) (*ExecResult, error) {
	if e == nil {
		return nil, ErrNilExecutor
	}
	return execPlan(ctx, e.db, plan, e.opts)
}
