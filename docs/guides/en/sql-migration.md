# SQL Mode: Getting Started & Migration

English | [简体中文](../zh/sql-migration.md)

## Applicable Scenarios

- You are used to mysql/psql habits and want to write familiar queries directly against MongoDB collections.
- You need to understand mongo-go's SQL three-valued `NULL` semantics, BSON `null`/missing-field mapping, same-database equality `JOIN` limits, and supported `INSERT`/`UPDATE`/`DELETE`.
- You hit an unsupported-syntax error and need the rewrite alternative.

## Prerequisites

- `mongo-go` on your `PATH` and a reachable MongoDB 4.0+ connection (SQL compiles to Find/Aggregation; `EXPLAIN` also works offline with `--nodb`).
- Example collections `users` and `orders` (**example collection names, replace them with your collections**). Example `users` rows include `age`, `dept`, `role`, `active`, and `role` is `null` or missing in some rows.
- Write protection: `--readonly`, `--dry-run`, `--yes`, and REPL destructive confirmation follow the same rules as JS writes.

## Copyable Commands

Common queries (mysql/psql-style SQL):

```sql
SELECT name, age FROM users WHERE age >= 25 ORDER BY age DESC LIMIT 10 OFFSET 0;
SELECT DISTINCT dept FROM users ORDER BY dept;
SELECT name FROM users WHERE name LIKE 'A%' OR name ILIKE 'b%' ORDER BY _id;
SELECT dept, COUNT(*) AS cnt, AVG(age) AS avg_age
FROM users
GROUP BY dept
HAVING COUNT(*) >= 2
ORDER BY cnt DESC;
SELECT name FROM users ORDER BY _id LIMIT 1, 2;
```

NULL / missing-field behavior:

```sql
SELECT name, role FROM users WHERE role IS NULL ORDER BY _id;
SELECT name FROM users WHERE role != 'admin' ORDER BY _id;
SELECT name FROM users WHERE role NOT IN ('admin', NULL);
SELECT name FROM users WHERE role = NULL;
SELECT name FROM users WHERE name LIKE 'A!%' ESCAPE '!';
```

Same-database equality JOIN, CTE, subquery, and UNNEST:

```sql
SELECT u.name, o.amount, o.status
FROM users u
LEFT JOIN orders o ON u._id = o.userId
WHERE o.status = 'paid'
ORDER BY u._id, o.amount DESC;

WITH paid AS (
  SELECT userId, SUM(amount) AS total
  FROM orders
  WHERE status = 'paid'
  GROUP BY userId
)
SELECT u.name, p.total
FROM users u
LEFT JOIN paid p ON u._id = p.userId
ORDER BY p.total DESC;

SELECT name FROM users
WHERE _id IN (SELECT userId FROM orders WHERE status = 'paid')
ORDER BY _id;
```

DML and upsert:

```sql
INSERT INTO users (name, age) VALUES ('Zoe', 22);
INSERT INTO users (_id, name, visits) VALUES (10, 'Zoe', 1)
ON CONFLICT (_id) DO UPDATE SET visits = visits + 1;
UPDATE users SET age = age + 1 WHERE _id = 10;
DELETE FROM users WHERE _id = 10;
```

`_id` 24-char hex auto-conversion (explicit `ObjectId(...)` avoids the warning):

```sql
SELECT name FROM oids WHERE _id = '656565656565656565656565';
SELECT name FROM oids WHERE _id = ObjectId('656565656565656565656565');
```

Inspect schema/indexes and switch output format:

```sql
DESCRIBE users LIMIT 5;
SHOW INDEXES FROM users;
\format vertical
SELECT name, age FROM users ORDER BY _id LIMIT 1;
\format table
```

## Expected Output (Redacted)

```text
+-------+------+------+
| name  | dept | role |
+-------+------+------+
| Diana | ops  | null |
| Eve   | ops  |      |
+-------+------+------+
(2 rows)
```

`role != 'admin'` excludes rows whose `role` is `null` or missing (unlike raw MongoDB `$ne`):

```text
+---------+
| name    |
+---------+
| Bob     |
| Charlie |
+---------+
(2 rows)
```

`NOT IN ('admin', NULL)` is never TRUE, and `role = NULL` returns no rows:

```text
(0 rows)
```

A bare 24-char hex string on `_id` works but prints a warning (structured/export warnings go to stderr):

```text
Warning: auto-converted 24-char hex string "656565656565656565656565" in WHERE _id to ObjectId('656565656565656565656565'); use ObjectId('656565656565656565656565') explicitly to silence this warning.
```

Unsupported syntax returns a positioned error with `docs/sql-support.md` guidance and non-zero exit in scripts/`--eval`:

```text
Error: SQL syntax error at line 1, column 24: set operations (UNION/INTERSECT/EXCEPT) are not supported
near: SELECT name FROM users UNION SELECT name FROM users;
hint: see the SQL support matrix (docs/sql-support.md / help("sql")) (暂不支持，查看 SQL 支持矩阵)
```

## Parameters & Defaults

