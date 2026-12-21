# Write Safety, Authentication & Profiles

English | [简体中文](../zh/safety-and-auth.md)

## Applicable Scenarios

- Protect production clusters from accidental writes or destructive operations using `--readonly`, `--dry-run`, and `--yes` (`WriteGuard`).
- Manage reusable connection profiles (`--save-profile` / `--profile`) without storing plaintext passwords on disk.
- Understand password source priority, credential redaction boundaries, and exit codes (`0/1/2/3/4`) for CI/CD automation.

## Prerequisites

- `mongo-go` on your `PATH` and a reachable MongoDB 4.0+ server.
- Example collection `users` (**example collection name, replace it with your collection**).
- `--readonly` is a client-side session guard and does not replace a server-side read-only database user.

## Copyable Commands

Enforce client-side read-only mode or preview writes without executing:

```bash
# Block all writes client-side (reads still run; exit code 3 on blocked write)
mongo-go --readonly mongodb://127.0.0.1:27017/shop

# Preview writes on stderr without executing (stdout stays pure read data; exit code 4 if any write was previewed)
mongo-go --dry-run mongodb://127.0.0.1:27017/shop --eval 'DELETE FROM users WHERE age < 18;'

# Allow destructive operations in non-interactive runs with --yes (never bypasses --readonly or --dry-run)
mongo-go --yes mongodb://127.0.0.1:27017/shop --eval 'DELETE FROM users;'
```

Save and use connection profiles without storing plaintext passwords:

```bash
# Save a profile without storing a password (default; any password in URI or -p is stripped)
mongo-go --host db.example.com --port 27017 -u alice --authenticationDatabase admin --save-profile prod

# Opt in to saving a machine-bound encrypted password (prompts interactively on stderr with no echo)
mongo-go --host db.example.com --port 27017 -u alice --authenticationDatabase admin --save-profile prod --save-password

# List and delete profiles
mongo-go --list-profiles
mongo-go --delete-profile prod

# Connect with a saved profile using MONGO_GO_PASSWORD or interactive -p
MONGO_GO_PASSWORD='secret' mongo-go --profile prod
mongo-go --profile prod -p

# Pass a positional script after an explicit -p value using --
mongo-go -u alice -p secret -- script.js
```

## Expected Output (Redacted)

Blocked write under `--readonly` (stderr, exit code `3`):

```text
Error: write blocked by --readonly: db.shop.users.deleteMany({"age":{"$lt":18}})
```

Write preview under `--dry-run` (stderr, exit code `4`; stdout contains only read-query output):

```text
[dry-run] NOT EXECUTED: db.shop.users.deleteMany({"age":{"$lt":18}}) (matched: 3)
DRY-RUN: nothing executed
```

Interactive REPL destructive confirmation prompt (stderr):

```text
WARNING: this will DELETE ALL DOCUMENTS in "shop.users". Continue? [y/N]: n
Cancelled: no changes were made.
```

## Parameters & Defaults

### Write Safety (`WriteGuard`)

All write protection is decided in one place (`WriteGuard.Check(op, policy)`) using a session-level policy that stays active across `db.getSiblingDB(...)`, `use`, and reconnects:

