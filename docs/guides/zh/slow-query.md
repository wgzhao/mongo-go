# 慢查询排查

[English](../en/slow-query.md) | 简体中文

## 适用场景

- 某条 SQL 查询很慢，需要确认它是否走索引、是否全表扫描。
- 需要向同事或 CI 日志解释 `EXPLAIN ANALYZE SELECT` 表格每一列，以及 `\format json` 的字段含义。
- 验证新增索引后 `indexUsed` 与 `planStages` 是否变化，或持续观察查询结果/计划指标变化。

## 前置条件

- `mongo-go` 在 `PATH` 中（本指南对应当前 `master` 构建，含 #41）。
- 可访问的 MongoDB 7 或 8，以及待分析的数据库与集合。
- 示例使用集合 `users`（**示例集合名，请替换为你的集合**），文档形如 `{ _id: 1, name: "Alice", age: 30 }`。
- `EXPLAIN` 可在 `--nodb` 离线预览，但 `EXPLAIN ANALYZE` 需要真实连接，且只支持只读查询。

## 可复制命令

进入交互式会话：

```bash
mongo-go --quiet mongodb://127.0.0.1:27017/demo
```

先预览计划，再执行只读查询获取真实统计：

```sql
EXPLAIN SELECT name, age FROM users WHERE age >= 25;
EXPLAIN ANALYZE SELECT name, age FROM users WHERE age >= 25;
```

查看稳定的机读 JSON 对象（单个对象，包含 `advice` 字段）：

```sql
\format json
EXPLAIN ANALYZE SELECT name, age FROM users WHERE age >= 25;
\format table
```

查看现有索引、建索引后再次分析：

```sql
SHOW INDEXES FROM users;
db.users.createIndex({ age: 1 }, { name: "age_1" });
EXPLAIN ANALYZE SELECT name, age FROM users WHERE age >= 25;
```

命令行一次性执行（告警与索引提示输出到 stderr）：

```bash
mongo-go --quiet --port 27017 demo --eval '\format json; EXPLAIN ANALYZE SELECT name, age FROM users WHERE age >= 25;'
```

持续观察结果或计划指标。`--diff` 需要交互式 TTY，非 TTY/CI 必须显式给出次数：

```sql
SELECT _id, name, age FROM users WHERE age >= 25 ORDER BY _id;
\watch --diff 2 3
\watch 2 3
```

## 预期效果（脱敏示例）

未建索引时报告集合扫描：

```text
+---------------------+-----------+-------------------+-------------------+-----------+------------------------------+
| executionTimeMillis | nReturned | totalDocsExamined | totalKeysExamined | indexUsed | planStages                   |
+---------------------+-----------+-------------------+-------------------+-----------+------------------------------+
| 0                   | 3         | 5                 | 0                 | COLLSCAN  | PROJECTION_SIMPLE > COLLSCAN |
+---------------------+-----------+-------------------+-------------------+-----------+------------------------------+
```

检测到 `COLLSCAN` 且存在简单 AND 等值/范围过滤条件时，stderr 输出一行可操作提示：

```text
hint: no index used; consider creating an index on: age
```

使用 `\format json` 时 stdout 为单个 JSON 对象，同样提示仍输出到 stderr：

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

创建 `age_1` 后走索引，提示消失：

```text
+---------------------+-----------+-------------------+-------------------+-----------+------------------------------------+
| executionTimeMillis | nReturned | totalDocsExamined | totalKeysExamined | indexUsed | planStages                         |
+---------------------+-----------+-------------------+-------------------+-----------+------------------------------------+
| 0                   | 3         | 3                 | 3                 | age_1     | PROJECTION_SIMPLE > FETCH > IXSCAN |
+---------------------+-----------+-------------------+-------------------+-----------+------------------------------------+
```

`EXPLAIN` 只编译并预览命令（例如 `db.users.find(...)`）；`EXPLAIN ANALYZE` 真正执行只读查询并返回执行统计。`LIMIT 0` 会短路为 `queryPlanner`，执行统计全为 0，但仍返回真实计划与索引信息。

## 参数/默认值要点

