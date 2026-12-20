# REPL Productivity

English | [简体中文](../zh/repl-efficiency.md)

## Applicable Scenarios

- You want to move faster in the interactive prompt using Tab completion, persistent history, the external editor, hints, and help lookup.
- You need to understand what Tab completion can and cannot see, how field sampling and cache TTL work, and where history is stored.
- You want to edit multi-line SQL/JS input before executing it, or disable/relocate history for privacy.

## Prerequisites

- `mongo-go` on your `PATH`; interactive features require a TTY prompt (not non-TTY stdin, pipes, scripts, `--eval`, `--shell` init, pager, or `\watch` loops).
- A writable home/config directory for history and first-run state, unless you use `--no-history`, `MONGO_GO_HISTORY`, `--quiet`, or `--nodb`.
- Example collection `users` (**example collection name, replace it with your collection**) for context-aware completion.

## Copyable Commands

Help and first-run hints:

```sql
\?
\? watch
help("sql")
help("shell")
\hints
```

Context-aware Tab completion (type the prefix and press `Tab`; shown here as annotations):

```text
\format <Tab>
\watch --d<Tab>
SELECT * FROM us<Tab>
db.users.fi<Tab>
use <Tab>
```

Persistent history and its controls:

```bash
# Custom history path for this run
MONGO_GO_HISTORY=/tmp/mongo-go-history mongo-go --quiet mongodb://127.0.0.1:27017/demo

# Disable persistent history loading and saving (in-session memory history still works)
mongo-go --no-history --quiet mongodb://127.0.0.1:27017/demo
```

```sql
\history
\history 10
\history clear
```

External editor `\e`:

```bash
export EDITOR="vim"
# or commands with arguments and quotes
export VISUAL="code --wait"
```

```text
# At the interactive prompt, optionally after typing a multi-line buffer:
\e
```

Pager defaults and control:

```sql
\pset
\pset pager off
\pset pager on
\pset pager always
\pset pager default
\pset pager less -S
```

```bash
PAGER='less -SR' mongo-go --quiet mongodb://127.0.0.1:27017/demo
```

## Expected Output (Redacted)

`\?`/`help()` overview lists shell commands and topics; `\? watch` or `help("watch")` prints focused help and examples:

```text
Help: watch
Re-run the previous read-only query on an interval with \watch [interval] [count] ...
```

`\hints` re-displays the five-line first-run guide (never written to history, bypasses `\out` and pager):

```text
Next steps (下一步试试):
  \? / \hints                     Show all shell commands / this guide again
  SELECT * FROM users LIMIT 5;    Run SQL; EXPLAIN ANALYZE SELECT ... shows execution stats
  \watch 2 5                      Re-run the last read-only query every 2s, 5 times
  Tab completes; \e edits input; \history shows history
```

History commands stay redacted:

```text
\history 10
\history clear
History cleared.
```

Completion lists deterministic candidates (up to 50) with a remaining marker:

```text
\format
table  json  csv  tsv  markdown  vertical
```

`\pset` shows the pager state and command (default `less -SR` when `PAGER` is unset):

```text
Pager: on (command: less -SR)
```

## Parameters & Defaults

### Tab completion (inside the REPL)

- **Trigger**: `Tab` at the interactive TTY REPL prompt only. Disabled for non-TTY stdin, pipes, scripts, `--eval`, `--shell` init, the pager, and `\watch` loops. `Tab` never executes the line or inserts a newline; an empty line does nothing and multi-line continuation input is preserved.
- **Coverage**: meta-command names (`\connect`, `\watch`, `\history`, `\hints`, `\pset`, `\format`, `\out`, `\limit`, `\timing`, `\e`, `\?`, `\d`, `\o`, `\sql`) and known args (`\format table/json/csv/tsv/markdown/vertical`, `\watch --diff/--no-diff/--diff-only`, `\pset pager on/off/always/default`, `\history clear`, `\timing on/off`, `\limit`); SQL keywords matched case-insensitively and completed uppercase, collections after `FROM`/`JOIN`/`INTO`/`UPDATE`, fields when the owning collection is unambiguous (including `alias.field`); JS `db.` collections, `db.<collection>.` methods, `use ` databases, `show ` targets, and current session JS variables.
- **Metadata & cache**: catalog metadata comes from read-only `listDatabases`, `listCollections`, and `listIndexes`; cached for `30s` by default and invalidated by a successful `use` or `\connect` (a failed `\connect` keeps the old cache). `\connect` lines trigger no queries at all and never open a new connection or query the old server. Catalog lookups have a `200ms` cap and silently degrade to static candidates on timeout/failure; concurrent lookups for the same dataset coalesce.
- **Field sampling**: field candidates prefer `listIndexes` index keys. When index information is insufficient (missing or only `_id`), each collection is sampled at most once per `30s` cache period, reading at most `20` documents with `maxTimeMS` within the `200ms` completion budget. Only field names are extracted and contents discarded immediately; document bodies are never cached, logged, or displayed; `system.*` collections are skipped. Sampling is read-only (works under `--readonly`), never executes user queries, and never writes; timeout/failure/budget exhaustion silently drops field candidates. **Current-build limitation:** a completion context with a deadline can make the driver inject `maxTimeMS` alongside the sampling command's own `maxTimeMS`, which MongoDB 7/8 rejects with `IDLDuplicateField`; sampled field candidates are then silently dropped (tracked in issue #43). Index-key fields and static candidates still work.
- **Display**: a single candidate completes inline; multiple candidates complete the common prefix and show deterministic candidates (prefix match first, then alphabetical; original case preserved; names with spaces/special characters quoted/escaped per syntax), capped at 50 with a remaining-count marker. Candidates and errors never contain passwords or URI credentials.
- **Separate from outer completion**: this is different from `mongo-go completion bash|zsh|fish`, which only completes CLI arguments before `mongo-go` starts; see [Shell Completion Installation](shell-completion.md).

