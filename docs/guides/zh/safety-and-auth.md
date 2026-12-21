# 写保护、认证与 Profile 管理

[English](../en/safety-and-auth.md) | 简体中文

## 适用场景

- 通过 `--readonly`、`--dry-run` 与 `--yes`（`WriteGuard`）防止生产集群出现误写入或误删操作。
- 使用 `--save-profile` / `--profile` 复用连接配置，同时确保磁盘上绝不保存明文密码。
- 在 CI/CD 自动化脚本中明确密码解析优先级、凭据脱敏边界与退出码规范（`0/1/2/3/4`）。

## 前置条件

- `mongo-go` 已加入 `PATH`，且目标 MongoDB 4.0+ 实例可达。
- 示例集合为 `users`（**示例集合名，请替换为你的集合**）。
- `--readonly` 仅为客户端会话级保护，不能替代服务端只读数据库账号。

## 可复制命令

启用客户端只读保护、预演写操作或非交互确认破坏性操作：

```bash
# 客户端拦截全部写操作（读查询仍正常执行；写操作返回退出码 3）
mongo-go --readonly mongodb://127.0.0.1:27017/shop

# 仅在 stderr 预览写操作而不执行（stdout 保持纯读数据；若预览过写操作返回退出码 4）
mongo-go --dry-run mongodb://127.0.0.1:27017/shop --eval 'DELETE FROM users WHERE age < 18;'

# 非交互模式显式确认破坏性操作（绝不会绕过 --readonly 或 --dry-run）
mongo-go --yes mongodb://127.0.0.1:27017/shop --eval 'DELETE FROM users;'
```

保存与使用连接 Profile（绝不落盘明文密码）：

```bash
# 保存 profile（默认不保存密码；URI 或 -p 中的密码会被剥离）
mongo-go --host db.example.com --port 27017 -u alice --authenticationDatabase admin --save-profile prod

# 显式保存本机绑定加密密码（未传密码值时在 stderr 交互提示输入且无回显）
mongo-go --host db.example.com --port 27017 -u alice --authenticationDatabase admin --save-profile prod --save-password

# 查看与删除 profile
mongo-go --list-profiles
mongo-go --delete-profile prod

# 配合 MONGO_GO_PASSWORD 或交互式 -p 使用 profile 连接
MONGO_GO_PASSWORD='secret' mongo-go --profile prod
mongo-go --profile prod -p

# 显式 -p <值> 后再传脚本文件时，用 -- 分隔
mongo-go -u alice -p secret -- script.js
```

## 预期效果（脱敏示例）

`--readonly` 拦截写入（输出至 stderr，退出码 `3`）：

```text
Error: write blocked by --readonly: db.shop.users.deleteMany({"age":{"$lt":18}})
```

`--dry-run` 预览写入（输出至 stderr，退出码 `4`；stdout 仅保留读查询数据）：

```text
[dry-run] NOT EXECUTED: db.shop.users.deleteMany({"age":{"$lt":18}}) (matched: 3)
DRY-RUN: nothing executed
```

交互式 REPL 破坏性操作确认提示（输出至 stderr）：

```text
WARNING: this will DELETE ALL DOCUMENTS in "shop.users". Continue? [y/N]: n
Cancelled: no changes were made.
```

## 参数/默认值要点

### 统一写保护（`WriteGuard`）

所有写保护统一由单一判定点 `WriteGuard.Check(op, policy)` 决定；策略挂在会话/引擎层，跨 `db.getSiblingDB(...)`、`use` 与重连持续生效：

