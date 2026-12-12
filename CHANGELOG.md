# Changelog

All notable changes to this project will be documented in this file.

The format is based on [Keep a Changelog](https://keepachangelog.com/en/1.1.0/),
and this project adheres to [Semantic Versioning](https://semver.org/spec/v2.0.0.html).

## [Unreleased]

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