- **Priority**: `--readonly` > `--dry-run` > destructive confirmation (`--yes` / REPL) > execute.
- **`--readonly`** (client-side guard only — not a substitute for a server-side read-only database user): every write, destructive operation, and unknown server command is refused with `write blocked by --readonly` and exit code `3`; `--yes` and `--dry-run` have no effect. Reads still execute.
- **`--dry-run`**: reads execute normally; each intercepted write prints `[dry-run] NOT EXECUTED: <op summary>` followed by `DRY-RUN: nothing executed` to **stderr** (stdout remains purely read-query data). JS write methods return `{acknowledged:false, dryRun:true}`; skipped aggregate `$out`/`$merge` results also support `toArray()` (returns `[]`) and `hasNext()` (returns `false`), so expressions such as `db.c.aggregate([{$out:"bak"}]).toArray()` work without a `TypeError`. SQL DML previews include the compiled command and a `(matched: N)` count estimate (using `--timeout`; timeout/failure prints `matched: unavailable (timeout)`). Unknown server commands are refused under `--dry-run` (exit `3`). `--yes` does not bypass `--dry-run`.
- **Destructive confirmation**: confirmation only happens inside the interactive REPL, which prompts on stderr (`WARNING: this will DELETE ALL DOCUMENTS in "<db>.<coll>". Continue? [y/N]: `); only `y`/`yes` (case-insensitive) executes; anything else or EOF prints `Cancelled: no changes were made.` and performs zero changes. Non-REPL runs (`-f`, `--eval`, positional scripts, stdin/pipes) never prompt — even if stdin is a terminal — and destructive operations without `--yes` are refused with exit code `3`. `--yes` only skips confirmation: it never overrides `--readonly` and never makes `--dry-run` execute. A refused operation itself makes no change, but statements executed earlier in the same run are not rolled back; only `--dry-run` guarantees zero changes for the entire run.
- **Server command whitelist (fail closed)**: read-only commands (`find`, `count`, `distinct`, `explain` with recursive inner-command checks, `aggregate` with pipeline/`$unionWith` scanning for `$out`/`$merge`, inline `mapReduce` (read-only only for `out: {inline: <truthy>}` document form with no other keys; string `out` including `"inline"` is a collection target and classified as write), `listDatabases`, `listCollections`, `listIndexes`, stats/info/ping/repl/currentOp/log/parameter/users/roles/getMore/killCursors, etc.) are allowed; known writes are `insert`/`update`/`delete`/`create`/`findAndModify`/`renameCollection`/`createIndexes`/`dropIndex`/`collMod`/user commands and more; `drop`, `dropDatabase`, `dropIndexes` (full), and `aggregate` with `$out` are destructive; anything unknown is refused under `--readonly` and `--dry-run`.
- **Destructive operations**: `deleteMany` / `updateMany` / `remove` / `update(..., {multi:true})` with missing, `undefined`, or `{}` filters; `findOneAndDelete`, `findOneAndUpdate`, `findOneAndReplace` with missing/`undefined`/`{}` filters; `bulkWrite` and `initializeOrderedBulkOp`/`initializeUnorderedBulkOp` `.execute()` containing empty-filter multi-document `deleteMany`/`updateMany`/`remove`/`update` ops; `drop()`, `dropDatabase()`, `dropIndexes()` / `dropIndexes("*")`; aggregation `$out` (including inside `$unionWith`); and SQL `UPDATE`/`DELETE` without `WHERE` or with a tautological `WHERE` (`TRUE`, `1`, `1=1` and their parenthesized/`AND` combinations). Ordinary writes (`insert*`, `save`, `updateOne`, `replaceOne`, `deleteOne`, filtered multi writes, `$merge`, `createIndex(es)`, `dropIndex(name)`, `renameCollection`, `createView`, `createCollection`, `createUser`/`dropUser`, `setProfilingLevel`, `killOp`, SQL `INSERT`/upsert and filtered `UPDATE`/`DELETE`) do not prompt but are still blocked by `--readonly`/`--dry-run`.
- **SQL migration note**: the old hard error for `UPDATE`/`DELETE` without `WHERE` has been removed. Such statements now compile to an empty filter and flow through `WriteGuard` as destructive: add `--yes` for non-interactive scripts (or confirm in the REPL), or use `--dry-run` to preview. Non-tautological predicates such as `_id != null`, `a = a`, or `1 OR 0` remain plain writes.

### Exit Codes

| Code | Meaning |
| --- | --- |
| `0` | Success (including `--dry-run` with no write previews) |
| `1` | Query/syntax/runtime/unknown help topic/missing password error, or `DESCRIBE`/`SHOW INDEXES` on a nonexistent collection |
| `2` | CLI usage or flag error |
| `3` | Safety refusal (`--readonly`, unknown command under `--dry-run`, destructive without `--yes`) |
| `4` | `--dry-run` previewed at least one write |

In non-interactive JS runs, even if a script catches `SecurityError` in `try/catch`, the process still exits `3` (or `4` if only dry-run previews occurred). REPL command failures or cancellations do not change the process exit code.