### History

- **Path & permissions**: default `~/.mongo-go_history`; override with `MONGO_GO_HISTORY=<path>`. Missing parent directory is created `0700`, history file is `0600`. A missing or empty file starts normally.
- **Legacy migration**: the default changed from `~/.mongo_go_history` to `~/.mongo-go_history`. On REPL startup, if the new default does not exist but the legacy file does, entries are read, redacted, and migrated to the new path with the same `0600`/1000-entry/dedupe rules; the legacy file is rewritten redacted (`0600`) or removed. If the new file already exists it is never overwritten; the legacy file is only scrubbed of credentials. Explicit `MONGO_GO_HISTORY` paths are never mixed with legacy data.
- **Retention & safety**: most recent `1000` entries are kept (oldest dropped); consecutive duplicates are stored once. Writes append with `O_APPEND` + `fsync` and use a lock so concurrent sessions do not truncate or corrupt the file; Ctrl-C/exit preserves existing history.
- **Degraded startup**: corrupt/oversized (`>64 KiB`) lines are skipped with a one-time warning; unreadable/unwritable files degrade to in-memory history with one warning and never block startup.
- **What is recorded**: only interactive REPL inputs. Non-TTY stdin, pipes, `--eval`, `-f`/script files, positional scripts, and `--shell` init scripts are never recorded; input typed after entering the REPL is saved normally. `\watch` loops do not append duplicates; `\out`/meta-commands are recorded normally.
- **Disable**: `--no-history` disables both reading and writing the persistent history file; in-session in-memory history still works.
- **Commands**: `\history [n]` shows the last `n` entries (default `20`), follows `\pset pager`, and prints redacted entries; `\history clear` clears memory and the history file and confirms.
- **Redaction**: credentials are masked as `***` before saving and when displaying history: MongoDB URI userinfo and `?password=` query parameters, single-line `db.auth(...)` calls, `--password`/`-p` values, and `MONGO_GO_PASSWORD`. Existing history is atomically scrubbed on startup (`0600`).

### External editor (`\e`)

- **Interactive only**: `\e` works at the interactive TTY REPL; scripts, `--eval`, non-TTY stdin, and `--shell` init reject it with an explicit error (non-zero exit in scripts). Passing arguments (`\e file.js`) reports a usage error without launching an editor.
- **Selection**: `$VISUAL`, then `$EDITOR`, then platform default (`vi` on Unix-like systems, `notepad` on Windows); empty/whitespace values count as unset and fall through. Unavailable editor prints an error explaining how to set `EDITOR`, preserves the buffer, and returns to the prompt without hanging.
- **Arguments & terminal**: editor commands may include arguments (`code --wait`, `vim -f`), split respecting quotes and executed directly without a shell; the editor shares the user's terminal stdin/stdout/stderr and inherits the environment. Raw mode/echo/signal handling is restored before launch and restored after exit even on non-zero exit/crash.
- **Temporary file & 1 MiB limit**: created with `os.CreateTemp` in the system temp directory, mode `0600`, name `mongo-go-edit-*.js` or `.sql`; contains only the current buffer and is always removed after success, failure, or Ctrl-C. Read-back is capped at `1 MiB` (`1048576` bytes); oversized content is rejected with an error and never executed.
- **Submit/cancel**: newlines are normalized (`\r\n`/`\r` to `\n`). Empty/whitespace-only or deleted files cancel without changing the previous-query record. A non-zero editor exit prints `Editor exited with status N; nothing executed.`, does not execute, does not update history or the previous-query record, and preserves the buffer. Complete edited content submits once as ordinary REPL input; incomplete edited content stays in the `... ` continuation buffer instead of erroring.
- **Safety/history**: `--readonly` and `--dry-run` apply to edited content; `\out` active redirects execution output; password redaction still applies. `\e` itself is never recorded in history; edited content is saved redacted and updates the previous-query record for `\watch` when read-only.

