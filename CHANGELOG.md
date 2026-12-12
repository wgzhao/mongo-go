# Changelog

All notable changes to this project will be documented in this file.

The format is based on [Keep a Changelog](https://keepachangelog.com/en/1.1.0/),
and this project adheres to [Semantic Versioning](https://semver.org/spec/v2.0.0.html).

## [Unreleased]

## [0.3.0] - 2026-12-12

### Highlights

- **SQL DML Support (`INSERT`, `UPDATE`, `DELETE`)**: Write, modify, and delete MongoDB documents using familiar SQL statements directly in the shell, protected by a default no-`WHERE` safety guard and smart `_id` `ObjectId` auto-coercion.

### Added

- **SQL DML Statements (`internal/sql/`, `internal/engine/`)**:
  - `INSERT INTO <coll> (col1, ...) VALUES (...), (...)`: Supports single-row (`insertOne`) and multi-row (`insertMany`) inserts, nested dotted paths (e.g. `profile.city`), and `ObjectId()` / `ISODate()` literal constructors.
  - `UPDATE <coll> SET col = val, count = count + 1 WHERE ...`: Compiles literal assignments to `$set` and `col = col +/- <number>` arithmetic to `$inc` via `updateMany`.
  - `DELETE FROM <coll> WHERE ...`: Compiles filtered deletes to `deleteMany`.
  - `EXPLAIN INSERT / UPDATE / DELETE`: Prints copy-pasteable `mongosh` write commands (`insertOne`, `insertMany`, `updateMany`, `deleteMany`) without executing them (also works offline in `--nodb` mode).
- **Default No-`WHERE` Safety Guard**:
  - Blocks `UPDATE` and `DELETE` statements without a `WHERE` clause by default to prevent accidental full-collection modifications or deletions.
  - Explicit full-collection operations remain possible with `WHERE 1 = 1` or `WHERE true`.
- **Smart `WHERE _id` `ObjectId` Auto-Coercion & Warning**:
  - Automatically converts bare 24-character hex strings in `WHERE _id` (and `._id`) predicates (`=`, `!=`, `IN`, `NOT IN`) to `bson.ObjectID`, printing a warning after the query result (or to `stderr` in `--json=relaxed|canonical` mode) reminding users to wrap with `ObjectId('...')`.
  - Leaves non-24-hex strings, numeric `_id`s, non-`_id` fields, and explicit `ObjectId('...')` untouched with zero warnings.
- **REPL & Docs**:
  - Updated `help`, Tab completion (`INSERT`, `UPDATE`, `DELETE`), and SQL DML / `ObjectId` examples in `README.md` and `README_zh.md`.

## [0.2.0] - 2026-12-12

### Highlights

- **Built-in SQL-Like Query Engine (`internal/sql/`)**: Query MongoDB collections directly with standard SQL (`SELECT` / `EXPLAIN SELECT`) right inside the shell—zero external parser dependencies, still a single zero-CGO static binary.

### Added

- **SQL Lexer, Parser & Compiler (`internal/sql/`)**:
  - Supports `SELECT [DISTINCT]`, `FROM <coll> [[AS] alias]`, `WHERE` (`AND` / `OR` / `NOT`, parentheses, `=` / `!=` / `<>` / `<` / `<=` / `>` / `>=`, `[NOT] IN`, `[NOT] BETWEEN`, `[NOT] LIKE` / `ILIKE`, `IS [NOT] NULL`), `ORDER BY [ASC|DESC]`, `LIMIT` / `OFFSET` (including `LIMIT offset, count`).
  - Compiles simple queries directly to MongoDB `Find` (`Filter`, `Projection`, `Sort`, `Skip`, `Limit`).
  - Compiles `GROUP BY`, `HAVING`, and aggregate functions (`COUNT(*)`, `COUNT(col)`, `COUNT(DISTINCT col)`, `SUM`, `AVG`, `MIN`, `MAX`) into Aggregation Pipelines.
  - Compiles `INNER JOIN` and `LEFT [OUTER] JOIN ... ON` into `$lookup` + `$unwind`.
  - Supports `EXPLAIN SELECT ...` to print copy-pasteable `db.<coll>.find(...)` / `db.<coll>.aggregate([...])` commands (also works offline in `--nodb` mode).
- **Table & JSON Result Views (`internal/output/table.go`)**:
  - Aligned ASCII table view with CJK display-width calculation, nested dotted field path lookup, BSON scalar formatting, and `(N rows)` footer.
  - Switch views interactively with `\format table` / `\format json` (or `\sql table|json`); automatically emits Extended JSON when `--json=relaxed` or `--json=canonical` is enabled.
- **REPL & Docs**:
  - Direct `SELECT ...` / `EXPLAIN SELECT ...` execution in interactive, `--eval`, stdin pipe, and multi-statement lines, plus updated `help` and Tab completion.
  - Added prebuilt binary download & SHA-256 verification instructions and SQL query examples to `README.md` and `README_zh.md`.
  - Automated GitHub Release notes extraction from `CHANGELOG.md`.

## [0.1.0] - 2026-12-12

### Added

- **Phase 1 — Pure Go `mongosh` Core**:
  - Zero-CGO MongoDB connection layer powered by `go.mongodb.org/mongo-driver/v2` with URI/`mongodb+srv://`, SCRAM/X509 authentication, TLS, `directConnection`, `--nodb`, and `Ctrl+C` active query cancellation.
  - Embedded JavaScript engine powered by `github.com/dop251/goja` with `db.<collection>` dynamic proxy, BSON constructors (`ObjectId`, `ISODate`, `NumberInt`, `NumberLong`/`Long`, `NumberDecimal`/`Decimal128`, `UUID`, `BinData`, `Timestamp`), and chained cursors (`.sort()`, `.skip()`, `.limit()`, `.projection()`, `.toArray()`, `.forEach()`, `.map()`, `.explain()`, etc.).
  - Shell command preprocessor supporting `show dbs|databases|collections|tables|users|roles|profile|log`, `use <db>`, `it` (20-document pagination), `cls`, `help`, and `exit`/`quit`.
  - Database, collection, replica set (`rs.*`), and sharding (`sh.*`) methods.
  - Interactive REPL powered by `github.com/ergochat/readline` with persistent history (`~/.mongo_go_history`), multi-line bracket/quote continuation, Tab completion for commands/databases/collections/methods, and topology-aware prompts (`rs0 [primary] db>`, `[mongos] db>`).
  - Colored pretty-printer and Extended JSON output modes (`--json=relaxed`, `--json=canonical`).
  - Scripting support via `--eval`, `-f`/`--file`, positional `.js` files, stdin piping, and `load()`.
- **CI & Automated Release**:
  - GitHub Actions CI covering unit tests (`-race`), `go vet`, MongoDB 7 & 8 single-node replica set integration tests, and 5-target cross-platform builds.
  - Automated tag-triggered release workflow publishing static binaries and SHA-256 checksums.

### Fixed

- Preserved exact 64-bit integer precision in `NumberLong`/`Long` string parsing and BSON-to-JS conversion.
- Aligned `ObjectId.toString()` / `toHexString()` / `valueOf()` with `mongosh` bare 24-char hex output and added `ObjectId.isValid()`.
- Respected cursor offset in `forEach()`, `map()`, and `toArray()`, and forwarded `hint`, `maxTimeMS`, `comment`, and `batchSize` in `cursor.explain()`.
- Propagated `quit(n)` / `exit(n)` exit codes through the engine and CLI entrypoint.
- Supported multiple semicolon-separated statements containing shell commands on a single line.
- Made internal BSON wrapper markers non-enumerable and added `toJSON()` on wrapped BSON values.
- Improved `maxTimeMS` timeout error messaging and padded relaxed Extended JSON `$date` timestamps to 3-digit milliseconds (`.000Z`).
