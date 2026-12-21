# 持续观察（`\watch`）

[English](../en/watch.md) | 简体中文

## 适用场景

- 定时重放上一条只读查询，持续观察计数、队列状态或生产数据行变化。
- 需要交互终端中的变化高亮（`Added`/`Changed`/`Removed`），或在 CI/脚本里进行有界次数的轮询。
- 需要配合 `\out` 导出查询数据，或在监控时保持机读输出干净。

## 前置条件

- `mongo-go` 在 `PATH` 中，可连接 MongoDB 4.0+。
- `\watch` 前必须有一条**成功执行的只读查询**：SQL `SELECT`，JS `find`/`findOne`/`aggregate`/`count`（`countDocuments`、`count`、`estimatedDocumentCount`）或 `EXPLAIN`。
- 脚本、管道、重定向、`--eval`、`--shell` 初始化阶段必须显式给出 `count`；只有交互式 TTY（stdin 与 stdout 均为终端）才能省略 `count` 并循环到 Ctrl-C。
- 示例使用集合 `users`（**示例集合名，请替换为你的集合**）。若希望变化行被识别为 `Changed` 而不是“删除 + 新增”，投影中请包含 `_id`。

## 可复制命令

交互式 TTY 会话：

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

有界非 TTY/CI 运行（不清屏、必须给 `count`）：

```bash
mongo-go --quiet --port 27017 demo --eval 'SELECT _id, name, active FROM users WHERE active = true ORDER BY _id; \watch 0.1 2'
```

机读格式自动关闭差异；每轮由独立 `[watch]` 头部行分隔：

```bash
mongo-go --quiet --port 27017 demo --eval '\format json; SELECT name FROM users ORDER BY _id LIMIT 2; \watch 0.1 2'
```

用 `\out` 与 `\format csv` 导出纯数据（运行 `\watch` 前先关闭 `\out`）：

```bash
rm -f /tmp/users.csv
mongo-go --quiet --port 27017 demo --eval '\format csv; \out /tmp/users.csv; SELECT name, age FROM users ORDER BY _id LIMIT 2; \out'
cat /tmp/users.csv
```

## 预期效果（脱敏示例）

TTY 差异模式显示本轮完整结果，新增行绿色、变更行黄色，每轮末尾输出摘要：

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

`--diff-only` 隐藏未变化行，无变化时仍打印头部与 `No changes.`：

```text
[watch] interval=0.5s | 2026-01-01T00:00:04Z | SELECT _id, name, age FROM users ORDER BY _id
No changes.
```

非 TTY 每轮输出一行头部加结果，不清屏：

```text
[watch] interval=0.1s | 2026-01-01T00:00:00Z | SELECT name FROM users ORDER BY _id LIMIT 2
[
  {"name": "Alice"},
  {"name": "Bob"}
]
```

通过 `\out` 导出的 CSV 为纯数据（不含分页控制字符或状态文本）：

```text
name,age
Alice,30
Bob,25
```

## 参数/默认值要点

完整语法：`\watch [--diff|--no-diff|--diff-only] [interval] [count]`。

- **选项**：`--diff`、`--no-diff`、`--diff-only` 互斥，位置不限；重复或未知选项报用法错误。
- **`interval`**：秒，默认 `2`，支持 `0.5` 等小数，必须大于 `0` 且实际间隔至少 `1ns`。
- **`count`**：正整数。管道、重定向、脚本、`--eval`、`--shell` 初始化阶段必须显式给出；TTY 下省略会持续循环直到 Ctrl-C。
- **差异 auto 规则**：默认 `auto`，仅在交互式 TTY（stdin 与 stdout 均为终端）、启用颜色（`--no-color`/`NO_COLOR` 会关闭）且 `\format` 为 `table` 或 `vertical` 时开启。非 TTY、`json`/`csv`/`tsv`/`markdown` 自动保持纯输出，不混入 ANSI 或额外文本。非 TTY 或机读格式下显式传 `--diff`/`--diff-only` 会在循环开始前报错。
- **差异语义**：首轮只建立基线并完整展示、不高亮；之后与上一轮比较，结果含 `_id` 时按 `_id` 匹配，否则按整行内容哈希匹配。同 `_id` 字段变化为 `Changed`，新行为 `Added`，上一轮有而本轮没有为 `Removed`。`--diff`/auto 输出 `Added X, Changed Y, Removed Z` 并最多列出 10 条删除标识（超出 `... and N more`）；`--diff-only` 只显示新增/变更行和摘要，无变化输出 `No changes.`；`vertical` 按字段高亮变化。
- **上限**：只保留一份基线，最多 10,000 行或 8 MiB；超限本轮回退完整纯输出并只提示一次 `diff disabled: result too large`，随后本次循环持续禁用差异。
- **生命周期**：首轮立即执行，之后每轮等待上轮完成后间隔 `interval`。Ctrl-C 中断循环回到提示符不退出 shell；任意一轮查询失败输出 stderr 并结束循环（非 TTY 非零退出）。新监控、`\connect` 成功、查询失败、Ctrl-C 会清空基线；分页器按 `q` 只跳过本轮显示，基线仍更新。
- **交互规则**：`\format`、`\limit`、`\timing` 每轮生效；`\out` 激活期间拒绝 `\watch`；`\watch` 本身不覆盖上一条查询记录，连续 `\watch` 或修改间隔仍监控同一查询。

## 常见错误与排查

- **`Error: \watch requires an explicit count in non-interactive mode`**：加上次数，例如 `\watch 1 3`；非 TTY 不能无限循环。
- **`Error: \watch --diff requires an interactive TTY`**：管道/CI 请改用普通 `\watch [interval] <count>` 或 `--no-diff`；`--diff-only` 同样只支持 TTY。
- **`Error: \watch --diff-only is not supported with machine-readable output format "json"`**：切回 `\format table` 或 `\format vertical`，或去掉差异选项（auto 已自动保持 JSON 干净）。
- **`Error: \watch: no previous executable read-only query`**：紧挨着 `\watch` 前执行只读 `SELECT`/`find`/`aggregate`/`count`/`EXPLAIN`；新会话、元命令、写操作/DDL 或 `\connect` 都会清空上一条查询记录。
- **`\watch 只重放只读查询`**：上一条是写操作/DDL，或包含 `$out`/`$merge` 的聚合，均被拒绝。
- **`Error: \watch cannot run while \out is active`**：先用 `\out` 关闭导出。
- **`diff disabled: result too large`**：结果超过 10,000 行或 8 MiB，请缩小投影/过滤条件或对受监控查询使用 `\limit`。
- **变化行显示成删除 + 新增**：结果投影未包含 `_id`，按整行哈希匹配；请在 `SELECT`/投影中包含 `_id`。
- **JSON 多轮输出不是一个 JSON 数组**：每轮前都有 `[watch] ...` 头部行，这是设计行为；请按头部行解析，或改用普通 `\watch` 配合表格/CSV 导出。

## 相关命令与帮助入口

- Shell 内：`help("watch")`、`help("format")`、`help("shell")`、`\?`、`\? watch`。
- 任务指南：[慢查询排查](slow-query.md)、[多环境切换](connect.md)、[REPL 效率](repl-efficiency.md)。
- 项目文档：[README](../../../README_zh.md)、[SQL 支持矩阵](../../sql-support.md)。
- 其他语言：[Continuous Observation with \watch](../en/watch.md)。
