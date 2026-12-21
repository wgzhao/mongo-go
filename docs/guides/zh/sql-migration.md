# SQL 模式上手与迁移

[English](../en/sql-migration.md) | 简体中文

## 适用场景

- 习惯 mysql/psql 写法，希望直接对 MongoDB 集合使用熟悉的 SQL。
- 需要理解 mongo-go 的 SQL 三值 `NULL` 语义、BSON `null`/缺失字段映射、同库等值 `JOIN` 限制，以及支持的 `INSERT`/`UPDATE`/`DELETE`。
- 遇到不支持语法报错，需要可操作的替代写法。

## 前置条件

- `mongo-go` 在 `PATH` 中，可连接 MongoDB 4.0+（SQL 会编译为 Find/聚合；`EXPLAIN` 在 `--nodb` 下也可离线预览）。
- 示例使用集合 `users` 与 `orders`（**示例集合名，请替换为你的集合**）。示例 `users` 含 `age`、`dept`、`role`、`active`，部分行的 `role` 为 `null` 或缺失。
- 写保护：`--readonly`、`--dry-run`、`--yes` 及 REPL 破坏性确认与 JS 写入规则一致。

## 可复制命令

常用查询（mysql/psql 风格 SQL）：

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

NULL / 缺失字段行为：

```sql
SELECT name, role FROM users WHERE role IS NULL ORDER BY _id;
SELECT name FROM users WHERE role != 'admin' ORDER BY _id;
SELECT name FROM users WHERE role NOT IN ('admin', NULL);
SELECT name FROM users WHERE role = NULL;
SELECT name FROM users WHERE name LIKE 'A!%' ESCAPE '!';
```

同库等值 JOIN、CTE、子查询与 UNNEST：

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

DML 与 UPSERT：

```sql
INSERT INTO users (name, age) VALUES ('Zoe', 22);
INSERT INTO users (_id, name, visits) VALUES (10, 'Zoe', 1)
ON CONFLICT (_id) DO UPDATE SET visits = visits + 1;
UPDATE users SET age = age + 1 WHERE _id = 10;
DELETE FROM users WHERE _id = 10;
```

`_id` 24 位十六进制字符串自动转换（显式 `ObjectId(...)` 可免警告）：

```sql
SELECT name FROM oids WHERE _id = '656565656565656565656565';
SELECT name FROM oids WHERE _id = ObjectId('656565656565656565656565');
```

查看字段画像/索引并切换输出格式：

```sql
DESCRIBE users LIMIT 5;
SHOW INDEXES FROM users;
\format vertical
SELECT name, age FROM users ORDER BY _id LIMIT 1;
\format table
```

## 预期效果（脱敏示例）

```text
+-------+------+------+
| name  | dept | role |
+-------+------+------+
| Diana | ops  | null |
| Eve   | ops  |      |
+-------+------+------+
(2 rows)
```

`role != 'admin'` 不匹配 `role` 为 `null` 或缺失的行（区别于原生 MongoDB `$ne`）：

```text
+---------+
| name    |
+---------+
| Bob     |
| Charlie |
+---------+
(2 rows)
```

`NOT IN ('admin', NULL)` 永不为 TRUE，`role = NULL` 也不返回行：

```text
(0 rows)
```

裸 24 位十六进制字符串用于 `_id` 可命中，但会打印警告（结构化输出/导出时警告走 stderr）：

```text
Warning: auto-converted 24-char hex string "656565656565656565656565" in WHERE _id to ObjectId('656565656565656565656565'); use ObjectId('656565656565656565656565') explicitly to silence this warning.
```

不支持语法会返回带行列位置的错误并指向 `docs/sql-support.md`，脚本/`--eval` 非零退出：

```text
Error: SQL syntax error at line 1, column 24: set operations (UNION/INTERSECT/EXCEPT) are not supported
near: SELECT name FROM users UNION SELECT name FROM users;
hint: see the SQL support matrix (docs/sql-support.md / help("sql")) (暂不支持，查看 SQL 支持矩阵)
```

## 参数/默认值要点

### mysql/psql 习惯对照

| mysql / psql 习惯 | mongo-go 对应写法 |
| --- | --- |
| `SHOW TABLES` / `\dt` | `show collections` 或 `show tables` |
| `USE db` / `\c db` | Shell 命令 `use db` 或 `\connect mongodb://host/db` |
| `DESCRIBE t` / `\d t` | `DESCRIBE <coll> [LIMIT n \| SAMPLE [n]]` / `DESC` / `\d <coll> [n]` |
| mysql `\G` | `\format vertical`（别名 `\format v`） |
| `LIMIT offset, count` / `LIMIT count OFFSET offset` | 两种写法都支持 |
| `LIKE` / `ILIKE` / `ESCAPE 'c'` | 支持；模式锚定 `^...$`，`%` 任意长度、`_` 单字符，正则元字符会转义 |
| `GROUP BY` / `HAVING` / `CASE WHEN` / `COALESCE` / `IFNULL` / `NULLIF` | 支持；完整函数清单见 [SQL 支持矩阵](../../sql-support.md) |
| `INSERT ... ON CONFLICT` | 支持（冲突目标应建唯一索引；多行 UPSERT 通过顺序 bulkWrite 执行，非单事务原子操作） |
| `SELECT` 结果输出 | `\format table`（默认）、`json`、`csv`、`tsv`、`markdown`/`md`、`vertical`/`v`；`\out <file>` 导出纯数据 |
| 对 SQL 结果 `\watch` | `\watch` 只重放只读 `SELECT`/`EXPLAIN`；写入与 `$out`/`$merge` 被拒绝 |

