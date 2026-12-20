# SQL Support Matrix / SQL 支持矩阵

mongo-go translates a focused SQL subset directly into MongoDB Find commands and
Aggregation Pipelines. This document is the source of truth for what is supported,
how SQL semantics map onto BSON/MongoDB, and how to rewrite unsupported syntax.
mongo-go 将一组聚焦的 SQL 子集直接编译为 MongoDB Find 与聚合管道。本文档列出已支持语法、
SQL 语义到 BSON/MongoDB 的映射、明确不支持的语法及可操作的替代写法。

The same information is available from the shell with `help("sql")`, and every
unsupported-syntax error points back to this document.
在 Shell 中可执行 `help("sql")` 查看摘要；遇到不支持的语法时，错误信息会指向本文档。

## Supported Syntax Matrix / 已支持语法矩阵

| Area | Supported syntax | Compiles to / Notes |
| --- | --- | --- |
| Queries | `SELECT`, `EXPLAIN SELECT`, `EXPLAIN ANALYZE SELECT` | Find or aggregation pipeline; `EXPLAIN` works offline in `--nodb`, `EXPLAIN ANALYZE` executes read-only queries with MongoDB `executionStats` |
| Projection | Columns, expressions (`a + b AS total`), `*`, dotted paths (`addr.city`, `u.addr.city`), aliases | Find projection or `$addFields` / `$project` |
| Distinct | `SELECT DISTINCT col, expr AS alias` | `$group` on the selected expressions |
| Filtering | `=`, `!=`, `<>`, `<`, `<=`, `>`, `>=`, `AND`, `OR`, `NOT`, parentheses, `IS NULL`, `IS NOT NULL` | Index-friendly Find filter for simple fields; SQL three-valued `$expr` logic where needed |
| Membership | `IN (...)`, `NOT IN (...)`, `IN (SELECT one_col FROM ...)`, `NOT IN (SELECT ...)` | `$in` / `$nin` or hoisted `$lookup` with null guards |
| Ranges | `BETWEEN a AND b`, `NOT BETWEEN`, including `NULL` bounds | `$gte`/`$lte` or three-valued `$expr` |
| Pattern matching | `LIKE`, `NOT LIKE`, `ILIKE`, `NOT ILIKE`, optional `ESCAPE 'c'` | Anchored MongoDB regex; `%` = any run, `_` = one character, regex metacharacters quoted |
| Null checks | `IS NULL`, `IS NOT NULL` | Both BSON `null` and missing fields are SQL `NULL` |
| Conditional expressions | Searched and simple `CASE WHEN ... THEN ... ELSE ... END` | `$switch` with three-valued branch tests |
| Scalar functions | `LOWER`/`LCASE`, `UPPER`/`UCASE`, `TRIM`/`LTRIM`/`RTRIM`, `LENGTH`/`CHAR_LENGTH`, `CONCAT`, `SUBSTR`/`SUBSTRING`, `LEFT`, `RIGHT`, `REPLACE`, `SPLIT`, `STRPOS`/`INSTR`, `YEAR`, `MONTH`, `DAY`/`DAYOFMONTH`, `DAYOFWEEK`, `DAYOFYEAR`, `WEEK`, `HOUR`, `MINUTE`, `SECOND`, `DATE_FORMAT`, `DATE_TRUNC`, `DATE_ADD`, `DATE_SUB`, `DATE_DIFF`, `NOW`/`CURRENT_TIMESTAMP`, `TO_DATE`, `COALESCE`, `IFNULL`, `NULLIF`, `ABS`, `CEIL`/`CEILING`, `FLOOR`, `ROUND` | MongoDB aggregation expressions |
| Aggregation | `COUNT(*)`, `COUNT(col)`, `COUNT(DISTINCT col)`, `SUM`, `AVG`, `MIN`, `MAX`, `GROUP BY` multiple columns/expressions/aliases, `HAVING` | `$group`, then `$match` (HAVING), `$sort`, `$project`; `WHERE` runs before `$group`, `HAVING` after |
| Sorting / paging | `ORDER BY col [ASC|DESC], ...`, `LIMIT n`, `OFFSET m`, `LIMIT offset, count` | `$sort`, `$skip`, `$limit`; `LIMIT 0` short-circuits to zero rows |
| Joins | Same-database `INNER JOIN`, `LEFT [OUTER] JOIN`, `JOIN` (inner), `AS` table aliases, single equality `ON left = right` | `$lookup` + `$unwind`; `LEFT JOIN` uses `preserveNullAndEmptyArrays: true` |
| Array unwinding | `UNNEST(array)`, comma/CROSS/INNER/LEFT JOIN `UNNEST`, `WITH ORDINALITY`, `WITH OFFSET`, `AS table(item, pos)` | `$addFields` + `$unwind` (`preserveNullAndEmptyArrays` for LEFT) |
| CTEs | Non-recursive `WITH name AS (SELECT ...)`, chained CTEs, CTEs in `FROM` and `JOIN` | Inlined pipeline / `$lookup` sub-pipeline |
| Subqueries | `FROM (SELECT ...) AS alias`, `JOIN (SELECT ...) AS alias`, `WHERE [NOT] IN (SELECT one_col FROM ...)` | Prepended pipeline, `$lookup` sub-pipeline; correlated references are rejected |
| DML | `INSERT INTO ... VALUES ...`, multi-row insert, nested column paths, `ObjectId()`, `ISODate()`, `ON CONFLICT ... DO NOTHING / DO UPDATE`, `UPDATE ... SET ... [WHERE]`, `DELETE FROM ... [WHERE]` | Insert, two-phase upsert/bulk upsert, `updateMany`, `deleteMany`; writes obey `--readonly`, `--dry-run`, `--yes` and REPL confirmation |
| Helpers | `ObjectId('...')`, `ObjectId()`, `ISODate('...')`, `ISODate()`, `TRUE`, `FALSE`, `NULL` | Parsed as BSON literals |

