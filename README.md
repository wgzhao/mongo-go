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
| **Verified Compatibility** | Tested against MongoDB 7 & 8 (Replica Set) in CI | Full official MongoDB feature matrix |

## Key Use Cases

- **DevOps & SREs**: Drop a single binary into Alpine/Debian containers, Kubernetes pods, or air-gapped jump servers—no Node.js, no shared library issues.
- **Backend Developers & DBAs**: Enjoy instant startup, colored pretty-printing, Tab completion, `rs0 [primary] db>` prompts, and ad-hoc SQL queries (`SELECT` / `GROUP BY` / `JOIN` / `EXPLAIN`) over MongoDB collections.
- **CI/CD & Automation**: Run `--eval`, `-f script.js`, or stdin pipelines and emit valid Extended JSON (`--json=relaxed` / `--json=canonical`) for `jq` and downstream tooling.

## Features

- **Zero-CGO Single Binary**: Built on `go.mongodb.org/mongo-driver/v2` with `CGO_ENABLED=0`—no Node.js runtime, fast startup, and easy cross-platform distribution.
- **Embedded JavaScript Engine**: Powered by `github.com/dop251/goja` with `db.<collection>` dynamic proxies, supporting native JS expressions, variables, regex literals (`/pattern/i`), and chained cursors.
- **Built-in SQL-Like Query Engine**: Run `SELECT`, `WITH` CTEs, subqueries, `UNNEST`, `CASE WHEN` & scalar functions, `INSERT` / `ON CONFLICT` UPSERT, `UPDATE`, `DELETE`, `EXPLAIN`, and `EXPLAIN ANALYZE` directly in the shell—with `table`, `json`, `csv`, `tsv`, `markdown`, and `vertical` (MySQL `\G` style) output formats (`\format`), file export (`\out`), and execution timing (`\timing`).
- **Familiar `mongosh` Experience**:
  - Shell commands: `show dbs`, `show collections`, `show indexes [from|on] <coll>`, `DESCRIBE` / `DESC` / `\d <coll> [LIMIT n]`, `show users`, `show roles`, `show profile`, `show log`, `use <db>`, `it` (20-doc pagination), `cls`, `help` / `help("<topic>")`, `exit`/`quit`, `\history [n]` / `\history clear`, `\e` (interactive REPL external editor), `\watch [--diff|--no-diff|--diff-only] [interval] [count]`, and runtime `\connect [<mongodb-uri>]` connection switching.
  - BSON helpers: `ObjectId()` (including `new ObjectId()` and static `ObjectId.isValid()`), `ISODate()`, `NumberInt()`, `NumberLong()` / `Long()`, `NumberDecimal()` / `Decimal128()`, `UUID()`, `BinData()`, `Timestamp()`.
  - mongosh compatibility helpers: `ObjectId.isValid(value)` follows bson semantics and never throws; `db.getMongo()` exposes `getDB(name)` and `getDBNames()`; `EJSON.stringify` / `EJSON.parse` round-trip `ObjectId`, `Date`, `Decimal128`, `Long`, and other driver types with relaxed/canonical options. See [mongosh compatibility differences](docs/mongosh-compat.md) for supported APIs, unsupported entry points, and alternatives.
  - Full CRUD, aggregation, bulk write, index management, `rs.*` replica set helpers, and `sh.*` sharding helpers.
