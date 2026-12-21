# 初始化脚本与自动化

[English](../en/init-automation.md) | 简体中文

## 适用场景

- 一次性加载连接、`use <db>`、JS 变量与会话设置（`\format`、`\limit`、`\timing`、`\pset`），随后在同一连接与上下文中进入交互式 REPL。
- 在 CI/CD 中通过文件或 `--eval` 执行初始化，失败时非零退出且不进入 REPL。
- 进入 REPL 前多次切换连接，或从 `--nodb` 接入真实连接。

## 前置条件

- `mongo-go` 在 `PATH` 中，目标 URI 可达 MongoDB 4.0+。
- 示例使用集合 `users`（**示例集合名，请替换为你的集合**）。
- 当前构建中，`.js` 初始化脚本里的多条 shell 元命令需要用 `;` 分隔；脚本内仅用换行分隔 shell 命令的问题记录在 issue #42，目前会报 `\connect` 用法错误。
- `--readonly`/`--dry-run`/`--yes` 沿用非 REPL 规则与退出码（`0/1/2/3/4`）。

## 可复制命令

创建 `init.js`（注意 shell 命令之间显式分号）：

```javascript
\connect mongodb://127.0.0.1:27017/shop;
\connect mongodb://127.0.0.1:27018/reporting;
use reporting;
\format table;
\limit 50;
var threshold = 10;
```

执行初始化脚本，并在最终连接/库上进入 REPL：

```bash
mongo-go --shell init.js
```

使用 `--eval` 作为初始化输入（可从 `--nodb` 开始）：

```bash
mongo-go --nodb --shell --eval '\connect mongodb://127.0.0.1:27017/shop; use shop'
```

普通非交互执行（不进入 REPL，适合 CI）：

```bash
mongo-go --quiet --port 27017 shop --eval 'db.users.countDocuments({ active: true })'
mongo-go --quiet --port 27017 shop -f seed.js -f verify.js
```

在初始化脚本中留下 `\out`，观察进入 REPL 前的安全关闭提示：

```javascript
\format csv;
\out /tmp/init_leftover.csv;
SELECT name FROM users ORDER BY _id LIMIT 1;
```

安全与历史开关：

```bash
mongo-go --readonly --shell init.js
mongo-go --dry-run --shell init.js
mongo-go --no-history --shell init.js
MONGO_GO_HISTORY=/tmp/mongo-go-history mongo-go --shell init.js
```

## 预期效果（脱敏示例）

初始化输出后进入 REPL，banner 与提示符使用最终连接/库（密码始终脱敏为 `***`）：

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

失败时打印脱敏错误并以非零码退出，不进入 REPL：

```text
Error: \connect failed; existing connection preserved: failed to connect to MongoDB: ... 127.0.0.1:1 ...
```

```text
Error: write blocked by --readonly: db.test.users.insertOne({"a":1})
```

`--dry-run` 下写操作预览到 stderr，进程以 `4` 退出且不进入 REPL：

```text
[dry-run] NOT EXECUTED: db.test.users.insertOne({"a":1})
DRY-RUN: nothing executed
```

## 参数/默认值要点

### `--shell init.js` 与 `--eval` 的差异

| 输入方式 | 不带 `--shell` | 带 `--shell` |
| --- | --- | --- |
| `--eval 'expr'`（可重复） | 执行 JS/混合语句后退出 | 先执行 eval，启动成功则在同一会话进入交互式 REPL |
| 位置参数 `init.js` / `-f init.js` | 执行脚本文件后退出 | 执行文件脚本，随后在同一会话进入交互式 REPL |
| 位置参数 `.sql` 文件 | 执行 SQL 语句后退出 | 执行 SQL 初始化输入，随后进入同一会话 REPL |