### Authentication, Profiles & Secrets

Password sources are resolved in this priority order:

1. Explicit `-p <value>` / `--password=<value>`
2. Bare `-p` (explicitly requests an interactive `Enter password: ` prompt on stderr with no echo; in non-TTY mode it exits with code `1` and does **not** fall back to `MONGO_GO_PASSWORD` or a saved profile password)
3. Encrypted password saved in the loaded profile (`--save-profile --save-password`)
4. `MONGO_GO_PASSWORD` environment variable (used when a loaded profile or username needs a password)
5. Interactive prompt on a TTY (`Enter password: ` on stderr, no echo); in non-TTY mode the CLI exits with code `1` before connecting

- **Profiles (`~/.mongo-go/profiles.json` or `--config` / `MONGO_GO_CONFIG`)**: `--save-profile` strips passwords by default and prints a stderr warning when a password was provided/stripped. Passing `--save-password` stores the password encrypted (`password_enc`, `AES-256-GCM`) with a key derived from the current machine and OS user (protecting against casual plaintext exposure and cross-machine file leaks, comparable to `mysql_config_editor`; for high-sensitivity production environments, prefer `MONGO_GO_PASSWORD` or interactive `-p`). Legacy profiles containing plaintext passwords keep working with a one-time stderr warning; re-saving removes the plaintext secret.
- **`-p` argument parsing**: a `-p` immediately followed by a non-flag argument is treated as the password value (`-p <value>`). To pass a script path or positional target after the password, separate flags from positionals with `--` (for example, `mongo-go -u alice -p secret -- script.js`).
- **Credential redaction**: password masking (`***`) covers connection URIs, `?password=` query parameters, single-line `db.auth("u","p")` calls (including string-mechanism calls such as `db.auth("u","p","SCRAM-SHA-256")` and `db.getSiblingDB("admin").auth(...)` / `connect(...).auth(...)`), profile listings, banners, driver/server errors, and REPL history (applied per line).

### Known Boundaries

- **Credential redaction limits**: the options-object form `db.auth("u","p",{ mechanism: "SCRAM-SHA-256" })` and `.auth(` calls split across multiple lines are not redacted. Keep such calls off persistent history files or use environment-based credentials.
- **No rollback on refusal**: only `--dry-run` guarantees zero changes for the whole run. A refused operation makes no change itself, but earlier statements in the same run are not rolled back.
- **Destructive confirmation coverage**: `$merge` does **not** trigger confirmation (it is a plain write); aggregation `$out` **does** trigger confirmation. `deleteOne`, `updateOne`, `replaceOne` (even with empty filters), `dropIndex(name)`, `renameCollection`, and `createIndex` are ordinary writes and do not prompt.

## Common Errors & Troubleshooting

- **`Error: write blocked by --readonly`**: `--readonly` takes priority over `--dry-run` and `--yes`. Restart without `--readonly` if you intend to write.
- **Non-interactive script exits `3` on `DELETE`/`drop()`**: non-REPL runs never prompt even on a terminal; pass `--yes` for intentional destructive operations or `--dry-run` to preview.
- **Bare `-p` fails in CI even when `MONGO_GO_PASSWORD` is set**: bare `-p` explicitly asks for an interactive TTY prompt and never falls back to `MONGO_GO_PASSWORD`. Omit `-p` when using `MONGO_GO_PASSWORD`.
- **Script path swallowed as password after `-p`**: separate flags and positional scripts with `--` (`mongo-go -u alice -p secret -- script.js`).
- **Unknown server command rejected under `--readonly`/`--dry-run`**: `runCommand`/`adminCommand` fail closed against the read-only allowlist. Use a standard read method or remove the safety flag when safe.

## Related Commands & Help

- CLI: `mongo-go --help`.
- Task guides: [Init Scripts & Automation](init-automation.md), [Multi-Environment Switching](connect.md), [REPL Productivity](repl-efficiency.md).
- Project documentation: [README](../../../README.md), [mongosh compatibility differences](../../mongosh-compat.md).
- Other languages: [写保护、认证与 Profile 管理](../zh/safety-and-auth.md).
