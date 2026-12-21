# Continuous Observation with `\watch`

English | [简体中文](../zh/watch.md)

## Applicable Scenarios

- Periodically re-run the last read-only query to monitor counts, queue state, or rows changing in production.
- You want change highlighting (`Added`/`Changed`/`Removed`) in an interactive terminal, or a plain bounded loop in CI/scripts.
- You want to export query data with `\out` or keep machine-readable output clean while watching.

## Prerequisites

- `mongo-go` on your `PATH` and a reachable MongoDB 4.0+ connection.
- A **successfully executed read-only query immediately before `\watch`**. Supported query texts are SQL `SELECT`, JS `find`/`findOne`/`aggregate`/`count` (`countDocuments`, `count`, `estimatedDocumentCount`), and `EXPLAIN`.
- In scripts, pipes, redirection, `--eval`, and `--shell` init, you must pass an explicit `count`; only an interactive TTY (stdin and stdout both terminals) may omit `count` and loop until Ctrl-C.
- Examples use the collection `users` with `_id` (**example collection name, replace it with your collection**). Include `_id` in the projection if you want changed rows to be classified as `Changed` instead of one `Removed` plus one `Added`.

## Copyable Commands

Interactive TTY session:

```bash
mongo-go --quiet mongodb://127.0.0.1:27017/demo
```

```sql
SELECT _id, name, active FROM users WHERE active = true ORDER BY _id;
\watch
\watch 0.5 5
\watch --diff 0.5 5
\watch --diff-only 0.5 5
\watch --no-diff 2 5
```

Bounded non-TTY/CI run (output never clears the screen and requires `count`):

```bash
mongo-go --quiet --port 27017 demo --eval 'SELECT _id, name, active FROM users WHERE active = true ORDER BY _id; \watch 0.1 2'
```

Machine-readable format automatically disables diff; each round is separated by its `[watch]` header line:

```bash
mongo-go --quiet --port 27017 demo --eval '\format json; SELECT name FROM users ORDER BY _id LIMIT 2; \watch 0.1 2'
```

Export pure query data with `\out` and `\format csv` (close `\out` before running `\watch`):

```bash
rm -f /tmp/users.csv
mongo-go --quiet --port 27017 demo --eval '\format csv; \out /tmp/users.csv; SELECT name, age FROM users ORDER BY _id LIMIT 2; \out'
cat /tmp/users.csv
```

## Expected Output (Redacted)

TTY diff mode keeps the full current result, highlights added rows green and changed rows yellow, and ends each round with a summary:

```text
[watch] interval=1s | 2026-01-01T00:00:03Z | SELECT _id, name, age FROM users ORDER BY _id
+-----+------+-----+
| _id | name | age |
+-----+------+-----+
| 2   | Bob  | 26  |
| 3   | Cara | 22  |
+-----+------+-----+
Added 1, Changed 1, Removed 0
```

`--diff-only` hides unchanged rows and still prints the header plus `No changes.` when nothing changed:

```text
[watch] interval=0.5s | 2026-01-01T00:00:04Z | SELECT _id, name, age FROM users ORDER BY _id
No changes.
```

Non-TTY output prints one header line plus the result per round without screen clearing:

```text
[watch] interval=0.1s | 2026-01-01T00:00:00Z | SELECT name FROM users ORDER BY _id LIMIT 2
[
  {"name": "Alice"},
  {"name": "Bob"}
]
```

CSV export via `\out` contains data only (no pager control characters or status text):

```text
name,age
Alice,30
Bob,25
```

## Parameters & Defaults

Full syntax: `\watch [--diff|--no-diff|--diff-only] [interval] [count]`.

