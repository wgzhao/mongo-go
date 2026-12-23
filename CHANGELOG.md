# Changelog

All notable changes to this project will be documented in this file.

The format is based on [Keep a Changelog](https://keepachangelog.com/en/1.1.0/),
and this project adheres to [Semantic Versioning](https://semver.org/spec/v2.0.0.html).

## [Unreleased]

## [1.1.0] - 2026-12-23

Introduces the public **Go SDK** (`mongosql` & `mongosql/driver`), enabling Go applications to embed the SQL-to-MongoDB compiler and execution engine with zero JS/REPL dependencies.

### Added

- **Public `mongosql` Go SDK (`mongosql/`) (#70)**:
  - Offline SQL compilation and plan inspection (`Compile`, `Explain`, `CountParams`, `(*Plan).FormatExplain()`, `(*Plan).IsWrite()`).
  - Native MongoDB execution via package-level functions (`Query`, `Exec`, `OpenCursor`, `QueryPlan`, `ExecPlan`, `OpenPlanCursor`) and a reusable, goroutine-safe `Executor` (`mongosql.New(db, opts...)` with immutable `WithOptions`).
  - Execution safety guardrails (`WithReadOnly`, `WithAllowDestructive`, `WithMaxRows`) and sentinel errors (`ErrReadOnly`, `ErrDestructiveWrite`, `ErrNotQuery`, `ErrNotDML`, `ErrNilDatabase`, `ErrNilPlan`, `ErrNilExecutor`).
  - Depends strictly on `go.mongodb.org/mongo-driver/v2` with zero `goja`, `readline`, or `pflag` dependencies.
- **Standard `database/sql` driver (`mongosql/driver`) (#70)**:
  - Registers the `"mongogo"` driver (`sql.Open("mongogo", uri)`) with shared `*mongo.Client` connection pooling and `OpenDB`/`NewConnector` helpers for wrapping an existing `*mongo.Database`.
  - Supports multi-host MongoDB URIs while parsing and stripping driver-specific options (`database`, `readOnly`, `allowDestructive`, `maxRows`, `starMode`, `schemaSampleSize`).
  - Implements `driver.NamedValueChecker` (supporting BSON primitives like `bson.ObjectID` and `bson.Decimal128` alongside `sql.Null*`, `driver.Valuer`, and named scalar types), `SELECT *` column discovery (`infer` and `json` modes), and BSON-to-`driver.Value` mapping.
- **SQL parameter placeholders (`internal/sql/`) (#70)**:
  - Added positional (`?`) and numbered (`$1`, `$2`, ...) parameter placeholders across `SELECT`, `LIMIT`/`OFFSET`, subqueries, and DML statements, with strict scalar/BSON-primitive allowlist binding to prevent MongoDB operator injection.
- **Release workflow Go proxy & `pkg.go.dev` indexing (`.github/workflows/release.yml`)**: Automatically notifies `proxy.golang.org` and `pkg.go.dev` on versioned releases so published SDK docs are indexed promptly.

### Changed & Security

- **Hardened DML destructive-write detection (`internal/sql/`, `internal/sqlexec/`) (#70)**: Any `UPDATE` or `DELETE` whose compiled MongoDB filter is empty (`{}`) — including tautological `WHERE` clauses (`2 > 1`, `'a' = 'a'`, `x = 1 OR 1 = 1`, `? = ?`) or hand-constructed empty-filter plans — is now flagged as destructive.
- **Shared headless SQL executor (`internal/sqlexec/`, `internal/engine/sql_exec.go`) (#70)**: Unified CLI and SDK SQL execution paths (both `SELECT` cursors and DML writes including two-phase `ON CONFLICT` upserts).

## [1.0.0] - 2026-12-23

First General Availability (GA) release of **mongo-go** — a pure Go, zero-CGO MongoDB 4.0+ shell with a built-in SQL-like query engine.

### Highlights

- **Built-in SQL Engine & `EXPLAIN ANALYZE`**: Query and modify MongoDB collections with mysql/psql-style `SELECT`, `WHERE`, `GROUP BY`/`HAVING`, same-database equality `INNER`/`LEFT JOIN`, `WITH` CTEs, derived tables, `UNNEST`, `CASE WHEN`, scalar functions, strict SQL three-valued `NULL` semantics, `INSERT ... ON CONFLICT`, `UPDATE`, `DELETE`, offline `EXPLAIN`, and `EXPLAIN ANALYZE SELECT` with index advice.
- **Interactive REPL & DBA Ergonomics**: Context-aware Tab completion (SQL, JS, meta-commands, indexes/fields), real-time syntax highlighting, persistent redacted history (`~/.mongo-go_history`, `\history`), external editor (`\e`), interactive pager (`PAGER` / `\pset pager`), live query monitoring (`\watch --diff` / `--diff-only`), runtime connection switching (`\connect`), `--shell` init scripts, first-run `\hints`, and fast `_id`-descending `DESCRIBE` / `\d` (default `20` docs, `5s` timeout cap, explicit `SAMPLE [n]`).
- **Unified Safety & Credential Protection**: Single session-level `WriteGuard` (`--readonly`, `--dry-run`, `--yes`, interactive destructive confirmation, `0/1/2/3/4` exit-code contract), opt-in machine-bound `AES-256-GCM` encrypted profile passwords (`--save-password`), `MONGO_GO_PASSWORD`, and credential redaction across output, errors, and history.
- **Multi-Platform Distribution**: Static zero-CGO archives for Linux, macOS, and Windows, plus Linux `.deb` / `.rpm` packages (nFPM + Gemfury) and outer shell completion (`mongo-go completion bash|zsh|fish`).

### Fixed & Maintenance (since `v1.0.0-rc3`)

- **Release packaging (`nfpm.yaml`) (#66)**: Enabled environment variable expansion for `BIN_PATH` so nFPM resolves the staged Linux binary cleanly during `.deb` / `.rpm` packaging.
- **CI workflow scheduling (`.github/workflows/ci.yml`) (#67, #68)**: Switched scheduled CI runs to weekly cadence and skipped redundant push triggers alongside pull-request checks.

> Consolidates all changes from `v1.0.0-rc1`, `v1.0.0-rc2`, and `v1.0.0-rc3` below.

## [1.0.0-rc3] - 2026-12-22

### Added

- **Linux `.deb` / `.rpm` packaging with nFPM (`nfpm.yaml`, `.github/workflows/release.yml`, `README.md`, `README_zh.md`) (#63)**:
  - Added root `nfpm.yaml` (using `version_schema: semver`) to package the static `mongo-go` binary (`/usr/bin/mongo-go`), `LICENSE`, and `README.md` for `linux/amd64` and `linux/arm64`.
  - Updated the release workflow to install pinned `nfpm` `v2.49.2` with SHA-256 verification, build `.deb` and `.rpm` packages into `dist/`, include them in `checksums.txt`, and add Linux package install hints to release notes and bilingual READMEs.
- **Gemfury package publishing (`.github/workflows/release.yml`) (#64)**: Uploads built `.deb` and `.rpm` packages to Gemfury (`push.fury.io/xplore/`) after publishing the GitHub Release (skipped cleanly when `FURY_TOKEN` is unset).
- **Landing page social metadata & favicon (`site/`) (#61)**: Added Open Graph and Twitter Card meta tags, an OG preview image, and a favicon.
- **README downloads badge (`README.md`, `README_zh.md`) (#62)**: Added the GitHub release downloads badge.

## [1.0.0-rc2] - 2026-12-21

### Added

- **Opt-in encrypted profile passwords (`--save-password`) (`internal/config/`, `cmd/mongo-go/`) (#57)**:
  - `--save-profile` continues to strip passwords by default and never writes plaintext secrets to disk.
  - Added `--save-password` to store a machine-bound `AES-256-GCM` encrypted password (`password_enc: "v1:..."`) in `profiles.json` using a key derived from the host machine identifier (`IOPlatformUUID` on macOS, `/etc/machine-id` on Linux, `MachineGuid` on Windows, with hostname fallback) and OS user identity.
  - Prompts interactively on `stderr` with no echo when `--save-password` is passed without a password value; `--list-profiles` displays `[password saved]` without leaking secrets, and cross-machine decryption failure returns an actionable re-authentication/re-save hint.
- **README SQL query demo GIF (`site/assets/demo.gif`, `site/assets/demo.tape`, `site/assets/demo-seed.js`) (#59)**: Added a reproducible VHS recording showcasing multi-clause SQL (`INNER JOIN` / `GROUP BY` / `HAVING`), `EXPLAIN`, and `\format vertical` + `EXPLAIN ANALYZE` in both `README.md` and `README_zh.md`.

### Changed

- **Fast default `DESCRIBE` sampling (`internal/engine/`) (#56)**: Changed default `DESCRIBE` / `\d` sampling to `_id` descending with limit `20` for faster inspection on large collections.
- **Streamlined bilingual READMEs and separated landing page into `site/` (`README.md`, `README_zh.md`, `site/`, `.github/workflows/`) (#58)**: Trimmed `README.md` and `README_zh.md` from 302 to 135 lines, moved `Project Structure` to `CONTRIBUTING.md`, and moved the 12 landing page web assets from `docs/` to `site/` so documentation edits no longer trigger GitHub Pages rebuilds.
- **Streamlined unit test suite (#54)**: Consolidated redundant unit tests and removed obsolete PR documentation assertions.

### Fixed

- **Interactive `-p` password prompt display (`cmd/mongo-go/auth.go`) (#57)**: Fixed bare `-p` blocking without displaying a prompt (caused by `ergochat/readline`'s `ReadPassword` ignoring its `prompt` argument). Now prints `Enter password: ` to `stderr` with no echo so redirected `stdout` remains clean.
- **MongoDB < 4.0 wire version hint (`internal/client/`) (#55)**: Added a clear MongoDB 4.0+ baseline hint when connecting to servers with an unsupported wire protocol version and documented the baseline across guides.

## [1.0.0-rc1] - 2026-12-21

### Added

- **Go SDK roadmap & design draft (`docs/sdk-roadmap.md`)**: Documented the post-v1.0.0 plan for exposing a lightweight, zero-CLI-dependency `mongosql` compilation/execution package (`v1.1.0`), a standard `database/sql` driver (`v1.2.0`), and an optional headless engine SDK, while keeping `internal/` private during the `v1.0.0` GA stabilization cycle.
- **Task guides and shell completion guide (`docs/guides/en/`, `docs/guides/zh/`, `README.md`, `README_zh.md`) (#44, #45)**:
  - Added seven bilingual task-oriented guides with a uniform structure (applicable scenarios, prerequisites, copyable commands, redacted expected output, parameters/defaults, troubleshooting, related commands/help): slow-query troubleshooting (`EXPLAIN ANALYZE SELECT` columns, `\format json` fields, `COLLSCAN`/index advice, `\watch --diff`), continuous observation (`\watch` syntax, TTY diff/`--diff-only`, non-TTY count requirement, `\out` exports, machine-readable formats disabling diff), init scripts & automation (`--shell init.js` vs `--eval`, non-zero failure without REPL, init `\connect`, cleared previous query and closed leftover `\out`, persistent `--readonly`, `--no-history`/`MONGO_GO_HISTORY`), multi-environment switching (`\connect` URI rules, failure preservation, URI-authoritative TLS including `?tls=false`, credential/history redaction, `\watch` reset), SQL mode getting started & migration (mysql/psql-style queries, three-valued `NULL`/missing-field semantics, same-database equality `JOIN` limits, unsupported syntax and rewrites, `_id` auto-conversion warning), REPL efficiency (Tab completion coverage, 30s cache TTL/200ms budget/≤20-doc field sampling, history 1000 entries/`~/.mongo-go_history`/legacy migration, `\e` with 1 MiB read cap, `\hints`/`\?`), and standalone shell completion installation/troubleshooting (`mongo-go completion bash|zsh|fish` temporary source and persistent bash-completion/`fpath`+`compinit`/fish installs, outer CLI vs REPL built-in completion, `--nodb` and common failure fixes).
  - Streamlined `README.md`/`README_zh.md`, moving detailed references into `docs/guides/` and adding English "Task Guides" and Chinese "任务指南" indexes linking all seven language-matched guides.
  - Added a documentation test validating guide completeness, bilingual counterparts, relative links, code-fence language tags, key defaults, and control-character-free files.

- **First-run hints and `\hints` (`internal/hints/`, `internal/engine/`, `cmd/mongo-go/`) (#41)**:
  - The first interactive REPL startup now prints a five-line (header plus four entries) "Next steps" guide once after the banner and before the prompt, only listing capabilities that exist in this build (`\?`, a placeholder `SELECT ... LIMIT 5;` example, `EXPLAIN ANALYZE SELECT ...`, `\watch`, Tab completion, `\e`, `\history`, `\hints`); `--nodb` includes `\connect <uri>`. The guide is plain text with no ANSI colors, credentials, or host details.
  - Added the repeatable `\hints` shell meta-command (also listed in `\?`, `help("shell")`, `--help`, REPL completion candidates, shell command recognition, and the timing-skip table). Its output bypasses an active `\out` export and the pager, is never written to history, and works under `--readonly`/`--dry-run`.
  - First-run state is stored per user at `os.UserConfigDir()/mongo-go/seen-hints` (directory `0700`, file `0600`) with an injectable path for tests; a second startup does not show the guide, and write failures silently degrade to showing it without blocking startup. `--quiet`, non-TTY stdin/pipes, scripts, `--eval`, `--shell` init scripts, and `completion` never show the guide or consume the first-run state; `--shell` that successfully enters the interactive REPL counts as a normal startup. Runtime `\connect`, `use`, `\watch`, and the pager never repeat the guide.
  - Added unit/CLI tests for first-run once-only display, second-start suppression, repeatable `\hints`, `--quiet`/non-TTY/script/`--eval`/`--shell` init suppression without consuming state, `--shell` REPL entry, state file `0600`/directory `0700` permissions, write-failure degradation, `--nodb` `\connect` line, runtime non-repetition, `\out`/pager bypass, history exclusion, `--readonly`/`--dry-run`/`--no-color`, and capability/doc/control-character checks; updated English/Chinese READMEs, `--help`, `\?`, `help("shell")`, and CHANGELOG.

### Changed

- **Concise 80-column CLI & interactive help (`cmd/mongo-go/`, `internal/engine/`) (#50)**: Streamlined `--help` and interactive `help(...)` / `\?` output to a clean 80-column layout.
- **Release workflow prerelease support (`.github/workflows/release.yml`)**: Automatically passes `--prerelease` to `gh release create` for prerelease tags (e.g. `v1.0.0-rc1`) and uses `versionsort.suffix=-` when computing changelog comparison tags.
- **Landing page hero slogan (`docs/`) (#51)**: Redesigned hero slogan typography and hierarchy for bilingual zh/en views.

### Fixed

- **P0/P1/P2 stability, performance, and architecture hardening (#46, #47, #48, #49)**:
  - Hardened `goja` JS execution (stack/file-size/load-depth caps and interrupt handling), SQL parser recursion depth limits, REPL completion sampling, and `WriteGuard` safety enforcement (#47).
  - Implemented P1 performance and stability hardening across query execution, cursor tracking, and output paths (#48).
  - Decomposed oversized `Engine` and internal files into focused modules and hardened persistent history file locking (#49).
- **SQL keyword Tab completion casing (`internal/repl/`) (#52)**: Matched the user's typed prefix case when completing SQL keywords in the REPL.

## [0.9.0] - 2026-12-20

### Added

**v0.9.0 feature highlights (value + minimal usage):**

- **Persistent redacted REPL history (#34)**: Keep command history across sessions in `~/.mongo-go_history` with credential masking, automatic legacy migration, and `\history` management — `\history 10` / `\history clear` (or `MONGO_GO_HISTORY=/path mongo-go mydb`).
- **Smarter REPL Tab completion (#35)**: Complete meta commands, SQL keywords/collections/fields, and JS `db.` collections/methods/properties from live read-only metadata — type `\format `, `SELECT * FROM us<Tab>`, or `db.users.fi<Tab>`.
- **External editor `\e` (#36)**: Edit the current input buffer (including multi-line continuation text) in `$VISUAL`/`$EDITOR` before submitting — type `\e`, edit, save and exit.
- **Watch change highlighting / diff-only (#37)**: Spot added, changed, and removed rows between `\watch` rounds, with diff auto-enabled only for interactive colored `table`/`vertical` output — `\watch --diff 2 5` or `\watch --diff-only 0.5 5`.
- **`--shell` + `\connect` init switching (#38)**: Run init connection switches before entering the REPL on the last successful target, with the previous query cleared and leftover `\out` closed — `mongo-go --shell init.js` or `mongo-go --nodb --shell --eval '\connect mongodb://localhost:27017/shop'`.
- **Expanded SQL syntax & three-valued NULLs (#39)**: Run SQL with `LIKE ... ESCAPE`, NULL-safe `NOT IN`, same-database equality `JOIN`, multi-column `HAVING`, and `EXPLAIN ANALYZE` — `SELECT name FROM users WHERE name LIKE 'A!%' ESCAPE '!' AND role NOT IN ('guest', NULL)`.

- **SQL Syntax Coverage Matrix, Three-Valued NULL Semantics & Positioned Unsupported-Syntax Errors (`internal/sql/`, `internal/engine/`, `docs/sql-support.md`)**:
  - Audited and documented the full SQL subset in the new bilingual `docs/sql-support.md` (linked from both `README.md` and `README_zh.md` and summarized in `help("sql")`): projection expressions/aliases, `DISTINCT`, `COUNT(*)`/`COUNT(col)`/`SUM`/`AVG`/`MIN`/`MAX`, multi-column `GROUP BY`/`HAVING` with `WHERE` before aggregation, multi-column `ORDER BY ASC/DESC`, `LIMIT/OFFSET`, dotted fields, `CASE WHEN`, scalar string/date/null/math functions, same-database `INNER`/`LEFT JOIN` with equality `ON` and `AS` aliases, `UNNEST`, non-recursive `WITH` CTEs, `FROM`/`JOIN` derived tables, and `WHERE [NOT] IN (SELECT ...)` subqueries.
  - Completed condition/expression coverage with `!=`/`<>`, `NOT` including nested `NOT (a AND b)`, `IS [NOT] NULL`, `[NOT] IN (values | SELECT ...)`, `[NOT] BETWEEN`, `LIKE`/`ILIKE`/`NOT LIKE` with anchored rune-safe regex conversion and optional `ESCAPE 'c'`, parentheses, and SQL precedence (`AND` binds tighter than `OR`).
  - Enforced SQL three-valued NULL semantics: BSON `null` and missing fields both map to SQL `NULL`; comparisons with `NULL` are `UNKNOWN`; `!=`, `NOT`, `NOT LIKE`, `NOT BETWEEN`, `NOT IN` lists/subqueries no longer match missing/null rows incorrectly; `NOT IN` with any `NULL` list item or subquery result returns zero rows; `IS NULL`/`IS NOT NULL` handle null/missing uniformly; `CASE` and aggregate expressions use the same logic. Documented `_id` 24-hex string auto-conversion to `ObjectId` with warning.
  - Added positioned errors with line/column, `near:` snippet, short reason, and `docs/sql-support.md` + `查看 SQL 支持矩阵` hint for unsupported syntax: window functions (`OVER`), `RIGHT`/`FULL OUTER JOIN`, `UNION`/`INTERSECT`/`EXCEPT`, non-equality or complex `JOIN ON`, cross-database/qualified `JOIN`, stored procedures (`CALL`/`EXEC`/`CREATE PROCEDURE`), DDL/transaction statements, `WITH RECURSIVE`, table-valued functions, and `RETURNING`; errors go to stderr and scripts/`--eval` exit non-zero.
  - Added table-driven unit tests and real-MongoDB integration tests comparing SQL results with equivalent hand-written Mongo queries for `JOIN`, `LIKE` escaping, `HAVING`, `OFFSET`, `NOT IN` NULL boundaries, NULL/missing fields, type mismatches, and error inputs; verified interactive, file/`--eval`, `EXPLAIN ANALYZE`, `\watch`, `\format`/`\out`, and `--readonly`/`--dry-run` behavior. Updated `--help`, `help("sql")`, shell help, `README.md`, `README_zh.md`, `docs/sql-support.md`, and `CHANGELOG`.

- **`--shell` + `\connect` Combined Experience (`cmd/mongo-go/`, `internal/engine/`, `internal/repl/`)**:
  - Init scripts (`--shell init.js`, `--shell --eval "..."`) can run `\connect` one or more times, including from `--nodb`: the REPL starts on the last successful connection/database (A -> B -> C ends on C), earlier connections are closed with the normal atomic switch/handle-invalidation rules, and queries before/after each switch use the current real target. A failed init `\connect` prints a redacted `Error: ...`, exits non-zero (`1`), does not enter the REPL, keeps the old session intact, and closes any unused connection; no half-switched state is exposed.
  - Entering the REPL clears the previous-query record used by `\watch`, so an init-script read-only query cannot be replayed by the first interactive `\watch` until a fresh query runs; `\limit`, `\timing`, `\format`, `\pset`, and `use` preferences continue to apply. A `\out` export left active by init is flushed and closed before the prompt, preserving file contents and restoring REPL output to stdout with a short notice on stderr (never polluting stdout).
  - The `--shell` banner is printed once after init on the final connection summary (password always masked as `***`; host, database, username visible, no duplicate summary when final equals startup) and the prompt uses the final database. Init scripts remain excluded from history; interactive input including `\connect` is recorded with credentials redacted.
  - `--readonly` and `--dry-run` persist across init `\connect` (an init write under `--readonly` exits `3` without REPL; under `--dry-run` previews and exits `4` without REPL), while `--no-history`, `--no-color`, `MONGO_GO_HISTORY`, and non-TTY `--shell` (run init then exit without reading stdin) keep working. REPL Tab completion rebuilds catalog caches from the final connection/database without stale startup-connection candidates (30s TTL / CatalogRevision invalidation preserved).
  - Added unit/CLI tests for init `\connect` success into REPL (final target B/C, final banner/prompt with password masked, old connections closed), failed init `\connect` non-zero/no REPL/redacted/unused closure, `--shell --eval '\connect B'`, `--nodb` init connect, multiple switches ending on C, init query then REPL `\watch` refusal, init `\out` flush/close, completion cache invalidation without A leftovers, readonly/dry-run persistence across switches, history isolation/redaction (`MONGO_GO_HISTORY`/`--no-history`), and non-TTY no-stdin behavior, plus a real-MongoDB integration test verifying query targets across init switches. Updated `--help`, `help("connect")`, `help("shell")`, shell help, English/Chinese READMEs (new “Switching Connections in Init Scripts” / “初始化脚本中切换连接” section), `docs/mongosh-compat.md`, and CHANGELOG (control-character scan clean).

- **Watch Change Highlighting / Diff-Only (`\watch [--diff|--no-diff|--diff-only] [interval] [count]`) (`internal/engine/`, `internal/output/`, `internal/repl/`, `cmd/mongo-go/`)**:
  - Extended `\watch` with mutually exclusive `--diff`, `--no-diff`, and `--diff-only` options allowed in any position (duplicates, conflicting combinations, and unknown options report a usage error; plain `\watch [interval] [count]` remains backward compatible). Default diff mode is `auto`: enabled only on an interactive TTY with color enabled and `\format table` or `vertical`; non-TTY, `--no-color`, `NO_COLOR`, and `json`/`csv`/`tsv`/`markdown` formats automatically keep the original plain output with no added ANSI or text. Explicit `--diff`/`--diff-only` in a non-TTY or machine-readable format reports an actionable error before the loop (non-zero in scripts/`--eval`) instead of silently ignoring it.
  - Diff semantics: the first round builds one baseline and shows the full result without highlighting; later rounds compare with the previous result, matching rows by `_id` when present and by full-row content hash otherwise. New rows are Added (green), same-`_id` changes are Changed (yellow), and missing previous rows are Removed. `--diff` shows the full current result plus `Added X, Changed Y, Removed Z` and lists up to 10 removed identifiers (`_id` or full row, then `... and N more`); `--diff-only` shows only added/changed rows plus the summary and prints the header plus `No changes.` when nothing changed; `vertical` highlights changed fields without breaking the key/value layout.
  - Memory and state boundaries: only one baseline copy is retained (capped at 10,000 rows or 8 MiB); exceeding the cap falls back to full plain output and emits `diff disabled: result too large` once, staying disabled for the rest of that loop. `\limit` truncation participates in diffing, and `EXPLAIN ANALYZE` result rows are captured into the same baseline/diff/`--diff-only` pipeline as other allowed read-only queries. The baseline resets on a new watch, successful `\connect`, round failure, and Ctrl-C, while a successful round still updates it when pager `q` only skips display. Existing `[watch]` headers, per-round `\timing`, `\format`, `\limit`, `\out` rejection, non-TTY count rules, pager behavior, and exit codes are preserved.
  - Added injectable-clock/result-sequence unit tests plus CLI tests covering option parsing, auto/color/format rules, ANSI presence, `_id` and content-hash Added/Changed/Removed, `No changes.`, `--diff-only`, removed-list cap, size-cap fallback with a single warning, pager skip baseline updates, state resets, timing, `\limit`, and vertical field highlighting; added `--diff`/`--no-diff`/`--diff-only` to REPL `\watch` Tab completion and updated `\?`, `help("shell")`, `help("watch")`, shell help, REPL completion docs, English/Chinese READMEs, `docs/mongosh-compat.md`, and CHANGELOG (control-character scan clean).
- **External Editor (`\e`) (`internal/repl/`, `internal/engine/`, `cmd/mongo-go/`)**:
  - Added the interactive-REPL-only `\e` meta-command to edit the current input buffer (including accumulated multi-line continuation text) in an external editor; saving and exiting submits the edited content once as ordinary REPL input through existing statement splitting, SQL/JS detection, meta-commands, and multi-line execution, then clears the buffer/continuation state for complete input; edited content that still ends in an incomplete statement (unclosed JS block, open quote, or multi-line SQL without a terminating semicolon) is retained in the REPL `... ` continuation buffer (or can be reopened with `\e`) instead of reporting a syntax error and discarding it. Arguments or extra content (`\e file.js` reserved for the future) report a usage error without launching an editor.
  - Editor selection priority is `$VISUAL` -> `$EDITOR` -> platform default (`vi` on Unix-like systems, `notepad` on Windows); empty/whitespace-only values are treated as unset and skipped. Missing/unavailable editors report an error explaining how to set `EDITOR` (for example `export EDITOR="vim"` or `export EDITOR="code --wait"`), preserve the buffer, and return to the prompt without hanging. Commands with arguments (`code --wait`, `vim -f`) are split respecting quotes and executed directly without a shell on Unix and Windows; the editor reuses terminal stdin/stdout/stderr and inherits the environment (`$TERM` unchanged).
  - Terminal raw mode/echo/signal handling is restored before launching the editor and REPL input state plus saved terminal state are restored afterward even on non-zero exit or crash. Temporary files use `os.CreateTemp` in the system temp directory with mode `0600` and recognizable `mongo-go-edit-*.js`/`.sql` names, contain only the current buffer (no logs/history), and are always cleaned up on success, failure, or Ctrl-C; read-back is capped at 1 MiB (1048576 bytes) and oversized content is rejected without hanging or excessive memory use.
  - Newlines are normalized; empty/whitespace-only or deleted files cancel without executing or changing the previous-query record. Non-zero editor exit prints `Editor exited with status N; nothing executed.`, does not execute, does not update history or the previous-query record, and preserves the original buffer. Successful edited content enters history redacted (the `\e` command itself is not recorded), updates the previous-query record for `\watch` when read-only, honors `--readonly`/`--dry-run`, works while `\out` is active, and keeps password redaction. Scripts, `--eval`, non-TTY stdin/pipes, and `--shell` init inputs reject `\e` with an explicit error (non-zero exit in scripts) and never launch an editor.
  - Added `\e` to shell command recognition, the timing-skip table, `\?`/`help("shell")` command lists, REPL meta-command completion candidates, `--help`, English/Chinese READMEs, and CHANGELOG; added injectable editor runner/temp-dir/environment tests plus real editor script end-to-end tests covering env priority, quoting/arguments, missing editors, non-zero exit buffer preservation, empty/deleted cancel, multi-line SQL/JS execution, 1 MiB rejection, `--readonly`, `\out`, history redaction, non-TTY rejection, `0600` permissions and cleanup on success/failure.
- **REPL Tab Completion Enhancement (`internal/repl/`, `internal/engine/`, `internal/client/`)**:
  - Tab completion now covers four line contexts at the interactive REPL prompt only: meta-command names (`\connect`, `\watch`, `\history`, `\pset`, `\format`, `\out`, `\limit`, `\timing`, `\?`, `\d`, `\o`, `\sql`) with known argument values (`\format table/json/csv/tsv/markdown/vertical`, `\pset pager on/off/always/default`, `\history clear`, `\timing on/off`, `\limit`); SQL keywords (case-insensitive matching, uppercase completion), collections after `FROM`/`JOIN`/`INTO`/`UPDATE`, and fields when the owning collection is unambiguous (including `alias.field`); JS `db.` collections, `db.<collection>.` methods, `use ` databases, `show ` targets, and current session JS variables.
  - Field candidates prefer `listIndexes` index keys; when index information is insufficient, each collection may be sampled at most once per 30s cache period with a bounded read-only sample of at most 20 documents using `maxTimeMS` (within the 200ms completion budget), extracting field names only and immediately discarding contents (document bodies are never cached, logged, or displayed; `system.*` collections are skipped). Timeout, failure, or insufficient budget silently drops field candidates without affecting static candidates or other completion. Sampling is read-only (works under `--readonly`), never executes user queries, and never writes; candidates/errors contain no URI credentials or passwords. Catalog metadata (`listDatabases`/`listCollections`/`listIndexes`) is cached for 30s and invalidated after successful `use` or `\connect` (failed `\connect` keeps old cache); switching connections never reuses old-database candidates, and `\connect` lines trigger no queries at all (never connect or query the old server). Catalog lookups cap at 200ms and silently degrade to static candidates on timeout/failure; concurrent lookups of the same dataset coalesce into one query.
  - Single candidates complete inline; multiple candidates complete the common prefix and list deterministic candidates (prefix match then alphabetical, original collection case preserved, special/space names quoted per syntax) capped at 50 entries with a remaining-count marker. Tab never executes the line or inserts a newline, empty lines do nothing, multi-line input is preserved, and completion is not enabled for non-TTY stdin, pipes, scripts, `--eval`, `--shell` init, the pager, or `\watch` loops.
  - Added injectable metadata source/clock/TTL unit tests covering all four contexts, common prefix and multi-candidate display/cap, timeout/failure degradation, cache TTL and use/connect success/failure invalidation, empty/multiline state, special-character quoting, singleflight concurrency, and non-TTY non-triggering, plus real-MongoDB integration tests for collection/field completion and `use` cache switching. Updated `help("shell")`, `\?`/shell help, `--help`, English/Chinese READMEs, and CHANGELOG, clearly separating REPL Tab completion from outer-shell `mongo-go completion`.
- **REPL History Persistence (`internal/repl/`, `internal/engine/`, `internal/config/`, `cmd/mongo-go/`)**:
  - Interactive REPL history now persists to `~/.mongo-go_history` by default (override with `MONGO_GO_HISTORY=<path>`), changing the previous default `~/.mongo_go_history`; parent directories are created `0700` and the history file `0600`. On startup, if the new default file does not exist and the legacy `~/.mongo_go_history` exists, its entries are read, redacted, and migrated to the new path with the same 0600/1000-entry/consecutive-dedupe rules, and the legacy file is rewritten redacted (mode 0600) so no plaintext credentials remain; if the new path already exists it is never overwritten (the legacy file is only scrubbed of credentials). Only interactive REPL inputs are recorded: non-TTY stdin, pipes, `--eval`, `-f`/script files, positional scripts, and `--shell` init scripts are never written.
  - Retains the latest `1000` entries (oldest dropped) and collapses consecutive duplicate commands. Appends use `O_APPEND` + `fsync` with a lock so concurrent `mongo-go` processes never truncate or corrupt the file and Ctrl-C/exit preserves existing history.
  - Startup skips corrupt/oversized (>64 KiB) lines or degrades to empty history with a one-time warning; read/write failures (read-only directory, disk full, permission denied) warn once and continue with in-memory history.
  - Added `\history [n]` (default 20, follows `\pset pager` and stays redacted) and `\history clear` (clears memory, readline history, and the file). `\watch` loops do not append duplicate entries; `\out` and other meta-commands are recorded normally; `\history` is listed in `\?` and `help("shell")`.
  - Credential redaction (`***`) now also covers URI `?password=` query parameters, `--password`/`-p` values, and `MONGO_GO_PASSWORD`, alongside URI userinfo and single-line `db.auth(...)`; existing history is atomically scrubbed on startup. Added `--no-history` to disable both reading and writing the history file (in-memory session history remains) and included it in `--help` and outer completion flag candidates.
  - Added unit/CLI tests covering `0600` file and `0700` directory permissions, cross-session persistence, consecutive dedupe, over-limit eviction, corrupt/large-line degradation with one warning, write failure resilience with one warning, credential redaction (including URI `?password=` and `-p`/`--password`), `--no-history`, non-TTY/script/eval non-recording, concurrent append integrity, `\history` output/pager/clear, and documentation/control-character checks. Updated `--help`, `help("shell")`, `\?`, English/Chinese READMEs, and CHANGELOG with path, legacy migration behavior, permissions, limit, disable method, and redaction policy.


### Upgrade Notes

- **SQL three-valued `NULL` semantics changed**: BSON `null` and missing fields now both evaluate as SQL `NULL`, and comparisons/`NOT`/`!=`/`NOT IN`/`NOT BETWEEN`/`NOT LIKE` follow SQL three-valued logic instead of the previous two-valued/missing-field behavior. For example, in `WHERE NOT (a = 1 AND b = 1)`, when `a = 1` is `TRUE` and `b` is `NULL` or missing, the `AND` result is `UNKNOWN` and `NOT UNKNOWN` is `UNKNOWN`, so that row is not returned; use `IS NULL`/`IS NOT NULL` when you need to include or exclude null/missing values explicitly. See `docs/sql-support.md` and `help("sql")` for the complete matrix.
- **REPL history default path changed**: History now defaults to `~/.mongo-go_history` (override with `MONGO_GO_HISTORY`). On REPL startup, a legacy `~/.mongo_go_history` is read, redacted, and migrated with the same `0600`/1000-entry/dedupe rules when the new default file does not exist, and the legacy file is rewritten redacted (or removed) so no plaintext credentials remain; an existing `~/.mongo-go_history` is never overwritten.
- **`\e` cancel and history rules**: A non-zero editor exit or empty/whitespace-only/deleted content cancels without executing and preserves the original buffer; `\e` itself is never recorded in history (successfully edited content is recorded redacted).
- **`\watch` diff defaults to `auto`**: Diff highlighting is enabled only on an interactive TTY with color enabled and `\format table` or `vertical`; non-TTY output, `--no-color`, `NO_COLOR`, and `json`/`csv`/`tsv`/`markdown` keep plain output with no added ANSI/text, and explicit `--diff`/`--diff-only` there reports an error before looping. Use `--no-diff` to force plain output on a TTY.
- **`JOIN` scope**: Only same-database `INNER JOIN`/`LEFT JOIN` with a single equality `ON left = right` is supported; cross-database/qualified joins, non-equality or complex `ON` conditions, `RIGHT`/`FULL OUTER JOIN`, `UNION`, window functions, and similar unsupported syntax fail with a positioned error pointing to `docs/sql-support.md` instead of being partially executed.
- **Tab completion field sampling exception**: Field candidates prefer `listIndexes` index keys; when indexes are insufficient, a collection may be sampled at most once per 30s cache period with a bounded read-only sample of at most 20 documents using `maxTimeMS` within the 200ms completion budget. Only field names are extracted and document bodies are immediately discarded; `system.*` collections are skipped, sampling never writes and works under `--readonly`, and timeout/failure silently drops field candidates.
- **`--shell` init scripts with `\connect`**: Multiple init `\connect` calls leave the REPL on the last successful connection/database (a failed init `\connect` exits non-zero without entering the REPL); entering the REPL clears the previous-query record so `\watch` cannot replay an init query, and a leftover `\out` export is flushed and closed with a stderr notice while REPL output returns to stdout. Non-TTY stdin keeps `--shell` non-interactive and never hangs.

### Behavior Changes

- **SQL condition and NULL semantics**: `WHERE` filtering now uses SQL three-valued logic (`UNKNOWN` is filtered out), `NOT (a = 1 AND b = 1)` needs `IS NULL`/`IS NOT NULL` for explicit null handling, `NOT IN` with a `NULL` list item or subquery result returns zero rows, and `LIKE`/`ILIKE` support `ESCAPE 'c'`; unsupported syntax returns positioned errors and scripts/`--eval` exit non-zero.
- **REPL history persistence and secrets**: Interactive inputs persist to `~/.mongo-go_history` with `0700`/`0600` permissions, 1000-entry limit, consecutive dedupe, credential redaction, and `\history`/`--no-history` controls; non-interactive entries are never recorded.
- **REPL completion and external editing**: Tab completion now queries read-only catalog metadata with a 30s TTL and 200ms budget (and a bounded ≤20-document field sample only when index keys are insufficient), while `\e` adds external-editor input editing for interactive sessions only.
- **`\watch` diff mode and `--shell` init switching**: `\watch` now performs change highlighting/diff-only when `auto` conditions match (or when explicitly requested), and `--shell` init scripts can switch connections with `\connect` before the REPL starts on the final target.

### Known Boundaries

- **SQL subset and JOIN limits**: Only same-database `INNER JOIN`/`LEFT JOIN` equality joins, non-recursive `WITH` CTEs, `FROM`/`JOIN` derived tables, and single-column `IN (SELECT ...)` / `NOT IN (SELECT ...)` are supported; correlated subqueries, cross-database joins, `RIGHT`/`FULL OUTER JOIN`, `UNION`/`INTERSECT`/`EXCEPT`, window functions, DDL/transactions, and `RETURNING` are rejected with positioned errors (`docs/sql-support.md`).
- **`\e` scope**: Interactive TTY REPL only; scripts, `--eval`, non-TTY stdin, and `--shell` init reject it. Read-back is capped at 1 MiB, temporary files are `0600` and always removed, and an incomplete edited statement stays in the continuation buffer instead of executing or reporting a syntax error.
- **REPL history boundaries**: Only interactive REPL inputs are recorded (non-TTY stdin, pipes, scripts, `--eval`, and `--shell` init are excluded); the most recent 1000 entries are kept, consecutive duplicates collapse, corrupt/oversized lines are skipped with one warning, and write failures degrade to in-memory history.
- **`\watch` boundaries**: Replays only the previous successfully executed read-only query (`SELECT`, `find`/`findOne`/`aggregate`/`count`, `EXPLAIN`); writes/DDL/`$out`/`$merge` are rejected. One baseline copy is capped at 10,000 rows or 8 MiB (exceeding it disables diff once for that loop), non-TTY runs require an explicit `count`, and `\out` active rejects `\watch`.
- **Completion boundaries**: Interactive TTY prompt only (not non-TTY, pipes, scripts, `--eval`, `--shell` init, pager, or `\watch` loops); sampling is read-only, at most 20 documents per collection per 30s cache period within the 200ms budget, skips `system.*`, and candidates/errors never include secrets. REPL Tab completion is separate from outer `mongo-go completion bash|zsh|fish`.
- **`--shell` init `\connect` boundaries**: Non-TTY stdin stays non-interactive; a failed init `\connect` exits non-zero without entering the REPL; init scripts are never written to history, and safety flags (`--readonly`/`--dry-run`/`--yes`) persist across switches.
- **Pager default unchanged**: `PAGER` unset still defaults to `less -SR`; paging remains interactive-TTY-only and never applies to `\out` exports or non-TTY runs.

## [0.8.0] - 2026-12-20

### Added

**v0.8.0 feature highlights (value + minimal usage):**

- **SQL `EXPLAIN ANALYZE SELECT ...` (#24)**: See where MongoDB spends time and which index a read-only query uses without leaving the shell — `EXPLAIN ANALYZE SELECT name, age FROM users WHERE age >= 25;` (use `\format json` for a single machine-readable object).
- **`--shell` init scripts then REPL (#25)**: Load context, variables, and session settings once and continue interactively on the same connection — `mongo-go mydb --shell init.js` or `mongo-go mydb --shell --eval 'use shop; var threshold = 10'`.
- **Interactive output pager `PAGER` / `\pset pager` (#26)**: Read long or wide REPL results comfortably with `less -SR` by default and control paging at runtime — `PAGER='less -SR' mongo-go mydb` or `\pset pager on|off|always|default|<command>`.
- **`mongosh` compatibility pack (#27)**: Use familiar `ObjectId.isValid`, `db.getMongo()`, and `EJSON.stringify` / `EJSON.parse` round-trips, with actionable guidance for unsupported entry points — `EJSON.parse(EJSON.stringify({ _id: ObjectId(), big: NumberLong("9007199254740993") }))` (see `docs/mongosh-compat.md`).
- **Live query watch `\watch` (#28)**: Re-run the last read-only query on an interval to monitor changing data — `SELECT count(*) FROM users;` then `\watch 2 5` (or `\watch 0.5` on a TTY).
- **Runtime connection switching `\connect` (#29)**: Switch databases or clusters at runtime without losing variables or restarting — `\connect mongodb://localhost:27017/shop` (or `\connect` to print the password-masked current summary).
- **Outer shell completion (#30)**: Complete `mongo-go` flags, enum values, files, and URIs in bash, zsh, or fish — `source <(mongo-go completion bash)` (see Shell Completion in the README for zsh/fish).

- **Outer Shell Completion (`mongo-go completion bash|zsh|fish`) (`internal/completion/`, `internal/config/`, `cmd/mongo-go/`)**:
  - Added the offline `mongo-go completion bash|zsh|fish` subcommand. It writes only the completion script to stdout and exits `0` without parsing connection options, loading profiles, reading MongoDB URIs/environment connection settings, connecting to a server, printing a banner, or requiring `--nodb`; output is deterministic for a given shell. Missing or unsupported shell names (for example `powershell`, `fishh`) and extra arguments are usage errors written to stderr with exit code `2` and empty stdout. The command never edits `~/.bashrc`, `~/.zshrc`, or fish configuration.
  - Generated bash/zsh/fish scripts cover every top-level flag from `--help` (including short flags), support both `--flag=value` and `--flag value`, complete static enums (`--json relaxed|canonical`, `--authenticationMechanism ...`), use file completion for path flags (`--tlsCAFile`, `--tlsCertificateKeyFile`, `-f`/`--file`, `--config`), complete `completion bash|zsh|fish`, and complete first-positional `.js`/`.sql` files plus `mongodb://`, `mongodb+srv://`, and `completion` without guessing hosts/databases. Scripts define no `mongo-go` wrapper function/alias and trigger no interactive/pager/`--shell` behavior.
  - Unified flag registration (`config.newFlagSet`/`config.FlagSet`) so `--help`, argument parsing, and completion generation share one flag source; added `--json <mode>` space-form normalization alongside `--json=<mode>`. `completion` is detected before normal parsing (including when preceded by global flags such as `--nodb` or connection flags) and exits early without side effects.
  - Outer CLI completion remains separate from REPL-internal completion/highlighting, which is unchanged. Updated `--help`, English/Chinese READMEs with all three shells and both `source <(...)`/completion-directory installation methods, and CHANGELOG.
  - Added structure/snapshot tests (non-empty, deterministic, distinct per shell, key registration markers), flag drift tests against `--help`, bash `-n` and optional zsh/fish `-n` syntax checks, runtime completion checks for bash/fish when available, CLI stdout/stderr/exit-code tests (missing/illegal subcommands, pure stdout, no server dependency, `--nodb`/profile/connection flags), documentation and control-character scans.

- **Runtime Connection Switching (`\connect [<mongodb-uri>]`) (`internal/engine/connect.go`, `internal/client/`, `internal/config/`, `internal/repl/`, `cmd/mongo-go/`)**:
  - Added `\connect <mongodb-uri>` using the same startup URI parsing entry (`config.ParseConnectURI` delegates to `config.Parse`); only `mongodb://` and `mongodb+srv://` are accepted (profiles/aliases are rejected and documented), URI auth/TLS/directConnection/readPreference options work as at startup, and process-level timeouts/TLS files are inherited unless overridden by the URI. A URI without a database selects the default database `test` (never inheriting the old database), a URI with `/<db>` switches to that database, and reconnecting to the same URI is allowed and idempotent.
  - `\connect` without arguments prints the current connection summary (scheme, host:port, database, username, password masked as `***`, redacted URI) without establishing a new connection. The REPL prompt updates to the new connection/database after a successful switch.
  - Atomic switching: the new connection is created and pinged (bounded by `--connect-timeout`/server selection timeout) before swapping the session and closing the old connection. Any failure (invalid URI, auth error, timeout, DNS failure) keeps the old connection, current database, JS variables, and `\format`/`\limit`/`\timing`/`\pset` settings untouched, reports the error to stderr, and returns to the REPL prompt; scripts/`--eval`/`--shell` init abort with a non-zero exit and stop later statements. Ctrl-C cancels only the in-flight switch via the active-operation cancellation path and preserves a usable old connection with no half-switched state.
  - `\connect` is refused while `\out` is active (same rule as `\watch`). On success the previous-query record for `\watch` is cleared so old queries are never replayed against the new connection/database; open server cursors are closed, old cursors and old `db.getMongo()`/`db`/collection handles throw an explicit `connection switched/closed (连接已切换/已关闭)` error instead of hanging or returning stale data, while ordinary JS variables are preserved by value and `\limit`/`\timing`/`\format`/`\pset` preferences remain in effect.
  - `--readonly`/`--dry-run`/`--yes` remain process-level and stay active across `\connect` (writes remain blocked/previewed after switching); `--nodb` can use `\connect <uri>` to attach a real connection and then behaves like a normal connection; changing safety mode requires restarting the process.
  - Credential redaction (`***`) covers connection summaries, success/error messages, and prompts; `\connect` commands containing URI passwords are saved to REPL history redacted (for example `user:***@host`) and existing history is cleaned on startup; passwords are passed directly to the driver without a shell.
  - Explicit URI `tls`/`ssl` switches are authoritative for all TLS settings: `\connect mongodb://...?tls=false` clears inherited startup `--tlsCAFile`/`--tlsCertificateKeyFile`/`--tlsAllowInvalid*` helpers so startup TLS config cannot force TLS back on; URIs without an explicit `tls`/`ssl` key continue to inherit startup TLS settings.
  - Fixed the mixed JS/shell statement scanner so unquoted `mongodb://` / `mongodb+srv://` scheme separators inside `\connect` commands are not mistaken for JS line comments.
  - Updated `\?`, `help("connect")`, `help("shell")`, shell help, `--help`, REPL completion, English/Chinese READMEs, `docs/mongosh-compat.md`, and CHANGELOG. Added injectable connector/cancellation unit tests, CLI script/help/history tests, and real-MongoDB integration tests covering switching databases, idempotent same-URI reconnect, failed-switch state preservation, `--readonly` persistence, `--nodb` attach, old-handle/cursor invalidation, and `\watch` clearing.
- **Live Query Watch (`\watch [interval] [count]`) (`internal/engine/watch.go`, `internal/engine/`, `internal/output/pager.go`, `internal/repl/`, `cmd/mongo-go/`)**:
  - Added `\watch [interval] [count]`: `interval` is seconds (default `2`, decimals such as `0.5` accepted, must be `> 0` and yield at least a `1ns` effective duration) and `count` is a positive integer. Invalid interval/count values or extra arguments report an actionable error and return to the prompt; scripts/`--eval` exit non-zero. Non-TTY entry points (pipes, redirection, scripts, `--eval`, `--shell` init) must pass an explicit `count` and otherwise error instead of hanging, then return automatically after the requested rounds.
  - Replays only the previous successfully executed read-only query: SQL `SELECT`, `find`/`findOne`/`aggregate`/`count` (`countDocuments`/`count`/`estimatedDocumentCount`), and `EXPLAIN`. Writes (`INSERT`/`UPDATE`/`DELETE`), DDL, and aggregation pipelines containing `$out`/`$merge` are rejected with `\watch 只重放只读查询`; a fresh shell, previous meta-command, or previous write/DDL also refuses to start. The query text itself is re-evaluated each round (variables and current database context), and `\watch` never overwrites the previous-query record so repeated `\watch` or changing the interval keeps monitoring the same query.
  - First round executes immediately, then each later round waits `interval` after the previous round completes without overlap. Ctrl-C during the wait, query, or pager interrupts immediately back to the prompt while preserving `db`, variables, `\limit`, `\timing`, and other session state. TTY rounds (stdin and stdout terminals) clear the screen and print a header (interval, timestamp, query text); non-TTY output, including redirected stdout, prints one header line plus results without clearing and requires an explicit count. A query error ends the loop, writes to stderr, and exits non-zero in non-TTY runs.
  - `\format` (`table`/`json`/`csv`/`tsv`/`markdown`/`vertical`), `\limit`, and `\timing` apply every round. In JSON mode each round is separated by its `[watch] ...` header line and rounds are not merged into one JSON array. `\watch` is refused while `\out` is active. TTY rounds use per-round pager capture honoring `PAGER`/`\pset pager`; pressing `q` skips only the current round and continues, Ctrl-C exits the loop, non-TTY never pages, and `\pset pager off` prints directly.
  - Added `\? [topic]` help alias, updated `--help`, `help()`, `help("shell")`, `help("watch")`, shell help, REPL completion, English/Chinese READMEs, `docs/mongosh-compat.md`, and CHANGELOG. Added unit/CLI/integration tests covering parameter boundaries, read-only rejection, TTY/non-TTY behavior, Ctrl-C/wait interruption, repeated `\watch` retaining the previous query, `\out` rejection, pager `q`/Ctrl-C interactions, per-round `\format`/`\limit`/`\timing`, and docs/help checks.
- **mongosh Compatibility Pack (`internal/bsonconv/`, `internal/engine/`, `internal/repl/`, `cmd/mongo-go/`, `docs/mongosh-compat.md`)**:
  - `ObjectId.isValid(value)` follows bson semantics: 24-character hex strings (case-insensitive) and ObjectId instances return `true`; 23/25-character strings, non-hex strings, `null`/`undefined`, numbers, arrays, plain objects (including circular/throwing-getter objects) return `false` without throwing. Both `ObjectId(...)` and `new ObjectId(...)` remain supported, with `ObjectId.isValid` attached as a static method.
  - `db.getMongo()` returns a connection handle with `getDB(name)` (a fixed-database object equivalent to `db`, unaffected by later `use`) and `getDBNames()`; offline `--nodb` calls report a clear connection error, and unimplemented Mongo methods throw an explicit actionable error pointing to the differences doc instead of returning `undefined` or empty values.
  - Added `EJSON.stringify(value, {relaxed?, canonical?})` and `EJSON.parse(text, {relaxed?})` round-tripping `ObjectId`, `Date`/`ISODate`, `Decimal128`, `Long`, `NumberInt`, `BinData`, `Timestamp`, RegExp, and nested documents/arrays; relaxed is the default, `canonical:true`/`relaxed:false` selects canonical output, `parse` accepts both formats by default and with `relaxed:false` parses BSON wrappers in canonical form (plain JSON scalars/numbers remain accepted; relaxed BSON wrappers are rejected), `Long` and JS integers outside int32 stay `$numberLong` in relaxed output to preserve type/precision (documented trade-off), parsed values convert back to exact BSON types for direct query use, and unsupported types (functions, `undefined`, circular references) plus invalid options/JSON report clear errors.
  - Known unsupported mongosh entry points (`rs.*`/`sh.*` admin operations, `connect()`/`new Mongo()`, sessions/transactions, change streams, GridFS, Node.js runtime APIs such as `require`/`process`/`fs`/timers, and unsupported BSON helpers) now emit one actionable `not supported yet (暂不支持)` hint on stderr pointing to `docs/mongosh-compat.md`, while scripts still fail non-zero and stdout stays clean; `load`, supported `sh.*`/`rs.*` methods, and the new APIs remain working.
  - Added Chinese compatibility/differences documentation (`docs/mongosh-compat.md`) with supported APIs, unsupported features, alternatives, error/stderr behavior, and migration examples; linked from English/Chinese READMEs and updated `--help`, `help()`, `help("shell")`, REPL completion/highlighting, and CHANGELOG. Receiver-scoped unsupported-method hints keep generic `.add()`/`.remove()` calls on collections/cursors/db/Mongo from being misreported as replica-set administration.
  - Added unit/CLI tests covering `ObjectId.isValid` matrix, `db.getMongo()` handle semantics and explicit unimplemented errors, EJSON relaxed/canonical round-trips and error cases, unsupported-feature stderr + non-zero exit behavior, four-entrypoint consistency (REPL, `--eval`, script file, `--shell`), help/completion/highlighting, and docs links.
- **Interactive Output Pager (`PAGER` / `\pset pager`) (`internal/output/pager.go`, `internal/engine/pager.go`, `internal/engine/commands.go`, `internal/repl/`, `cmd/mongo-go/`)**:
  - Added an interactive REPL pager honoring `PAGER` (arguments split on whitespace with quote support, e.g. `PAGER='less -S'`; unset defaults to `less -SR`, with `-R` preserving ANSI colors; an empty value or `off`/`none`/`false` disables paging) and `\pset pager` (`\pset` / `\pset pager` show status, `on`/`off` enable or disable automatic paging, `always` forces paging, `default` restores the initial `PAGER`-derived command and enabled state (empty/`off` stays disabled), and `\pset pager <command>` sets a command with arguments).
  - Paging is enabled by default only for the interactive REPL on a TTY and is automatically disabled for pipes, redirection, scripts, `--eval`, `-f`, and non-interactive stdin, even if `\pset pager on` is set. Output is captured per top-level evaluation and paged only when it exceeds terminal height or width (from `LINES`/`COLUMNS`, falling back to 24x80; short output prints directly) across `table`, `json`, `csv`, `tsv`, `markdown`, and `vertical` formats; `\out` file exports bypass the pager completely and remain pure data with no pagination control characters.
  - Quitting the pager with `q` returns to the REPL with JS variables, current database, and session settings intact. Pager launch failures (missing executable, abnormal exit) fall back to direct output without losing data or crashing.
  - Added injectable TTY/size/runner hooks so tests do not depend on a real terminal, plus unit and CLI tests covering env/`\pset` control, `q` state preservation, non-TTY/non-interactive disabling, `\out` pure-data exports, format threshold behavior, pager failure fallback, help topics, and updates to `--help`, `help("shell")`, `help("pset")`, shell help, English/Chinese READMEs, completion, highlighting, and CHANGELOG.
- **`--shell` init script row-limit fix (`cmd/mongo-go/main.go`, `internal/engine/`)**:
  - Init scripts now run with normal non-REPL defaults (SQL `SELECT` row cap unlimited unless `--max-rows` or an explicit `\limit` is given, matching `mongo-go init.js`). When entering the REPL after a successful script, the interactive default `maxRows=1000` is applied only if neither `--max-rows` nor a script `\limit` set the limit; a script `\limit 7` stays `7` in the REPL. Added tests for ordinary `mongo-go init.js` (unlimited), `--shell init.js` (unlimited during init, 1000 in REPL), and script `\limit 7` preserved in the REPL.
- **`--shell` Init Scripts then REPL (`cmd/mongo-go/`, `internal/config/`, `internal/engine/`)**:
  - Added `--shell`: runs `--eval` / `-f` / positional init script(s) through the existing file/eval entry points, then enters the interactive REPL on the same connection, database context, JS variables, and session settings (`use db`, `\format`, `\timing`, `\limit`).
  - Script/eval failures print `Error: ...` and exit non-zero (`1`, or `3` for WriteGuard safety refusals) without entering the REPL; `quit(n)`/`exit(n)` also exits without entering the REPL. Init scripts keep existing non-REPL `--readonly` / `--dry-run` / `--yes` semantics and exit-code contract (`0/1/2/3/4`).
  - `--shell --eval "..."` works with the same rules; `--shell` without scripts is identical to ordinary interactive mode. On non-TTY stdin (pipe/redirection), `--shell` stays non-interactive and exits after scripts or stdin without hanging.
  - `EvalFile` splitting: mixed shell commands in `.js` scripts (such as `use shop;` alongside JS variables) now execute statement-by-statement via `EvalAt`, so `use` and session settings persist across the script and REPL while pure JS files keep whole-file execution.
  - Updated `--help`, `help("sql")` (including the `LIMIT 0 uses queryPlanner with zero execution stats` wording), `help("shell")`, shell help, English/Chinese READMEs, and CHANGELOG.
- **SQL `EXPLAIN ANALYZE SELECT ...` (`internal/sql/`, `internal/engine/explain_analyze.go`, `internal/engine/sql_exec.go`)**:
  - Added `EXPLAIN ANALYZE SELECT ...` for Find and Aggregation queries. It executes the read-only query with MongoDB `executionStats` and reports stable fields `executionTimeMillis`, `nReturned`, `totalDocsExamined`, `totalKeysExamined`, `indexUsed` (`COLLSCAN` when no index is used), `planStages`, and `advice`.
  - Extracts plan stages and index names from real MongoDB 7/8 `queryPlanner.winningPlan` / `executionStats` structures (including SBE `queryPlan`, aggregate `stages`, `$lookup`, and `$group`). When top-level totals are absent and per-shard `shards` docs are present, per-shard `nReturned` / `totalDocsExamined` / `totalKeysExamined` / `executionTimeMillis` are summed and `indexUsed` / `planStages` are merged/deduplicated; replica-set results use the normal explain response.
  - Emits one index hint on stderr when a `COLLSCAN` is detected and the compiled filter is an AND conjunction with actual equality/range fields (e.g. `hint: no index used; consider creating an index on: age`); projections, sorts, regex, negation, expressions, and `$or` branches (which cannot be served by one combined compound index) are not suggested, and no hint is printed when no field can be determined.
  - `LIMIT 0` on both Find and Aggregate paths uses `verbosity: "queryPlanner"` instead of executing documents/full aggregation: `indexUsed` and `planStages` come from the real query plan while `executionTimeMillis` / `nReturned` / `totalDocsExamined` / `totalKeysExamined` are reported as 0; Find commands never send `limit: 0` (MongoDB interprets that as unlimited). `LIMIT n > 0` continues to use `executionStats` and applies the limit.
  - `\format json` emits a single JSON object with the fixed fields above plus `advice` (stable numeric types); `\out` exports pure data and keeps hints/warnings on stderr. Default table output uses the same six display columns.
  - Rejects `UPDATE`/`DELETE`/`INSERT` with an explicit unsupported error and rejects any aggregation pipeline containing `$out`/`$merge` (including nested pipelines) before execution, guaranteeing no writes.
  - Respects existing syntax error `line:col` reporting, `--timeout` via operation context, `--readonly` allow (read-only), and `--dry-run` normal execution with exit code `0`.
  - Added unit snapshot tests with injected `explain("executionStats")` fixtures (timing excluded from snapshots, asserted non-negative), output-format/guard tests, and integration tests under `-tags=integration` covering MongoDB 7/8 COLLSCAN + advice, index creation IXSCAN + index name, aggregate `$lookup`/`$group`, and empty results.
  - Updated English/Chinese READMEs, `--help`, `help("sql")`, shell help, REPL completion/highlighting, and CHANGELOG.

### Behavior Changes

- **`JSToBSON` rejects function values**: JS functions are no longer silently converted into empty documents. Passing a function as a document, filter, update, array element, or EJSON value now returns an explicit `unsupported type function` error instead of producing an empty `{}` document. Migration: remove function values from query/update documents (or call the function first and pass its result).
- **`EvalFile` mixed statement splitting now applies to ordinary `.js` files**: Any JavaScript script containing top-level shell commands (for example `use shop;`, `\format json;`, `\timing on;`) now executes statement-by-statement through `EvalAt`, so shell commands and session settings persist across the script and into `--shell` REPL; pure JavaScript files still execute whole-file.
- **`--shell init.js` and ordinary script row limits are unified**: Init scripts (both `mongo-go init.js` and `mongo-go --shell init.js`) run with non-REPL defaults (SQL `SELECT` rows unlimited unless `--max-rows` or an explicit `\limit` is given). The interactive default of 1000 rows is applied only when the REPL actually starts and neither `--max-rows` nor a script `\limit` set a limit; a script `\limit 7` remains `7` in the REPL.
- **`--readonly` persists across `\connect`**: Safety flags (`--readonly`, `--dry-run`, `--yes`) are process-level and stay active after switching connections. Writes remain blocked with exit code `3` under `--readonly` on the new connection; changing safety mode requires restarting the process.

### Known Boundaries

- **`EXPLAIN ANALYZE`** only supports read-only `SELECT` (Find/Aggregation); `UPDATE`/`DELETE`/`INSERT` and pipelines containing `$out`/`$merge` are rejected before execution. `LIMIT 0` uses `queryPlanner` with zero execution stats, and COLLSCAN index hints are only generated for AND-conjunction equality/range filters.
- **`--shell` on non-TTY stdin** stays non-interactive and exits after scripts or stdin; script/eval failures exit non-zero without entering the REPL.
- **PAGER / `\pset pager`** default is `less -SR`; paging only runs in the interactive REPL on a TTY and is disabled for pipes, redirection, scripts, `--eval`, `-f`, and non-interactive stdin. `\out` exports are never paged.
- **`\watch`** defaults to a 2-second interval; non-TTY entry points (pipes, redirection, scripts, `--eval`, `--shell` init) must pass an explicit `count`. Only the previous successfully executed read-only query is replayed, and `\watch` is refused while `\out` is active.
- **`\connect`** accepts only `mongodb://` and `mongodb+srv://` URIs (no profiles/aliases); a URI without a database selects `test` rather than inheriting the old database. On success, old cursors/handles are invalidated, the previous `\watch` query is cleared, and ordinary JS variables plus `\limit`/`\timing`/`\format`/`\pset` preferences are preserved.
- **`mongo-go completion bash|zsh|fish`** only completes outer CLI arguments and does not replace REPL-internal completion; it never edits shell rc files and does not guess hosts or databases.
- **`mongosh` compatibility** covers `ObjectId.isValid`, `db.getMongo()`, and `EJSON.stringify`/`EJSON.parse`; unsupported entry points (sessions/transactions, change streams, GridFS, Node.js runtime APIs, admin helpers) print an actionable hint to stderr pointing to `docs/mongosh-compat.md` and fail non-zero in scripts.
- **EJSON canonical parsing**: default `EJSON.parse` accepts relaxed and canonical input; `{relaxed:false}` and `{canonical:true}` parse BSON wrappers in canonical form (plain JSON scalars/documents remain accepted, relaxed BSON wrappers are rejected).

## [0.7.0] - 2026-12-20

### Highlights

- **Schema & Index Inspection (#20)**: Added `DESCRIBE` / `DESC` / `\d <coll> [LIMIT n]` field profiling and `SHOW INDEXES [FROM|ON] <coll>` with deterministic table/JSON output, bounded sampling, REPL completion, and consistent error handling.
- **Error Guidance, Topic Help & Credential Safety (#21)**: Added actionable SQL/JS error hints, focused `help("<topic>")` topics, `MONGO_GO_PASSWORD` resolution, plaintext-free profiles, credential redaction across output/errors/history, and legacy profile/history migration.
- **Unified WriteGuard (#22)**: Single session-level write guard covering JS, SQL, and raw commands with `--readonly`, `--dry-run`, `-y`/`--yes`, REPL confirmation, and the `0/1/2/3/4` exit-code contract.

### Added

- **Collection Schema Profiling & Index Inspection (#20) (`internal/engine/describe.go`, `internal/engine/show_indexes.go`, `internal/engine/inspect.go`, `internal/repl/`, `internal/sql/`)**:
  - Added `DESCRIBE <coll> [LIMIT n]`, `DESC <coll> [LIMIT n]`, and `\d <coll> [n]` with default sample size `100` and valid explicit range `1-10000`. Also supports `SAMPLE`/bare `n` for `\d`.
  - Sampling uses `EstimatedDocumentCount` and reports estimated totals as `~M`: when `M <= N`, fetches up to `N+1` documents and reports `(full scan)` with an exact `M` **only** when exhausted; when the estimate was too low and `N+1` documents exist, profiles only the first `N` and reports `(partial scan)` with `~M` (never below `N`); when `M > N`, uses `$sample` and reports `Sampled N of ~M documents (random sample)`.
  - Profiles dotted field paths up to 2 nested levels, tracks BSON type shares, presence percentages, and examples truncated to 80 runes; caps display at 200 fields with a `... N more fields` note.
  - Deterministic table output (`field`, `types`, `presence`, `example`) and clean structured output: sampling metadata goes to `stderr` for `json`/`csv`/`tsv` and any `\out` file redirection.
  - Missing arguments and invalid `LIMIT` values report `SQL syntax error at line L, column C: ...` with `near:` and `hint: usage: DESCRIBE <collection> [LIMIT <1-10000>] or \d <coll> [n]`; nonexistent collections return `Collection "<db>.<coll>" not found.` (exit `1`).
  - Added `SHOW INDEXES [FROM|ON] <coll>` (and `SHOW INDEX`) with columns `name`, `key`, `unique`, `sparse`, `expireAfterSeconds`, `partialFilterExpression`, `v`, `hidden`; exact key declaration order is preserved. JSON output emits stable types (`unique`/`sparse`/`hidden` booleans, `v`/`expireAfterSeconds` number or null, `partialFilterExpression` object or null); table/csv/tsv keep human-readable values. An existing collection with no indexes returns `No indexes found on collection "<db>.<coll>".` (exit `0`); a nonexistent collection errors with the same not-found message as `DESCRIBE` (exit `1`).
  - Added REPL Tab completion and syntax highlighting for `DESCRIBE`/`DESC`/`\d` and `SHOW INDEXES`, while preserving JS expressions such as `desc = 1`, `desc()`, `desc.x`, `var desc = 1`, `print(desc)`, and `db.desc.find()`.

- **Error Guidance & Help Topics (#21) (`internal/engine/guidance.go`, `internal/engine/help.go`, `internal/sql/errors.go`, `cmd/mongo-go/`)**:
  - SQL lexer/parser errors now include absolute `line`/`column`, a `near:` snippet, and a `hint:` repair suggestion (including keyword did-you-mean, e.g. `FORM → FROM`); positions are absolute across `-f` files and stdin streams and relative for `--eval` and the REPL.
  - Unknown JS methods provide did-you-mean candidates, explicit "not supported yet" guidance for common `mongosh` APIs (change streams, sessions/transactions, GridFS), or available-method and `db.runCommand(...)` suggestions, without altering custom property semantics.
  - Added `help()` overview updates and focused `help("<topic>")` / `help <topic>` topics: `sql`, `find`, `format`, `crud`, `index`, `describe`, `cluster`, `shell`. Unknown topics return a stable sorted topic list (non-interactive exit `1`).

- **Credential Redaction, `MONGO_GO_PASSWORD` & Secure Profiles (#21) (`cmd/mongo-go/auth.go`, `internal/config/`, `internal/repl/`)**:
  - Added authentication password resolution with strict priority: explicit `-p <value>` / `--password=<value>` > bare `-p` interactive prompt > `MONGO_GO_PASSWORD` > TTY prompt (non-TTY errors with exit `1` before connecting). Bare `-p` in non-TTY mode does not fall back to `MONGO_GO_PASSWORD`.
  - Disambiguated `-p <value>` from bare `-p`: a `-p` followed by a non-flag token is treated as the password value; use `--` before positional script paths/targets.
  - `--save-profile` no longer persists plaintext passwords: URI passwords are stripped and the `password` field is omitted; a stderr notice is printed only when a password was actually provided/stripped. Legacy profiles containing plaintext passwords still load but emit a one-time stderr warning, and re-saving removes the secret.
  - Added credential redaction (`***`) for connection URIs, `db.auth(...)` calls (including `db.getSiblingDB("admin").auth(...)`, `connect(...).auth(...)`, and single-line string-mechanism three-argument calls), profile listings, startup banners, and driver/server errors; sensitive fields in dry-run previews are also masked.
  - History is redacted before being written, and an existing `~/.mongo_go_history` is atomically rewritten with credentials redacted on startup (mode `0600`, temp file also `0600`).

- **Unified WriteGuard Write Protection (#22) (`internal/engine/guard.go`, `internal/engine/collection.go`, `internal/engine/db.go`, `internal/engine/sql_exec.go`, `internal/sql/`, `internal/config/`, `cmd/mongo-go/`)**:
  - Single session-level decision point `WriteGuard.Check(op, SafetyPolicy)` classifying operations as `OpRead`, `OpWrite`, `OpDestructive`, or `OpUnknown`; policy survives `db.getSiblingDB(...)`, `use`, and reconnects.
  - New CLI flags `--readonly`, `--dry-run`, and `-y` / `--yes` with strict priority `--readonly` > `--dry-run` > destructive confirmation > execute.
  - Fail-closed `runCommand` / `adminCommand` read whitelist with recursive `explain` validation and recursive `aggregate` pipeline / `$unionWith` scanning for `$out` (destructive) and `$merge` (write); `mapReduce` is read-only only for the document form `out: {inline: <truthy>}` with no other keys; string `out` values (including `"inline"`, which targets a collection named `inline`) and falsy/empty/other forms fail closed as write.
  - Complete JS method coverage: added `save()`, `initializeOrderedBulkOp()` / `initializeUnorderedBulkOp()` (`.insert`, `.find().remove()/removeOne()/update()/updateOne()/replaceOne()`, `.execute()`), `db.createView()`, and `coll.mapReduce()`; all writes routed through WriteGuard. Empty-filter `deleteMany`/`updateMany`/`remove`/`update`/`findOneAnd*`, destructive bulk ops, `drop`/`dropDatabase`/`dropIndexes`/`$out` are destructive and require REPL confirmation or non-REPL `--yes`. Ordinary writes such as `deleteOne`, `updateOne`, `replaceOne` (even with empty filters), `$merge`, `dropIndex(name)`, `renameCollection`, and `createIndex` do not prompt but remain blocked by `--readonly`/`--dry-run`.
  - `--dry-run` previews writes on stderr (`[dry-run] NOT EXECUTED: ...` followed by `DRY-RUN: nothing executed`) while stdout keeps only read-query data; JS writes return `{acknowledged:false, dryRun:true}`; skipped aggregate `$out`/`$merge` results implement `toArray()` (returning `[]`) and `hasNext()` (returning `false`) so `aggregate([{$out:...}]).toArray()` no longer throws `TypeError`. SQL DML previews include the compiled command and a `(matched: N)` estimate (or `matched: unavailable (timeout)`).
  - Destructive confirmation happens only in the interactive REPL (stderr `WARNING: ... Continue? [y/N]: `; only `y`/`yes` executes, anything else/EOF cancels with `Cancelled: no changes were made.`). Non-REPL runs (`-f`, `--eval`, positional scripts, stdin/pipes, even when stdin is a terminal) never prompt and refuse destructive operations without `--yes` (exit `3`). `--yes` only skips confirmation: it never overrides `--readonly` and never makes `--dry-run` execute.
  - Complete exit-code contract: `0` success (including `--dry-run` with no write previews), `1` query/syntax/runtime/unknown help topic/missing password/nonexistent collection for `DESCRIBE`/`SHOW INDEXES`, `2` CLI usage errors, `3` safety refusals (also preserved in non-interactive JS even when `SecurityError` is caught in `try/catch`), `4` `--dry-run` previewed at least one write.

### Changed

- **SQL `UPDATE`/`DELETE` without `WHERE` (`internal/sql/compile_dml.go`, `internal/sql/where_safety_test.go`, `internal/engine/sql_exec.go`)**: Removed the compile-time hard error. Such statements now compile to an empty filter and are classified as destructive, together with tautological `WHERE` forms (`TRUE`, `1`, `1=1` and parenthesized/`AND` combinations). Non-tautological predicates such as `_id != null`, `a = a`, or `1 OR 0` remain ordinary writes.
- **Profile storage & command-line password handling**: New profiles never store plaintext passwords; legacy profiles remain loadable with a one-time warning and are scrubbed on re-save. Bare `-p` prompts interactively and no longer falls back to `MONGO_GO_PASSWORD` in non-TTY mode.

### Breaking Changes & Migration Guide

- **SQL `UPDATE`/`DELETE` without `WHERE`**: no longer permanently rejected at compile time; it now compiles to an empty filter and enters the destructive WriteGuard path. Non-REPL runs require `--yes` (or use `--dry-run` to preview); inside the REPL confirm at the prompt (or pass `--yes`).
- **Destructive confirmation rules**: outside the REPL (including `-f`, `--eval`, positional scripts, stdin, and pipes) destructive operations without `--yes` are refused and exit with code `3`; pass `--yes` / `-y` to execute them. `--yes` only skips confirmation and never overrides `--readonly` or lets `--dry-run` execute. A refused operation makes no change, but statements executed earlier in the same run are not rolled back; only `--dry-run` guarantees zero changes for the entire run.
- **Plaintext profile passwords**: new profiles no longer save plaintext passwords. Use the `MONGO_GO_PASSWORD` environment variable or pass `-p` on the next connection; `--save-profile` strips any URI password and omits the password field. Existing profiles that still contain a plaintext password remain compatible and load with a one-time stderr warning; re-saving with `--save-profile` removes the plaintext secret.
- **History redaction & migration**: commands are redacted before being written to history, and any existing `~/.mongo_go_history` is atomically rewritten with credentials redacted (mode `0600`) before the first new write. Single-line `db.auth("u","p")` and string-mechanism `db.auth("u","p","SCRAM-SHA-256")` calls are covered; object-option `db.auth("u","p",{...})` and multi-line `.auth(` calls are not covered (known boundary).
- **`SHOW INDEXES` missing collections**: `SHOW INDEXES` on a nonexistent collection now writes `Collection "<db>.<coll>" not found.` to stderr and exits with code `1` (matching `DESCRIBE`). A friendly empty result with exit code `0` is returned only when the collection exists but has no indexes.
- **Fail-closed raw commands & exit codes**: unknown server commands are refused under `--readonly` and `--dry-run` (exit `3`); `--readonly` is a client-side guard and does not replace a server-side read-only database user. Scripts relying on the old bare `-p` + `MONGO_GO_PASSWORD` fallback in non-TTY mode should use `-p <value>` or fix their credential source.

### Known Boundaries

- Single-line `db.auth("u","p",{ mechanism: ... })` (options-object third argument) and `.auth(` calls split across lines are not redacted; string-mechanism `db.auth("u","p","SCRAM-SHA-256")` is redacted.
- A standalone JS variable/line named `desc` is parsed as the `DESC` command and reports a missing-collection error (confirmed trade-off; use another variable name or `DESCRIBE <coll>`).
- Empty-filter `findOneAndDelete`/`findOneAndUpdate`/`findOneAndReplace` prompt for confirmation; `$merge` does not prompt; `$out` does prompt.
- No rollback on refusal: only `--dry-run` guarantees zero changes for the entire run. A refused operation makes no change itself, but statements already executed earlier in the same run are not rolled back.
- Confirmation only happens in the interactive REPL. `-f`, `--eval`, positional scripts, stdin, and pipes always use non-REPL rules (destructive operations require `--yes`) even when stdin is a terminal; in non-interactive JS runs, catching `SecurityError` in `try/catch` still leaves the process exit code at `3`.
- `--readonly` is client-side allowlist interception (including recursive `explain`/`aggregate`/`mapReduce` classification) and cannot replace server-side read-only credentials; `mapReduce` is read-only only for `out: {inline: <truthy>}` with no other keys, while string `out` (including `"inline"`) is treated as a write.

### Testing

- Added inspect unit/CLI/integration tests covering DESCRIBE sampling branches (`full scan`, `partial scan`, `random sample`), nested paths, example truncation, 200-field cap, JSON/CSV/TSV and `\out` stderr metadata, invalid `LIMIT`/missing-arg positions, nonexistent collection errors, and `SHOW INDEXES` columns/types/empty results.
- Added guidance/help/auth/profile/redaction/history tests covering error hints, topic help, password-source priority, legacy profile warnings and re-save scrubbing, credential redaction and redacted output, atomic history cleaning (`0600`), and `-p` argument disambiguation.
- Added WriteGuard unit/CLI/integration tests covering policy priority, dry-run previews and exit code `4`, `--readonly` fail-closed commands, `mapReduce` out forms, destructive classification and confirmation, `--yes`/`-y`, bulk ops, SQL tautology detection, try/catch exit code `3`, and aggregate cursor compatibility.

## [0.6.0] - 2026-12-16

### Added

- **Vertical SQL Output Format (`\format vertical` / `\format v`) (`internal/output/`, `internal/engine/`, `internal/repl/`)**:
  - Added MySQL `\G`-style vertical row display (`*************************** N. row ***************************` with right-aligned column names), supporting interactive `it` pagination, `O(1)` streaming (`VerticalStreamWriter`), CJK column alignment, and Tab completion.
- **Interactive REPL Syntax Highlighting & `NO_COLOR` Support (`internal/repl/`, `cmd/mongo-go/`)**:
  - Added zero-dependency real-time input syntax highlighting for MongoDB/JS, SQL, and shell commands via `ergochat/readline` (`Config.Painter` + `Config.Listener`), with cross-line context tracking and a 4096-rune paste guard.
  - Honored the standard `NO_COLOR` environment variable alongside `--no-color` and TTY detection for both output formatting and REPL highlighting.

## [0.5.1] - 2026-12-14

### Highlights

- **Comprehensive v0.5.0 Codebase Audit Fixes (#14)**: Resolved all P0/P1/P2 findings across PRs `#15`, `#16`, and `#17`, covering security hardening, SQL compiler correctness, MongoDB query performance optimizations, resource cleanup, and modular architecture refactoring.

### Security & Bug Fixes

- **SQL `UPDATE SET` Operator Validation (`internal/sql/compile_dml.go`)**: Validated arithmetic operators (`+`/`-`) in `compileUpdate` so unsupported operators (`*`, `/`, `%`) return an error instead of silently compiling to `$inc`.
- **Safe `bson.Regex` JS Conversion & Cycle Detection (`internal/bsonconv/conv.go`)**: Constructed `RegExp` instances via Goja's native constructor instead of `vm.RunString` (closing a JS code injection vector), and added circular reference detection (`ErrCircularReference`) in `JSToBSON`.
- **TLS Flag Preservation (`internal/client/client.go`)**: Preserved `--tlsAllowInvalidCertificates` and `--tlsAllowInvalidHostnames` alongside `--tlsCAFile` and `--tlsCertificateKeyFile`.
- **Unified JS/SQL Scanner (`internal/sql/splitter.go`, `internal/engine/scanner.go`)**: Properly handles SQL `--` line comments, JS template literals, and JS regex literals in multiline detection and top-level statement splitting.
- **Cancellation & `--nodb` Safety (`internal/client/client.go`, `internal/engine/cursor.go`)**: Tracked active operation cancellations by ID (including `maxTimeMS` cursors) so nested `OpContext()` calls do not clobber each other and `Ctrl+C` cancels `maxTimeMS` queries; guarded `ShellCursor.explain()` against nil clients in `--nodb` mode.
- **CLI, Config & IPv6 Fixes (`cmd/mongo-go/main.go`, `internal/config/`)**:
  - Replaced `bufio.Scanner` with `bufio.Reader` in `evalStdin` to remove the 64KB line limit, propagate read errors, and tear down reader goroutines cleanly.
  - Stopped executing subsequent `-f` / positional `.js` files when `quit(0)` / `exit(0)` is invoked.
  - Added full IPv6 host/port parsing and formatting via `net.JoinHostPort` / `net.SplitHostPort` and fixed positional `host:port/db` overrides on top of `--profile` URIs.
- **SQL Compiler Edge Cases (`internal/sql/`)**:
  - Evaluated compound expressions (arithmetic, `COALESCE`/`IFNULL`, `CASE WHEN`, scalar functions) for empty-collection ungrouped aggregates and `HAVING`.
  - Replaced the `$size($objectToArray($$ROOT))` heuristic in `ON CONFLICT (_id) DO UPDATE` with exact update-or-insert semantics.
  - Enabled `IN (SELECT ...)` subqueries inside `CASE WHEN` expressions and arithmetic expressions in `INSERT ... VALUES (...)`.
- **Output Determinism & MongoDB Compatibility (`internal/output/`, `internal/engine/collection.go`)**:
  - Sorted map keys when pretty-printing `bson.M` / `map[string]any`, ensured `formatExtJSON` and `JSONStreamWriter` never emit invalid JSON on marshal errors, and excluded ANSI escape codes from `writeArray`'s 80-char width check.
  - Migrated deprecated `collStats` command to `$collStats`, accepted numeric `expireAfterSeconds` values in `createIndex`, and supported key-spec documents in `dropIndex`.

### Performance

- **SQL `WHERE` Predicate Pushdown (`internal/sql/compile_select.go`)**: Splits top-level `AND` conjuncts and pushes base-collection-only predicates into a leading `$match` stage before `$lookup` / `$unwind` (`JOIN`, `UNNEST`, and `WHERE IN` subqueries) to enable index usage and reduce lookup fan-out.
- **Batch/Stream-Scoped Cursor Contexts (`internal/engine/cursor.go`)**: Eliminated per-row `context.WithTimeout` timer allocations and `session.mu` locks during cursor iteration and streaming exports.
- **Collection Wrapper Caching & Faster Table Rendering (`internal/engine/db.go`, `internal/output/table.go`)**: Cached `db.<coll>` wrapper objects per `(dbName, collName)` while ignoring JS built-in properties, and indexed top-level fields once per row in table rendering.
- **Resource Leak Fixes (`internal/repl/repl.go`, `internal/engine/cursor.go`)**: Cleanly terminated the REPL signal-handler goroutine on exit, tracked JS-created cursors on `Engine`, and exposed `cursor.close()` / `cursor.isClosed()`.

### Refactored

- **Modularized Core Packages**: Split monolithic files (`internal/sql/compiler.go`, `internal/sql/parser.go`, `internal/engine/engine.go`, `internal/engine/collection.go`) by responsibility, decoupled `Engine` output/stderr handling, consolidated shared date/int helpers into `internal/bsonutil`, and renamed `config.Options.ConnTimout` to `ConnTimeout`.

## [0.5.0] - 2026-12-13

### Highlights

- **Streaming Cursors, SQL Pagination & OOM Protection (`--max-rows` / `\limit`)**: Replaced full-result `cur.All()` materialization with lazy server-side cursor streaming across both JS and SQL paths, added interactive SQL `it` pagination, true streaming JSON/CSV/TSV/Markdown writers, and a configurable default SQL row cap (`1000` in interactive REPL, unlimited in scripts/pipes).
- **Live WebAssembly SQL `EXPLAIN` Playground**: Added a static landing page (`docs/`) with an in-browser Go WebAssembly SQL-to-MongoDB `EXPLAIN` playground deployed via GitHub Pages.

### Added

- **Lazy Streaming Cursors & Interactive SQL Pagination (`internal/engine/cursor.go`, `internal/engine/engine.go`)**:
  - `ShellCursor` and `SQLCursor` now stream documents incrementally via a shared `liveCursor` / `docIterator` state machine instead of loading entire result sets into memory.
  - Interactive SQL queries paginate at 50 rows per page via `it` with row-range footers (`(rows 1-50)`, `(rows 51-80, 80 total)`) in both `table` and `markdown` formats, and emit compiler warnings immediately on the first page.
  - Non-interactive `table` output renders in bounded 1,000-row chunks instead of buffering entire collections.
- **Streaming Structured Output Writers (`internal/output/`)**:
  - Added `JSONStreamWriter`, `CSVStreamWriter`, `TSVStreamWriter`, and `MarkdownStreamWriter` with bounded 100-document header discovery for schema-less collections.
- **Configurable SQL Row Cap (`--max-rows` & `\limit`) (`internal/config/`, `internal/engine/`, `internal/repl/`)**:
  - Added `--max-rows` CLI flag and `\limit [N|off]` REPL meta-command (interactive default `1000`; non-interactive `--eval`/`-f`/stdin default `0` unlimited), with Tab completion and help text.
  - Uses a server-side `maxRows + 1` probe to detect truncation accurately and print a clear warning (routed to `stderr` in structured JSON/CSV/TSV modes), while explicit SQL `LIMIT` clauses always override `\limit`.
- **WebAssembly SQL Playground & Landing Page (`docs/`, `cmd/sql-wasm/`, `.github/workflows/pages.yml`)**:
  - Added bilingual (EN/ZH) project landing page and interactive WASM SQL `EXPLAIN` playground with README badges and automated GitHub Pages publishing.

### Fixed

- **Non-Consuming `cursor.count()` & At-Most-Once `$out`/`$merge` Execution**: `cursor.count()` now counts server-side (`CountDocuments` / `$count`) without advancing or exhausting the live cursor, while terminal-write pipelines ending in `$out` or `$merge` execute at most once across `count()` and `toArray()`.
- **WASM `CASE WHEN` Explain Test**: Updated `cmd/sql-wasm/explain_test.go` to match `$switch` compilation output.

## [0.4.0] - 2026-12-13

### Highlights

- **Advanced SQL Engine (CTEs, Subqueries, `UNNEST`, `UPSERT`, `CASE WHEN` & Scalar Functions)**: Major expansion of the built-in SQL engine with `WITH` CTEs, derived-table and `IN` subqueries, `UNNEST` array unwinding, `INSERT ... ON CONFLICT` upserts, `CASE WHEN` expressions, and rich string/date/null/math scalar functions.
- **Enhanced CLI, Profiles & Export Workflows**: Saved connection profiles (`--profile`), `--connect-timeout`, `--slow-query` warnings, `\timing` execution timers, `csv`/`tsv`/`markdown` output formats, `\out` file export, and SQL collection Tab completion.

### Added

- **SQL CTEs & Subqueries (`internal/sql/`)**:
  - `WITH cte AS (...)` Common Table Expressions (single and multiple chained CTEs).
  - Derived-table subqueries in `FROM (SELECT ...) AS alias` and `INNER`/`LEFT JOIN (SELECT ...) AS alias ON ...`.
  - `WHERE col [NOT] IN (SELECT ...)` subqueries (referencing collections or CTEs), with empty-CTE aggregate preservation and validation against forward/correlated references.
- **SQL `INSERT ... ON CONFLICT` UPSERT (`internal/sql/`, `internal/engine/`)**:
  - `INSERT INTO <coll> (...) VALUES (...) ON CONFLICT (<cols>) DO NOTHING` and `DO UPDATE SET ...` with `EXCLUDED.<col>` references and arithmetic increments (`visits = visits + 1`).
  - Single-row upserts compile to `updateOne(..., { upsert: true })` and multi-row upserts execute via `bulkWrite`, with `EXPLAIN` preview support.
- **SQL `UNNEST` Array Unwinding (`internal/sql/`)**:
  - Supports comma-separated `UNNEST(expr)`, `CROSS JOIN` / `INNER JOIN` / `LEFT JOIN UNNEST(...)`, `WITH ORDINALITY` (1-based, null-safe), `WITH OFFSET` (0-based), expression inputs such as `UNNEST(SPLIT(...))`, and chained nested `UNNEST` combined with `JOIN`, `GROUP BY`, and `CASE WHEN`.
- **SQL `CASE WHEN` & Scalar Functions (`internal/sql/`)**:
  - Searched and simple `CASE WHEN ... THEN ... ELSE ... END` expressions usable in `SELECT`, `WHERE`, `GROUP BY`, `HAVING`, and `ORDER BY`.
  - String functions (`LOWER`, `UPPER`, `TRIM`, `LENGTH`, `CONCAT`, `SUBSTR`, `LEFT`, `RIGHT`, `REPLACE`, `SPLIT`, `STRPOS`), date functions (`YEAR`, `MONTH`, `DAY`, `HOUR`, `MINUTE`, `SECOND`, `DATE_FORMAT`, `DATE_TRUNC`, `DATE_ADD`, `DATE_SUB`, `DATE_DIFF`, `NOW`, `TO_DATE`), and null/math functions (`COALESCE`, `IFNULL`, `NULLIF`, `ABS`, `CEIL`, `FLOOR`, `ROUND`).
- **Connection Profiles, Timeouts & Slow-Query Warnings (`internal/config/`, `internal/engine/`, `cmd/mongo-go/`)**:
  - `--profile`, `--save-profile`, `--list-profiles` (redacted), `--delete-profile`, and `--config` (or `MONGO_GO_CONFIG`, defaulting to `~/.mongo-go/profiles.json` with atomic `0600` permissions).
  - `--connect-timeout` for initial connection/server selection and `--slow-query` to warn when queries exceed a configured duration threshold.
- **Output Formats, File Export & Timing (`internal/output/`, `internal/engine/`)**:
  - Extended `\format` with `csv`, `tsv`, and `markdown` (alias `md`), alongside existing `table` and `json` modes.
  - Added `\out <file>` / `\o <file>` to redirect query results to a file (omit path to restore stdout) and `\timing [on|off]` to display per-statement execution time.
- **Interactive REPL Auto-Completion & Shortcuts (`internal/repl/`)**:
  - Added context-aware SQL collection name completion after `FROM`, `JOIN`, `INTO`, and `UPDATE` (including `WITH` CTEs, multi-line continuations, and multi-statement lines), case-preserving SQL keyword completion, and macOS Option-key Readline word-editing shortcuts (`Option+F/B/D/H`).

## [0.3.1] - 2026-12-12

### Fixed

- **Empty-Input Aggregates & `HAVING`**: Ungrouped aggregate queries (`COUNT`, `SUM`, `AVG`, `MIN`, `MAX`) on empty collections or non-matching `WHERE` filters now return a single synthesized row (with `COUNT = 0`, others `null`) and properly evaluate `HAVING` predicates (e.g., `HAVING COUNT(*) = 0`).
- **`LIMIT 0` Short-Circuiting**: `SELECT ... LIMIT 0` now returns `(0 rows)` instead of all rows on both Find and Aggregate paths, with consistent `EXPLAIN` output.
- **`ORDER BY` on Projected-Away & Aliased Columns**: Fixed `ORDER BY` referencing unprojected aggregates/group keys (e.g., `SELECT d FROM aggx GROUP BY d ORDER BY COUNT(*) DESC, d ASC`) and source columns of aliased `DISTINCT` projections.
- **`DISTINCT` Aggregates**: Added proper deduplication support for `SUM(DISTINCT ...)`, `AVG(DISTINCT ...)`, `MIN(DISTINCT ...)`, and `MAX(DISTINCT ...)`.
- **Multi-Line SQL in `stdin` & Script Files**:
  - Restored incremental streaming execution for `stdin` pipes while supporting multi-line SQL with intervening blank lines and `--` comments.
  - Added multi-statement `.sql` file execution with leading/trailing comment handling, while ensuring `.js` files starting with SQL-keyword variable assignments (e.g., `select = 1;`) always execute as JavaScript.
- **Machine-Readable `\format json` Output**: `\format json` now emits valid JSON for both `SELECT` and DML statements, routing warnings (such as `_id` `ObjectId` auto-coercion notices) to `stderr`.
- **Constant Predicates & Precision**: Fixed `WHERE FALSE`, `WHERE 1 = 2`, SQL three-valued `NULL` comparisons (`WHERE NULL = NULL` returns 0 rows), and exact `int64` comparison without `float64` precision loss.
- **Unicode Identifiers & Duplicate Checks**: Allowed unquoted non-ASCII identifiers (e.g., CJK column names) in SQL queries, and added compile-time errors for duplicate `SELECT` aliases, duplicate `INSERT` columns, and duplicate `UPDATE SET` targets.
- **`INSERT` `_id` `ObjectId` Auto-Coercion**: Bare 24-hex `_id` strings in `INSERT INTO ... VALUES (...)` now auto-coerce to `ObjectId` (with a warning), matching `WHERE _id` behavior.

### Testing

- Added end-to-end integration test suite (`internal/engine/sql_e2e_test.go`) covering all Issue #4 scenarios against MongoDB 7 and 8, plus `cmd/mongo-go` stdin streaming and comment-handling unit tests.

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
