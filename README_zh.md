<div align="center">

# mongo-go

[![badge](https://github.com/wgzhao/mongo-go/actions/workflows/ci.yml/badge.svg)](https://github.com/wgzhao/mongo-go/actions/workflows/ci.yml)
[![badge](https://img.shields.io/badge/Go-1.24%2B-00ADD8?logo=go&logoColor=white)](https://go.dev/)
[![badge](https://img.shields.io/badge/MongoDB-7%20%7C%208%20Tested-47A248?logo=mongodb&logoColor=white)](https://www.mongodb.com/)
[![badge](https://img.shields.io/badge/CGO-0%20Static%20Binary-2EA44F)](#安装)
[![badge](https://img.shields.io/badge/License-MIT-blue.svg)](LICENSE)
[![badge](https://img.shields.io/badge/SQL%20Playground-Live%20WASM-10B981?logo=webassembly&logoColor=white)](https://wgzhao.github.io/mongo-go/#playground)

**纯 Go、零 CGO 单二进制 MongoDB Shell —— 轻量替代 Node.js 版 `mongosh`，内置类 SQL 查询引擎。**

[English](README.md) | [简体中文](README_zh.md)

</div>

## 为什么选择 mongo-go？

官方 `mongosh` 内嵌了完整的 Node.js 运行时，在精简 Linux 容器、Kubernetes 调试 Pod、CI Runner 或离线堡垒机上不仅体积庞大、部署繁琐，冷启动也有明显延迟。

**mongo-go** 基于 `mongo-driver/v2` 和纯 Go JS 引擎 `goja` 构建，编译为**单个约 17 MB 的零 CGO 静态二进制**。丢到任意 Linux、macOS 或 Windows 环境即可毫秒级启动，直接沿用熟悉的 `mongosh` 语法操作数据库，也支持直接编写类 SQL 查询（`SELECT` / `GROUP BY` / `JOIN`），自动编译为 MongoDB Find 或聚合管道执行。

| 对比维度 | `mongo-go` | 官方 `mongosh` |
| --- | --- | --- |
| **运行时与分发** | 单文件静态二进制（约 17 MB，零 CGO） | 内嵌 Node.js + V8 运行时 |
| **冷启动速度** | 毫秒级即时启动 | 存在 Node.js 冷启动开销 |
| **容器与堡垒机部署** | 复制单个文件即可运行（适配 `alpine`/`scratch`） | 镜像层大或需安装完整依赖包 |
| **查询语言** | 兼容 `mongosh` JS 语法（`goja`）+ 内置类 SQL 引擎 | 完整 JavaScript / `mongosh` API |
| **版本兼容** | 支持 MongoDB 4.0+（CI 已接入真实 MongoDB 7 & 8 副本集集成测试） | MongoDB 4.0+（官方全量特性矩阵） |

**典型适用场景**：
- **运维与 SRE**：在精简容器、Kubernetes Pod 或内网跳板机中即拷即用，无 Node.js 与动态库依赖。
- **后端开发与 DBA**：毫秒级启动、彩色输出、Tab 自动补全、`rs0 [primary] db>` 拓扑提示符与开箱即用的类 SQL 查询（`SELECT` / `GROUP BY` / `JOIN` / `EXPLAIN ANALYZE`）。
- **CI/CD 与自动化脚本**：通过 `--eval`、`-f script.js`、`--shell init.js` 或管道批处理数据，支持 Extended JSON（`--json=relaxed` / `--json=canonical`）与明确退出码。

## 核心特性

- **纯 Go 单二进制，零 CGO**：基于 `go.mongodb.org/mongo-driver/v2`（`CGO_ENABLED=0`），启动快、易于跨平台分发。
- **内嵌 JS 引擎与 `mongosh` 兼容**：基于 `goja` 提供 `db.<collection>` 动态代理、BSON 构造函数（`ObjectId`、`ISODate`、`Decimal128`、`Long`、`UUID`、`EJSON`）、CRUD、聚合、索引及 `rs.*`/`sh.*` 命令。详见 [mongosh 兼容性差异说明](docs/mongosh-compat.md)。
- **内置类 SQL 查询引擎**：直接执行 `SELECT`、`WITH` CTE、子查询、`UNNEST`、`CASE WHEN`、标量函数、`INSERT`/`ON CONFLICT` UPSERT、`UPDATE`、`DELETE`、`EXPLAIN`、`EXPLAIN ANALYZE`、`DESCRIBE` 与 `SHOW INDEXES`，支持 `table`/`json`/`csv`/`tsv`/`markdown`/`vertical` 格式（`\format`）与文件导出（`\out`）。详见 [SQL 支持矩阵](docs/sql-support.md) 与 [SQL 模式上手与迁移](docs/guides/zh/sql-migration.md)。
- **现代化交互式 REPL**：实时 JS/SQL 语法高亮、上下文 Tab 补全、脱敏历史持久化（`~/.mongo-go_history`、`\history`）、外部编辑器（`\e`）、TTY 分页器（`PAGER` / `\pset pager`）、首次引导（`\hints`）与 `Ctrl+C` 查询取消。详见 [REPL 效率](docs/guides/zh/repl-efficiency.md)。
- **实时监控与运行时切换**：通过 `\watch` 定时重放只读查询并高亮变化，通过 `\connect` 原子切换连接与数据库。详见 [持续观察（`\watch`）](docs/guides/zh/watch.md) 与 [多环境切换（`\connect`）](docs/guides/zh/connect.md)。
- **脚本、Profile 与外层 Shell 补全**：支持 `--eval`、`-f`、`--shell` 初始化脚本、`--nodb`、不保存明文密码的 `--profile`、`--slow-query` 与离线 `mongo-go completion bash|zsh|fish`。详见 [初始化脚本与自动化](docs/guides/zh/init-automation.md) 与 [Shell 补全安装与排查](docs/guides/zh/shell-completion.md)。
- **统一写保护（`WriteGuard`）**：会话级 `--readonly`、`--dry-run` 写预览、交互式破坏性确认、非交互 `--yes` 以及完整退出码规范（`0/1/2/3/4`）。详见 [写保护、认证与 Profile 管理](docs/guides/zh/safety-and-auth.md)。

## 安装

### 下载预编译二进制（推荐）

前往 [GitHub Releases](https://github.com/wgzhao/mongo-go/releases) 下载对应平台的静态压缩包（支持 `linux/amd64`、`linux/arm64`、`darwin/amd64`、`darwin/arm64`、`windows/amd64`），解压后将 `mongo-go`（Windows 为 `mongo-go.exe`）放入 `PATH`：

```bash
# Linux / macOS（按需替换版本号、系统与架构）
tar -xzf mongo-go_v0.9.0_linux_amd64.tar.gz
sudo mv mongo-go /usr/local/bin/
mongo-go --version
```

```powershell
# Windows（PowerShell）
Expand-Archive -Path .\mongo-go_v0.9.0_windows_amd64.zip -DestinationPath .\mongo-go
$env:Path += ";$PWD\mongo-go"
mongo-go.exe --version
```

可选 SHA-256 校验（同目录下载对应版本的 `checksums.txt`）：

```bash
sha256sum -c --ignore-missing checksums.txt          # Linux / Git Bash / WSL
shasum -a 256 -c --ignore-missing checksums.txt      # macOS
```

### 从源码编译

```bash
make build
make install
```

编译产物位于 `bin/mongo-go`，默认以 `CGO_ENABLED=0` 静态编译。

## 快速开始

### 连接 MongoDB

```bash
# 默认连接 localhost:27017/test
mongo-go

# 使用标准 URI 或 SRV URI 连接
mongo-go "mongodb://<host>:27017/<db>"
mongo-go "mongodb+srv://<cluster-host>/<db>" -u <user> -p

# mongosh 风格参数（裸 -p 会交互式提示输入密码）
mongo-go --host <host> --port 27017 -u <user> -p --authenticationDatabase admin <db>

# TLS 连接或无库离线模式
mongo-go --host <host> --tls --tlsCAFile <path-to-ca.pem>
mongo-go --nodb
```

> 首次进入交互式 REPL 时会展示一次五行的**首次连接提示**（状态记录于 `os.UserConfigDir()/mongo-go/seen-hints`），随时可用 `\hints` 重新查看，或通过 `--quiet` 关闭。详见 [REPL 效率](docs/guides/zh/repl-efficiency.md)。

### 交互式操作示例

```javascript
// 切换数据库与查看集合
rs0 [primary] test> show dbs
rs0 [primary] test> use shop
rs0 [primary] shop> show collections

// CRUD 与游标链式调用
rs0 [primary] shop> db.users.insertOne({ name: "Alice", age: 28, role: "admin", balance: Decimal128("120.50"), createdAt: ISODate() })
rs0 [primary] shop> db.users.find({ age: { $gt: 25 }, name: /^A/i }, { _id: 0, name: 1, age: 1 }).sort({ age: -1 }).limit(10)
rs0 [primary] shop> it
rs0 [primary] shop> db.users.updateOne({ name: "Alice" }, { $inc: { age: 1 } })
rs0 [primary] shop> db.users.deleteMany({ role: "guest" })

// 聚合管道与索引
rs0 [primary] shop> db.orders.aggregate([
...   { $match: { status: "paid" } },
...   { $group: { _id: "$userId", total: { $sum: "$amount" } } },
...   { $sort: { total: -1 } }
... ])
rs0 [primary] shop> db.users.createIndex({ name: 1 }, { unique: true })
```

### 类 SQL 查询

可在 Shell、`--eval` 或 `.sql` 文件中直接运行 SQL。完整语法矩阵、三值 `NULL` 语义、`EXPLAIN ANALYZE` 统计列与 `DESCRIBE`/`SHOW INDEXES` 细节请见 [SQL 支持矩阵](docs/sql-support.md)、[SQL 模式上手与迁移](docs/guides/zh/sql-migration.md) 和 [慢查询排查](docs/guides/zh/slow-query.md)。

```sql
-- 过滤、排序、分组聚合与关联查询
SELECT name, age, role FROM users WHERE age >= 25 AND name LIKE 'A%' ORDER BY age DESC LIMIT 10;

SELECT dept, COUNT(*) AS cnt, AVG(salary) AS avg_sal
FROM employees WHERE active = true GROUP BY dept HAVING COUNT(*) >= 2 ORDER BY cnt DESC;

SELECT u.name, o.amount, o.status
FROM users u LEFT JOIN orders o ON u._id = o.userId
WHERE u.role = 'member' ORDER BY o.amount DESC;

-- UNNEST 数组展开与 WITH CTE
SELECT o.id, item.sku, SUM(item.qty) AS total_qty
FROM orders o CROSS JOIN UNNEST(o.items) AS item GROUP BY o.id, item.sku;

WITH paid AS (SELECT userId, SUM(amount) AS total FROM orders WHERE status = 'paid' GROUP BY userId)
SELECT u.name, p.total FROM users u LEFT JOIN paid p ON u._id = p.userId;

-- 预览执行计划与真实执行统计（EXPLAIN 在 --nodb 离线模式下也可用）
EXPLAIN SELECT dept, COUNT(*) AS cnt FROM employees GROUP BY dept;
EXPLAIN ANALYZE SELECT name, age FROM users WHERE age >= 25;

-- DML（INSERT、ON CONFLICT UPSERT、UPDATE、DELETE）与字段画像/索引查看
INSERT INTO users (_id, name, visits) VALUES (1, 'Alice', 1)
ON CONFLICT (_id) DO UPDATE SET name = EXCLUDED.name, visits = visits + 1;
UPDATE users SET age = age + 1 WHERE _id = ObjectId('656565656565656565656565');
DELETE FROM users WHERE age < 18;

DESCRIBE users LIMIT 200;
SHOW INDEXES FROM users;

-- 切换输出格式并导出纯数据
\format csv
\out users.csv
SELECT name, dept FROM users ORDER BY _id;
\out
\format table
```

### 非交互式与脚本自动化

```bash
# 执行表达式或输出 Extended JSON
mongo-go mydb --quiet --eval 'db.users.countDocuments({ active: true })'
mongo-go mydb --quiet --json=relaxed --eval 'db.users.find().limit(5)'

# 执行脚本文件或从管道输入
mongo-go mydb -f seed.js -f verify.js
echo 'db.users.findOne()' | mongo-go mydb --quiet

# 先执行初始化脚本（或 --eval），再在同一连接与上下文中进入交互式 REPL
mongo-go mydb --shell init.js
mongo-go --nodb --shell --eval '\connect mongodb://localhost:27017/shop; use shop'
```

关于初始化脚本多次 `\connect`、遗留 `\out` 处理、`--readonly`/`--dry-run` 退出码与非 TTY 行为，详见 [初始化脚本与自动化](docs/guides/zh/init-automation.md)。

### 交互式常用指令速览

| 指令 / 功能 | 用途 | 详细指南 |
| --- | --- | --- |
| `\watch [--diff\|--no-diff\|--diff-only] [interval] [count]` | 按间隔重放上一条只读查询，TTY 下支持变化高亮 | [持续观察（`\watch`）](docs/guides/zh/watch.md) |
| `\connect [<mongodb-uri>]` | 运行时原子切换连接/数据库，或打印脱敏连接摘要 | [多环境切换（`\connect`）](docs/guides/zh/connect.md) |
| `\e` | 使用 `$VISUAL` / `$EDITOR` 编辑当前（或多行）输入缓冲区 | [REPL 效率](docs/guides/zh/repl-efficiency.md) |
| `\history [n\|clear]` | 查看或清空脱敏持久化历史（`~/.mongo-go_history`、`--no-history`） | [REPL 效率](docs/guides/zh/repl-efficiency.md) |
| `\pset pager [on\|off\|always\|default\|<命令>]` | 控制 TTY 输出分页（`PAGER`，默认 `less -SR`） | [REPL 效率](docs/guides/zh/repl-efficiency.md) |
| `Tab` 自动补全 | 上下文感知补全元命令、SQL、JS、库名、集合名与字段名 | [REPL 效率](docs/guides/zh/repl-efficiency.md) |
| `\? [topic]` / `help("<topic>")` / `\hints` | 分主题帮助（`sql`、`watch`、`connect`、`shell` 等）与首次引导 | [REPL 效率](docs/guides/zh/repl-efficiency.md) |

## 任务指南

按常见运维/开发任务整理的步骤化指南，命令可直接复制：

- [慢查询排查](docs/guides/zh/slow-query.md) — `EXPLAIN ANALYZE SELECT` 各列含义、`\format json` 字段、`COLLSCAN` 索引建议与 `\watch --diff`。
- [持续观察（`\watch`）](docs/guides/zh/watch.md) — 间隔/次数语法、TTY 差异高亮与 `--diff-only`、非 TTY 次数、`\out` 导出与机读格式。
- [初始化脚本与自动化](docs/guides/zh/init-automation.md) — `--shell init.js` 与 `--eval` 差异、失败退出码、初始化 `\connect`、遗留 `\out`、`--readonly` 与 `--no-history`。
- [多环境切换（`\connect`）](docs/guides/zh/connect.md) — 运行时 URI 切换、失败保留旧连接、TLS 以 URI 为准、凭据脱敏与 `\watch` 重置。
- [SQL 模式上手与迁移](docs/guides/zh/sql-migration.md) — mysql/psql 风格查询、三值 `NULL` 语义、等值 `JOIN` 限制、`DESCRIBE`/`SHOW INDEXES` 与 [SQL 支持矩阵](docs/sql-support.md)。
- [REPL 效率](docs/guides/zh/repl-efficiency.md) — Tab 补全范围/缓存/采样、history、`\e`、`\hints`、`\?`、分页器与 [mongosh 兼容性差异](docs/mongosh-compat.md)。
- [Shell 补全安装与排查](docs/guides/zh/shell-completion.md) — `mongo-go completion bash|zsh|fish` 临时/持久安装、外层与 REPL 补全区别、常见不生效排查。
- [写保护、认证与 Profile 管理](docs/guides/zh/safety-and-auth.md) — `WriteGuard`（`--readonly`、`--dry-run`、`--yes`）、只读命令白名单、退出码规范、密码优先级、无明文 Profile 与脱敏边界。

参考文档：[SQL 支持矩阵](docs/sql-support.md) · [mongosh 兼容性差异说明](docs/mongosh-compat.md) · English guides: [Task Guides](README.md#task-guides)。

## 写保护与认证安全

`WriteGuard` 在会话层统一管控 JS、SQL 与原始命令（优先级：`--readonly` > `--dry-run` > 破坏性确认（`--yes` / REPL）> 执行）：

- **`--readonly`**：客户端拦截全部写入、破坏性操作与未知命令（退出码 `3`）。
- **`--dry-run`**：仅在 stderr 预览写入（含 SQL `(matched: N)` 行数估算）而不执行（预览过写入时退出码 `4`）。
- **破坏性确认**：交互式 REPL 中弹出确认；非 REPL 运行需显式加 `--yes`（否则退出码 `3`）。
- **退出码**：`0` 成功 · `1` 查询/语法/运行时/缺密码错误 · `2` 参数用法错误 · `3` 安全拒绝 · `4` `--dry-run` 预览过写入。
- **Profile 与密码**：密码解析优先级为 `-p <值>` > 裸 `-p`（在 stderr 显示提示符且无回显，不回退环境变量）> Profile 加密保存的密码 > `MONGO_GO_PASSWORD` > TTY 提示；`--save-profile` 默认不保存密码，显式传入 `--save-password` 可将密码以本机绑定 `AES-256-GCM` 密文写入 `profiles.json`。

完整的只读白名单、破坏性操作清单、`-p ... -- script.js` 用法及凭据脱敏边界见 [写保护、认证与 Profile 管理](docs/guides/zh/safety-and-auth.md)。

## 常用命令行参数

| 参数 | 说明 | 默认值 |
| --- | --- | --- |
| `--host` / `--port` | MongoDB 服务器地址与端口 | `localhost` / `27017` |
| `-u, --username` / `-p, --password` | 认证凭据（裸 `-p` 交互提示；未指定时回退 `MONGO_GO_PASSWORD`） | |
| `--authenticationDatabase` | 认证库（`authSource`） | 指定 `-u` 时默认 `admin` |
| `--authenticationMechanism` | 认证机制（`SCRAM-SHA-256`、`SCRAM-SHA-1`、`X509` 等） | |
| `--directConnection` | 强制直连单节点 | 单节点 seed 时默认 `true` |
| `--tls` / `--tlsCAFile` / `--tlsCertificateKeyFile` | 启用 TLS 并指定 CA 或客户端 PEM 证书 | `false` |
| `--tlsAllowInvalidCertificates` / `--tlsAllowInvalidHostnames` | 跳过服务端证书或主机名校验 | `false` |
| `--eval` / `-f, --file` | 执行 JS/SQL 表达式或脚本文件（可重复指定） | |
| `--shell` | 先执行 `--eval` / 脚本文件，再在同一会话中进入交互式 REPL | `false` |
| `--quiet` / `--nodb` | 静默启动横幅与首次提示 / 不连接数据库直接启动 | `false` |
| `--json[=mode]` | 以 Extended JSON 输出（`relaxed` 或 `canonical`） | |
| `--no-color` / `--no-history` | 禁用 ANSI 彩色（支持 `NO_COLOR`）/ 禁用持久历史（支持 `MONGO_GO_HISTORY`） | `false` |
| `--profile` / `--save-profile` / `--save-password` / `--list-profiles` / `--delete-profile` | 管理已保存的连接 Profile（绝不保存明文密码；`--save-password` 可显式启用本机绑定加密保存） | |
| `--config` | 指定 Profile 配置文件路径（支持 `MONGO_GO_CONFIG`） | `~/.mongo-go/profiles.json` |
| `--timeout` / `--connect-timeout` | 单次操作超时 / 初始连接与选主超时 | `30s` / `10s` |
| `--slow-query` | 慢查询告警阈值（如 `500ms`、`1s`） | `0`（关闭） |
| `--max-rows` | 无 `LIMIT` 的 SQL `SELECT` 默认行数上限（`0` 表示不限制） | `1000`（交互）/ `0`（非交互） |
| `--readonly` / `--dry-run` / `-y, --yes` | 客户端写保护、写操作预览与非交互破坏性确认 | `false` |
| `-v, --version` / `-h, --help` | 显示版本或帮助信息 | |

### 外层 Shell 补全

离线生成 `bash`、`zsh` 或 `fish` 的外层命令行补全脚本（与 REPL 内置 Tab 补全相互独立）：

```bash
source <(mongo-go completion bash)     # bash（当前会话生效）
source <(mongo-go completion zsh)      # zsh（需先初始化 compinit）
mongo-go completion fish | source      # fish（当前会话生效）
```

持久安装路径与排查步骤见 [Shell 补全安装与排查](docs/guides/zh/shell-completion.md)。

## 支持的 Shell API 速览

在 Shell 中可执行 `help()`、`\?` 或 `help("<topic>")`（支持 `sql`、`find`、`format`、`crud`、`index`、`describe`、`cluster`、`connect`、`watch`、`shell`、`pset`）查看内置用法与示例。

- **Shell 命令**：`show dbs|databases|collections|tables|indexes|users|roles|profile|log`、`DESCRIBE` / `DESC` / `\d <coll> [LIMIT n]`、`SHOW INDEXES [FROM|ON] <coll>`、`use <db>`、`it`、`cls`、`help` / `help("<topic>")`、`exit`、`quit`、`\format [table|json|csv|tsv|markdown|vertical]`、`\limit [N|off]`、`\timing [on|off]`、`\out [file]` / `\o [file]`、`\pset [pager ...]`、`\sql`、`\watch [--diff|--no-diff|--diff-only] [interval] [count]`、`\connect [<mongodb-uri>]`、`\history [n|clear]`、`\e`、`\hints`、`\? [topic]`
- **SQL 查询**：`WITH` CTE、`SELECT [DISTINCT]`、`FROM`/派生表、`INNER JOIN`/`LEFT JOIN`、`UNNEST`（`WITH ORDINALITY`/`WITH OFFSET`）、`WHERE`（`IN`、`BETWEEN`、`LIKE`/`ILIKE` + `ESCAPE`、`IS NULL`）、`CASE WHEN`、字符串/日期/空值/数学标量函数、`GROUP BY`、`HAVING`、`COUNT`/`SUM`/`AVG`/`MIN`/`MAX`、`ORDER BY`、`LIMIT`/`OFFSET`、`INSERT`（`ON CONFLICT`）、`UPDATE`、`DELETE`、`EXPLAIN`、`EXPLAIN ANALYZE`
- **全局辅助函数**：`ObjectId`（`new ObjectId()`、`ObjectId.isValid()`）、`ISODate`、`NumberInt`、`NumberLong`/`Long`、`NumberDecimal`/`Decimal128`、`EJSON`（`stringify`/`parse`）、`UUID`、`BinData`、`Timestamp`、`print`、`printjson`、`sleep`、`load`、`pwd`、`ls`、`cat`、`version`
- **数据库（`db.*`）**：`getName`、`getMongo`（`getDB`、`getDBNames`）、`getSiblingDB`、`getCollection`、`getCollectionNames`、`getCollectionInfos`、`createCollection`、`dropDatabase`、`runCommand`、`adminCommand`、`stats`、`version`、`serverStatus`、`hostInfo`、`hello`、`currentOp`、`killOp`、`getProfilingStatus`、`setProfilingLevel`、`getUsers`、`createUser`、`dropUser`
- **集合（`db.<coll>.*`）**：`find`、`findOne`、`insertOne`、`insertMany`、`insert`、`save`、`updateOne`、`updateMany`、`update`、`replaceOne`、`deleteOne`、`deleteMany`、`remove`、`findOneAndUpdate`、`findOneAndReplace`、`findOneAndDelete`、`bulkWrite`、`initializeOrderedBulkOp`、`initializeUnorderedBulkOp`、`countDocuments`、`count`、`estimatedDocumentCount`、`distinct`、`aggregate`、`mapReduce`、`createIndex`、`createIndexes`、`getIndexes`、`dropIndex`、`dropIndexes`、`drop`、`stats`、`dataSize`、`storageSize`、`totalIndexSize`、`totalSize`、`isCapped`、`validate`、`renameCollection`
- **游标**：`sort`、`limit`、`skip`、`projection`、`batchSize`、`hint`、`comment`、`maxTimeMS`、`pretty`、`toArray`、`count`、`hasNext`、`next`、`forEach`、`map`、`explain`
- **集群**：`rs.status()`、`rs.conf()`、`rs.hello()`、`rs.isMaster()`、`sh.status()`、`sh.getBalancerState()`、`sh.isBalancerRunning()`

## 目录结构

```text
mongo-go/
├── cmd/mongo-go/       # CLI 主入口与端到端 CLI 测试
├── docs/               # SQL 支持矩阵、mongosh 兼容说明、WASM Playground 与任务指南
│   └── guides/         # 中英文任务指南（en/ 与 zh/）
├── internal/
│   ├── bsonconv/       # JS 与 BSON 双向转换及 BSON 辅助函数
│   ├── client/         # MongoDB Driver v2 会话、TLS、认证与提示符状态
│   ├── completion/     # 外层 shell 补全脚本生成器（bash/zsh/fish）
│   ├── config/         # 兼容 mongosh 的参数与 URI 解析
│   ├── engine/         # Goja JS 引擎、Shell 预处理器及 db/collection/cursor/rs/sh 实现
│   ├── output/         # 彩色 Pretty 输出、Extended JSON 与 ASCII 表格格式化
│   ├── repl/           # Readline 交互层、多行续行与 Tab 补全
│   └── sql/            # 零依赖 SQL 词法/语法解析器与 MongoDB 编译器
└── Makefile
```

## 参与贡献

欢迎提交 Issue 或 Pull Request！详情请参阅 [CONTRIBUTING.md](CONTRIBUTING.md)。

## 开源协议

本项目基于 [MIT License](LICENSE) 开源。