## Expression and Clause Rules / 表达式与子句规则

- Precedence follows SQL: parentheses, `NOT`, comparisons/`IN`/`BETWEEN`/`LIKE`, `AND`, then `OR`.
  `OR` has lower precedence than `AND`, and `NOT (a AND b)` uses three-valued logic.
  优先级遵循 SQL：括号、`NOT`、比较/`IN`/`BETWEEN`/`LIKE`、`AND`、最后 `OR`；`OR` 优先级低于 `AND`，
  `NOT (a AND b)` 按三值逻辑求值。
- `LIKE` patterns are anchored (`^...$`). `%` becomes `.*`, `_` becomes `.`, and all other
  characters (including `.`, `[`, `]`, `(`, `)`, `*`, `+`, `?`, `^`, `$`, `\`, and Unicode)
  are regex-quoted. Use `LIKE '100!%' ESCAPE '!'` (or another single character) to match a
  literal wildcard. `ESCAPE '!'` means the next pattern character is literal; a trailing escape
  character is a compile error. `NOT LIKE` matches only non-NULL string values that do not match.
  `LIKE` 模式会锚定为 `^...$`，`%` 转义为 `.*`、`_` 转义为 `.`，其余字符（含正则元字符与 Unicode）
  全部转义；可用 `ESCAPE '!'` 匹配字面量 `%`/`_`，末尾悬空转义符会报编译错误。`NOT LIKE`
  仅匹配“非 NULL 且不匹配模式”的字符串。
- Stage order for aggregates is always: source/CTE/derived table -> pushed base `WHERE` ->
  joins/UNNEST -> remaining `WHERE` -> `GROUP BY` -> `HAVING` -> `ORDER BY` -> `PROJECT` ->
  `OFFSET` -> `LIMIT`. `WHERE` cannot reference aggregate functions; `HAVING` can reference
  grouped keys, aggregates, and SELECT aliases.
  聚合阶段顺序固定为：数据源/CTE/派生表 -> 可下推的基础 `WHERE` -> JOIN/UNNEST -> 剩余 `WHERE`
  -> `GROUP BY` -> `HAVING` -> `ORDER BY` -> `PROJECT` -> `OFFSET` -> `LIMIT`。
- `DISTINCT` requires explicit projected columns/expressions (not `SELECT DISTINCT *`).
  `SELECT *` cannot be combined with `GROUP BY` or aggregate functions.
  `DISTINCT` 需要显式投影列/表达式；`SELECT *` 不能与 `GROUP BY` 或聚合函数混用。

## SQL NULL, Missing Fields, and `_id` Semantics / NULL、缺失字段与 `_id` 语义

- **BSON `null` and missing fields both represent SQL `NULL`.** `IS NULL` matches documents
  where the field is BSON `null` or absent; `IS NOT NULL` matches documents where the field
  exists and is not `null`. In projection/expressions, a missing field is normalized with
  `$ifNull` to `null` before comparisons. BSON `null` 与缺失字段都视为 SQL `NULL`：`IS NULL`
  同时匹配 `null` 与缺失字段，`IS NOT NULL` 只匹存在且非 `null` 的字段；表达式比较前会先将缺失字段
  规范化为 `null`。
- **Three-valued logic / 三值逻辑:** comparisons (`=`, `!=`, `<`, `<=`, `>`, `>=`,
  `BETWEEN`, `LIKE`, `IN`) involving `NULL` evaluate to `UNKNOWN`; `WHERE` and `HAVING`
  only keep rows where the predicate is `TRUE`. `NOT UNKNOWN` stays `UNKNOWN`.
  `a != 1` requires `a` to exist and be non-null (unlike raw MongoDB `$ne`, which also
  matches missing fields). `NOT (a = 1)` does not match rows where `a` is `NULL`.
  涉及 `NULL` 的比较结果为 `UNKNOWN`，`WHERE`/`HAVING` 只保留结果为 `TRUE` 的行；
  `NOT UNKNOWN` 仍为 `UNKNOWN`。`a != 1` 不会匹配 `NULL`/缺失字段（区别于原生 MongoDB `$ne`）。
- **NULL comparisons / NULL 比较:** `col = NULL`, `col != NULL`, `col < NULL` are always
  `UNKNOWN` in `WHERE`/`HAVING` and return no rows; use `IS NULL` / `IS NOT NULL`.
  `col = NULL` 等写法始终为 `UNKNOWN`，不会返回任何行；请使用 `IS NULL` / `IS NOT NULL`。
- **`IN` / `NOT IN` / NULL:**
  - `x IN ('a', NULL)` matches only `x = 'a'` (other non-null values are `UNKNOWN`, which is
    filtered out just like `FALSE`). `x IN (NULL)` returns no rows.
  - `x NOT IN ('a', 'b')` matches only existing non-null values other than `a` and `b`; `NULL`
    never matches.
  - `x NOT IN ('a', NULL)` is never `TRUE` for any row (each row is either `FALSE` or
    `UNKNOWN`), so it returns zero rows.
  - `x NOT IN (SELECT col FROM ...)` returns zero rows if the subquery returns any `NULL`
    (including a missing field). In `x IN (...)` / `x NOT IN (...)`, non-null results keep
    SQL membership semantics; `NULL` in the list/subquery is handled as above.
  - `x IN ('a', NULL)` 只匹配 `x='a'`；`x IN (NULL)` 不返回行；`x NOT IN ('a', NULL)` 恒不返回行；
    子查询 `NOT IN (SELECT ...)` 只要子查询结果含 `NULL`/缺失字段就返回零行。
- **`BETWEEN` / `NOT BETWEEN` and NULL:** `x BETWEEN low AND high` with a `NULL` bound is never
  `TRUE`. `NOT BETWEEN` follows `NOT (x >= low AND x <= high)` with three-valued logic; for
  example `x NOT BETWEEN NULL AND 10` is `TRUE` only when `x > 10`.
  `BETWEEN` 任一界为 `NULL` 时不会为 `TRUE`；`NOT BETWEEN` 严格按 `NOT (x >= low AND x <= high)`
  的三值逻辑求值。
- **LIKE / NOT LIKE and NULL:** a `NULL` (or missing) value is `UNKNOWN`; `NOT LIKE` does not
  match `NULL` or non-string values. Positive `LIKE` matches string values (and MongoDB array
  elements); `NOT LIKE` requires a string field.
  `LIKE`/`NOT LIKE` 对 `NULL` 结果为 `UNKNOWN`；`NOT LIKE` 不匹配 `NULL`/缺失字段或非字符串值。
- **Type mismatch behavior / 类型不匹配:** MongoDB is schema-flexible, so comparisons between
  different BSON types simply do not match (or follow MongoDB's cross-type comparison rules for
  range operators); they are not SQL type errors. `LIKE` requires a string literal pattern and
  only matches strings; `SUM`/`AVG` ignore non-numeric/null values per MongoDB aggregation
  semantics. Avoid relying on implicit cross-type ordering; cast/convert values in the document
  model if strict SQL typing is required. 本实现遵循 MongoDB 动态类型语义：跨 BSON 类型比较通常不匹配，
  不会抛出严格 SQL 类型错误；`LIKE` 模式必须为字符串字面量且只匹配字符串。
- **`_id` string and ObjectId / `_id` 字符串与 ObjectId:** a bare 24-character hexadecimal
  string compared or assigned to `_id` (or a join-qualified field ending in `._id`, e.g.
  `u._id = '...'`) is automatically converted to `ObjectId` and emits one warning per distinct
  conversion on stderr (warnings stay on stderr for JSON/CSV/TSV and `\out` exports). Use
  `ObjectId('...')` to suppress the warning explicitly. Other string lengths and non-`_id`
  fields are left as strings. 对 `_id` 或 `alias._id` 使用 24 位十六进制字符串时会自动转换为
  `ObjectId` 并给出一次警告；显式使用 `ObjectId('...')` 可免警告；其他长度或非 `_id` 字段保持字符串。
- **JOIN limitations / JOIN 限制:** only same-database `INNER JOIN` and `LEFT JOIN` with a
  single equality `ON left_field = right_field` are supported. Qualified/cross-database table
  names, non-equality comparisons, and multiple/complex `ON` conditions are rejected with a
  positioned error pointing to this matrix. Use unqualified collection names in the current
  database; switch databases with `use` / `\connect` or join in JS if needed.
  仅支持同库 `INNER JOIN`/`LEFT JOIN` 的单等值条件 `ON left = right`；跨库/带库限定表名、
  非等值或复合 `ON` 条件都会返回带行列位置并指向本矩阵的错误。
- **CTE / subquery limitations / CTE 与子查询限制:** non-recursive CTEs and derived tables
  (`FROM (SELECT ...)`, `JOIN (SELECT ...) AS alias`) are supported. Correlated subqueries
  referencing an outer alias, `WITH RECURSIVE`, and `IN (SELECT ...)` subqueries returning
  more than one column (or used in `UPDATE`/`DELETE`/`HAVING`) are rejected with actionable
  errors. 支持非递归 CTE、`FROM`/`JOIN` 派生表；不支持关联子查询、`WITH RECURSIVE`、返回多列的
  `IN (SELECT ...)`，以及在 `UPDATE`/`DELETE`/`HAVING` 中使用 `IN (SELECT ...)`。

## Unsupported Syntax and Rewrites / 不支持的语法与替代写法

| Unsupported syntax | Error behavior | Alternative / 替代写法 |
| --- | --- | --- |
| Window functions (`OVER`, `PARTITION BY`, `ROW_NUMBER`, ...) | Positioned error at `OVER` / function modifier with matrix hint | Use `GROUP BY` + aggregates for summary rows, or compute rankings/window values in JS / an aggregation pipeline via `db.coll.aggregate([...])` |
| `RIGHT JOIN`, `FULL OUTER JOIN` | Positioned error at `RIGHT`/`FULL` with matrix hint | Rewrite by swapping left/right tables with `LEFT JOIN`, or use JS/two queries |
| `UNION`, `INTERSECT`, `EXCEPT` | Positioned error at set operator with matrix hint | Run separate `SELECT` statements and combine in JS, or use `db.coll.aggregate` with `$unionWith` |
| Non-equality or complex `JOIN ON` (`ON a.x > b.x`, `ON a.x = b.x AND ...`) | Positioned error at the operator/extra condition with matrix hint | Use equality `ON left = right` plus `WHERE` filters; for non-equality joins use JS/`db.coll.find`/aggregation |
| Cross-database or database-qualified `JOIN` (`db1.a JOIN db2.b`) | Positioned error at the qualified table with matrix hint | Switch to the current database (`use` / `\connect`) and use unqualified collection names, or perform two queries / join in JS |
| Stored procedures (`CALL`, `EXEC`, `EXECUTE`, `CREATE PROCEDURE`) | Positioned error at the leading keyword with matrix hint | Use `db.runCommand(...)`, server functions via `db.eval`-style JS APIs where available, or the `mongosh` shell |
| DDL / admin / transaction statements (`CREATE`, `ALTER`, `DROP`, `TRUNCATE`, `GRANT`, `REVOKE`, `MERGE`, `BEGIN`, `COMMIT`, `ROLLBACK`) | Positioned error at the leading keyword with matrix hint | Use collection/index methods (`createIndex`, `drop`, ...), `db.runCommand(...)`, or shell commands |
| `WITH RECURSIVE` | Positioned error at `RECURSIVE` with matrix hint | Use a non-recursive CTE or iterative JS queries |
| Correlated subqueries | Compile error naming the outer alias | Precompute the inner query, or use `IN (SELECT ...)` without outer references / `JOIN` |
| `SELECT` without `FROM` | Syntax error with expected-`FROM` hint | Query a collection or run a JS expression/constant in the shell |
| `RETURNING`, `MERGE`, table-valued functions, `CROSS JOIN` of two tables | Positioned/compile error with matrix hint | Use DML result objects, `ON CONFLICT`/`EXISTS`, `LEFT JOIN`, or JS aggregation |

Every unsupported-syntax error includes a 1-based line/column position (or the offending token),
a short reason, a `near:` snippet for lexer/parser errors, and a hint containing
`docs/sql-support.md` plus `查看 SQL 支持矩阵`. Errors are written to stderr; scripts, files and
`--eval` exit non-zero.

## Entry Points / 入口一致性

All supported syntax works the same way in:

- the interactive SQL prompt and `--shell` init scripts;
- `.sql` script files, stdin, and `--eval`;
- `EXPLAIN SELECT` (offline preview) and `EXPLAIN ANALYZE SELECT` (real execution stats and
  plan stages, including new predicates/projections/joins/HAVING/OFFSET);
- `\watch` (read-only `SELECT`/`EXPLAIN` only; writes and `$out`/`$merge` remain rejected);
- `\format table|json|csv|tsv|markdown|vertical` and `\out` (pure data exports);
- write guards: `--readonly`, `--dry-run`, `--yes`, and REPL destructive confirmation for
  `INSERT`/`UPDATE`/`DELETE`.

Errors from parsing or compiling unsupported syntax go to stderr and produce a non-zero exit
for scripts, `--eval`, and one-shot stdin. See `README.md` / `README_zh.md` and `help("sql")`
for examples and CLI usage.