- 初始化阶段按普通非 REPL 默认值执行：SQL `SELECT` 行数上限默认不限，除非指定 `--max-rows` 或显式 `\limit`。进入交互式 REPL 时，仅当既未指定 `--max-rows` 也未由脚本设置 `\limit` 时才套用交互默认 `maxRows=1000`（脚本内 `\limit 7` 保持为 `7`）。
- 多次初始化 `\connect` 每次原子切换，REPL 停在**最后一次成功**的连接与库。初始化 `\connect` 失败会打印脱敏错误、以 `1` 退出且不进入 REPL。
- 进入 REPL 时清空供 `\watch` 使用的上一条查询记录，因此必须先在新会话执行只读查询；`use`、`\format`、`\limit`、`\timing`、`\pset` 等偏好继续保留。
- 遗留的 `\out <文件>` 在进入提示符前会 flush 并关闭（保留文件内容），stderr 给出简短提示，随后 REPL 输出恢复写到 stdout。
- 不带脚本的 `--shell` 等同普通交互模式。非 TTY stdin（管道/重定向）下 `--shell` 只执行初始化后非交互退出，不读取 stdin、不会挂起。
- `--readonly`/`--dry-run`/`--yes` 是跨初始化 `\connect` 的进程级策略：只读下初始化写操作退出码 `3` 不进入 REPL；`--dry-run` 预览后退出码 `4` 不进入 REPL。切换安全模式需重启进程。
- 初始化脚本永不写入历史；进入 REPL 后的交互输入（含 `\connect`）正常保存且凭据脱敏。`--no-history` 同时关闭持久历史读写（会话内内存历史仍可用）；`MONGO_GO_HISTORY` 覆盖默认路径 `~/.mongo-go_history`。
- `\e` 在 `--eval`、脚本文件、非 TTY 输入和 `--shell` 初始化阶段会被明确拒绝。
- `PAGER` 未设置默认 `less -SR`，仅在交互式 TTY 生效，绝不作用于脚本或 `\out` 导出。

## 常见错误与排查

- **初始化文件报 `Error: usage: \connect <mongodb-uri>`**（issue #42）：在脚本文件中给每条 shell 元命令行加 `;`，例如 `\connect mongodb://host/db;` 再 `use db;`。
- **初始化报错后仍出现 REPL**：`--shell` 仅在初始化成功且 stdin 为 TTY 时进入 REPL。脚本/eval 错误会打印 `Error: ...` 并以非零码退出（普通 `1`，安全拒绝 `3`）；`quit(n)`/`exit(n)` 同样直接退出不进入 REPL。
- **CI 中 `--shell` 似乎挂起**：非 TTY stdin 应在初始化后退出；请注意 `--shell` 非 TTY 下不读取 stdin、不进入 REPL，而 `--eval`/`-f`/stdin 非交互执行会执行完即退出。
- **`\watch` 无法重放初始化查询**：进入 REPL 会清空上一条查询记录，这是设计行为；请先执行新的只读查询。
- **遗留 `\out` 文件有数据但 REPL 不继续写入**：预期行为，进入 REPL 前文件已 flush 关闭并在 stderr 提示。
- **`write blocked by --readonly` / `--dry-run` 退出码 `4`**：安全策略正常工作；`--yes` 只用于破坏性确认，不能绕过 `--readonly` 或 `--dry-run`。
- **`--shell` 运行后历史里没有初始化脚本内容**：初始化脚本有意不记入历史，只有进入 REPL 后的交互输入才保存；同时检查 `--no-history` 与 `MONGO_GO_HISTORY`。
- **`\e is only available in the interactive REPL`**：外部编辑器仅限交互式 TTY 提示符；初始化脚本不能启动编辑器。

## 相关命令与帮助入口

- Shell 内：`help("shell")`、`help("connect")`、`help("watch")`、`\?`、`\? shell`。
- 任务指南：[多环境切换](connect.md)、[REPL 效率](repl-efficiency.md)、[持续观察](watch.md)。
- 项目文档：[README](../../../README_zh.md)、[mongosh 兼容性差异说明](../../mongosh-compat.md)。
- 其他语言：[Init Scripts & Automation](../en/init-automation.md)。
