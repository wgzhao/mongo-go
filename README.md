<div align="center">

# mongo-go

[![badge](https://github.com/wgzhao/mongo-go/actions/workflows/ci.yml/badge.svg)](https://github.com/wgzhao/mongo-go/actions/workflows/ci.yml)
[![badge](https://img.shields.io/badge/Go-1.24%2B-00ADD8?logo=go&logoColor=white)](https://go.dev/)
[![badge](https://img.shields.io/badge/MongoDB-7%20%7C%208%20Tested-47A248?logo=mongodb&logoColor=white)](https://www.mongodb.com/)
[![badge](https://img.shields.io/badge/CGO-0%20Static%20Binary-2EA44F)](#installation)
[![badge](https://img.shields.io/badge/License-MIT-blue.svg)](LICENSE)
[![badge](https://img.shields.io/badge/SQL%20Playground-Live%20WASM-10B981?logo=webassembly&logoColor=white)](https://wgzhao.github.io/mongo-go/#playground)

**A pure Go, zero-CGO, single-binary MongoDB Shell — lightweight alternative to Node.js `mongosh`, with a built-in SQL-like query engine.**

[English](README.md) | [简体中文](README_zh.md)

</div>

## Why mongo-go?

The official `mongosh` ships with an embedded Node.js runtime, making it heavy to install on minimal Linux containers, Kubernetes debug pods, CI runners, and air-gapped bastion hosts—and slow on cold start.

**mongo-go** compiles into a **single ~17 MB static binary** (`CGO_ENABLED=0`) powered by `mongo-driver/v2` and the pure Go `goja` JavaScript engine. Drop it onto any Linux, macOS, or Windows machine and start querying MongoDB immediately with familiar `mongosh` syntax—or run standard SQL (`SELECT` / `GROUP BY` / `JOIN`) compiled straight into MongoDB Find queries and Aggregation Pipelines.

| Dimension | `mongo-go` | Official `mongosh` |
| --- | --- | --- |
| **Runtime & Distribution** | Single static Go binary (~17 MB, zero CGO) | Bundled Node.js + V8 runtime |
| **Cold Start** | Instant (milliseconds) | Noticeable Node.js startup overhead |
| **Containers & Bastion Hosts** | Copy one binary (`alpine` / `scratch` ready) | Heavy image layer or package install |
| **Query Language** | `mongosh`-compatible JS (`goja`) + built-in SQL engine | Full JavaScript / `mongosh` API |
| **Compatibility** | MongoDB 4.0+ supported (CI tested against MongoDB 7 & 8 Replica Set) | MongoDB 4.0+ (full official feature matrix) |

**Key Use Cases**:
- **DevOps & SREs**: Single binary for Alpine/Debian containers, Kubernetes pods, or air-gapped bastion hosts—no Node.js or shared library dependencies.
- **Backend Developers & DBAs**: Instant startup, colored output, Tab completion, cluster-aware prompts (`rs0 [primary] db>`), and ad-hoc SQL queries (`SELECT` / `GROUP BY` / `JOIN` / `EXPLAIN ANALYZE`).
- **CI/CD & Automation**: Run `--eval`, `-f script.js`, `--shell init.js`, or stdin pipelines with Extended JSON (`--json=relaxed` / `--json=canonical`) and deterministic exit codes.

## Features

- **Zero-CGO Single Binary**: Built on `go.mongodb.org/mongo-driver/v2` (`CGO_ENABLED=0`) for fast startup and simple cross-platform distribution.
- **Embedded JS & `mongosh` Compatibility**: Powered by `goja` with `db.<collection>` dynamic proxies, BSON helpers (`ObjectId`, `ISODate`, `Decimal128`, `Long`, `UUID`, `EJSON`), CRUD, aggregation, indexes, `rs.*`, and `sh.*`. See [mongosh compatibility differences](docs/mongosh-compat.md).
- **Built-in SQL-Like Query Engine**: Run `SELECT`, `WITH` CTEs, subqueries, `UNNEST`, `CASE WHEN`, scalar functions, `INSERT`/`ON CONFLICT` UPSERT, `UPDATE`, `DELETE`, `EXPLAIN`, `EXPLAIN ANALYZE`, `DESCRIBE`, and `SHOW INDEXES`, with `table`/`json`/`csv`/`tsv`/`markdown`/`vertical` formats (`\format`) and file export (`\out`). See [SQL Support Matrix](docs/sql-support.md) and [SQL Mode Guide](docs/guides/en/sql-migration.md).
- **Modern Interactive REPL**: Real-time JS/SQL syntax highlighting, context-aware Tab completion, redacted persistent history (`~/.mongo-go_history`, `\history`), external editor (`\e`), TTY pager (`PAGER` / `\pset pager`), first-run hints (`\hints`), and `Ctrl+C` query cancellation. See [REPL Productivity](docs/guides/en/repl-efficiency.md).
- **Live Monitoring & Runtime Switching**: Periodically replay read-only queries with diff highlighting via `\watch`, and atomically switch servers/databases via `\connect`. See [Continuous Observation](docs/guides/en/watch.md) and [Multi-Environment Switching](docs/guides/en/connect.md).
- **Scripting, Profiles & Shell Completion**: Supports `--eval`, `-f`, `--shell` init scripts, `--nodb`, no-plaintext connection profiles (`--profile`), `--slow-query`, and offline `mongo-go completion bash|zsh|fish`. See [Init Scripts & Automation](docs/guides/en/init-automation.md) and [Shell Completion](docs/guides/en/shell-completion.md).
- **Write Safety (`WriteGuard`)**: Session-level `--readonly`, `--dry-run` previews, interactive destructive confirmation, `--yes` for non-interactive runs, and a strict exit-code contract (`0/1/2/3/4`). See [Write Safety, Authentication & Profiles](docs/guides/en/safety-and-auth.md).

## Installation

### Prebuilt Binaries (Recommended)

Download the latest static archive for your platform (`linux/amd64`, `linux/arm64`, `darwin/amd64`, `darwin/arm64`, `windows/amd64`) from [GitHub Releases](https://github.com/wgzhao/mongo-go/releases) and place `mongo-go` (`mongo-go.exe` on Windows) in your `PATH`:

```bash
# Linux / macOS (replace version, OS, and arch as needed)
tar -xzf mongo-go_v0.9.0_linux_amd64.tar.gz
sudo mv mongo-go /usr/local/bin/
mongo-go --version
```

```powershell
# Windows (PowerShell)
Expand-Archive -Path .\mongo-go_v0.9.0_windows_amd64.zip -DestinationPath .\mongo-go
$env:Path += ";$PWD\mongo-go"
mongo-go.exe --version
```

Optional SHA-256 verification (download `checksums.txt` alongside the archive):

```bash
sha256sum -c --ignore-missing checksums.txt          # Linux / Git Bash / WSL
shasum -a 256 -c --ignore-missing checksums.txt      # macOS
```

### Build from Source

```bash
make build
make install
```

The resulting binary in `bin/mongo-go` is statically compiled with `CGO_ENABLED=0`.

## Quick Start

### Connecting to MongoDB

```bash
# Default localhost:27017/test
mongo-go

# Standard or SRV URI
mongo-go "mongodb://<host>:27017/<db>"
mongo-go "mongodb+srv://<cluster-host>/<db>" -u <user> -p

# mongosh-style flags (bare -p prompts interactively for password)
mongo-go --host <host> --port 27017 -u <user> -p --authenticationDatabase admin <db>

# TLS or offline --nodb mode
mongo-go --host <host> --tls --tlsCAFile <path-to-ca.pem>
mongo-go --nodb
```

> On first interactive startup, `mongo-go` prints a short five-line **First-run hints** guide once (remembered in `os.UserConfigDir()/mongo-go/seen-hints`). Run `\hints` anytime to view it again, or pass `--quiet` to suppress it. See [REPL Productivity](docs/guides/en/repl-efficiency.md).

### Interactive Usage

```javascript
// Switch databases & inspect collections
rs0 [primary] test> show dbs
rs0 [primary] test> use shop
rs0 [primary] shop> show collections

// CRUD operations & cursor chaining
rs0 [primary] shop> db.users.insertOne({ name: "Alice", age: 28, role: "admin", balance: Decimal128("120.50"), createdAt: ISODate() })
rs0 [primary] shop> db.users.find({ age: { $gt: 25 }, name: /^A/i }, { _id: 0, name: 1, age: 1 }).sort({ age: -1 }).limit(10)
rs0 [primary] shop> it
rs0 [primary] shop> db.users.updateOne({ name: "Alice" }, { $inc: { age: 1 } })
rs0 [primary] shop> db.users.deleteMany({ role: "guest" })

// Aggregation & indexes
rs0 [primary] shop> db.orders.aggregate([
...   { $match: { status: "paid" } },
...   { $group: { _id: "$userId", total: { $sum: "$amount" } } },
...   { $sort: { total: -1 } }
... ])
rs0 [primary] shop> db.users.createIndex({ name: 1 }, { unique: true })
```

### SQL-Like Queries

Run SQL queries directly in the shell, via `--eval`, or from `.sql` files. See [SQL Support Matrix](docs/sql-support.md), [SQL Mode Guide](docs/guides/en/sql-migration.md), and [Slow Query Troubleshooting](docs/guides/en/slow-query.md) for full syntax, three-valued `NULL` rules, `EXPLAIN ANALYZE` stats, and `DESCRIBE`/`SHOW INDEXES` details.

```sql
-- Filtering, sorting, grouping, and joins
SELECT name, age, role FROM users WHERE age >= 25 AND name LIKE 'A%' ORDER BY age DESC LIMIT 10;

SELECT dept, COUNT(*) AS cnt, AVG(salary) AS avg_sal
FROM employees WHERE active = true GROUP BY dept HAVING COUNT(*) >= 2 ORDER BY cnt DESC;

SELECT u.name, o.amount, o.status
FROM users u LEFT JOIN orders o ON u._id = o.userId
WHERE u.role = 'member' ORDER BY o.amount DESC;

-- UNNEST arrays & WITH CTEs
SELECT o.id, item.sku, SUM(item.qty) AS total_qty
FROM orders o CROSS JOIN UNNEST(o.items) AS item GROUP BY o.id, item.sku;

WITH paid AS (SELECT userId, SUM(amount) AS total FROM orders WHERE status = 'paid' GROUP BY userId)
SELECT u.name, p.total FROM users u LEFT JOIN paid p ON u._id = p.userId;

-- Inspect execution plan & live execution stats (EXPLAIN works in --nodb too)
EXPLAIN SELECT dept, COUNT(*) AS cnt FROM employees GROUP BY dept;
EXPLAIN ANALYZE SELECT name, age FROM users WHERE age >= 25;

-- DML (INSERT, ON CONFLICT UPSERT, UPDATE, DELETE) & schema/index inspection
INSERT INTO users (_id, name, visits) VALUES (1, 'Alice', 1)
ON CONFLICT (_id) DO UPDATE SET name = EXCLUDED.name, visits = visits + 1;
UPDATE users SET age = age + 1 WHERE _id = ObjectId('656565656565656565656565');
DELETE FROM users WHERE age < 18;

DESCRIBE users LIMIT 200;
SHOW INDEXES FROM users;

-- Switch output format & export pure data
\format csv
\out users.csv
SELECT name, dept FROM users ORDER BY _id;
\out
\format table
```

### Scripting & Automation

```bash
# Evaluate an expression or emit Extended JSON
mongo-go mydb --quiet --eval 'db.users.countDocuments({ active: true })'
mongo-go mydb --quiet --json=relaxed --eval 'db.users.find().limit(5)'

# Run script files or pipe from stdin
mongo-go mydb -f seed.js -f verify.js
echo 'db.users.findOne()' | mongo-go mydb --quiet

# Run an init script (or --eval), then enter the REPL on the same connection & context
mongo-go mydb --shell init.js
mongo-go --nodb --shell --eval '\connect mongodb://localhost:27017/shop; use shop'
```

For multi-step init `\connect`, leftover `\out` handling, `--readonly`/`--dry-run` exit codes, and non-TTY behavior, see [Init Scripts & Automation](docs/guides/en/init-automation.md).

### Interactive Shell Commands

| Command / Feature | Purpose | Detailed Guide |
| --- | --- | --- |
| `\watch [--diff\|--no-diff\|--diff-only] [interval] [count]` | Re-run the last read-only query periodically with optional TTY change highlighting | [Continuous Observation](docs/guides/en/watch.md) |
| `\connect [<mongodb-uri>]` | Atomically switch server/database at runtime or print redacted connection summary | [Multi-Environment Switching](docs/guides/en/connect.md) |
| `\e` | Edit the current (or multi-line) REPL buffer in `$VISUAL` / `$EDITOR` | [REPL Productivity](docs/guides/en/repl-efficiency.md) |
| `\history [n\|clear]` | View or clear redacted persistent history (`~/.mongo-go_history`, `--no-history`) | [REPL Productivity](docs/guides/en/repl-efficiency.md) |
| `\pset pager [on\|off\|always\|default\|<cmd>]` | Control TTY output paging (`PAGER`, defaults to `less -SR`) | [REPL Productivity](docs/guides/en/repl-efficiency.md) |
| `Tab` completion | Context-aware completion for meta commands, SQL, JS, DBs, collections, and fields | [REPL Productivity](docs/guides/en/repl-efficiency.md) |
| `\? [topic]` / `help("<topic>")` / `\hints` | Topic-scoped help (`sql`, `watch`, `connect`, `shell`, ...) and first-run guide | [REPL Productivity](docs/guides/en/repl-efficiency.md) |

## Task Guides

Step-by-step, copyable guides for common operational tasks:

- [Slow Query Troubleshooting](docs/guides/en/slow-query.md) — `EXPLAIN ANALYZE SELECT` columns, `\format json` fields, `COLLSCAN` advice, and `\watch --diff`.
- [Continuous Observation with `\watch`](docs/guides/en/watch.md) — interval/count, TTY diff highlighting and `--diff-only`, non-TTY count, `\out` exports, and machine-readable formats.
- [Init Scripts & Automation](docs/guides/en/init-automation.md) — `--shell init.js` vs `--eval`, failure exit codes, init `\connect`, leftover `\out`, `--readonly`, and `--no-history`.
- [Multi-Environment Switching (`\connect`)](docs/guides/en/connect.md) — runtime URI switching, failure preservation, TLS URI precedence, redaction, and `\watch` reset.
- [SQL Mode: Getting Started & Migration](docs/guides/en/sql-migration.md) — mysql/psql-style queries, three-valued `NULL` semantics, equality `JOIN` limits, `DESCRIBE`/`SHOW INDEXES`, and [SQL Support Matrix](docs/sql-support.md).
- [REPL Productivity](docs/guides/en/repl-efficiency.md) — Tab completion coverage/cache/sampling, history, `\e`, `\hints`, `\?`, pager, and [mongosh compatibility](docs/mongosh-compat.md).
- [Shell Completion Installation & Troubleshooting](docs/guides/en/shell-completion.md) — `mongo-go completion bash|zsh|fish` temporary/persistent installs, outer vs REPL completion, and fixes.
- [Write Safety, Authentication & Profiles](docs/guides/en/safety-and-auth.md) — `WriteGuard` (`--readonly`, `--dry-run`, `--yes`), server command allowlist, exit codes, password priority, no-plaintext profiles, and redaction boundaries.

Reference docs: [SQL Support Matrix](docs/sql-support.md) · [mongosh Compatibility Differences](docs/mongosh-compat.md) · Chinese guides: [任务指南](README_zh.md#任务指南).

## Write Safety & Authentication

`WriteGuard` enforces a single session-level policy across JS, SQL, and raw commands (priority: `--readonly` > `--dry-run` > destructive confirmation (`--yes` / REPL) > execute):

- **`--readonly`**: client-side guard blocking all writes, destructive ops, and unknown commands (exit `3`).
- **`--dry-run`**: previews writes on stderr without executing, including SQL `(matched: N)` estimates (exit `4` if any write was previewed).
- **Destructive confirmation**: prompts in the interactive REPL; non-REPL runs require `--yes` (otherwise exit `3`).
- **Exit codes**: `0` success · `1` query/syntax/runtime/missing-password error · `2` CLI usage error · `3` safety refusal · `4` `--dry-run` write previewed.
- **Profiles & passwords**: password resolution order is `-p <value>` > bare `-p` (interactive prompt on stderr with no echo, never falls back to env) > saved encrypted profile password > `MONGO_GO_PASSWORD` > TTY prompt. `--save-profile` strips passwords by default; pass `--save-password` to store a machine-bound encrypted password (`AES-256-GCM`) in `profiles.json`.

See [Write Safety, Authentication & Profiles](docs/guides/en/safety-and-auth.md) for the full allowlist, destructive operation matrix, `-p ... -- script.js` syntax, and credential redaction boundaries.

## CLI Options

| Flag | Description | Default |
| --- | --- | --- |
| `--host` / `--port` | MongoDB server hostname and port | `localhost` / `27017` |
| `-u, --username` / `-p, --password` | Auth credentials (bare `-p` prompts interactively; falls back to `MONGO_GO_PASSWORD` when omitted) | |
| `--authenticationDatabase` | Auth database (`authSource`) | `admin` (when `-u` is set) |
| `--authenticationMechanism` | Auth mechanism (`SCRAM-SHA-256`, `SCRAM-SHA-1`, `X509`, etc.) | |
| `--directConnection` | Force direct connection to a single host | `true` for single-host seeds |
| `--tls` / `--tlsCAFile` / `--tlsCertificateKeyFile` | Enable TLS and specify CA or client PEM files | `false` |
| `--tlsAllowInvalidCertificates` / `--tlsAllowInvalidHostnames` | Bypass TLS certificate or hostname validation | `false` |
| `--eval` / `-f, --file` | Evaluate JS/SQL expression(s) or execute script file(s) (repeatable) | |
| `--shell` | Execute `--eval` / script file(s), then enter the interactive REPL on the same session | `false` |
| `--quiet` / `--nodb` | Suppress startup banner & first-run hints / start without connecting | `false` |
| `--json[=mode]` | Output Extended JSON (`relaxed` or `canonical`) | |
| `--no-color` / `--no-history` | Disable ANSI colors (also `NO_COLOR`) / disable persistent history (`MONGO_GO_HISTORY`) | `false` |
| `--profile` / `--save-profile` / `--save-password` / `--list-profiles` / `--delete-profile` | Manage saved connection profiles (never stores plaintext passwords; `--save-password` opts into machine-bound encryption) | |
| `--config` | Path to profiles JSON file (also `MONGO_GO_CONFIG`) | `~/.mongo-go/profiles.json` |
| `--timeout` / `--connect-timeout` | Per-operation timeout / initial connection timeout | `30s` / `10s` |
| `--slow-query` | Warn when a query takes at least this duration (e.g. `500ms`, `1s`) | `0` (disabled) |
| `--max-rows` | Default row cap for SQL `SELECT` without `LIMIT` (`0` = unlimited) | `1000` (REPL) / `0` (non-REPL) |
| `--readonly` / `--dry-run` / `-y, --yes` | Client-side write protection, dry-run preview, and non-interactive destructive confirmation | `false` |
| `-v, --version` / `-h, --help` | Show version or help message | |

### Shell Completion

Generate offline outer-shell completion scripts for `bash`, `zsh`, or `fish` (separate from the REPL's built-in Tab completion):

```bash
source <(mongo-go completion bash)     # bash (current shell)
source <(mongo-go completion zsh)      # zsh (after compinit)
mongo-go completion fish | source      # fish (current shell)
```

For persistent install paths and troubleshooting, see [Shell Completion Installation & Troubleshooting](docs/guides/en/shell-completion.md).

## Supported Shell API

Use `help()` or `\?` in the shell (and `help("<topic>")` for `sql`, `find`, `format`, `crud`, `index`, `describe`, `cluster`, `connect`, `watch`, `shell`, `pset`) for inline usage and examples.

- **Shell Commands**: `show dbs|databases|collections|tables|indexes|users|roles|profile|log`, `DESCRIBE` / `DESC` / `\d <coll> [LIMIT n]`, `SHOW INDEXES [FROM|ON] <coll>`, `use <db>`, `it`, `cls`, `help` / `help("<topic>")`, `exit`, `quit`, `\format [table|json|csv|tsv|markdown|vertical]`, `\limit [N|off]`, `\timing [on|off]`, `\out [file]` / `\o [file]`, `\pset [pager ...]`, `\sql`, `\watch [--diff|--no-diff|--diff-only] [interval] [count]`, `\connect [<mongodb-uri>]`, `\history [n|clear]`, `\e`, `\hints`, `\? [topic]`
- **SQL Queries**: `WITH` CTEs, `SELECT [DISTINCT]`, `FROM` / derived tables, `INNER JOIN` / `LEFT JOIN`, `UNNEST` (`WITH ORDINALITY` / `WITH OFFSET`), `WHERE` (`IN`, `BETWEEN`, `LIKE`/`ILIKE` + `ESCAPE`, `IS NULL`), `CASE WHEN`, string/date/null/math scalar functions, `GROUP BY`, `HAVING`, `COUNT`/`SUM`/`AVG`/`MIN`/`MAX`, `ORDER BY`, `LIMIT`/`OFFSET`, `INSERT` (`ON CONFLICT`), `UPDATE`, `DELETE`, `EXPLAIN`, `EXPLAIN ANALYZE`
- **Global Helpers**: `ObjectId` (`new ObjectId()`, `ObjectId.isValid()`), `ISODate`, `NumberInt`, `NumberLong`/`Long`, `NumberDecimal`/`Decimal128`, `EJSON` (`stringify`/`parse`), `UUID`, `BinData`, `Timestamp`, `print`, `printjson`, `sleep`, `load`, `pwd`, `ls`, `cat`, `version`
- **Database (`db.*`)**: `getName`, `getMongo` (`getDB`, `getDBNames`), `getSiblingDB`, `getCollection`, `getCollectionNames`, `getCollectionInfos`, `createCollection`, `dropDatabase`, `runCommand`, `adminCommand`, `stats`, `version`, `serverStatus`, `hostInfo`, `hello`, `currentOp`, `killOp`, `getProfilingStatus`, `setProfilingLevel`, `getUsers`, `createUser`, `dropUser`
- **Collection (`db.<coll>.*`)**: `find`, `findOne`, `insertOne`, `insertMany`, `insert`, `save`, `updateOne`, `updateMany`, `update`, `replaceOne`, `deleteOne`, `deleteMany`, `remove`, `findOneAndUpdate`, `findOneAndReplace`, `findOneAndDelete`, `bulkWrite`, `initializeOrderedBulkOp`, `initializeUnorderedBulkOp`, `countDocuments`, `count`, `estimatedDocumentCount`, `distinct`, `aggregate`, `mapReduce`, `createIndex`, `createIndexes`, `getIndexes`, `dropIndex`, `dropIndexes`, `drop`, `stats`, `dataSize`, `storageSize`, `totalIndexSize`, `totalSize`, `isCapped`, `validate`, `renameCollection`
- **Cursor**: `sort`, `limit`, `skip`, `projection`, `batchSize`, `hint`, `comment`, `maxTimeMS`, `pretty`, `toArray`, `count`, `hasNext`, `next`, `forEach`, `map`, `explain`
- **Cluster**: `rs.status()`, `rs.conf()`, `rs.hello()`, `rs.isMaster()`, `sh.status()`, `sh.getBalancerState()`, `sh.isBalancerRunning()`

## Project Structure

```text
mongo-go/
├── cmd/mongo-go/       # CLI entrypoint & end-to-end CLI tests
├── docs/               # SQL support matrix, mongosh compat, WASM playground & task guides
│   └── guides/         # Bilingual task guides (en/ and zh/)
├── internal/
│   ├── bsonconv/       # JS <-> BSON conversion & BSON shell constructors
│   ├── client/         # MongoDB driver v2 session, TLS, auth & prompt state
│   ├── completion/     # Outer-shell completion script generator (bash/zsh/fish)
│   ├── config/         # mongosh-compatible CLI flag & URI parser
│   ├── engine/         # Goja JS runtime, shell preprocessor, db/collection/cursor/rs/sh
│   ├── output/         # Colored pretty-printer, Extended JSON & ASCII table formatter
│   ├── repl/           # Readline REPL, multi-line input & Tab completion
│   └── sql/            # Zero-dependency SQL lexer, parser & MongoDB compiler
└── Makefile
```

## Contributing

Contributions are welcome! Please read [CONTRIBUTING.md](CONTRIBUTING.md) before opening a pull request.

## License

This project is licensed under the [MIT License](LICENSE).