- **优先级**：`--readonly` > `--dry-run` > 破坏性确认（`--yes` / REPL）> 执行。
- **`--readonly`**（仅为客户端保护，不替代服务端只读账号）：所有写入、破坏性操作与未知服务端命令均被拒绝，stderr 包含 `write blocked by --readonly`，退出码 `3`；`--yes` 与 `--dry-run` 均无效。只读查询正常执行。
- **`--dry-run`**：只读查询正常执行；每条被拦截的写操作向 **stderr** 输出 `[dry-run] NOT EXECUTED: <操作摘要>` 及紧随其后的 `DRY-RUN: nothing executed`（stdout 永远只保留读查询数据）。JS 写方法返回 `{acknowledged:false, dryRun:true}`；被跳过的聚合 `$out`/`$merge` 结果同样支持 `toArray()`（返回 `[]`）与 `hasNext()`（返回 `false`），因此 `db.c.aggregate([{$out:"bak"}]).toArray()` 不会抛 `TypeError`。SQL DML 预览包含编译后的命令与 `(matched: N)` 行数估算（沿用 `--timeout`，超时/失败输出 `matched: unavailable (timeout)`）。未知服务端命令在 `--dry-run` 下同样拒绝（退出码 `3`），`--yes` 不能绕过 `--dry-run`。
- **破坏性确认**：仅交互式 REPL 会话弹出确认（stderr 输出 `WARNING: this will DELETE ALL DOCUMENTS in "<db>.<coll>". Continue? [y/N]: `）；仅 `y`/`yes`（不区分大小写）执行，其他输入/空输入/EOF 输出 `Cancelled: no changes were made.` 且零改动。非 REPL 场景（`-f`、`--eval`、位置脚本、stdin/管道）一律不弹确认——即使 stdin 是终端——破坏性操作无 `--yes` 时直接拒绝并返回退出码 `3`。`--yes` 只跳过确认：既不覆盖 `--readonly`，也不让 `--dry-run` 执行。被拒绝的操作本身不产生改动，但同一运行中此前已执行的语句不会回滚；只有 `--dry-run` 保证全程零改动。
- **服务端命令只读白名单（fail closed）**：放行 `find`、`count`、`distinct`、`explain`（递归校验内部命令）、`aggregate`（递归扫描 pipeline 及 `$unionWith`，无 `$out`/`$merge`）、`mapReduce`（仅文档形式 `out:{inline:<truthy>}` 且不含其他键时为只读；字符串 `out`（含 `"inline"`）代表目标集合名，归 Write）、`listDatabases`、`listCollections`、`listIndexes`、`dbStats`、`collStats`、`dataSize`、`buildInfo`、`hello`、`isMaster`、`ping`、`serverStatus`、`hostInfo`、`replSetGetStatus`、`replSetGetConfig`、`currentOp`、`connectionStatus`、`getParameter`、`getLog`、`getCmdLineOpts`、`usersInfo`、`rolesInfo`、`getMore`、`killCursors` 等；已知写入命令归 Write；`drop`、`dropDatabase`、`dropIndexes`（全删）、含 `$out` 的 `aggregate` 归 Destructive；未知命令归 Unknown，在 `--readonly` 与 `--dry-run` 下拒绝。
- **破坏性操作精确清单**：无参/`undefined`/`{}` 过滤的 `deleteMany`、`updateMany`、`remove`、`update(..., {multi:true})`；空过滤的 `findOneAndDelete`、`findOneAndUpdate`、`findOneAndReplace`；`bulkWrite` 及 `initializeOrderedBulkOp`/`initializeUnorderedBulkOp` `.execute()` 中含空过滤多文档 `deleteMany`/`updateMany`/`remove`/`update` 操作；`drop()`、`dropDatabase()`、`dropIndexes()` / `dropIndexes("*")`；聚合 `$out`（含 `$unionWith` 子管道）；SQL 无 `WHERE` 或恒真 `WHERE`（`TRUE`、`1`、`1=1` 及其括号/`AND` 组合）。普通写入（`insert*`、`save`、`updateOne`、`replaceOne`、`deleteOne`、带过滤的多文档写删、`$merge`、`createIndex(es)`、`dropIndex(name)`、`renameCollection`、`createView`、`createCollection`、`createUser`/`dropUser`、`setProfilingLevel`、`killOp`、SQL `INSERT`/UPSERT 与带过滤的 `UPDATE`/`DELETE`）不触发确认，但仍受 `--readonly`/`--dry-run` 约束。
- **SQL 迁移说明**：旧版“无 `WHERE` 直接报错”的硬阻断已移除；无 `WHERE` 的 `UPDATE`/`DELETE` 编译为空 filter 并交由 `WriteGuard` 按破坏性处理，非交互脚本请加 `--yes`（或 REPL 中确认），亦可用 `--dry-run` 预览。`_id != null`、`a = a`、`1 OR 0` 等非恒真条件仍归普通写入。

### 退出码规范

| 退出码 | 含义 |
| --- | --- |
| `0` | 成功（含 `--dry-run` 全程无写预览） |
| `1` | 查询/语法/运行时/未知 help 主题/缺密码错误，或 `DESCRIBE`/`SHOW INDEXES` 针对不存在的集合 |
| `2` | 命令行参数或用法错误 |
| `3` | 安全拒绝（`--readonly`、`--dry-run` 未知命令、非 REPL 破坏性操作缺 `--yes`） |
| `4` | `--dry-run` 至少预览过一次写操作 |