### Hints, help, and pager

- **`\hints` and first-run**: the five-line "Next steps" guide is shown once after the banner and before the prompt on the first interactive startup, and remembered in `os.UserConfigDir()/mongo-go/seen-hints` (directory `0700`, file `0600`). `--quiet` suppresses it; non-TTY stdin, pipes, scripts, `--eval`, `--shell` init, and completion commands never show it or consume first-run state; `--nodb` interactive startup includes the `\connect <uri>` line. `\hints` re-displays it on demand, bypasses `\out` and the pager, uses no ANSI color, and is never written to history; it works under `--readonly`/`--dry-run`. Write failures still show it once without blocking startup.
- **Help**: `help()` prints the overview; `help("<topic>")` (case-insensitive, also `help <topic>`) supports `sql`, `find`, `format`, `crud`, `index`, `describe`, `cluster`, `connect`, `watch`, `shell`, and `pset`; `\? [topic]` is an alias. Unknown topics error on stderr with the sorted topic list (non-interactive exit `1`; REPL returns to prompt).
- **Pager**: `PAGER` unset defaults to `less -SR` (`-S` keeps wide tables on one line, `-R` preserves ANSI colors); set but empty or `off`/`none`/`false` disables paging. `\pset` / `\pset pager` show status; `\pset pager on|off` toggles auto paging; `always` forces paging; `default` restores the initial `PAGER`-derived command and enabled state (empty/`off` stays disabled); `\pset pager <command>` sets a command with arguments. Paging runs only in the interactive REPL on a TTY, is disabled for pipes/redirection/scripts/`--eval`/`-f`/non-interactive stdin even with `\pset pager on`, never applies to `\out` exports, uses `LINES`/`COLUMNS` or falls back to `24x80`, preserves session state after `q`, and falls back to direct output if the pager cannot start or exits abnormally.

## Common Errors & Troubleshooting

- **Tab completion shows no database/collection/field candidates**: completion only runs at the interactive TTY prompt. Non-TTY/scripts/`--eval`/pager/`\watch` never trigger it; `\connect` lines intentionally trigger no queries. On timeout/failure/budget exhaustion, static candidates still work while field candidates are silently dropped.
- **New collection fields are missing from completion**: catalog metadata is cached for 30s; run a successful `use`/`\connect` or wait for TTL expiry. Field names prefer index keys; without useful indexes a bounded sample (up to 20 docs / 200ms) is used, and sampling is skipped for `system.*` or failures. In the current build the deadline context can trigger the `IDLDuplicateField` sampling failure tracked in issue #43, leaving only index-key fields and static keywords.
- **Completion does not know hosts/databases before startup**: use `mongo-go completion bash|zsh|fish` for outer CLI arguments and REPL Tab after connecting; the two systems are independent. See [Shell Completion Installation](shell-completion.md).
- **History file not updating**: only interactive REPL input is recorded; check `--no-history`, `MONGO_GO_HISTORY`, unwritable paths (one warning then in-memory history), and whether you used pipes/`--eval`/scripts/`--shell` init (not recorded).
- **Legacy history entries not seen**: migration only happens for the default path when `~/.mongo-go_history` is missing; explicit `MONGO_GO_HISTORY` is not mixed with legacy data. If the new file exists it is never overwritten.
- **`\e` errors with non-zero exit / missing editor**: set `VISUAL` or `EDITOR` to an installed editor (for example `export EDITOR="vim"` or `export EDITOR="code --wait"`); empty/whitespace values are ignored. `\e` is unavailable in scripts/`--eval`/non-TTY/init.
- **`\e` rejects oversized content**: read-back is capped at 1 MiB; edit smaller content. The temporary file is `0600` and removed automatically.
- **`\e` non-zero exit message**: `Editor exited with status N; nothing executed.`; the buffer is preserved and nothing ran. Empty/deleted content cancels silently.
- **Hints did not show on second startup**: the guide is shown once per user in `os.UserConfigDir()/mongo-go/seen-hints`; use `\hints` to redisplay, and `--quiet` suppresses the automatic guide.
- **Pager hangs or pages scripts**: paging is TTY-only; `\pset pager off` disables it, `PAGER=""` or `PAGER=off` disables it, and `\out` exports are never paged.
- **Unknown help topic**: check `\?` for the topic list (topics are case-insensitive; unknown topics exit `1` in non-interactive runs).

## Related Commands & Help

- In the shell: `\?`, `\? shell`, `help("shell")`, `help("pset")`, `help("watch")`, `help("sql")`, `\hints`.
- Task guides: [Shell Completion Installation](shell-completion.md), [Continuous Observation](watch.md), [Multi-Environment Switching](connect.md), [Init Scripts & Automation](init-automation.md).
- Compatibility and differences: [mongosh compatibility differences](../../mongosh-compat.md).
- Project documentation: [README](../../../README.md).
- Other languages: [REPL 效率](../zh/repl-efficiency.md).
