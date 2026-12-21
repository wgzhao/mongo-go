# 多环境切换（`\connect`）

[English](../en/connect.md) | 简体中文

## 适用场景

- 不退出 Shell 就在 dev/staging/生产 MongoDB 主机或数据库之间切换。
- 切换连接时保留 JS 变量与会话设置，或在 `--nodb` 启动后接入真实连接。
- 验证 TLS 参数继承、凭据脱敏，以及切换后不会重放旧查询。

## 前置条件

- `mongo-go` 在 `PATH` 中，目标 MongoDB 4.0+ 可达。
- `\connect` 仅接受 `mongodb://` 与 `mongodb+srv://` URI，不支持 profile/别名（profile 请在启动时用 `--profile`）。
- 凭据必须来自 URI 或其认证选项，密码不经过 shell。
- 示例使用集合 `users`（**示例集合名，请替换为你的集合**）。

## 可复制命令

交互式运行时切换（库名来自 `/<db>`；URI 不带库时默认 `test`）：

```bash
mongo-go --quiet mongodb://127.0.0.1:27017/shop
```

```sql
\connect mongodb://127.0.0.1:27017/shop
\connect mongodb://alice:secret@db.example.com:27017/shop?authSource=admin
\connect mongodb+srv://cluster.example.net/shop
\connect
```

打印脱敏的当前连接摘要，不新建连接：

```sql
\connect
```

在初始化脚本中使用 `\connect`（当前构建中多条 shell 命令用分号分隔）：

```javascript
\connect mongodb://127.0.0.1:27017/shop;
\connect mongodb://127.0.0.1:27018/reporting;
use reporting;
```

```bash
mongo-go --shell init.js
mongo-go --nodb --shell --eval '\connect mongodb://127.0.0.1:27017/shop; use shop'
```

URI 显式指定 `tls`/`ssl` 时对所有 TLS 选项生效；`?tls=false` 会清空启动期继承的 CA/证书/放宽校验参数：

```bash
mongo-go --nodb --tls --tlsCAFile /nonexistent/ca.pem --eval '\connect mongodb://127.0.0.1:27017/shop?tls=false; db.users.countDocuments()'
```

## 预期效果（脱敏示例）

无参数摘要（不建立新连接；密码脱敏为 `***`）：

```text
Current connection:
  scheme:   mongodb
  host:     localhost:27017
  database: guides_demo
  username: (none)
  password: (none)
  uri:      mongodb://localhost:27017/guides_demo
```

带凭据 URI 时输出与历史均脱敏：

```text
Connected to mongodb://alice:***@db.example.com:27017/shop (database: shop)
```

切换失败保留旧连接并输出脱敏错误：

```text
Error: \connect failed; existing connection preserved: failed to connect to MongoDB: ... 127.0.0.1:1 ...
```

带 `?tls=false` 时即使启动参数含 TLS/CA 也能成功连接：

```text
Connected to mongodb://127.0.0.1:27017/shop?tls=false (database: shop)
5
```

## 参数/默认值要点

- **接受输入**：无参数 `\connect` 打印摘要（不新建连接、不切库）；`\connect <mongodb-uri>` 仅接受 `mongodb://` 与 `mongodb+srv://`，复用启动 URI 解析器；不接受 profile/别名。
- **默认库规则**：URI 带 `/<db>` 切换到该库；不带库时选择默认库 `test`，绝不继承旧连接的库名；同一 URI 幂等重连允许。
- **原子切换与失败保留**：先建立新连接并 ping（受 `--connect-timeout` / 驱动选主超时约束），成功后才替换；任何失败或 Ctrl-C 都保持旧连接、当前库、JS 变量与 `\format`/`\limit`/`\timing`/`\pset` 设置不变。脚本、`--eval`、`--shell` 初始化中失败会非零退出并中止后续语句。
- **成功后状态重置**：清空 `\watch` 上一条查询记录（不会把旧连接查询重放到新库）；关闭旧服务端游标；旧游标及旧 `db.getMongo()`/`db`/collection 句柄再次调用会报 `connection switched/closed (连接已切换/已关闭)`。普通 JS 变量按值保留；`\limit`、`\timing`、`\format`、`\pset`/分页器保留；提示符更新为新连接/库。
- **TLS 继承规则**：进程级超时与启动期 TLS 文件/放宽校验参数仅在 URI 未显式指定 `tls`/`ssl` 时继承；URI 指定 `tls`/`ssl`（如 `?tls=false`）时以 URI 为准，并清空继承的 CA/证书/放宽校验配置，避免被启动参数重新强制开启 TLS。
- **安全开关跨切换生效**：`--readonly`、`--dry-run`、`--yes` 是进程级策略，切换后写入仍被拦截/预览；`--nodb` 后可用 `\connect <uri>` 接入真实连接；切换安全模式需重启进程。
- **`\out` 保护**：`\out` 激活期间拒绝 `\connect`，先用 `\out` 关闭导出。
- **脱敏与历史**：密码不出现在 stdout、stderr、错误、摘要或提示符中。`\connect` URI 在历史中脱敏保存（`mongodb://user:***@host/db`、`?password=***`），启动时也会清理已有历史凭据；`--no-history` 关闭持久历史读写。
- **初始化行为**：多次初始化 `\connect` 后 REPL 停在最后一次成功的连接/库；banner 与提示符显示最终目标；初始化 `\connect` 失败非零退出且不进入 REPL。进入 REPL 时清空初始化上一条查询记录，并关闭遗留 `\out`（stderr 提示）。

## 常见错误与排查

- **`Error: invalid \connect URI: only mongodb:// and mongodb+srv:// URIs are supported`**：请传完整 URI；`\connect` 不接受 profile/别名或裸 host/db。
- **`Error: \connect failed; existing connection preserved: ...`**：检查主机/端口/DNS/认证/TLS。切换是原子的，旧连接仍可用；REPL 中回到提示符，脚本/初始化中进程非零退出。
- **连到了错误的库**：URI 不带 `/<db>` 时按设计选择 `test`，请补上库路径。
- **切换后报 `tls configuration error`**：URI 未显式指定 `tls`/`ssl`，继承了启动期 TLS 参数。明文连接请加 `?tls=false`，或提供匹配的 URI TLS 选项。
- **`Error: \connect cannot run while \out is active`**：先用 `\out` 关闭导出。
- **`connection switched/closed (连接已切换/已关闭)`**：旧游标/句柄属于上一个连接，请在切换后重新获取 `db`/集合/游标。
- **切换后 `\watch: no previous executable read-only query`**：`\connect` 按设计清空上一条查询记录，先执行新的只读查询再 `\watch`。
- **切换后写入仍被拦截**：`--readonly`/`--dry-run` 跨 `\connect` 持续生效；修改安全模式需重启进程。
- **摘要显示 `password: ***`**：脱敏预期行为，真实密码不会打印。

## 相关命令与帮助入口

- Shell 内：`help("connect")`、`help("shell")`、`help("watch")`、`\?`、`\? connect`。
- 任务指南：[初始化脚本与自动化](init-automation.md)、[持续观察](watch.md)、[REPL 效率](repl-efficiency.md)。
- 项目文档：[README](../../../README_zh.md)、[mongosh 兼容性差异说明](../../mongosh-compat.md)。
- 其他语言：[Multi-Environment Switching](../en/connect.md)。