| 字段 / 参数 | 含义 | 默认值 / 说明 |
| --- | --- | --- |
| `executionTimeMillis` | MongoDB 报告的执行耗时（毫秒） | 整数；极快查询或 `LIMIT 0` 计划预览时为 `0` |
| `nReturned` | 返回结果行数 | `LIMIT 0` 时为 `0` |
| `totalDocsExamined` | 计划扫描的文档数 | `LIMIT 0` 时为 `0`；返回行数固定时越低越好 |
| `totalKeysExamined` | 扫描的索引键数 | `COLLSCAN` 时为 `0` |
| `indexUsed` | 使用的索引名，或 `COLLSCAN`、`IDHACK` | `COLLSCAN` 表示未使用索引 |
| `planStages` | 计划阶段名；表格用 ` > ` 连接，JSON 为数组 | 如 `IXSCAN`、`FETCH`、`COLLSCAN`、`$lookup`、`$group` |
| `advice` | 索引建议（JSON 字段，同时以 hint 形式输出到 stderr） | 仅针对 AND 合取等值/范围条件；`$or` 不会生成联合索引建议 |
| `\format` | 输出格式：`table`、`json`、`csv`、`tsv`、`markdown`/`md`、`vertical`/`v` | `table` |
| `\watch` interval / count | 每隔数秒重放上一条只读查询，可选正整数次数 | interval 默认 `2`；非 TTY 必须给 count；diff 默认 `auto`（TTY + 颜色 + `table`/`vertical`） |
| `--readonly` | 允许 `EXPLAIN ANALYZE`（只读） | 写入仍被拦截 |
| `--dry-run` | 正常执行 `EXPLAIN ANALYZE`，退出码 `0` | 不会产生写入预览 |

`EXPLAIN ANALYZE` 拒绝 `UPDATE`/`DELETE`/`INSERT` 以及包含 `$out`/`$merge` 的聚合管道。错误、警告和索引提示输出到 stderr；`\out` 导出纯数据，提示仍留在 stderr。`PAGER` 未设置时默认 `less -SR`，仅交互式 TTY 生效，绝不影响 `\out` 导出。

## 常见错误与排查

- **出现 `COLLSCAN` 但没有 hint 行**：建议仅针对 `COLLSCAN` 与简单 AND 等值/范围过滤条件生成；`$or`、正则、取反、投影和表达式过滤不会生成联合索引建议，请按真实过滤条件建索引。
- **`Error: EXPLAIN ANALYZE only supports SELECT queries; UPDATE statements are not supported`**：写入请用 `EXPLAIN` 预览，或按正常 `--readonly`/`--dry-run` 规则执行。
- **`Error: EXPLAIN ANALYZE does not support aggregation stage $out`**：`$out`/`$merge` 属于写入，请移除或改用只读管道。
- **`not connected to a MongoDB server (--nodb mode)`**：先连接再执行或去掉 `--nodb`；只有 `EXPLAIN` 支持离线。
- **`LIMIT 0` 全是 0**：这是预期行为，使用 `queryPlanner` 不扫描文档但保留真实计划与索引选择；`find` 不会发送 MongoDB 会当作不限制的 `limit: 0`。
- **CI/管道中 `\watch --diff` 报错**：`--diff`/`--diff-only` 需要带颜色且格式为 `table`/`vertical` 的交互式 TTY；非 TTY 请用普通 `\watch [interval] <count>` 或 `--no-diff`。
- **`\watch` 拒绝启动**：只重放上一条成功执行的只读查询，请紧挨着 `\watch` 前执行 `SELECT`/`find`/`aggregate`/`count`/`EXPLAIN`；元命令、写操作与 `\connect` 会清空上一条查询记录。
- **`\watch cannot run while \out is active`**：先用 `\out` 关闭导出。

## 相关命令与帮助入口

- Shell 内：`help("sql")`、`help("watch")`、`help("format")`、`\?`、`\? watch`。
- 完整 SQL 语法与替代写法：[SQL 支持矩阵](../../sql-support.md)。
- 任务指南：[持续观察](watch.md)、[SQL 模式上手与迁移](sql-migration.md)、[REPL 效率](repl-efficiency.md)。
- 其他语言：[Slow Query Troubleshooting](../en/slow-query.md)；项目总览：[README](../../../README_zh.md)。
