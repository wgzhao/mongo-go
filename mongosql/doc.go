// Package mongosql provides an embedded SQL-to-MongoDB compiler and execution
// engine for Go applications.
//
// It compiles a rich subset of SQL (SELECT, JOIN, WITH CTEs, derived tables,
// IN subqueries, GROUP BY/HAVING, scalar/aggregate functions, INSERT,
// INSERT ... ON CONFLICT upsert, UPDATE, and DELETE) into native MongoDB Find,
// Aggregate, and DML plans using only the official MongoDB Go Driver v2, with
// zero terminal, REPL, or JavaScript runtime dependencies.
//
// Parameter placeholders follow standard Go SQL conventions: both positional
// placeholders (?) and numbered placeholders ($1, $2, ...) are supported
// (mixing both styles in the same statement is rejected).
//
// Offline compilation and plan inspection require no database connection:
//
//	plan, err := mongosql.Compile("SELECT name, age FROM users WHERE age >= ? LIMIT ?", 18, 10)
//	explain, err := mongosql.Explain("SELECT name FROM users WHERE status = $1", "active")
//
// For execution against a *mongo.Database, callers can use either the package-level
// functions (Query, Exec, OpenCursor) or a reusable Executor:
//
//	exec := mongosql.New(db, mongosql.WithReadOnly(true), mongosql.WithMaxRows(1000))
//	res, err := exec.Query(ctx, "SELECT name, age FROM users WHERE age >= ?", 18)
package mongosql
