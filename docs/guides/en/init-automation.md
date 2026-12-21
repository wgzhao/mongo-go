# Init Scripts & Automation

English | [简体中文](../zh/init-automation.md)

## Applicable Scenarios

- Load a connection, `use <db>`, JS variables, and session settings (`\format`, `\limit`, `\timing`, `\pset`) once, then continue in the interactive REPL on the same connection and context.
- Run initialization from a file or `--eval` in CI/CD, then exit non-zero on failure without entering the REPL.
- Switch connections multiple times before starting the REPL, or attach a connection from `--nodb`.

## Prerequisites

- `mongo-go` on your `PATH`, MongoDB 4.0+ reachable for the target URIs.
- Example collection `users` (**example collection name, replace it with your collection**).
- In a `.js` init file, separate multiple shell meta-commands with `;` in the current build. Newline-only separation of shell commands in script files is tracked in issue #42 and currently fails with a `\connect` usage error.
- `--readonly`/`--dry-run`/`--yes` use the same non-REPL rules and exit codes (`0/1/2/3/4`) as ordinary scripts.

## Copyable Commands

Create `init.js` (note the explicit semicolons between shell commands):

```javascript
\connect mongodb://127.0.0.1:27017/shop;
\connect mongodb://127.0.0.1:27018/reporting;
use reporting;
\format table;
\limit 50;
var threshold = 10;
```

Run the init script and enter the REPL on the final connection/database:

```bash
mongo-go --shell init.js
```

Use `--eval` as init input, including from `--nodb`:

```bash
mongo-go --nodb --shell --eval '\connect mongodb://127.0.0.1:27017/shop; use shop'
```

Plain non-interactive execution (no REPL; useful in CI):

```bash
mongo-go --quiet --port 27017 shop --eval 'db.users.countDocuments({ active: true })'
mongo-go --quiet --port 27017 shop -f seed.js -f verify.js
```

Leave `\out` active in an init script to see the safe close notice when entering the REPL:

```javascript
\format csv;
\out /tmp/init_leftover.csv;
SELECT name FROM users ORDER BY _id LIMIT 1;
```

Safety and history flags:

```bash
mongo-go --readonly --shell init.js
mongo-go --dry-run --shell init.js
mongo-go --no-history --shell init.js
MONGO_GO_HISTORY=/tmp/mongo-go-history mongo-go --shell init.js
```

## Expected Output (Redacted)

Init output followed by REPL entry with the final connection/database (passwords always masked as `***`):

```text
Connected to mongodb://127.0.0.1:27017/shop (database: shop)
Connected to mongodb://127.0.0.1:27018/reporting (database: reporting)
switched to db reporting
Note: closed \out output file from init script before entering REPL (/tmp/init_leftover.csv)
mongo-go 0.9.0 (pure Go MongoDB Shell)
Connecting to:  mongodb://127.0.0.1:27018/reporting
Host:           127.0.0.1:27018
Database:       reporting
Username:       alice
reporting>
```

Failures print a redacted error and exit non-zero without entering the REPL:

```text
Error: \connect failed; existing connection preserved: failed to connect to MongoDB: ... 127.0.0.1:1 ...
```

```text
Error: write blocked by --readonly: db.test.users.insertOne({"a":1})
```

Under `--dry-run`, a write is previewed on stderr and the process exits `4` without entering the REPL:

```text
[dry-run] NOT EXECUTED: db.test.users.insertOne({"a":1})
DRY-RUN: nothing executed
```

## Parameters & Defaults

### `--shell init.js` vs `--eval`

| Input | Behavior without `--shell` | Behavior with `--shell` |
| --- | --- | --- |
| `--eval 'expr'` (repeatable) | Evaluates JS/mixed statements and exits | Runs eval first, then enters the interactive REPL on the same session if startup succeeds |
| Positional `init.js` / `-f init.js` | Executes the script file(s) and exits | Executes the file script(s), then enters the interactive REPL on the same session |
| Positional `.sql` file | Executes SQL statements and exits | Runs SQL init input, then enters the REPL on the same session |

