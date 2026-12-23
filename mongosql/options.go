package mongosql

import "errors"

var (
	// ErrReadOnly is returned when a DML write statement is executed with WithReadOnly(true).
	ErrReadOnly = errors.New("mongosql: write operation rejected in read-only mode")

	// ErrDestructiveWrite is returned when an UPDATE or DELETE without a restrictive
	// WHERE clause is executed without WithAllowDestructive(true).
	ErrDestructiveWrite = errors.New("mongosql: destructive write rejected (missing or tautological WHERE clause); pass WithAllowDestructive(true) to allow")

	// ErrNotQuery is returned when a DML statement is passed to Query or OpenCursor.
	ErrNotQuery = errors.New("mongosql: statement is not a SELECT query; use Exec instead")

	// ErrNotDML is returned when a SELECT statement is passed to Exec.
	ErrNotDML = errors.New("mongosql: statement is a SELECT query; use Query or OpenCursor instead")

	// ErrNilDatabase is returned when a nil *mongo.Database is supplied.
	ErrNilDatabase = errors.New("mongosql: database must not be nil")

	// ErrNilPlan is returned when a nil *Plan is supplied.
	ErrNilPlan = errors.New("mongosql: plan must not be nil")
)

type execOptions struct {
	readOnly         bool
	allowDestructive bool
	maxRows          int64
}

// Option configures execution-time safety guardrails and query behavior.
type Option func(*execOptions)

// WithReadOnly rejects INSERT, UPSERT, UPDATE, and DELETE statements with ErrReadOnly.
func WithReadOnly(v bool) Option {
	return func(o *execOptions) {
		o.readOnly = v
	}
}

// WithAllowDestructive controls whether UPDATE/DELETE statements without a
// restrictive WHERE clause (or with a tautological WHERE such as 1=1) are allowed.
// By default destructive writes are rejected with ErrDestructiveWrite.
func WithAllowDestructive(v bool) Option {
	return func(o *execOptions) {
		o.allowDestructive = v
	}
}

// WithMaxRows caps the number of returned rows when a SELECT query does not
// specify an explicit LIMIT clause. Values <= 0 disable the cap.
func WithMaxRows(n int64) Option {
	return func(o *execOptions) {
		o.maxRows = n
	}
}

func applyOptions(base execOptions, opts []Option) execOptions {
	for _, opt := range opts {
		if opt != nil {
			opt(&base)
		}
	}
	return base
}