- **Interactive REPL**: Powered by `github.com/ergochat/readline` with real-time JS/SQL/shell syntax highlighting, persistent history (`~/.mongo-go_history`, redacted, 0600, 1000 entries), external editor (`\e`), multi-line bracket/quote continuation (`... `), Tab completion for meta commands, SQL/JS contexts, databases/collections/fields/methods and session variables (see [REPL Tab Completion](#repl-tab-completion-inside-the-shell)), `Ctrl+C` in-flight query cancellation, and cluster-aware prompts (`rs0 [primary] test>`, `[mongos] test>`).
- **Interactive Pager (`PAGER` / `\pset pager`)**: Long or wide REPL output is paginated through `PAGER` (default `less -SR`, arguments like `less -S` supported) or `\pset pager on|off|always|default|<command>`. Paging is enabled by default only on a TTY, automatically disabled for pipes/redirection/scripts/`--eval`/`-f`/non-interactive stdin, never affects `\out` file exports, and falls back to direct output if the pager cannot start or exits abnormally; quitting with `q` preserves shell state.
- **Live Query Watch (`\watch [interval] [count]`)**: Re-run the previous read-only query every `interval` seconds (default 2, decimals like 0.5 allowed) with optional positive `count`, and optionally highlight changes with `--diff` (default auto on interactive colored `table`/`vertical` output), `--no-diff`, or `--diff-only`. Added rows are green, changed rows yellow, and each diff round ends with `Added X, Changed Y, Removed Z` plus removed identifiers; baselines are capped at 10,000 rows/8 MiB. TTY rounds clear the screen and print a header; non-TTY prints one header line plus results and requires an explicit count. Only SQL `SELECT`, `find`/`findOne`/`aggregate`/`count`, and `EXPLAIN` are replayed; writes, DDL, and `$out`/`$merge` are rejected. Ctrl-C stops back to the prompt, `\format`/`\limit`/`\timing` apply every round, and `\out` active or non-TTY count misuse fails cleanly.
- **Runtime Connection Switching (`\connect [<mongodb-uri>]`)**: Switch the live connection or database with `\connect mongodb://...` / `mongodb+srv://...` (same startup URI parser; auth/TLS options in the URI apply; profiles/aliases are not accepted by `\connect`). Without arguments prints a password-masked connection summary. New connections are pinged before swapping; failures and Ctrl-C keep the old connection, database, variables, and settings untouched. `\connect` is refused while `\out` is active; on success it clears the previous-query record for `\watch`, invalidates old cursors/handles with a clear connection-switched/closed error, and preserves `--readonly`/`--dry-run`/`--nodb` safety semantics across reconnects.
- **Scripting, Profiles & Observability**: Supports `--eval`, `-f` / `--file`, positional `.js`/`.sql` scripts, `--shell` (run init script/eval, then enter the REPL on the same connection and context), stdin piping, `load("script.js")`, `--nodb` mode, saved connection profiles (`--profile`), `--connect-timeout`, `--slow-query` warnings, and Extended JSON output (`--json=relaxed` / `--json=canonical`).
- **Outer Shell Completion (`mongo-go completion bash|zsh|fish`)**: Prints a deterministic outer-shell completion script for CLI flags, enum values, file/path flags, the `completion` subcommand, and positional `.js`/`.sql` files or MongoDB URI prefixes to stdout and exits 0. Works completely offline (no profile loading, URI parsing, connection, banner, or `--nodb` requirement), never edits shell rc files, and does not replace the REPL's built-in Tab completion/highlighting (see [Shell Completion](#shell-completion-outer-cli-arguments)).
- **Write Safety Guard (`WriteGuard`)**: A single session-level decision point classifies every JS/SQL/raw-command operation as read, write, destructive, or unknown. Use `--readonly` (block all writes), `--dry-run` (preview writes on stderr without executing, with SQL `(matched: N)` estimates), and `--yes` / `-y` for non-interactive destructive operations; the interactive REPL prompts before destructive operations. Full exit-code contract (`0/1/2/3/4`).
- **Schema & Index Inspection**: `DESCRIBE` / `DESC` / `\d <coll> [LIMIT n]` profiles field types, presence, and examples from a bounded sample (default 100, range 1-10000; estimated totals shown as `~M`, with `(full scan)`, `(partial scan)`, or `(random sample)` labels), and `SHOW INDEXES [FROM|ON] <coll>` renders a typed, consistent index table. Nonexistent collections return `Collection "<db>.<coll>" not found.` with exit code 1.

## Installation

### Prebuilt Binaries (Recommended)

Download the latest static binary archive for your platform (`linux/amd64`, `linux/arm64`, `darwin/amd64`, `darwin/arm64`, `windows/amd64`) from the [GitHub Releases](https://github.com/wgzhao/mongo-go/releases) page, then extract and place `mongo-go` (`mongo-go.exe` on Windows) in your `PATH`:

```bash
# Example: Linux amd64 (replace version, OS, and arch as needed)
tar -xzf mongo-go_v0.9.0_linux_amd64.tar.gz
sudo mv mongo-go /usr/local/bin/
mongo-go --version
```

Windows amd64: download `mongo-go_v0.9.0_windows_amd64.zip`, extract `mongo-go.exe`, and add its directory to `PATH`:

```powershell
# Example (PowerShell): extract and add to PATH for the current session
Expand-Archive -Path .\mongo-go_v0.9.0_windows_amd64.zip -DestinationPath .\mongo-go
$env:Path += ";$PWD\mongo-go"
mongo-go.exe --version
```

To make the `PATH` change permanent, add the extracted directory to your user or system environment variable `PATH`.

Optional checksum verification: first download `checksums.txt` for the same version from the GitHub Releases page and put it in the same directory as the downloaded archive (for example, `mongo-go_v0.9.0_linux_amd64.tar.gz`), then run:

```bash
sha256sum -c --ignore-missing checksums.txt
```

On macOS, use `shasum -a 256 -c --ignore-missing checksums.txt` instead. On Windows, run the same `sha256sum` command in Git Bash or WSL, or in PowerShell compare `(Get-FileHash .\mongo-go_v0.9.0_windows_amd64.zip -Algorithm SHA256).Hash` with the matching line in `checksums.txt`.

### Build from Source

```bash
make build
make install
```

The resulting binary in `bin/mongo-go` is statically compiled with `CGO_ENABLED=0`.

## Quick Start

### Connecting to MongoDB

```bash
# Connect to default localhost:27017/test
mongo-go

# Connect using a standard or SRV connection URI
mongo-go "mongodb://<host>:27017/<db>"
mongo-go "mongodb+srv://<cluster-host>/<db>" -u <user> -p

# Connect using mongosh-style flags (prompts for password when value is omitted after -p)
mongo-go --host <host> --port 27017 -u <user> -p --authenticationDatabase admin <db>

# Connect with TLS
mongo-go --host <host> --tls --tlsCAFile <path-to-ca.pem>

# Start without connecting to a database
mongo-go --nodb
```

### First-run hints

The first interactive REPL startup prints a short, five-line "Next steps" guide once, after the banner and before the prompt (plain text, no ANSI colors, no credentials or host details):

```text
Next steps (下一步试试):
  \? / \hints                     Show all shell commands / this guide again
  SELECT * FROM users LIMIT 5;    Run SQL; EXPLAIN ANALYZE SELECT ... shows execution stats
  \watch 2 5                      Re-run the last read-only query every 2s, 5 times
  Tab completes; \e edits input; \history shows history
```

- Re-display the guide at any time with `\hints`.
- Disable the automatic first-run guide with `--quiet` (which also silences the banner). It is also suppressed for non-TTY/piped stdin, scripts, `--eval`, `--shell` init scripts, and the `completion` subcommands; a `--shell` run that successfully enters the interactive REPL counts as a normal startup.
- `--nodb` interactive startup includes the `\connect <uri>` line. The guide never repeats on runtime `\connect`, `use`, `\watch`, or inside the pager, works normally under `--readonly`/`--dry-run`, is never written to REPL history, bypasses an active `\out` export and the pager, and uses no ANSI color under `--no-color`/`NO_COLOR`.
- The five-line guide is shown once per user: mongo-go remembers it in `os.UserConfigDir()/mongo-go/seen-hints` (directory `0700`, file `0600`). If the state file cannot be written, the guide still shows once silently without blocking startup.
- `\hints` is listed in `\?`, `help("shell")`, and `--help`, and is recognized as a timing-skipped shell meta-command.

### Interactive Usage

```javascript
// Switch databases & inspect collections
rs0 [primary] test> show dbs
rs0 [primary] test> use shop
switched to db shop
rs0 [primary] shop> show collections

// Create: insertOne & insertMany
rs0 [primary] shop> db.users.insertOne({ name: "Alice", age: 28, role: "admin", balance: Decimal128("120.50"), createdAt: ISODate() })
rs0 [primary] shop> db.users.insertMany([
...   { name: "Bob", age: 24, role: "member" },
...   { name: "Albert", age: 35, role: "member" },
...   { name: "Charlie", age: 30, role: "member" }
... ])

// Read: findOne, chained find cursor, pagination with "it", and countDocuments
rs0 [primary] shop> db.users.findOne({ name: "Alice" })
rs0 [primary] shop> db.users.find({ age: { $gt: 25 }, name: /^A/i }, { _id: 0, name: 1, age: 1 }).sort({ age: -1 }).limit(10)
rs0 [primary] shop> it
rs0 [primary] shop> db.users.countDocuments({ role: "member" })

// Update: updateOne, updateMany, and findOneAndUpdate
rs0 [primary] shop> db.users.updateOne({ name: "Bob" }, { $set: { age: 25 } })
rs0 [primary] shop> db.users.updateMany({ age: { $gte: 30 } }, { $set: { tier: "senior" } })
rs0 [primary] shop> db.users.findOneAndUpdate({ name: "Charlie" }, { $inc: { age: 1 } }, { returnDocument: "after" })

// Delete: deleteOne & deleteMany
rs0 [primary] shop> db.users.deleteOne({ name: "Bob" })
rs0 [primary] shop> db.users.deleteMany({ role: "guest" })

// Aggregation & Indexes
rs0 [primary] shop> db.orders.aggregate([
...   { $match: { status: "paid" } },
...   { $group: { _id: "$userId", total: { $sum: "$amount" } } },
...   { $sort: { total: -1 } }
... ])
rs0 [primary] shop> db.users.createIndex({ name: 1 }, { unique: true })
rs0 [primary] shop> db.users.find({ name: "Alice" }).explain()
```

### SQL-Like Queries

Run `SELECT` and `EXPLAIN SELECT` directly inside the shell (or via `--eval` / stdin).
See the complete [SQL Support Matrix and semantics](docs/sql-support.md) for supported syntax,
NULL/missing-field and `_id` semantics, JOIN/subquery limits, and rewrite guidance for
unsupported syntax. Condition coverage includes `LIKE`/`ILIKE`/`NOT LIKE` with optional
`ESCAPE`, `[NOT] IN`/`BETWEEN` with SQL three-valued `NULL` semantics, multi-column
`GROUP BY`/`HAVING`, and same-database equality `INNER`/`LEFT JOIN` (out-of-scope syntax
fails with a positioned error pointing to the matrix).

```sql
-- Basic filtering, sorting, and pagination (compiles to Find; rendered as ASCII table)
SELECT name, age, role FROM users
WHERE age >= 25 AND name LIKE 'A%'
ORDER BY age DESC LIMIT 10 OFFSET 0;

-- Grouping, aggregates, and HAVING (compiles to Aggregation Pipeline)
SELECT dept, COUNT(*) AS cnt, SUM(salary) AS total, AVG(salary) AS avg_sal
FROM employees
WHERE active = true
GROUP BY dept
HAVING COUNT(*) >= 2
ORDER BY total DESC;

-- Joins (INNER JOIN / LEFT JOIN compile to $lookup + $unwind)
SELECT u.name, o.amount, o.status
FROM users u
LEFT JOIN orders o ON u._id = o.userId
WHERE u.role = 'member'
ORDER BY o.amount DESC;

-- CASE WHEN conditional expressions + date/string scalar functions + expression grouping
SELECT YEAR(createdAt) AS yr,
       UPPER(TRIM(dept)) AS udept,
       SUM(CASE WHEN status = 'paid' THEN amount ELSE 0 END) AS paid_total
FROM orders
WHERE LOWER(status) IN ('paid', 'pending')
GROUP BY yr, udept
ORDER BY yr DESC;

-- Array unwinding with UNNEST (compiles to $unwind; supports LEFT JOIN, WITH ORDINALITY / WITH OFFSET)
SELECT o.id, item.sku, SUM(item.qty) AS total_qty
FROM orders o
CROSS JOIN UNNEST(o.items) AS item
GROUP BY o.id, item.sku;

-- CTEs (WITH ... AS (...)) and Subqueries (FROM/JOIN derived tables, WHERE [NOT] IN (SELECT ...))
WITH paid AS (SELECT userId, SUM(amount) AS total FROM orders WHERE status = 'paid' GROUP BY userId)
SELECT u.name, p.total
FROM users u
LEFT JOIN paid p ON u._id = p.userId
WHERE u._id IN (SELECT userId FROM paid WHERE total >= 100);

-- Preview the compiled MongoDB Find / Aggregation Pipeline (works in --nodb too)
EXPLAIN SELECT dept, COUNT(*) AS cnt FROM employees GROUP BY dept;

-- EXPLAIN ANALYZE SELECT ... actually executes the read-only Find/Aggregation query
-- with MongoDB executionStats. EXPLAIN only compiles/previews the command; EXPLAIN
-- ANALYZE runs it and reports executionTimeMillis, nReturned, totalDocsExamined,
-- totalKeysExamined, indexUsed (COLLSCAN when no index is used), and planStages
-- (IXSCAN/COLLSCAN/$lookup/$group/...). When a COLLSCAN is detected for real
-- equality/range filters, one index hint line goes to stderr (e.g. "hint: no index
-- used; consider creating an index on: age"); warnings/errors also go to stderr.
-- Suggestions are only generated for AND-conjunction equality/range filters; $or
-- predicates produce no combined compound-index hint (advice is left empty).
-- \format json emits one object with those fixed fields plus advice; \out exports
-- pure data. UPDATE/DELETE/INSERT and pipelines containing $out/$merge are rejected.
-- LIMIT 0 uses queryPlanner with zero execution stats on both Find and Aggregate
-- paths (no document scan/full aggregation): real plan/index info is reported while
-- executionTimeMillis/nReturned/totalDocsExamined/totalKeysExamined are 0, and find
-- never sends limit:0 (which MongoDB interprets as unlimited).
-- --readonly allows it, and --dry-run executes it normally (exit 0, no write preview).
EXPLAIN ANALYZE SELECT name, age FROM users WHERE age >= 25;

-- DML: INSERT (single/multi-row, nested paths, ObjectId/ISODate), UPSERT (ON CONFLICT), UPDATE ($set/$inc), DELETE
INSERT INTO users (name, age, profile.city, createdAt)
VALUES ('Alice', 28, 'Beijing', ISODate('2026-01-02T03:04:05Z')),
       ('Bob', 24, 'Shanghai', ISODate());

-- Conflict targets should be backed by a unique index (multi-row upserts run via bulkWrite sequentially)
INSERT INTO users (_id, name, visits)
VALUES (1, 'Alice', 1)
ON CONFLICT (_id) DO UPDATE SET name = EXCLUDED.name, visits = visits + 1;

UPDATE users SET profile.city = 'Shenzhen', age = age + 1 WHERE name = 'Alice';

-- Match ObjectId _id explicitly (bare 24-char hex strings in WHERE _id are also auto-converted with a warning)
SELECT * FROM users WHERE _id = ObjectId('656565656565656565656565');
UPDATE users SET role = 'admin' WHERE _id = ObjectId('656565656565656565656565');

-- SQL write safety: UPDATE/DELETE without WHERE, or with a tautological WHERE
-- (TRUE, 1, 1=1 and their parenthesized/AND combinations), are classified as
-- destructive by WriteGuard. Outside the REPL pass --yes to execute them or
-- --dry-run to preview; in the REPL you are prompted unless --yes is set.
DELETE FROM users WHERE age < 18;
DELETE FROM users;          -- destructive: needs --yes (or REPL confirmation)
EXPLAIN DELETE FROM users;

-- Inspect collection schema (DESCRIBE / DESC / \d) & indexes (SHOW INDEXES)
-- Default sample limit is 100 (allowed range: 1-10000). The document total comes from
-- MongoDB EstimatedDocumentCount, which is an estimate (not an exact count): if the
-- estimated M <= N, up to N+1 docs are read to verify exhaustion (only exhausted scans
-- are labeled "(full scan)" with an exact total; if the estimate was too low and N+1
-- docs exist, only the first N are analyzed and labeled "(partial scan)" with "~M" >= N);
-- if M > N, MongoDB $sample with size N is used. Summaries show estimated totals as
-- "~M" (e.g. "Sampled 3 of ~250 documents (random sample)").
-- Expands up to 2 nested levels (a -> a.b -> a.b.c), truncates example values to 80
-- chars, and caps display at 200 fields. Sampling metadata goes to stderr for
-- json/csv/tsv and any \out export. A bare DESC/DESCRIBE statement (trailing ;/space/
-- comment only) is reported as a missing-collection syntax error with line/column and
-- hint; JS expressions such as desc = 1, desc(), desc.x, var desc = 1, print(desc),
-- and db.desc.find() keep executing as JS. SHOW INDEXES on a nonexistent collection
-- errors with Collection "<db>.<coll>" not found. (exit 1), matching DESCRIBE; an
-- existing collection with no indexes returns a friendly empty result (exit 0).
-- JSON output of SHOW INDEXES uses consistent column types: unique/sparse/hidden are
-- booleans (false when unset), v/expireAfterSeconds are numbers or null, and
-- partialFilterExpression is a JSON object or null; table/csv/tsv keep human-readable
-- values (missing optional fields blank).
DESCRIBE users;
DESC orders LIMIT 500;
\d users 200;
SHOW INDEXES FROM users;
SHOW INDEXES ON orders;

-- Switch SQL result output format (table, json, csv, tsv, markdown/md, vertical/v)
\format csv
\out users.csv
SELECT name, dept FROM users ORDER BY _id;
\out
\format table

-- Toggle query execution timing
\timing on
```

### Non-Interactive / Scripting

```bash
# Evaluate an expression and exit
mongo-go mydb --quiet --eval 'db.users.countDocuments({ active: true })'

# Output Extended JSON (relaxed or canonical)
mongo-go mydb --quiet --json=relaxed --eval 'db.users.find().limit(5)'

# Execute script file(s)
mongo-go mydb -f seed.js -f verify.js
mongo-go mydb migrate.js

# Pipe commands from stdin
echo 'db.users.findOne()' | mongo-go mydb --quiet

# Run an init script (or --eval) and then enter the interactive REPL on the same
# connection, database context, JS variables, and session settings (use db,
# \format, \timing, \limit):
mongo-go mydb --shell init.js
mongo-go mydb --shell --eval 'use shop; var threshold = 10'

# If the init script/eval fails, the error is printed and the process exits
# non-zero without entering the REPL. With non-TTY stdin (pipe/redirect),
# --shell stays non-interactive and exits after scripts/stdin instead of hanging.
```

### Init Scripts then REPL (`--shell`)

- `--shell <script.js>` / `--shell -f script.js` / `--shell --eval '...'` executes the init inputs through the normal file/eval entry points, then enters the REPL on the **same** session, engine, database context, JS variables, and session settings (`use`, `\format`, `\timing`, `\limit`).
- During the init phase, scripts run with normal non-REPL defaults: the SQL `SELECT` row cap is **unlimited** unless `--max-rows` or an explicit `\limit` is given (the same as `mongo-go init.js`). When the REPL is entered after a successful script, the interactive default `maxRows=1000` is applied **only if** neither `--max-rows` nor a script `\limit` set the limit; a script `\limit 7` remains `7` in the REPL.
- Init scripts use the normal non-REPL write-safety rules (`--readonly` / `--dry-run` / `--yes`, exit codes `0/1/2/3/4`). A script error prints `Error: ...` and exits non-zero (`1`, or `3` for safety refusals) **without** entering the REPL; `quit(n)`/`exit(n)` also exits without entering the REPL.
- `--shell` without a script/`--eval` is identical to ordinary interactive mode. On non-TTY stdin (pipe/redirection), `--shell` does not enter the REPL or wait for input: it runs scripts/eval (or reads stdin when no scripts were given) and exits like non-interactive mode.

#### Switching Connections in Init Scripts (`\connect`)

Init scripts (`--shell init.js`, `--shell --eval "..."`) can run `\connect <mongodb-uri>` one or more times before the REPL starts, including when the process started with `--nodb`:

```js
// init.js (separate shell meta-commands with semicolons)
\connect mongodb://alice:secret@db-b.example.com:27017/shop;
\connect mongodb://bob:secret@db-c.example.com:27017/reporting;
use reporting;
```

```bash
mongo-go --shell init.js
mongo-go --nodb --shell --eval '\connect mongodb://localhost:27017/shop; use shop'
```

- **Final connection**: each successful `\connect` is atomic (the new connection is pinged before swapping, the old connection is closed, and old cursors/handles are invalidated). A sequence `A -> B -> C` leaves the REPL on `C`'s connection and database, and queries after each switch run against the current target. A failed init `\connect` prints a redacted `Error: ...`, exits non-zero (`1`), and never enters the REPL; the old connection stays intact and no unused connection is leaked.
- **Banner and prompt**: the `--shell` banner is printed once after initialization completes and shows the **final** connection summary (host, database, and username visible; password always masked as `***`), and the REPL prompt shows the final database. If the final connection is the same as the startup connection, the summary is not printed twice. Init scripts are never written to history; interactive input (including `\connect`) is recorded normally with passwords redacted.
- **Previous query cleared**: entering the REPL clears the previous-query record used by `\watch`, so the first `\watch` is refused until a new read-only query runs in the interactive session. Client preferences set in init (`\limit`, `\timing`, `\format`, `\pset`, `use`) continue to apply.
- **Leftover `\out` closed**: if an init script leaves `\out <file>` active, entering the REPL flushes and closes the export before the prompt (file contents are kept) and prints a short notice on stderr (never mixed into stdout); REPL output returns to stdout instead of continuing to write into that file.
- **Safety and global options**: `--readonly` and `--dry-run` persist across init `\connect` (an init write under `--readonly` exits `3` without entering the REPL; under `--dry-run` it previews and exits `4` without entering the REPL). `--no-history`, `--no-color`, `MONGO_GO_HISTORY`, and the other global options keep working in this combined mode. On non-TTY stdin, `--shell` still runs initialization and exits without reading stdin.
- **Completion**: after entering the REPL, Tab completion rebuilds database/collection/field/method candidates from the final connection and database; catalog metadata from the startup connection is not reused (the usual 30s TTL and `use`/`\connect` invalidation rules apply).

### Output Paging (`PAGER` / `\pset pager`)

In the interactive REPL on a TTY, output that is longer than the terminal height or wider than the terminal width (short output is not paged) is displayed through a pager. Non-TTY output, pipes, redirection, scripts, `--eval`, `-f`, and non-interactive stdin automatically disable paging so output is never swallowed or hung; `\pset pager on` cannot override the non-TTY/interactive guard.

```bash
# Environment variable (arguments allowed; split on whitespace, quotes supported)
PAGER='less -SR' mongo-go mydb
```

- `PAGER` unset defaults to `less -SR` (`-S` keeps wide tables on one line and `-R` preserves ANSI colors from the default colored REPL output); a set but empty value (or `off`/`none`/`false`) disables paging. Non-empty values are parsed into an executable plus arguments and invoked directly without a shell, so `PAGER='less -S'` runs `less` with `-S`.
- `\pset` or `\pset pager` shows the current pager status.
- `\pset pager on|off` enables automatic paging or disables it; `\pset pager always` always uses the pager; `\pset pager default` restores the initial `PAGER`-derived command **and enabled state** (so `PAGER=""` or `PAGER=off` resets to disabled); `\pset pager <command>` sets a command with arguments (for example `\pset pager less -S`).
- Quitting the pager with `q` returns to the REPL with variables, the current database, and session settings (`\format`, `\timing`, `\limit`, ...) preserved.
- `\out <file>` exports remain pure data: no pager, no pagination control characters, and no status text mixed into the file. All `\format` outputs (`table`, `json`, `csv`, `tsv`, `markdown`, `vertical`) follow the same paging rule: long/wide results page, short results print directly.
- If the pager command cannot be started or exits abnormally, output falls back to direct printing without losing data or crashing the shell.
- The paging threshold reads terminal size from `LINES` and `COLUMNS`; when unset or invalid it falls back to 24 lines × 80 columns.

### REPL History Persistence (`\history`)

Interactive REPL input is persisted to `~/.mongo-go_history` by default (override with `MONGO_GO_HISTORY=<path>`). Only interactive REPL inputs are recorded: non-TTY stdin, pipes, `--eval`, `-f`/script files, positional scripts, and `--shell` init scripts are never written to history; commands typed after entering the REPL are saved normally.

- **Path & permissions**: a missing parent directory is created with mode `0700` and the history file uses mode `0600`. A missing or empty history file starts normally.
- **Legacy migration**: the default path changed from `~/.mongo_go_history` to `~/.mongo-go_history`. On REPL startup, if `~/.mongo-go_history` does not exist but `~/.mongo_go_history` does, its entries are read, redacted, and migrated to the new path using the same `0600`/limit/dedupe rules, and the legacy file is rewritten redacted (mode `0600`) or removed so no plaintext credentials remain. If `~/.mongo-go_history` already exists it is never overwritten; the legacy file is only scrubbed of credentials. Explicit `MONGO_GO_HISTORY` paths are not mixed with legacy data.
- **Retention & safety**: the most recent `1000` entries are kept (the oldest are dropped) and consecutive duplicate commands are stored once. Writes append with `O_APPEND` and `fsync`, and a lock serializes updates so two `mongo-go` processes opening the same history file never truncate or corrupt each other; Ctrl-C or process exit leaves existing history intact.
- **Degraded startup**: corrupt lines (invalid UTF-8/control garbage) and oversized lines (>64 KiB) are skipped with a one-time warning; unreadable files degrade to empty history with a one-time warning. Write failures (read-only directory, disk full, permission denied) also warn once and keep the shell usable with in-memory history. `MONGO_GO_HISTORY` pointing at an unwritable path is handled the same way and never blocks startup.
- **Disable**: `--no-history` disables both reading and writing the persistent history file (in-session in-memory history still works).
- **Commands**: `\history [n]` shows the last `n` entries (default `20`), follows `\pset pager`, and prints redacted entries. `\history clear` clears both memory and the history file and confirms. `\history` is listed in `\?` and `help("shell")`. `\watch` loops never append duplicate history entries, while `\out` and other meta-commands are recorded normally.
- **Redaction**: credentials are masked as `***` before saving and when displaying history using the same logic as `\connect`: MongoDB URI userinfo and `?password=` query parameters, single-line `db.auth(...)` calls, `--password`/`-p` values, and `MONGO_GO_PASSWORD`. Existing history files are atomically scrubbed on startup (mode `0600`), and `\history` output remains redacted.

### External Editor (`\e`)

`\e` opens the current REPL input buffer in an external editor (interactive TTY REPL only). If a multi-line continuation buffer is in progress (for example an unclosed brace or multi-line SQL), that accumulated buffer is the initial file content. Save and exit to submit the edited content once as ordinary REPL input: existing statement splitting, SQL/JS mode detection, meta-commands, and multi-line statements run normally; complete input clears the buffer and continuation state afterward, while edited content that still ends in an incomplete statement (for example an unclosed JavaScript block, an open quote, or a multi-line SQL statement without its terminating semicolon) is kept in the REPL continuation buffer (`... ` prompt, or reopen it with `\e`) instead of reporting a syntax error and discarding it; credentials are redacted before being saved to history; and the previous-query record for `\watch` is updated for read-only queries. The `\e` command itself is never recorded in history, so up-arrow does not repeat it. Passing arguments or extra content (for example `\e file.js`, reserved for a possible future feature) reports a usage error without launching an editor.

- **Editor selection**: `$VISUAL`, then `$EDITOR`, then the platform default (`vi` on Unix-like systems, `notepad` on Windows). Empty or whitespace-only values are treated as unset and skipped. If the selected editor is unavailable, `\e` prints an error explaining how to set `EDITOR` (for example `export EDITOR="vim"` or `export EDITOR="code --wait"`), preserves the current buffer, and returns to the prompt without hanging.
- **Arguments and quoting**: editor commands may include arguments such as `code --wait` or `vim -f`; commands are split on whitespace respecting single/double quotes and executed directly without a shell on Unix and Windows. The editor reuses the user's terminal stdin/stdout/stderr and inherits the environment (`TERM` and others unchanged). Before launch, terminal raw mode is exited and echo/signal handling is restored; after the editor exits, REPL input state is restored even if the editor exits non-zero or crashes.
- **Temporary file**: created with `os.CreateTemp` in the system temp directory, mode `0600`, with a recognizable `mongo-go-edit-*.js` or `mongo-go-edit-*.sql` name. Only the current buffer is written (no logs or history), and the file is always removed after success, failure, or Ctrl-C. Read-back is capped at 1 MiB (1048576 bytes); oversized content is rejected with an error and never executed.
- **Cancel and non-zero exit**: newlines are normalized (`\r\n`/`\r` to `\n`). An empty/whitespace-only file or a file deleted by the editor cancels: nothing executes and the previous-query record is unchanged. A non-zero editor exit prints `Editor exited with status N; nothing executed.`, does not execute, does not update history or the previous-query record, and preserves the original buffer for retry.
- **Safety and output**: `--readonly` and `--dry-run` still apply to edited content (never a bypass), `\out` active redirects execution output to the export file, and password redaction still applies.
- **Non-interactive rejection**: scripts, `--eval`, non-TTY stdin/pipes, and `--shell` init scripts reject `\e` with an explicit error and never launch an editor (scripts exit non-zero).

### Live Query Watch (`\watch [interval] [count]`)

`\watch` re-runs the previous read-only query on a fixed interval so you can monitor changing data without retyping it. The full syntax is `\watch [--diff|--no-diff|--diff-only] [interval] [count]`; the three diff options are mutually exclusive, may appear in any position, and duplicate or unknown options report a usage error. Plain `\watch [interval] [count]` without options remains backward compatible. `interval` is in seconds (default `2`; decimals such as `0.5` are accepted and must be greater than `0`, with a minimum effective duration of `1ns` so near-zero values cannot spin without waiting). `count` is a positive integer; omitted in an interactive TTY it loops until interrupted, while pipes, redirection, scripts, `--eval`, and `--shell` init scripts **must** pass an explicit `count` (otherwise the command errors instead of hanging). `0`, negative numbers, non-numeric values, a zero/non-integer count, duplicate/mutually exclusive/unknown options, or extra arguments report an actionable error and return to the prompt in the REPL (or exit non-zero in scripts/`--eval`).

```sql
SELECT name, active FROM users WHERE active = true;
\watch 0.5 5     -- every 0.5s, 5 rounds, then return automatically
\watch --diff 0.5 5       -- explicit change highlighting (green Added / yellow Changed)
\watch --diff-only 0.5 5  -- only added/changed rows and the summary
\watch --no-diff 2 5      -- force plain output on a TTY
```

- **Diff mode and auto rules**: diff highlighting defaults to `auto`, which is enabled only for an interactive TTY (stdin and stdout terminals), when color is enabled (`--no-color` and `NO_COLOR` disable it), and when `\format` is `table` or `vertical`. Non-TTY output (pipes, redirection, scripts, `--eval`, `--shell` init), `--no-color`, `NO_COLOR`, and machine-readable `json`/`csv`/`tsv`/`markdown` formats automatically turn diff off and keep the original plain output, adding no ANSI escapes or extra text to machine-readable output. Explicitly passing `--diff` or `--diff-only` in a non-TTY or with a machine-readable format reports an actionable error before the loop starts and returns to the prompt (scripts/`--eval` exit non-zero) instead of silently ignoring the option. `--no-diff` always disables diff.
- **Change semantics**: the first round only establishes the single baseline and displays the full result without highlighting; from the second round onward the current result is compared with the previous round. Rows are matched by `_id` when the result contains `_id`, otherwise by a hash of the full row content. `EXPLAIN ANALYZE` result rows participate in the same diff/baseline/`--diff-only` behavior as other allowed read-only queries. A matching `_id` with changed fields is **Changed**, a newly appearing row is **Added**, and a previous row missing from the current result is **Removed**. Display rules: `--diff` (and auto) shows the full current result with added rows in green and changed rows in yellow, followed by the summary line `Added X, Changed Y, Removed Z` and, when rows were removed, a short list of removed-row identifiers (`_id` or the full row, first 10 entries, then `... and N more`). `--diff-only` shows only added/changed rows plus the summary and hides unchanged rows; when there are no changes, it still prints the header and `No changes.` so you can confirm monitoring is still active. In `vertical` format, changed fields are highlighted in yellow (added rows green) without breaking the existing key/value layout.
- **Size cap and limits**: only one baseline copy is retained. When a result reaches the cap (10,000 rows or 8 MiB), that round falls back to full plain output and prints `diff disabled: result too large` once, keeping diff disabled for the rest of that watch loop so memory stays bounded. `\limit` truncation participates in diffing so the comparison matches what is actually displayed.
- **Baseline reset boundaries**: the baseline is cleared when a new watch starts, after a successful `\connect`, when a query error ends the loop, and when Ctrl-C exits. Each successful round updates the baseline even if pressing `q` in the pager skips only that round's display, so the next round never misses real changes.
- **Read-only only**: the previous statement must be a successfully executed read-only query: SQL `SELECT`, `find`/`findOne`/`aggregate`/`count` (`countDocuments`, `count`, `estimatedDocumentCount`), or `EXPLAIN`. A fresh shell, a previous meta-command (such as `\format` or `use`), or a previous write/DDL refuses to start. `INSERT`/`UPDATE`/`DELETE`, DDL, and aggregation pipelines containing `$out`/`$merge` are rejected with `\watch 只重放只读查询`.
- **Replays the query text**: variables and the current database context are re-evaluated every round. `\watch` itself never overwrites the previous-query record, so entering `\watch` again or changing the interval keeps monitoring the same query.
- **Timing and interruption**: the first round runs immediately; each later round waits `interval` **after** the previous round completes (no overlapping executions). Ctrl-C during the wait or loop interrupts immediately and returns to the prompt without exiting the shell; `db`, variables, `\limit`, `\timing`, and other session state are preserved.
- **TTY vs non-TTY output**: in an interactive TTY (both stdin and stdout terminals) every round clears the screen and prints a header containing the interval, UTC timestamp, and one-line query text, so old results cannot be mistaken for new ones. Non-TTY output—including redirecting stdout—never clears the screen; it prints the same header as one line followed by the round's result, and requires an explicit `count`. Non-TTY runs with `count` exit automatically after the last round.
- **Errors**: a query failure in any round is written to stderr and ends the loop (non-TTY runs exit non-zero) instead of continuing to log errors.
- **Formats and limits**: `\format` (`table`/`json`/`csv`/`tsv`/`markdown`/`vertical`), `\limit`, and `\timing` take effect on every round. In `\format json` mode each round is preceded by its `[watch] ...` header line, so multiple rounds are separated by header lines and are **not** merged into one JSON array.
- **`\out` and pager**: `\watch` is refused while `\out` is active; close the export with `\out` first. On a TTY each round is paged according to `PAGER`/`\pset pager`: pressing `q` in the pager skips only that round's display and the loop continues, while Ctrl-C exits the loop. Non-TTY never pages, and `\pset pager off` prints directly.

### Runtime Connection Switching (`\connect [<mongodb-uri>]`)

`\connect <mongodb-uri>` switches the active connection at runtime without leaving the shell. Only `mongodb://` and `mongodb+srv://` URIs are accepted, and they are parsed through the same startup URI entry (so URI options such as `authSource`, `authMechanism`, `tls`/`tlsCAFile`, `directConnection`, `readPreference`, and timeouts work as usual). Connection profiles/aliases are not accepted by `\connect`; start with `--profile` instead. Process-level timeouts and TLS file/allow flags from the CLI are inherited when the URI has no explicit `tls`/`ssl` switch; an explicit URI `tls`/`ssl` setting is authoritative for all TLS options (for example `?tls=false` clears inherited CA/certificate/allow-invalid settings so TLS is not forced back on). Credentials always come from the URI (passed directly to the driver, never through a shell).

```sql
\connect mongodb://localhost:27017/shop
\connect mongodb://alice:secret@db.example.com:27017/shop?authSource=admin
\connect mongodb+srv://cluster.example.net/shop
\connect                 -- show current connection summary (password masked)
```

- **No-argument summary**: `\connect` prints the current scheme, host:port, database, username, and redacted password (`***`) plus the redacted URI, and does **not** open a new connection or change the current database.
- **Database defaulting**: a URI without a database path selects the default database `test`; it never inherits the previous connection's database. A URI with `/<db>` switches to that database. Connecting to the current URI is allowed and reconnects idempotently with the same cleanup rules.
- **Atomic switch & failure handling**: the new connection is created and pinged (bounded by `--connect-timeout` / driver server selection timeout) before the session is swapped. Any failure—invalid URI, authentication failure, timeout, DNS error—leaves the old connection, current database, JS variables, and `\format`/`\limit`/`\timing`/`\pset` settings untouched; the error is written to stderr and the REPL returns to the prompt. In scripts, `--eval`, and `--shell` init, a failed `\connect` exits non-zero and aborts later statements. Ctrl-C during the switch cancels only that attempt, keeps the old connection usable, and never exposes a half-switched state.
- **`\out` guard**: `\connect` is refused while `\out` is active (same rule as `\watch`); close the export with `\out` first.
- **State reset scope**: on success the previous-query record used by `\watch` is cleared (so an old query is never replayed against the new server/database), old server cursors are closed, and old cursors plus old `db.getMongo()` / `db` / collection handles throw an explicit `connection switched/closed (连接已切换/已关闭)` error instead of hanging or returning stale data. Ordinary JS variables are preserved by value; client preferences `\limit`, `\timing`, `\format`, and `\pset`/pager are preserved. The REPL prompt updates to the new connection/database.
- **Safety switches stay bound**: `--readonly`, `--dry-run`, and `--yes` are process-level policies and remain in effect after `\connect` (writes stay blocked under `--readonly` and previewed under `--dry-run`). `--nodb` can be followed by `\connect <uri>` to attach a real connection, after which behavior matches a normal connection. Changing a safety mode requires restarting the process.
- **Credential redaction & history**: passwords never appear in stdout, stderr, error messages, the connection summary, or the prompt. `\connect` commands containing URI credentials are saved in REPL history **redacted** (for example `mongodb://user:***@host/db`), and existing history entries are cleaned on startup like other credential-bearing commands.

## Task Guides

Step-by-step, copyable guides for common operational tasks:

- [Slow Query Troubleshooting](docs/guides/en/slow-query.md) — `EXPLAIN ANALYZE SELECT` columns, `\format json` fields, `COLLSCAN` advice, and `\watch --diff`.
- [Continuous Observation with `\watch`](docs/guides/en/watch.md) — interval/count, TTY diff highlighting and `--diff-only`, non-TTY count, `\out` exports, and machine-readable formats.
- [Init Scripts & Automation](docs/guides/en/init-automation.md) — `--shell init.js` vs `--eval`, failure exit codes, init `\connect`, leftover `\out`, `--readonly`, and `--no-history`.
- [Multi-Environment Switching (`\connect`)](docs/guides/en/connect.md) — runtime URI switching, failure preservation, TLS URI precedence, redaction, and `\watch` reset.
- [SQL Mode: Getting Started & Migration](docs/guides/en/sql-migration.md) — mysql/psql-style queries, three-valued `NULL` semantics, equality `JOIN` limits, unsupported syntax, and [SQL Support Matrix](docs/sql-support.md).
- [REPL Productivity](docs/guides/en/repl-efficiency.md) — Tab completion coverage/cache/sampling, history, `\e`, `\hints`, `\?`, and [mongosh compatibility](docs/mongosh-compat.md).
- [Shell Completion Installation & Troubleshooting](docs/guides/en/shell-completion.md) — `mongo-go completion bash|zsh|fish` temporary/persistent installs, outer vs REPL completion, and fixes.

Chinese guides: [任务指南](README_zh.md#任务指南).

## CLI Options

| Flag | Description | Default |
| --- | --- | --- |
| `--host` | Server hostname to connect to | `localhost` |
| `--port` | Server port to connect to | `27017` |
| `-u, --username` | Username for authentication | |
| `-p, --password` | Password (`-p <value>` / `--password=<value>` explicit; bare `-p` prompts interactively, and on non-TTY exits 1 without falling back to `MONGO_GO_PASSWORD`; when no password source is specified, falls back to `MONGO_GO_PASSWORD`) | |
| `--authenticationDatabase` | Authentication database (`authSource`) | `admin` (when `-u` is set) |
| `--authenticationMechanism` | Auth mechanism (`SCRAM-SHA-256`, `SCRAM-SHA-1`, `X509`, etc.) | |
| `--directConnection` | Force direct connection to a single host | `true` for single-host seeds |
| `--tls` | Enable TLS | `false` |
| `--tlsCAFile` | Path to CA certificate file | |
| `--tlsCertificateKeyFile` | Path to client PEM certificate/key file | |
| `--tlsAllowInvalidCertificates` | Bypass server certificate validation | `false` |
| `--tlsAllowInvalidHostnames` | Bypass server hostname validation | `false` |
| `--eval` | Evaluate JavaScript expression(s) and exit (repeatable) | |
| `-f, --file` | JavaScript file(s) to execute (repeatable) | |
| `--shell` | Execute `--eval` / file script(s) first, then enter the interactive REPL on the same connection and context; script errors exit non-zero without entering the REPL; non-TTY stdin stays non-interactive and never hangs | `false` |
| `--quiet` | Suppress startup banner | `false` |
| `--nodb` | Start shell without connecting to a server | `false` |
| `--json[=mode]` | Output Extended JSON (`relaxed` or `canonical`) | |
| `--no-color` | Disable ANSI colors for output and REPL syntax highlighting (also honors `NO_COLOR`) | `false` |
| `--no-history` | Disable REPL history loading and saving (default path `~/.mongo-go_history`, override with `MONGO_GO_HISTORY`) | `false` |
| `--profile` | Load connection settings from a saved profile (password via `MONGO_GO_PASSWORD` or `-p`) | |
| `--save-profile` | Save current connection settings (never plaintext passwords) under a profile name and exit | |
| `--list-profiles` | List all saved connection profiles (redacted) and exit | |
| `--delete-profile` | Delete a saved connection profile and exit | |
| `--config` | Path to profiles JSON file (also honors `MONGO_GO_CONFIG`) | `~/.mongo-go/profiles.json` |
| `--timeout` | Default timeout per database operation | `30s` |
| `--connect-timeout` | Timeout for initial connection and server selection | `10s` |
| `--slow-query` | Warn when a query takes at least this duration (e.g. `500ms`, `1s`) | `0` (disabled) |
| `--max-rows` | Default row cap for SQL `SELECT` without `LIMIT` (`0` = unlimited) | `1000` (interactive) / `0` (non-interactive) |
| `--readonly` | Block all write operations client-side (reads still run); takes priority over `--dry-run` and `--yes` | `false` |
| `--dry-run` | Preview write operations on stderr without executing them; read queries run normally | `false` |
| `-y, --yes` | Confirm destructive operations in non-interactive runs and skip REPL confirmation prompts | `false` |
| `-v, --version` | Show version information | |
| `-h, --help` | Show help message | |

### Shell Completion (Outer CLI Arguments)

`mongo-go completion bash|zsh|fish` writes a completion script for the **outer shell command line** to stdout and exits `0`. It is safe to run offline: it does not parse or connect to MongoDB, does not read URIs or connection settings from the environment, does not load profiles, does not print a banner, and does not require `--nodb`. The same arguments always produce identical output. A missing or unsupported shell name (for example `powershell` or `fishh`) is a usage error: stderr receives the message, exit status is `2`, and stdout stays empty. The command never modifies `~/.bashrc`, `~/.zshrc`, or fish configuration files and never defines a `mongo-go` wrapper function/alias or enables interactive, pager, or `--shell` behavior.

The generated scripts complete all top-level flags from `--help` (including short flags), support both `--flag=value` and `--flag value`, complete static enum values (`--json relaxed|canonical`, `--authenticationMechanism ...`), use file completion for path flags (`--tlsCAFile`, `--tlsCertificateKeyFile`, `-f`/`--file`, `--config`), and complete `completion bash|zsh|fish`. The first positional argument completes `.js`/`.sql` files plus `mongodb://`, `mongodb+srv://`, and `completion`; later positionals complete files without guessing hosts or database names. Flag candidates are generated from the same flag definitions as `--help`, so a new flag cannot drift out of the completion scripts.

This is separate from the REPL's built-in Tab completion and syntax highlighting (commands, databases, collections, JavaScript/SQL methods), which keeps working unchanged. The outer script only completes arguments typed in your interactive shell before `mongo-go` starts.

Bash installation:

```bash
# Try it in the current shell
source <(mongo-go completion bash)

# Or write the completion file into the bash-completion directory
mkdir -p ~/.local/share/bash-completion/completions
mongo-go completion bash > ~/.local/share/bash-completion/completions/mongo-go
# macOS Homebrew example:
# mongo-go completion bash > "$(brew --prefix)/etc/bash_completion.d/mongo-go"
```

Zsh installation:

```zsh
# Try it in the current shell (after compinit)
autoload -Uz compinit && compinit
source <(mongo-go completion zsh)

# Or write the completion file into a directory on $fpath (named _mongo-go)
mkdir -p ~/.zsh/completions
mongo-go completion zsh > ~/.zsh/completions/_mongo-go
# Add once to ~/.zshrc before compinit:
# fpath=(~/.zsh/completions $fpath)
# autoload -Uz compinit && compinit
```

Fish installation:

```fish
# Try it in the current shell
mongo-go completion fish | source

# Or write the completion file into fish's completion directory
mkdir -p ~/.config/fish/completions
mongo-go completion fish > ~/.config/fish/completions/mongo-go.fish
```

### REPL Tab Completion (Inside the Shell)

REPL Tab completion runs when you press `Tab` at the interactive REPL prompt (only on a TTY) and completes:

- **Meta commands**: `\connect`, `\watch`, `\history`, `\pset`, `\format`, `\out`, `\limit`, `\timing`, `\e`, `\?`, `\d`, `\o`, `\sql`, plus known argument values (`\format table/json/csv/tsv/markdown/vertical`, `\watch --diff/--no-diff/--diff-only`, `\pset pager on/off/always/default`, `\history clear`, `\timing on/off`, `\limit`).
- **SQL**: keywords matched case-insensitively and completed uppercase (`SELECT`, `FROM`, `WHERE`, `JOIN`, ...), collections after `FROM`/`JOIN`/`INTO`/`UPDATE`, and field names when the owning collection is unambiguous (including qualified `alias.field`).
- **JS**: `db.` collection names from the current database, `db.<collection>.` methods (`find`, `findOne`, `aggregate`, `insertOne`, `countDocuments`, ...), `use ` database names, `show ` targets (`dbs`/`collections`/...), and current session JS variables.

Catalog metadata comes from read-only catalog queries (`listDatabases`, `listCollections`, `listIndexes`) plus a bounded read-only field-name sample only when index information is insufficient. Field completion prefers `listIndexes` index keys; when indexes are insufficient, each collection may be sampled at most once per 30-second cache period, reading at most 20 documents with `maxTimeMS` (within the 200ms completion budget), extracting field names only and immediately discarding contents (document bodies are never cached, logged, or displayed; `system.*` collections are skipped). Sampling is read-only (works under `--readonly`), never executes user queries, and never performs writes; on timeout, failure, or insufficient budget field candidates are silently dropped without affecting static candidates or other completion. Completion never executes the current line and never writes. Candidates and errors never contain passwords or URI credentials, and completion on a `\connect` line triggers no queries at all (it never opens a new connection or queries the old server to guess the target).

Metadata is cached for 30 seconds by default. A successful `use` or `\connect` invalidates the cache and rebuilds it for the new database/connection, while a failed `\connect` keeps the old cache; switching connections never reuses old-database candidates. Catalog lookups are capped at 200ms: on timeout or error completion silently degrades to static candidates (meta commands, keywords, method names, variables) without printing errors, and concurrent lookups for the same dataset share one query.

A single candidate is inserted inline; multiple candidates complete the common prefix and list deterministic candidates (prefix match first, then alphabetical; collection case is preserved; names with spaces or special characters are quoted/escaped for the current syntax), capped at 50 entries with a remaining-count marker. `Tab` never executes the line or inserts a newline, an empty line does nothing, and multi-line continuation input is preserved. Completion is enabled only for `Tab` at the interactive REPL prompt: non-TTY stdin, pipes, scripts, `--eval`, `--shell` init scripts, the pager, and `\watch` loops never trigger it. This is separate from `mongo-go completion bash|zsh|fish`, which only completes outer CLI arguments before `mongo-go` starts.

## Write Safety (`WriteGuard`)

All write protection is decided in one place (`WriteGuard.Check(op, policy)`) using a session-level policy that stays active across `db.getSiblingDB(...)`, `use`, and reconnects:

- **Priority**: `--readonly` > `--dry-run` > destructive confirmation (`--yes` / REPL) > execute.
- **`--readonly`** (client-side guard only — it is not a substitute for a server-side read-only database user): every write, destructive operation, and unknown server command is refused with `write blocked by --readonly` and exit code `3`; `--yes` and `--dry-run` have no effect. Reads still execute.
- **`--dry-run`**: reads execute normally; each intercepted write prints `[dry-run] NOT EXECUTED: <op summary>` followed by `DRY-RUN: nothing executed` to **stderr** (stdout remains purely read-query data). JS write methods return `{acknowledged:false, dryRun:true}`; skipped aggregate `$out`/`$merge` results also support `toArray()` (returns `[]`) and `hasNext()` (returns `false`), so expressions such as `db.c.aggregate([{$out:"bak"}]).toArray()` work without a `TypeError`. SQL DML previews include the compiled command and a `(matched: N)` count estimate (using `--timeout`; timeout/failure prints `matched: unavailable (timeout)`). Unknown server commands are refused under `--dry-run` (exit `3`). `--yes` does not bypass `--dry-run`.
- **Destructive confirmation**: confirmation only happens inside the interactive REPL, which prompts on stderr (`WARNING: this will DELETE ALL DOCUMENTS in "<db>.<coll>". Continue? [y/N]: `); only `y`/`yes` (case-insensitive) executes; anything else or EOF prints `Cancelled: no changes were made.` and performs zero changes. Non-REPL runs (`-f`, `--eval`, positional scripts, stdin/pipes) never prompt—even if stdin is a terminal—and destructive operations without `--yes` are refused with exit code `3`. `--yes` only skips confirmation: it never overrides `--readonly` and never makes `--dry-run` execute. A refused operation itself makes no change, but statements executed earlier in the same run are not rolled back; only `--dry-run` guarantees zero changes for the entire run.
- **Server command whitelist (fail closed)**: read-only commands (`find`, `count`, `distinct`, `explain` with recursive inner-command checks, `aggregate` with pipeline/`$unionWith` scanning for `$out`/`$merge`, inline `mapReduce` (read-only only for `out: {inline: <truthy>}` document form with no other keys; string `out` including `"inline"` is a collection target and classified as write), `listDatabases`, `listCollections`, `listIndexes`, stats/info/ping/repl/currentOp/log/parameter/users/roles/getMore/killCursors, etc.) are allowed; known writes are `insert`/`update`/`delete`/`create`/`findAndModify`/`renameCollection`/`createIndexes`/`dropIndex`/`collMod`/user commands and more; `drop`, `dropDatabase`, `dropIndexes` (full), and `aggregate` with `$out` are destructive; anything unknown is refused under `--readonly` and `--dry-run`.
- **Destructive operations**: `deleteMany` / `updateMany` / `remove` / `update(..., {multi:true})` with missing, `undefined`, or `{}` filters; `findOneAndDelete`, `findOneAndUpdate`, `findOneAndReplace` with missing/`undefined`/`{}` filters; `bulkWrite` and `initializeOrderedBulkOp`/`initializeUnorderedBulkOp` `.execute()` containing empty-filter multi-document `deleteMany`/`updateMany`/`remove`/`update` ops; `drop()`, `dropDatabase()`, `dropIndexes()` / `dropIndexes("*")`; aggregation `$out` (including inside `$unionWith`); and SQL `UPDATE`/`DELETE` without `WHERE` or with a tautological `WHERE` (`TRUE`, `1`, `1=1` and their parenthesized/`AND` combinations). Ordinary writes (`insert*`, `save`, `updateOne`, `replaceOne`, `deleteOne`, filtered multi writes, `$merge`, `createIndex(es)`, `dropIndex(name)`, `renameCollection`, `createView`, `createCollection`, `createUser`/`dropUser`, `setProfilingLevel`, `killOp`, SQL `INSERT`/upsert and filtered `UPDATE`/`DELETE`) do not prompt but are still blocked by `--readonly`/`--dry-run`.
- **SQL migration note**: the old hard error for `UPDATE`/`DELETE` without `WHERE` has been removed. Such statements now compile to an empty filter and flow through WriteGuard as destructive: add `--yes` for non-interactive scripts (or confirm in the REPL), or use `--dry-run` to preview. Non-tautological predicates such as `_id != null`, `a = a`, or `1 OR 0` remain plain writes.
- **Exit codes**: `0` success (including `--dry-run` with no write previews); `1` query/syntax/runtime/unknown help topic/missing password, or `DESCRIBE`/`SHOW INDEXES` on a nonexistent collection; `2` CLI usage or flag error; `3` safety refusal (`--readonly`, unknown command under `--dry-run`, destructive without `--yes`); `4` `--dry-run` previewed at least one write. In non-interactive JS runs, even if a script catches `SecurityError` in `try/catch`, the process still exits `3` (or `4` if only dry-run previews occurred). REPL command failures or cancellations do not change the process exit code.

## Authentication, Profiles & Secrets

Password sources are resolved in this priority order:

1. Explicit `-p <value>` / `--password=<value>`
2. Bare `-p` (explicitly requests an interactive password prompt)
3. `MONGO_GO_PASSWORD` environment variable (used when a loaded profile or username needs a password)
4. Interactive prompt on a TTY; in non-TTY mode the CLI exits with code `1` before connecting

A bare `-p` in priority 2 explicitly requests an interactive prompt: in non-TTY mode it exits with code `1` and does **not** fall back to `MONGO_GO_PASSWORD`.

Profiles never store plaintext passwords: `--save-profile` strips passwords from URIs and omits the `password` field, printing a warning on stderr when a password was provided/stripped (use `MONGO_GO_PASSWORD` or `-p` when connecting). Legacy profiles that still contain plaintext passwords keep working but emit a one-time stderr warning, and re-saving removes the secret. Password masking (`***`) covers connection URIs, single-line `db.auth("u","p")` calls (including string-mechanism calls such as `db.auth("u","p","SCRAM-SHA-256")`, and `db.getSiblingDB("admin").auth(...)` / `connect(...).auth(...)`), profile listings, banners, and driver/server errors. Single-line `db.auth("u","p",{mechanism:...})` with an options object and `.auth(` calls split across lines are not covered (see Known Limitations). Existing `~/.mongo-go_history` (or `MONGO_GO_HISTORY`) is atomically rewritten with credentials redacted (mode `0600`) on startup when needed; every REPL command is redacted before being saved to history, including URI userinfo, `?password=` query parameters, `db.auth(...)`, `--password`/`-p`, and `MONGO_GO_PASSWORD`. History directory/file permissions (`0700`/`0600`), the 1000-entry limit, consecutive deduplication, `--no-history`, and `\history` behavior are documented in [REPL History Persistence](#repl-history-persistence-history). History redaction is applied per line.

> Note on `-p`: a `-p` immediately followed by a non-flag argument is treated as the password value (`-p <value>`). To pass a script path or positional target after the password, separate flags from positionals with `--` (for example, `mongo-go -u alice -p secret -- script.js`). A bare `-p` with no value prompts interactively.

## Help & Error Guidance

- `help()` prints the command overview; `help("<topic>")` (case-insensitive, also `help <topic>`) prints focused help and examples for `sql`, `find`, `format`, `crud`, `index`, `describe`, `cluster`, `connect`, `watch`, `shell`, and `pset`. Unknown topics are reported on stderr with the sorted topic list (non-interactive exit code `1`; the REPL returns to the prompt).
- SQL lexer/parser errors report `Error: SQL syntax error at line L, column C: ...` with a `near:` snippet and a `hint:` fix suggestion (including did-you-mean for mistyped keywords such as `FORM → FROM`). Positions are absolute across `-f` files and stdin streams, and relative to the string/block for `--eval` and the REPL. The complete supported subset, NULL/`_id` semantics, JOIN limits, and rewrite alternatives live in the [SQL Support Matrix](docs/sql-support.md) (also `help("sql")`).
- Unknown JS methods provide did-you-mean candidates (e.g. `Did you mean findOne?`), clearly mark unsupported high-frequency `mongosh` APIs (change streams, sessions/transactions, GridFS, Node.js runtime globals, `rs.*`/`sh.*` admin operations), or suggest `db.runCommand(...)`. Unsupported mongosh entry points print one actionable hint on stderr pointing to [docs/mongosh-compat.md](docs/mongosh-compat.md), and scripts still exit non-zero with clean stdout. Custom properties such as `db.users.x = 1` keep normal JS semantics.

## Known Limitations

- **Credential redaction**: single-line `db.auth("u","p")` and `db.auth("u","p","SCRAM-SHA-256")` (string mechanism) are masked, but the options-object form `db.auth("u","p",{ mechanism: "SCRAM-SHA-256" })` and `.auth(` calls split across multiple lines are not redacted. Keep such calls off persistent history files or use environment-based credentials.
- **Standalone `desc` identifier**: a bare `desc` statement (or a standalone JS variable named `desc` on its own line) is parsed as the `DESC` inspect command and reports a missing-collection syntax error. Use `DESCRIBE <coll>` for inspection and choose another JS variable name; expressions such as `desc = 1`, `desc()`, `desc.x`, `var desc = 1`, `print(desc)`, and `db.desc.find()` still execute as JavaScript.
- **Destructive confirmation coverage**: `findOneAndDelete` / `findOneAndUpdate` / `findOneAndReplace` with an empty filter trigger confirmation; `$merge` does **not** trigger confirmation (it is a plain write); aggregation `$out` **does** trigger confirmation. `deleteOne`, `updateOne`, `replaceOne` (even with empty filters), `dropIndex(name)`, `renameCollection`, and `createIndex` are ordinary writes and do not prompt.
- **mongosh compatibility scope**: see [mongosh compatibility differences](docs/mongosh-compat.md) for the supported API list, known unsupported features (sessions/transactions, change streams, GridFS, Node.js runtime APIs, sharding/replica-set admin helpers), and alternative commands. All supported compatibility APIs behave identically in the REPL, `--eval`, script files, and `--shell`.
- **No rollback on refusal**: only `--dry-run` guarantees zero changes for the whole run. A refused operation makes no change itself, but statements that already executed earlier in the same script/session are not rolled back.
- **`--readonly` is client-side only**: it is a session-level allowlist guard (including recursive `explain`/`aggregate`/`mapReduce` classification) and does not replace a server-side read-only MongoDB user. `runCommand`/`adminCommand` use a fail-closed read-only whitelist; `mapReduce` is read-only only for the document form `out: {inline: <truthy>}` with no other keys, while a string `out`—including `"inline"`, which names a collection—is treated as a write.
- **Non-REPL confirmation rules**: confirmation prompts exist only in the interactive REPL. `-f`, `--eval`, positional scripts, stdin, and pipes always use non-REPL rules (destructive operations require `--yes`) even when stdin is a terminal. In non-interactive JS runs, catching `SecurityError` in `try/catch` still leaves the process exit code at `3`.

## Supported Shell API

- **Shell Commands**: `show dbs|databases|collections|tables|indexes|users|roles|profile|log`, `DESCRIBE` / `DESC` / `\d <coll> [LIMIT n]`, `SHOW INDEXES [FROM|ON] <coll>`, `use <db>`, `it` (paginate JS & interactive SQL cursors), `cls`, `help` / `help("<topic>")`, `exit`, `quit`, `\format [table|json|csv|tsv|markdown|vertical]`, `\limit [N|off]`, `\timing [on|off]`, `\out [file]` / `\o [file]`, `\pset [pager [on|off|always|default|<command>]]`, `\sql`, `\watch [interval] [count]` / `\watch [--diff|--no-diff|--diff-only] [interval] [count]`, `\connect [<mongodb-uri>]`, `\history [n]`, `\history clear`, `\e` (interactive REPL external editor), `\? [topic]`
- **SQL Queries**: `WITH ... AS (...)` CTEs, `SELECT [DISTINCT]`, `FROM` (collections, CTEs, or `(SELECT ...)` derived tables), `INNER JOIN` / `LEFT JOIN ... ON` (collections, CTEs, or derived tables), `UNNEST(array_expr)` (comma, `CROSS JOIN`, `INNER JOIN`, `LEFT JOIN`, `WITH ORDINALITY` / `WITH OFFSET`), `WHERE` (`AND`/`OR`/`NOT`, `[NOT] IN (values | SELECT ...)`, `BETWEEN`, `LIKE`/`ILIKE`, `IS NULL`), `CASE WHEN ... THEN ... ELSE ... END`, string/date/null/math scalar functions (`LOWER`/`UPPER`/`TRIM`/`LENGTH`/`CONCAT`/`SUBSTR`/`LEFT`/`RIGHT`/`REPLACE`/`SPLIT`/`STRPOS`, `YEAR`/`MONTH`/`DAY`/`HOUR`/`MINUTE`/`SECOND`/`DATE_FORMAT` (MongoDB `$dateToString` format specifiers, e.g. `%Y-%m-%d %H:%M:%S`)/`DATE_TRUNC`/`DATE_ADD`/`DATE_SUB`/`DATE_DIFF`/`NOW`/`TO_DATE`, `COALESCE`/`IFNULL`/`NULLIF`/`ABS`/`CEIL`/`FLOOR`/`ROUND`), `GROUP BY` (columns, expressions, or aliases), `HAVING`, `COUNT`/`SUM`/`AVG`/`MIN`/`MAX`, `ORDER BY`, `LIMIT`/`OFFSET`, `INSERT ... [ON CONFLICT ... DO NOTHING | DO UPDATE SET ...]`, `UPDATE`, `DELETE`, `EXPLAIN`
- **Global Helpers**: `ObjectId` (including `new ObjectId()` and `ObjectId.isValid()`), `ISODate`, `NumberInt`, `NumberLong`/`Long`, `NumberDecimal`/`Decimal128`, `EJSON` (`stringify`/`parse`), `UUID`, `BinData`, `Timestamp`, `print`, `printjson`, `sleep`, `load`, `pwd`, `ls`, `cat`, `version`
- **Database (`db.*`)**: `getName`, `getMongo` (`getDB(name)`, `getDBNames()`), `getSiblingDB`, `getCollection`, `getCollectionNames`, `getCollectionInfos`, `createCollection`, `dropDatabase`, `runCommand`, `adminCommand`, `stats`, `version`, `serverStatus`, `hostInfo`, `hello`, `currentOp`, `killOp`, `getProfilingStatus`, `setProfilingLevel`, `getUsers`, `createUser`, `dropUser`
- **Collection (`db.<coll>.*`)**: `find`, `findOne`, `insertOne`, `insertMany`, `insert`, `save`, `updateOne`, `updateMany`, `update`, `replaceOne`, `deleteOne`, `deleteMany`, `remove`, `findOneAndUpdate`, `findOneAndReplace`, `findOneAndDelete`, `bulkWrite`, `initializeOrderedBulkOp`, `initializeUnorderedBulkOp`, `countDocuments`, `count`, `estimatedDocumentCount`, `distinct`, `aggregate`, `mapReduce`, `createIndex`, `createIndexes`, `getIndexes`, `dropIndex`, `dropIndexes`, `drop`, `stats`, `dataSize`, `storageSize`, `totalIndexSize`, `totalSize`, `isCapped`, `validate`, `renameCollection`
- **Cursor**: `sort`, `limit`, `skip`, `projection`, `batchSize`, `hint`, `comment`, `maxTimeMS`, `pretty`, `toArray`, `count`, `hasNext`, `next`, `forEach`, `map`, `explain`
- **Cluster**: `rs.status()`, `rs.conf()`, `rs.hello()`, `rs.isMaster()`, `sh.status()`, `sh.getBalancerState()`, `sh.isBalancerRunning()`

## Project Structure

```text
mongo-go/
├── cmd/mongo-go/       # CLI entrypoint
├── internal/
│   ├── bsonconv/       # JS <-> BSON conversion & BSON shell constructors
│   ├── client/         # MongoDB driver v2 session, TLS, auth & prompt state
│   ├── completion/     # Outer-shell completion script generator (bash/zsh/fish)
│   ├── config/         # mongosh-compatible CLI flag & URI parser
│   ├── engine/         # Goja JS runtime, shell preprocessor, db/collection/cursor/rs/sh
│   ├── output/         # Colored pretty-printer, Extended JSON & ASCII table formatter
│   ├── repl/           # Readline REPL, multi-line input & Tab completion
│   └── sql/            # Zero-dependency SQL lexer, parser & MongoDB compiler
├── Makefile
└── PLAN.md
```

## Contributing

Contributions are welcome! Please read [CONTRIBUTING.md](CONTRIBUTING.md) before opening a pull request.

## License

This project is licensed under the [MIT License](LICENSE).