- Init inputs run with normal non-REPL defaults: SQL `SELECT` row cap is unlimited unless `--max-rows` or an explicit `\limit` is given. When the interactive REPL starts, `maxRows=1000` is applied only if neither `--max-rows` nor a script `\limit` set it (a script `\limit 7` remains `7`).
- Multiple init `\connect` calls are atomic per switch; the REPL starts on the **last successful** connection/database. A failed init `\connect` prints a redacted error, exits `1`, and never enters the REPL.
- On entering the REPL, the previous-query record for `\watch` is cleared, so the first `\watch` is refused until a fresh read-only query runs in the interactive session. Preferences (`use`, `\format`, `\limit`, `\timing`, `\pset`) continue to apply.
- A leftover `\out <file>` is flushed and closed before the prompt; its file content is kept, a short notice goes to stderr, and REPL output returns to stdout.
- `--shell` without scripts is ordinary interactive mode. On non-TTY stdin (pipe/redirect), `--shell` runs init inputs and exits non-interactive without reading stdin or hanging.
- `--readonly`/`--dry-run`/`--yes` remain process-level policies across init `\connect`; `--readonly` write in init exits `3` without REPL; `--dry-run` previews and exits `4` without REPL. Changing safety mode requires restarting the process.
- Init scripts are never written to history. Interactive input after entering the REPL (including `\connect`) is recorded normally with credentials redacted. `--no-history` disables both reading and writing the persistent history file (in-session memory history still works); `MONGO_GO_HISTORY` overrides the default `~/.mongo-go_history` path.
- `\e` is rejected in `--eval`, script files, non-TTY input, and `--shell` init with an explicit error.
- `PAGER` unset defaults to `less -SR`; paging is interactive-TTY-only and never applies to scripts or `\out` exports.

## Common Errors & Troubleshooting

- **`Error: usage: \connect <mongodb-uri>` in an init file**（issue #42): put `;` after each shell meta-command line in the script file, for example `\connect mongodb://host/db;` then `use db;`.
- **Init error but REPL still appears**: `--shell` only enters the REPL when startup succeeds and stdin is a TTY. A script/eval error prints `Error: ...` and exits non-zero (`1`, or `3` for safety refusal); `quit(n)`/`exit(n)` also exit without entering the REPL.
- **`--shell` appears to hang in CI**: non-TTY stdin should exit after init; if you pipe intentionally, remember `--shell` does not read stdin or start a REPL on non-TTY, while `--eval`/`-f`/stdin non-interactive runs execute and exit.
- **`\watch` cannot replay an init query**: entering the REPL clears the previous-query record by design; run a new read-only query first.
- **Leftover `\out` file contains data but REPL does not keep writing to it**: expected. The file is flushed and closed on REPL entry with a stderr notice.
- **`write blocked by --readonly` / exit code `4` under `--dry-run`**: expected safety behavior; use `--yes` only for destructive confirmation where appropriate, never to bypass `--readonly` or `--dry-run`.
- **History missing after `--shell` run**: init scripts are intentionally excluded from history; only interactive REPL input after entry is saved. Check `--no-history` and `MONGO_GO_HISTORY` too.
- **`\e is only available in the interactive REPL`**: edit requests are restricted to the interactive TTY prompt; init scripts cannot launch an editor.

## Related Commands & Help

- In the shell: `help("shell")`, `help("connect")`, `help("watch")`, `\?`, `\? shell`.
- Task guides: [Multi-Environment Switching](connect.md), [REPL Efficiency](repl-efficiency.md), [Continuous Observation](watch.md).
- Project documentation: [README](../../../README.md), [mongosh compatibility differences](../../mongosh-compat.md).
- Other languages: [初始化脚本与自动化](../zh/init-automation.md).