### SQL 三值 NULL 与 BSON 映射

- **BSON `null` 与缺失字段都表示 SQL `NULL`**：`IS NULL` 同时匹配两者；`IS NOT NULL` 只匹配存在且非 `null` 的字段。
- **三值逻辑**：涉及 `NULL` 的比较（`=`、`!=`、`<`、`<=`、`>`、`>=`、`BETWEEN`、`LIKE`、`IN`）为 `UNKNOWN`；`WHERE`/`HAVING` 只保留 `TRUE`；`NOT UNKNOWN` 仍为 `UNKNOWN`。
- **`= NULL` / `<> NULL` 不匹配任何行**：请用 `IS NULL` / `IS NOT NULL`。
- **`a != 1`** 要求 `a` 存在且非空；原生 MongoDB `$ne` 会匹配缺失字段，SQL 语义更严格。
- **`NOT (a = 1)`** 不匹配 `a` 为 `NULL`/缺失的行。
- **含 `NULL` 的 `IN` / `NOT IN`**：`x IN ('a', NULL)` 只匹配 `a`；`x IN (NULL)` 不返回行；`x NOT IN ('a', NULL)` 恒不返回行；`NOT IN (SELECT ...)` 只要子查询返回 `NULL`/缺失值就返回零行。
- **`NOT BETWEEN` 与 `NULL` 边界** 严格按 `NOT (x >= low AND x <= high)` 三值逻辑求值。
- **`NOT LIKE`** 不匹配 `NULL`/缺失字段或非字符串值。
- **类型**：MongoDB 模式灵活，跨类型比较通常不匹配或遵循 MongoDB 比较规则，不会抛出严格 SQL 类型错误；`SUM`/`AVG` 忽略非数值/null。
- **`_id` 24 位十六进制字符串** 在 `WHERE`/赋值中（含 `alias._id`）自动转 `ObjectId`，每个不同转换给出一次警告；显式 `ObjectId('...')` 可消除警告。

### JOIN、CTE 与子查询限制

- 仅支持同库 `INNER JOIN` 与 `LEFT [OUTER] JOIN`，且 `ON` 只能是单等值条件 `ON left = right`，表名不能带库限定。
- 跨库/带库限定的 JOIN、非等值比较、多条件/复杂 `ON` 都会返回带行列位置并指向支持矩阵的错误。
- 支持非递归 `WITH` CTE、派生表（`FROM (SELECT ...) AS alias`、`JOIN (SELECT ...) AS alias`）以及单列 `WHERE [NOT] IN (SELECT one_col FROM ...)`。
- 不支持关联子查询（引用外层别名）、`WITH RECURSIVE`、返回多列的 `IN (SELECT ...)`，以及在 `UPDATE`/`DELETE`/`HAVING` 中使用 `IN (SELECT ...)`。

### 不支持语法与替代写法

| 不支持语法 | 替代写法 |
| --- | --- |
| 窗口函数（`OVER`、`PARTITION BY`、`ROW_NUMBER` 等） | 用 `GROUP BY` + 聚合生成汇总，或在 JS / `db.coll.aggregate([...])` 中计算排名 |
| `RIGHT JOIN`、`FULL OUTER JOIN` | 交换左右表改写为 `LEFT JOIN`，或用 JS/两次查询 |
| `UNION`、`INTERSECT`、`EXCEPT` | 分开执行 `SELECT` 在 JS 中合并，或使用聚合 `$unionWith` |
| 非等值/复杂 `JOIN ON`、跨库 JOIN | 等值 `ON left = right` + `WHERE`；用 `use`/`\connect` 切库并使用不带库名的集合，或在 JS 中关联 |
| 存储过程（`CALL`、`EXEC`、`CREATE PROCEDURE`） | `db.runCommand(...)` 或 Shell JS API |
| DDL/管理/事务语句（`CREATE`、`ALTER`、`DROP`、`TRUNCATE`、`GRANT`、`REVOKE`、`MERGE`、`BEGIN`、`COMMIT`、`ROLLBACK`） | 集合/索引方法（`createIndex`、`drop` 等）、`db.runCommand(...)` |
| `WITH RECURSIVE` | 非递归 CTE 或迭代 JS 查询 |
| 关联子查询 | 预计算内层查询，或改用不引用外层字段的 `IN (SELECT ...)` / `JOIN` |
| 无 `FROM` 的 `SELECT` | 查询集合，或在 Shell 执行 JS 表达式/常量 |
| `RETURNING`、`MERGE`、表值函数、两表 `CROSS JOIN` | DML 返回对象、`ON CONFLICT`/`EXISTS`、`LEFT JOIN` 或 JS 聚合 |

