# Changelog

All notable changes to this project will be documented in this file.

The format is based on [Keep a Changelog](https://keepachangelog.com/en/1.1.0/),
and this project adheres to [Semantic Versioning](https://semver.org/spec/v2.0.0.html).

## [Unreleased]

### Added

- **Phase 1 — Pure Go `mongosh` Core**:
  - Zero-CGO MongoDB connection layer powered by `go.mongodb.org/mongo-driver/v2` with URI/`mongodb+srv://`, SCRAM/X509 authentication, TLS, `directConnection`, `--nodb`, and `Ctrl+C` active query cancellation.
  - Embedded JavaScript engine powered by `github.com/dop251/goja` with `db.<collection>` dynamic proxy, BSON constructors (`ObjectId`, `ISODate`, `NumberInt`, `NumberLong`, `NumberDecimal`/`Decimal128`, `UUID`, `BinData`, `Timestamp`), and chained cursors (`.sort()`, `.skip()`, `.limit()`, `.projection()`, `.toArray()`, `.forEach()`, `.map()`, `.explain()`, etc.).
  - Shell command preprocessor supporting `show dbs|databases|collections|tables|users|roles|profile|log`, `use <db>`, `it` (20-document pagination), `cls`, `help`, and `exit`/`quit`.
  - Database, collection, replica set (`rs.*`), and sharding (`sh.*`) methods.
  - Interactive REPL powered by `github.com/ergochat/readline` with persistent history (`~/.mongo_go_history`), multi-line bracket/quote continuation, Tab completion for commands/databases/collections/methods, and topology-aware prompts (`rs0 [primary] db>`, `[mongos] db>`).
  - Colored pretty-printer and Extended JSON output modes (`--json=relaxed`, `--json=canonical`).
  - Scripting support via `--eval`, `-f`/`--file`, positional `.js` files, stdin piping, and `load()`.