- **Options**: `--diff`, `--no-diff`, and `--diff-only` are mutually exclusive, may appear in any position, and duplicates/unknown options report a usage error.
- **`interval`**: seconds, default `2`, decimals such as `0.5` allowed, must be greater than `0` with at least a `1ns` effective duration.
- **`count`**: positive integer. Required for pipes, redirection, scripts, `--eval`, and `--shell` init; omitted on a TTY loops until Ctrl-C.
- **Diff auto rule**: diff is `auto` and only enabled on an interactive TTY (stdin and stdout terminals), when color is enabled (`--no-color` and `NO_COLOR` disable it), and when `\format` is `table` or `vertical`. Non-TTY output and `json`/`csv`/`tsv`/`markdown` automatically keep plain output with no ANSI escapes or extra text. Explicit `--diff`/`--diff-only` in non-TTY or machine-readable formats errors before the loop starts.
- **Change semantics**: the first round only establishes the baseline and shows full output unhighlighted. Later rounds compare with the previous round, matching rows by `_id` when present, otherwise by full-row content hash. Same `_id` with changed fields is `Changed`, new rows are `Added`, missing previous rows are `Removed`. `--diff`/auto print `Added X, Changed Y, Removed Z` and list up to 10 removed identifiers (`... and N more` beyond that); `--diff-only` prints only added/changed rows plus the summary and `No changes.` when unchanged; `vertical` highlights changed fields.
- **Cap**: one baseline copy is retained, capped at 10,000 rows or 8 MiB. Exceeding the cap falls back to plain output and prints `diff disabled: result too large` once, keeping diff disabled for that loop.
- **Lifecycle**: first round runs immediately, then each later round waits `interval` after the previous round completes. Ctrl-C stops the loop without exiting the shell. A query error ends the loop (stderr, non-zero in non-TTY). Baselines reset on a new watch, successful `\connect`, query error, and Ctrl-C; pressing `q` in the pager skips only that round's display and still updates the baseline.
- **Interaction**: `\format`, `\limit`, and `\timing` apply every round. `\out` active refuses `\watch`; `\watch` itself never overwrites the previous-query record, so repeated `\watch` or changing the interval keeps monitoring the same query.

## Common Errors & Troubleshooting

- **`Error: \watch requires an explicit count in non-interactive mode`**: add a count such as `\watch 1 3`; non-TTY cannot loop forever.
- **`Error: \watch --diff requires an interactive TTY`**: use plain `\watch [interval] <count>` or `--no-diff` in pipes/CI; `--diff-only` is also TTY-only.
- **`Error: \watch --diff-only is not supported with machine-readable output format "json"`**: switch back with `\format table` or `\format vertical` (or omit diff flags; auto mode already keeps JSON clean).
- **`Error: \watch: no previous executable read-only query`**: run a read-only `SELECT`/`find`/`aggregate`/`count`/`EXPLAIN` immediately before `\watch`. A fresh shell, a meta-command, a write/DDL, or `\connect` clears the previous-query record.
- **`\watch 只重放只读查询`**: the previous statement was a write/DDL or an aggregation containing `$out`/`$merge`, which is rejected.
- **`Error: \watch cannot run while \out is active`**: close the export with `\out` first.
- **`diff disabled: result too large`**: the result exceeded 10,000 rows or 8 MiB; narrow the projection/filter or use `\limit` for the monitored query.
- **Changed rows show as Removed + Added**: the result projection did not include `_id`, so rows are matched by full-row hash. Include `_id` in the `SELECT`/projection.
- **JSON rounds are not one JSON array**: each round is preceded by its `[watch] ...` header line by design; parse per header or use plain `\watch` with table/CSV export instead.

## Related Commands & Help

- In the shell: `help("watch")`, `help("format")`, `help("shell")`, `\?`, `\? watch`.
- Task guides: [Slow Query Troubleshooting](slow-query.md), [Multi-Environment Switching](connect.md), [REPL Efficiency](repl-efficiency.md).
- Project documentation: [README](../../../README.md), [SQL Support Matrix](../../sql-support.md).
- Other languages: [持续观察](../zh/watch.md).