### 字段画像与索引查看（`DESCRIBE` / `SHOW INDEXES`）

- **`DESCRIBE` / `DESC` / `\d <coll> [LIMIT n | SAMPLE [n]]`**：默认采样 `20` 条（合法范围 `1-10000`，服务端超时上限 `5s`）。集合总数来自 MongoDB `EstimatedDocumentCount`（估算值）：默认模式下，当估算 `M <= N` 时最多读取 `N+1` 条以确认是否耗尽（仅确认耗尽时标注 `(full scan)` 与精确总数；若实际存在 `N+1` 条，则只分析前 `N` 条并标注 `(partial scan)`，且 `~M` 不低于 `N`）；当 `M > N` 时默认走 `_id` 倒序快速采样（`find().sort({_id: -1}).limit(N)`）并标注 `(latest sample)`，避免大表 `$sample` 扫描带来的高负载（不支持 `_id` 排序时自动回退为 `find().limit(N)`）。需要随机抽样时可显式指定 `SAMPLE [n]`（触发 `$sample(size=N)` 并标注 `(random sample)`）。估算总数统一显示为 `~M`；最多展开两层嵌套（`a -> a.b -> a.b.c`），示例值截断至 80 字符，最多展示 200 个字段；`json`/`csv`/`tsv` 或任意 `\out` 导出时采样元信息统一输出到 stderr。
- **独立 `desc` 标识符**：裸 `desc`/`DESCRIBE` 语句（仅含尾随分号/空白/注释）会识别为缺少集合名的语法错误并给出行列号与修复提示；`desc = 1`、`desc()`、`desc.x`、`var desc = 1`、`print(desc)`、`db.desc.find()` 等表达式仍按 JS 执行。
- **`SHOW INDEXES [FROM|ON] <coll>`**：不存在的集合报错 `Collection "<db>.<coll>" not found.`（退出码 `1`，与 `DESCRIBE` 一致），存在但无索引时输出友好空结果（退出码 `0`）。JSON 输出保持列类型一致（`unique`/`sparse`/`hidden` 为布尔值，`v`/`expireAfterSeconds` 为数字或 `null`，`partialFilterExpression` 为 JSON 对象或 `null`）。

写保护提示：无 `WHERE` 或 `WHERE` 为恒真（`TRUE`、`1`、`1=1` 及其 AND 组合）的 `UPDATE`/`DELETE` 会被判为破坏性操作；非 REPL 运行请加 `--yes` 或用 `--dry-run` 预览（输出 `matched: N` 估算），REPL 中默认弹出确认（`--yes` 可跳过）。`--readonly` 拦截全部写入。

## 常见错误与排查

- **`set operations (UNION/INTERSECT/EXCEPT) are not supported`**：分开查询在 JS 中合并，或使用 `db.coll.aggregate([{ $unionWith: ... }])`。
- **`window functions ... are not supported`**：用 `GROUP BY`/聚合，或在 JS/聚合管道中计算。
- **`RIGHT OUTER JOIN is not supported` / `cross-database or database-qualified JOIN is not supported` / `non-equi JOIN is not supported`**：交换左右表改写为同库等值 `LEFT JOIN`，或在 JS 中关联。
- **`NOT LIKE`/`NOT IN` 返回行数比预期少**：三值逻辑会排除 `NULL`/缺失值；显式使用 `IS NULL`/`IS NOT NULL`，并检查列表或子查询中的 `NULL` 是否让 `NOT IN` 返回零行。
- **裸 24 位十六进制 `_id` 出现警告**：预期行为，显式写 `ObjectId('...')` 可消除。
- **`write blocked by --readonly` / 破坏性 SQL 被拒绝**：非 REPL 下可 `--dry-run` 预览或在合适场景加 `--yes`；`--readonly` 不可覆盖。
- **`\watch 只重放只读查询`**：`\watch` 只重放只读 `SELECT`/`EXPLAIN`，请先执行新的只读查询。
- **无 `FROM` 的 `SELECT` 报错**：先指定集合，或在 Shell 使用 `print(1+1)` 等 JS 表达式。

## 相关命令与帮助入口

- Shell 内：`help("sql")`、`help("describe")`、`help("format")`、`\?`、`\? sql`。
- 完整语法矩阵与语义：[SQL 支持矩阵](../../sql-support.md)。
- 任务指南：[慢查询排查](slow-query.md)、[持续观察](watch.md)、[REPL 效率](repl-efficiency.md)。
- 兼容性差异：[mongosh 兼容性差异说明](../../mongosh-compat.md)。
- 其他语言：[SQL Mode: Getting Started & Migration](../en/sql-migration.md)。