非交互 JS 即使通过 `try/catch` 捕获 `SecurityError`，进程最终仍返回 `3`（若仅发生 dry-run 预览则为 `4`）。REPL 内单条命令失败或取消不改变进程退出码。

### 认证、Profile 与凭据安全

密码来源按以下优先级解析：

1. 显式 `-p <值>` / `--password=<值>`
2. 裸 `-p`（明确要求在 stderr 显示 `Enter password: ` 交互提示且无回显；非 TTY 环境下直接报错并返回退出码 `1`，**不会**回退使用 `MONGO_GO_PASSWORD` 或 profile 中已保存的密码）
3. Profile 中加密保存的密码（通过 `--save-profile --save-password` 写入）
4. `MONGO_GO_PASSWORD` 环境变量（加载 profile 或指定用户名需要密码时生效）
5. TTY 交互提示输入（stderr 显示 `Enter password: `，无回显）；非 TTY 环境下在发起连接前直接报错并返回退出码 `1`

- **Profile（`~/.mongo-go/profiles.json` 或 `--config` / `MONGO_GO_CONFIG`）**：`--save-profile` 默认不保存密码，仅在确实传入/剥离密码时在 stderr 给出提示；显式加 `--save-password` 会将密码以本机和当前系统用户绑定的 `AES-256-GCM` 密文（`password_enc`）落盘（定位等同 `mysql_config_editor`，防明文泄露与跨机拷贝复用；高敏生产环境仍推荐使用 `MONGO_GO_PASSWORD` 或交互式 `-p`）。旧的含明文密码 profile 仍可加载并输出一次性警告，重新保存即可去除明文。
- **`-p` 参数解析**：`-p` 后紧跟非 flag 参数会被视为密码值（`-p <值>`）；若同时传脚本路径或位置参数，请用 `--` 分隔（例如 `mongo-go -u alice -p secret -- script.js`）。
- **凭据脱敏**：密码脱敏（`***`）覆盖连接 URI、`?password=` 查询参数、单行 `db.auth("u","p")`（含字符串机制形式 `db.auth("u","p","SCRAM-SHA-256")` 及 `db.getSiblingDB("admin").auth(...)` / `connect(...).auth(...)`）、profile 列表、启动横幅、驱动/服务端报错以及 REPL 历史（按单行脱敏）。

### 已知边界

- **凭据脱敏边界**：第三参为对象的单行 `db.auth("u","p",{ mechanism: "SCRAM-SHA-256" })` 以及跨行拆分的 `.auth(` 调用尚未覆盖，请避免写入持久历史或改用环境变量传参。
- **拒绝不回滚**：只有 `--dry-run` 保证全程零改动；被拒绝的操作本身不会改动数据，但同一运行中此前已执行的语句不会回滚。
- **破坏性确认边界**：`$merge` **不**触发确认（按普通写入处理），聚合 `$out` **会**触发确认；`deleteOne`、`updateOne`、`replaceOne`（即使过滤为空）、`dropIndex(name)`、`renameCollection`、`createIndex` 均为普通写入，不触发确认。

## 常见错误与排查

- **`Error: write blocked by --readonly`**：`--readonly` 优先级高于 `--dry-run` 与 `--yes`，确需写入时请移除 `--readonly` 重新启动。
- **非交互脚本执行 `DELETE`/`drop()` 返回退出码 `3`**：非 REPL 场景即使 stdin 是终端也绝不弹确认，请显式传 `--yes` 或先用 `--dry-run` 预览。
- **已设置 `MONGO_GO_PASSWORD` 但带裸 `-p` 在 CI 中失败**：裸 `-p` 明确要求交互输入且不回退环境变量，使用 `MONGO_GO_PASSWORD` 时请去掉 `-p`。
- **`-p` 后脚本路径被当成密码**：用 `--` 分隔参数与脚本路径（`mongo-go -u alice -p secret -- script.js`）。
- **未知服务端命令在 `--readonly`/`--dry-run` 下被拒**：`runCommand`/`adminCommand` 采用 fail-closed 只读白名单，请改用标准读方法或在确认安全后移除只读标记。

## 相关命令与帮助入口

- CLI：`mongo-go --help`。
- 任务指南：[初始化脚本与自动化](init-automation.md)、[多环境切换](connect.md)、[REPL 效率](repl-efficiency.md)。
- 项目文档：[README](../../../README_zh.md)、[mongosh 兼容性差异说明](../../mongosh-compat.md)。
- 其他语言：[Write Safety, Authentication & Profiles](../en/safety-and-auth.md)。
