<div align="center">

# mongo-go

[![badge](https://github.com/wgzhao/mongo-go/actions/workflows/ci.yml/badge.svg)](https://github.com/wgzhao/mongo-go/actions/workflows/ci.yml)
[![GitHub Downloads](https://img.shields.io/github/downloads/wgzhao/mongo-go/total?logo=github)](https://github.com/wgzhao/mongo-go/releases)
[![badge](https://img.shields.io/badge/Go-1.24%2B-00ADD8?logo=go&logoColor=white)](https://go.dev/)
[![Go Reference](https://pkg.go.dev/badge/github.com/wgzhao/mongo-go/mongosql.svg)](https://pkg.go.dev/github.com/wgzhao/mongo-go/mongosql)
[![badge](https://img.shields.io/badge/MongoDB-7%20%7C%208%20Tested-47A248?logo=mongodb&logoColor=white)](https://www.mongodb.com/)
[![badge](https://img.shields.io/badge/CGO-0%20Static%20Binary-2EA44F)](#installation)
[![badge](https://img.shields.io/badge/License-MIT-blue.svg)](LICENSE)
[![badge](https://img.shields.io/badge/SQL%20Playground-Live%20WASM-10B981?logo=webassembly&logoColor=white)](https://wgzhao.github.io/mongo-go/#playground)

**A pure Go, zero-CGO, single-binary MongoDB Shell — lightweight alternative to Node.js `mongosh`, with a built-in SQL-like query engine.**

[English](README.md) | [简体中文](README_zh.md)

![mongo-go SQL query demo](site/assets/demo.gif)

</div>

## Why mongo-go?

The official `mongosh` bundles a full Node.js runtime, making it heavy for minimal Linux containers, Kubernetes debug pods, CI runners, and air-gapped bastion hosts—with noticeable cold-start latency.

**mongo-go** compiles into a **single ~17 MB static binary** (`CGO_ENABLED=0`) powered by `mongo-driver/v2` and the pure Go `goja` JavaScript engine. Drop it onto Linux, macOS, or Windows and query MongoDB immediately with `mongosh` syntax or standard SQL (`SELECT` / `GROUP BY` / `JOIN` / `EXPLAIN ANALYZE`).

| Dimension | `mongo-go` | Official `mongosh` |
| --- | --- | --- |
| **Distribution** | Single static Go binary (~17 MB, zero CGO) | Bundled Node.js + V8 runtime |
| **Cold Start** | Instant (milliseconds) | Noticeable Node.js startup overhead |
| **Containers & Bastions** | Copy one binary (`alpine` / `scratch` ready) | Heavy image layer or package install |
| **Query Language** | `mongosh`-compatible JS (`goja`) + built-in SQL engine | Full JavaScript / `mongosh` API |
| **Compatibility** | MongoDB 4.0+ (CI tested on MongoDB 7 & 8 Replica Set) | MongoDB 4.0+ (full official feature matrix) |

## Highlights

- **`mongosh`-Compatible JS**: `db.<coll>` CRUD, aggregation, indexes, `rs.*`/`sh.*`, and BSON helpers (`ObjectId`, `ISODate`, `Decimal128`, `Long`, `UUID`, `EJSON`).
- **Built-in SQL Engine**: `SELECT`, `WITH` CTEs, `JOIN`, `UNNEST`, `INSERT`/`ON CONFLICT`, `UPDATE`, `DELETE`, `EXPLAIN ANALYZE`, `DESCRIBE`, and `SHOW INDEXES`, with `table`/`json`/`csv`/`tsv`/`markdown`/`vertical` output (`\format`) and file export (`\out`).
- **Modern Interactive REPL**: JS/SQL syntax highlighting, context-aware Tab completion, redacted history (`\history`), external editor (`\e`), TTY pager (`\pset pager`), live diff polling (`\watch --diff`), and runtime switching (`\connect`).
- **Write Safety & Auth**: Session-level `--readonly` and `--dry-run` guards, destructive confirmation (`--yes` for scripts), deterministic exit codes (`0/1/2/3/4`), and connection profiles (`--profile`, optional machine-bound encrypted `--save-password`).
- **Automation Ready**: `--eval`, `-f script.js`, `--shell init.js`, stdin pipelines, Extended JSON (`--json`), and offline `completion bash|zsh|fish`.

## Installation

### Prebuilt Binaries (Recommended)

Download the static archive for your platform (`linux/amd64`, `linux/arm64`, `darwin/amd64`, `darwin/arm64`, `windows/amd64`) from [GitHub Releases](https://github.com/wgzhao/mongo-go/releases) and place `mongo-go` in your `PATH`:

```bash
# Linux (Debian / Ubuntu)
sudo apt install ./mongo-go_0.9.0_amd64.deb

# Linux (RHEL / CentOS / Fedora)
sudo dnf install ./mongo-go-0.9.0-1.x86_64.rpm

# Linux / macOS tarball (replace version, OS, and arch as needed)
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

Optional SHA-256 verification with `checksums.txt`: `sha256sum -c --ignore-missing checksums.txt` (Linux) or `shasum -a 256 -c --ignore-missing checksums.txt` (macOS).

### Build from Source

```bash
make build   # produces CGO_ENABLED=0 static binary at bin/mongo-go
make install
```

## Quick Start

### Connecting, Profiles & Safety

```bash
# Connect via default localhost, URI, or mongosh-style flags (bare -p prompts on stderr with no echo)
mongo-go
mongo-go "mongodb+srv://<cluster-host>/<db>" -u <user> -p
mongo-go --host <host> --port 27017 -u <user> -p --authenticationDatabase admin <db>

# Save reusable profiles (strips passwords by default; add --save-password for machine-bound AES-256-GCM)
mongo-go --host <host> -u <user> --authenticationDatabase admin --save-profile prod --save-password
mongo-go --profile prod --readonly
```

Run `mongo-go --help` for all CLI flags, environment variables, and exit codes.

### Interactive Shell & SQL

```javascript
rs0 [primary] test> use shop
rs0 [primary] shop> db.users.find({ age: { $gt: 25 } }, { _id: 0, name: 1, age: 1 }).sort({ age: -1 }).limit(10)
rs0 [primary] shop> db.orders.aggregate([{ $match: { status: "paid" } }, { $group: { _id: "$userId", total: { $sum: "$amount" } } }])
```

```sql
-- Standard SQL compiled to MongoDB Find / Aggregation Pipelines
SELECT u.name, COUNT(*) AS orders, SUM(o.amount) AS total
FROM users u LEFT JOIN orders o ON u._id = o.userId
WHERE u.active = true GROUP BY u.name ORDER BY total DESC LIMIT 10;

EXPLAIN ANALYZE SELECT name, age FROM users WHERE age >= 25;
DESCRIBE users LIMIT 200;
```

Use `help()` or `\? [topic]` inside the shell for inline command and API reference (and `\hints` to replay first-run tips).

### Scripting & Shell Completion

```bash
# Non-interactive evaluation, Extended JSON, scripts, and init + REPL
mongo-go mydb --quiet --json=relaxed --eval 'db.users.find().limit(5)'
mongo-go mydb --dry-run --eval 'DELETE FROM users WHERE age < 18;'
mongo-go mydb --shell init.js

# Outer-shell completion (bash / zsh / fish)
source <(mongo-go completion bash)     # or: zsh / fish | source
```

## Documentation

| Guide | Topic |
| --- | --- |
| [SQL Mode: Getting Started & Migration](docs/guides/en/sql-migration.md) | SQL queries, `JOIN`, `UNNEST`, `NULL` semantics, `DESCRIBE` |
| [Slow Query Troubleshooting](docs/guides/en/slow-query.md) | `EXPLAIN ANALYZE`, `COLLSCAN` hints, `\watch --diff` |
| [Write Safety, Authentication & Profiles](docs/guides/en/safety-and-auth.md) | `--readonly`, `--dry-run`, `--yes`, password priority, `--save-password` |
| [REPL Productivity](docs/guides/en/repl-efficiency.md) | Tab completion, `\history`, `\e`, `\pset pager`, `\hints`, `\?` |
| [Continuous Observation (`\watch`)](docs/guides/en/watch.md) | Periodic polling, diff highlighting, `\out` exports |
| [Multi-Environment Switching (`\connect`)](docs/guides/en/connect.md) | Runtime URI switching, TLS precedence, redaction |
| [Init Scripts & Automation](docs/guides/en/init-automation.md) | `--eval`, `-f`, `--shell init.js`, exit codes, non-TTY behavior |
| [Shell Completion](docs/guides/en/shell-completion.md) | Persistent `bash`/`zsh`/`fish` setup and troubleshooting |

Reference: [SQL Support Matrix](docs/sql-support.md) · [mongosh Compatibility Differences](docs/mongosh-compat.md) · [Go SDK Roadmap](docs/sdk-roadmap.md) · [中文文档](README_zh.md#文档导航)

## Go SDK (`mongosql` & `database/sql`)

Embed the SQL-to-MongoDB compiler and execution engine directly in Go applications (depends only on `mongo-driver/v2`, with zero JS/REPL dependencies):

```go
// 1. Offline SQL compilation / EXPLAIN (no DB connection required)
explain, _ := mongosql.Explain("SELECT name, age FROM users WHERE age >= ? LIMIT ?", 18, 10)

// 2. Native execution with safety guardrails
exec := mongosql.New(mongoDB, mongosql.WithReadOnly(true), mongosql.WithMaxRows(1000))
res, _ := exec.Query(ctx, "SELECT name, age FROM users WHERE dept = $1", "eng")

// 3. Standard database/sql driver ("mongogo")
// import _ "github.com/wgzhao/mongo-go/mongosql/driver"
db, _ := sql.Open("mongogo", "mongodb://localhost:27017/mydb?readOnly=true&maxRows=1000")
```

## Contributing & License

Contributions are welcome — see [CONTRIBUTING.md](CONTRIBUTING.md) for project layout and development guidelines. Licensed under the [MIT License](LICENSE).