### mysql/psql habit mapping

| mysql / psql habit | mongo-go equivalent |
| --- | --- |
| `SHOW TABLES` / `\dt` | `show collections` or `show tables` |
| `USE db` / `\c db` | shell `use db` or `\connect mongodb://host/db` |
| `DESCRIBE t` / `\d t` | `DESCRIBE <coll> [LIMIT n \| SAMPLE [n]]` / `DESC` / `\d <coll> [n]` |
| mysql `\G` | `\format vertical` (alias `\format v`) |
| `LIMIT offset, count` / `LIMIT count OFFSET offset` | both forms supported |
| `LIKE` / `ILIKE` / `ESCAPE 'c'` | supported; pattern anchored (`^...$`), `%` any run, `_` one char, regex metacharacters quoted |
| `GROUP BY` / `HAVING` / `CASE WHEN` / `COALESCE` / `IFNULL` / `NULLIF` | supported; see the [SQL Support Matrix](../../sql-support.md) for full function list |
| `INSERT ... ON CONFLICT` | supported (conflict target should have a unique index; multi-row upserts run via sequential bulkWrite, not one atomic transaction) |
| `SELECT` output | `\format table` (default), `json`, `csv`, `tsv`, `markdown`/`md`, `vertical`/`v`; `\out <file>` exports pure data |
| `\watch` on SQL results | `\watch` replays read-only `SELECT`/`EXPLAIN` only; writes and `$out`/`$merge` are rejected |

### SQL three-valued NULL and BSON mapping

- **BSON `null` and missing fields are both SQL `NULL`.** `IS NULL` matches both; `IS NOT NULL` matches only existing non-null fields.
- **Three-valued logic**: comparisons (`=`, `!=`, `<`, `<=`, `>`, `>=`, `BETWEEN`, `LIKE`, `IN`) involving `NULL` evaluate to `UNKNOWN`; `WHERE` and `HAVING` keep only `TRUE`. `NOT UNKNOWN` stays `UNKNOWN`.
- **`= NULL` / `<> NULL` match nothing**: use `IS NULL` / `IS NOT NULL`.
- **`a != 1`** requires `a` to exist and be non-null; raw MongoDB `$ne` also matches missing fields, so SQL behavior is stricter.
- **`NOT (a = 1)`** does not match rows where `a` is `NULL`/missing.
- **`IN` / `NOT IN` with `NULL`**: `x IN ('a', NULL)` matches only `a`; `x IN (NULL)` returns no rows; `x NOT IN ('a', NULL)` returns zero rows; `NOT IN (SELECT ...)` returns zero rows if the subquery returns any `NULL`/missing value.
- **`NOT BETWEEN` with `NULL` bounds** follows `NOT (x >= low AND x <= high)` with three-valued logic.
- **`NOT LIKE`** does not match `NULL`/missing or non-string values.
- **Types**: MongoDB is schema-flexible; cross-type comparisons generally do not match or follow MongoDB comparison rules rather than throwing SQL type errors. `SUM`/`AVG` ignore non-numeric/null values.
- **`_id` 24-char hex strings** in `WHERE`/assignments (including qualified `alias._id`) auto-convert to `ObjectId` with one warning per distinct conversion; use `ObjectId('...')` explicitly to silence it.

### JOIN, CTE, and subquery limits

- Only same-database `INNER JOIN` and `LEFT [OUTER] JOIN` with a single equality `ON left = right` are supported; unqualified collection names only.
- Cross-database/database-qualified joins, non-equality comparisons, and multiple/complex `ON` conditions are rejected with a positioned error.
- Non-recursive `WITH` CTEs, derived tables (`FROM (SELECT ...) AS alias`, `JOIN (SELECT ...) AS alias`), and single-column `WHERE [NOT] IN (SELECT one_col FROM ...)` are supported.
- Correlated subqueries referencing an outer alias, `WITH RECURSIVE`, multi-column `IN (SELECT ...)`, and `IN (SELECT ...)` in `UPDATE`/`DELETE`/`HAVING` are rejected.

### Unsupported syntax and alternatives

| Unsupported syntax | Alternative |
| --- | --- |
| Window functions (`OVER`, `PARTITION BY`, `ROW_NUMBER`, ...) | `GROUP BY` + aggregates for summary rows, or compute rankings in JS / `db.coll.aggregate([...])` |
| `RIGHT JOIN`, `FULL OUTER JOIN` | Swap left/right tables and use `LEFT JOIN`, or use JS/two queries |
| `UNION`, `INTERSECT`, `EXCEPT` | Run separate `SELECT`s and combine in JS, or use aggregation `$unionWith` |
| Non-equality/complex `JOIN ON`, cross-database JOIN | Equality `ON left = right` plus `WHERE`; switch database with `use`/`\connect` and use unqualified names, or join in JS |
| Stored procedures (`CALL`, `EXEC`, `CREATE PROCEDURE`) | `db.runCommand(...)` or shell JS APIs |
| DDL/admin/transaction statements (`CREATE`, `ALTER`, `DROP`, `TRUNCATE`, `GRANT`, `REVOKE`, `MERGE`, `BEGIN`, `COMMIT`, `ROLLBACK`) | collection/index methods (`createIndex`, `drop`, ...), `db.runCommand(...)` |
| `WITH RECURSIVE` | Non-recursive CTE or iterative JS queries |
| Correlated subqueries | Precompute the inner query, or use `IN (SELECT ...)` without outer references / `JOIN` |
| `SELECT` without `FROM` | Query a collection, or run a JS expression/constant in the shell |
| `RETURNING`, `MERGE`, table-valued functions, `CROSS JOIN` of two tables | DML result objects, `ON CONFLICT`/`EXISTS`, `LEFT JOIN`, or JS aggregation |

