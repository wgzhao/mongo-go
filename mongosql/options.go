package mongosql

import (
	"errors"

	"github.com/wgzhao/mongo-go/internal/sqlexec"
)

var (
	// ErrReadOnly is returned when a DML write statement is executed with WithReadOnly(true).
	ErrReadOnly = sqlexec.ErrReadOnly

	// ErrDestructiveWrite is returned when an UPDATE or DELETE without a restrictive
	// WHERE clause is executed without WithAllowDestructive(true).
	ErrDestructiveWrite = sqlexec.ErrDestructiveWrite

	// ErrNotQuery is returned when a DML statement is passed to Query or OpenCursor.
	ErrNotQuery = sqlexec.ErrNotQuery

	// ErrNotDML is returned when a SELECT statement is passed to Exec.
	ErrNotDML = sqlexec.ErrNotDML

	// ErrNilDatabase is returned when a nil *mongo.Database is supplied.
	ErrNilDatabase = sqlexec.ErrNilDatabase

	// ErrNilPlan is returned when a nil *Plan is supplied.
	ErrNilPlan = sqlexec.ErrNilPlan

	// ErrNilExecutor is returned when a method is called on a nil *Executor.
	ErrNilExecutor = errors.New("mongosql: executor must not be nil")
)

// Option configures execution-time safety guardrails and query behavior.
type Option func(*sqlexec.Options)

// WithReadOnly rejects INSERT, UPSERT, UPDATE, and DELETE statements with ErrReadOnly.
func WithReadOnly(v bool) Option {
	return func(o *sqlexec.Options) {
		o.ReadOnly = v
	}
}

// WithAllowDestructive controls whether UPDATE/DELETE statements without a
// restrictive WHERE clause (or with a tautological WHERE such as 1=1) are allowed.
// By default destructive writes are rejected with ErrDestructiveWrite.
func WithAllowDestructive(v bool) Option {
	return func(o *sqlexec.Options) {
		o.AllowDestructive = v
	}
}

// WithMaxRows caps the number of returned rows when a SELECT query does not
// specify an explicit LIMIT clause. Values <= 0 disable the cap.
func WithMaxRows(n int64) Option {
	return func(o *sqlexec.Options) {
		o.MaxRows = n
	}
}

func applyOptions(base sqlexec.Options, opts []Option) sqlexec.Options {
	for _, opt := range opts {
		if opt != nil {
			opt(&base)
		}
	}
	return base
}
