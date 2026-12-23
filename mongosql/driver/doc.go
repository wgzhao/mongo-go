// Package driver implements Go's standard database/sql/driver interface on top
// of github.com/wgzhao/mongo-go/mongosql.
//
// Importing this package registers the "mongogo" driver with database/sql:
//
//	import (
//		"database/sql"
//		_ "github.com/wgzhao/mongo-go/mongosql/driver"
//	)
//
//	db, err := sql.Open("mongogo", "mongodb://localhost:27017/mydb?readOnly=true&maxRows=1000")
//
// Alternatively, applications that already manage a *mongo.Database can wrap it
// directly without creating a second connection pool:
//
//	db := sql.OpenDB(driver.NewConnector(mongoDB, driver.WithReadOnly(true)))
//
// # DSN Query Parameters
//
// Standard MongoDB URI parameters are forwarded to mongo-driver/v2. The
// following driver-specific query parameters are parsed and stripped before
// passing the URI to mongo-driver/v2:
//
//   - database: database name fallback when the URI path does not specify one
//   - readOnly: "true" or "false" (default false) — reject DML writes
//   - allowDestructive: "true" or "false" (default false) — allow unguarded UPDATE/DELETE
//   - maxRows: integer (default 0, unlimited) — cap rows for SELECT without LIMIT
//   - starMode: "infer" (default) or "json" — how SELECT * determines columns
//   - schemaSampleSize: integer (default 100) — rows buffered to infer SELECT * columns
//
// # BSON to driver.Value Mapping
//
//   - string, bool, int64, float64, time.Time, nil -> native driver.Value
//   - bson.DateTime -> time.Time (UTC)
//   - bson.ObjectID -> 24-character hex string
//   - bson.Decimal128 -> canonical decimal string
//   - bson.Binary -> []byte
//   - bson.D, bson.M, bson.A -> relaxed Extended JSON string
package driver