### Schema & index inspection (`DESCRIBE` / `SHOW INDEXES`)

- **`DESCRIBE` / `DESC` / `\d <coll> [LIMIT n | SAMPLE [n]]`**: default sample limit is `20` (allowed range `1-10000`, capped at a `5s` server-side timeout). The document total comes from MongoDB `EstimatedDocumentCount`: by default, when estimated `M <= N`, up to `N+1` docs are read to verify exhaustion (exhausted scans are labeled `(full scan)` with an exact total; otherwise only the first `N` are analyzed and labeled `(partial scan)` with `~M >= N`); when `M > N`, fast `_id`-descending sampling (`find().sort({_id: -1}).limit(N)`) is used and labeled `(latest sample)` to avoid expensive `$sample` scans on large collections (automatically falling back to `find().limit(N)` when `_id` sorting is unavailable). Pass `SAMPLE [n]` explicitly to run MongoDB `$sample(size=N)` random sampling, labeled `(random sample)`. Estimated totals are shown as `~M`. Expands up to 2 nested levels (`a -> a.b -> a.b.c`), truncates examples to 80 chars, and caps display at 200 fields. Sampling metadata goes to stderr for `json`/`csv`/`tsv` and any `\out` export.
- **Standalone `desc` identifier**: a bare `desc` statement (trailing `;`/whitespace/comment only) is parsed as `DESC` and reports a missing-collection syntax error; JS expressions such as `desc = 1`, `desc()`, `desc.x`, `var desc = 1`, `print(desc)`, and `db.desc.find()` keep executing as JS.
- **`SHOW INDEXES [FROM|ON] <coll>`**: nonexistent collections return `Collection "<db>.<coll>" not found.` (exit `1`), matching `DESCRIBE`; an existing collection with no indexes returns a friendly empty result (exit `0`). JSON output uses consistent column types (`unique`/`sparse`/`hidden` booleans, `v`/`expireAfterSeconds` numbers or `null`, `partialFilterExpression` JSON object or `null`).

Write safety note: `UPDATE`/`DELETE` without `WHERE` or with a tautological `WHERE` (`TRUE`, `1`, `1=1`, and AND combinations) are classified as destructive; in non-REPL runs pass `--yes` or use `--dry-run` to preview (`matched: N` estimate), and in the REPL confirm unless `--yes` is set. `--readonly` blocks all writes.

## Common Errors & Troubleshooting

- **`set operations (UNION/INTERSECT/EXCEPT) are not supported`**: run separate queries and combine in JS, or use `db.coll.aggregate([{ $unionWith: ... }])`.
- **`window functions ... are not supported`**: use `GROUP BY`/aggregates or compute in JS/aggregation.
- **`RIGHT OUTER JOIN is not supported` / `cross-database or database-qualified JOIN is not supported` / `non-equi JOIN is not supported`**: rewrite with same-database equality `LEFT JOIN` after swapping tables, or join in JS.
- **`NOT LIKE`/`NOT IN` returns fewer rows than expected**: `NULL`/missing values are excluded under three-valued logic; use `IS NULL`/`IS NOT NULL` explicitly and check whether a `NULL` in the list or subquery makes `NOT IN` return zero rows.
- **Bare 24-hex `_id` warning**: expected; use `ObjectId('...')` to be explicit and silence it.
- **`write blocked by --readonly` / destructive SQL refused**: use `--dry-run` to preview or `--yes` where appropriate in non-REPL runs; `--readonly` cannot be overridden.
- **`\watch 只重放只读查询`**: `\watch` only replays read-only `SELECT`/`EXPLAIN`; run a new read-only query before watching.
- **`SELECT` without `FROM` fails**: query a collection or use a JS expression such as `print(1+1)` in the shell.

## Related Commands & Help

- In the shell: `help("sql")`, `help("describe")`, `help("format")`, `\?`, `\? sql`.
- Complete matrix and semantics: [SQL Support Matrix](../../sql-support.md).
- Task guides: [Slow Query Troubleshooting](slow-query.md), [Continuous Observation](watch.md), [REPL Efficiency](repl-efficiency.md).
- Compatibility differences: [mongosh compatibility](../../mongosh-compat.md).
- Other languages: [SQL 模式上手与迁移](../zh/sql-migration.md).
