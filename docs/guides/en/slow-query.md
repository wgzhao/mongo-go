# Slow Query Troubleshooting

English | [简体中文](../zh/slow-query.md)

## Applicable Scenarios

- You have a slow SQL query and want to know whether it uses an index or scans the whole collection.
- You need to explain `EXPLAIN ANALYZE SELECT` columns or the `\format json` fields to a teammate or CI log.
- You want to verify that adding an index changes `indexUsed` and `planStages`, or watch the query result/plan change over time.

## Prerequisites

- `mongo-go` on your `PATH` (this guide matches the current `master` build including #41).
- A reachable MongoDB 7 or 8 deployment, and a database/collection to inspect.
- Examples use the collection `users` (**example collection name, replace it with your collection**) with documents such as `{ _id: 1, name: "Alice", age: 30 }`.
- `EXPLAIN` works offline with `--nodb`, but `EXPLAIN ANALYZE` requires a live connection (read-only queries only).

## Copyable Commands

Start an interactive session:

```bash
mongo-go --quiet mongodb://127.0.0.1:27017/demo
```

Inspect the plan, then execute the read-only query with real execution stats:

```sql
EXPLAIN SELECT name, age FROM users WHERE age >= 25;
EXPLAIN ANALYZE SELECT name, age FROM users WHERE age >= 25;
```

Inspect the stable machine-readable object (one JSON object with `advice` included):

```sql
\format json
EXPLAIN ANALYZE SELECT name, age FROM users WHERE age >= 25;
\format table
```

Check the current indexes, add an index, and explain again:

```sql
SHOW INDEXES FROM users;
db.users.createIndex({ age: 1 }, { name: "age_1" });
EXPLAIN ANALYZE SELECT name, age FROM users WHERE age >= 25;
```

Run the same analysis from a shell one-liner (warnings and hints go to stderr):

```bash
mongo-go --quiet --port 27017 demo --eval '\format json; EXPLAIN ANALYZE SELECT name, age FROM users WHERE age >= 25;'
```

Observe the query result or plan metrics repeatedly. `--diff` requires an interactive TTY; non-TTY/CI runs must pass an explicit count:

```sql
SELECT _id, name, age FROM users WHERE age >= 25 ORDER BY _id;
\watch --diff 2 3
\watch 2 3
```

## Expected Output (Redacted)

Before adding the index, a collection scan is reported:

```text
+---------------------+-----------+-------------------+-------------------+-----------+------------------------------+
| executionTimeMillis | nReturned | totalDocsExamined | totalKeysExamined | indexUsed | planStages                   |
+---------------------+-----------+-------------------+-------------------+-----------+------------------------------+
| 0                   | 3         | 5                 | 0                 | COLLSCAN  | PROJECTION_SIMPLE > COLLSCAN |
+---------------------+-----------+-------------------+-------------------+-----------+------------------------------+
```

stderr receives one actionable hint when a `COLLSCAN` is detected for simple AND equality/range filters:

```text
hint: no index used; consider creating an index on: age
```

With `\format json`, stdout contains one object and the same hint still goes to stderr:

```json
{
  "executionTimeMillis": 0,
  "nReturned": 3,
  "totalDocsExamined": 5,
  "totalKeysExamined": 0,
  "indexUsed": "COLLSCAN",
  "planStages": ["PROJECTION_SIMPLE", "COLLSCAN"],
  "advice": "hint: no index used; consider creating an index on: age"
}
```

After creating `age_1`, the index is used and the hint disappears:

```text
+---------------------+-----------+-------------------+-------------------+-----------+------------------------------------+
| executionTimeMillis | nReturned | totalDocsExamined | totalKeysExamined | indexUsed | planStages                         |
+---------------------+-----------+-------------------+-------------------+-----------+------------------------------------+
| 0                   | 3         | 3                 | 3                 | age_1     | PROJECTION_SIMPLE > FETCH > IXSCAN |
+---------------------+-----------+-------------------+-------------------+-----------+------------------------------------+
```

`EXPLAIN` only previews the compiled command (`db.users.find(...)`); `EXPLAIN ANALYZE` actually runs the read-only query and reports execution stats. `LIMIT 0` short-circuits to `queryPlanner` with zero execution stats while still showing the real plan/index information.

## Parameters & Defaults

| Field / Option | Meaning | Default / Notes |
| --- | --- | --- |
| `executionTimeMillis` | MongoDB reported execution time in milliseconds | Integer; timing can be `0` for very fast or planned-only (`LIMIT 0`) runs |
| `nReturned` | Number of result rows returned | `0` for `LIMIT 0` |
| `totalDocsExamined` | Documents scanned by the plan | `0` for `LIMIT 0`; lower is better when `nReturned` is fixed |
| `totalKeysExamined` | Index keys scanned | `0` for `COLLSCAN` |
| `indexUsed` | Index name(s), `COLLSCAN`, or `IDHACK` | `COLLSCAN` means no index was used |
| `planStages` | Plan stage names joined by ` > ` in table output, array in JSON | Examples: `IXSCAN`, `FETCH`, `COLLSCAN`, `$lookup`, `$group` |
| `advice` | Index suggestion (JSON field; hint also printed to stderr) | Generated only for AND-conjunction equality/range filters; `$or` produces no combined compound-index hint |
| `\format` | Output format: `table`, `json`, `csv`, `tsv`, `markdown`/`md`, `vertical`/`v` | `table` |
| `\watch` interval / count | Re-run the previous read-only query every interval seconds, optional positive count | Interval default `2`; non-TTY requires an explicit count; diff defaults to `auto` (TTY + color + `table`/`vertical`) |
| `--readonly` | Allows `EXPLAIN ANALYZE` because it is read-only | Writes remain blocked |
| `--dry-run` | Runs `EXPLAIN ANALYZE` normally with exit code `0` | No write preview is produced |

`EXPLAIN ANALYZE` rejects `UPDATE`/`DELETE`/`INSERT` and aggregation pipelines containing `$out`/`$merge`. Errors, warnings, and index hints go to stderr; `\out` exports pure data and keeps hints on stderr. The pager defaults to `less -SR` when `PAGER` is unset and only applies to interactive TTY output, never to `\out` exports.

## Common Errors & Troubleshooting

- **`COLLSCAN` with no hint line**: suggestions are only generated when a `COLLSCAN` is combined with simple AND equality/range filters. `$or`, regex, negation, projections, and expression filters intentionally produce no compound-index advice. Create the index based on your real filter.
- **`Error: EXPLAIN ANALYZE only supports SELECT queries; UPDATE statements are not supported`**: use `EXPLAIN` to preview writes, or run the write under normal `--readonly`/`--dry-run` controls.
- **`Error: EXPLAIN ANALYZE does not support aggregation stage $out`**: `$out`/`$merge` are writes; remove them or use a read-only pipeline.
- **`not connected to a MongoDB server (--nodb mode)`**: connect first or omit `--nodb`; only `EXPLAIN` works offline.
- **`LIMIT 0` reports all zeros**: this is expected. It uses `queryPlanner` (no document scan) and still reports the plan and index choice; `find` never sends `limit: 0`.
- **`\watch --diff` errors in CI/pipe**: `--diff` and `--diff-only` require an interactive TTY with color and `table`/`vertical`. Use plain `\watch [interval] <count>` or `--no-diff` in non-TTY runs.
- **`\watch` refuses to start**: it replays only the previous successfully executed read-only query. Run the `SELECT`/`find`/`aggregate`/`count`/`EXPLAIN` immediately before `\watch`; meta-commands, writes, and `\connect` clear the previous-query record.
- **`\watch cannot run while \out is active`**: close the export with `\out` first.

## Related Commands & Help

- In the shell: `help("sql")`, `help("watch")`, `help("format")`, `\?`, `\? watch`.
- Full SQL syntax and rewrite guidance: [SQL Support Matrix](../../sql-support.md).
- Task guides: [Continuous Observation](watch.md), [SQL Mode & Migration](sql-migration.md), [REPL Efficiency](repl-efficiency.md).
- Other languages: [慢查询排查](../zh/slow-query.md); project overview: [README](../../../README.md).
