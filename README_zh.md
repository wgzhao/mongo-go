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
| **版本验证** | CI 已接入真实 MongoDB 7 & 8 副本集集成测试 | 官方全量特性矩阵 |

## 典型适用场景

- **运维与 SRE**：在精简容器、Kubernetes Pod 或内网跳板机中即拷即用，彻底告别 Node.js 体积和动态库依赖问题。
- **后端开发与 DBA**：毫秒级启动、彩色格式化输出、Tab 自动补全、`rs0 [primary] db>` 拓扑提示符，以及开箱即用的类 SQL 即席查询（`SELECT` / `GROUP BY` / `JOIN` / `EXPLAIN`）。
- **CI/CD 与自动化脚本**：通过 `--eval`、`-f script.js` 或标准输入管道批处理数据，并输出标准 Extended JSON（`--json=relaxed` / `--json=canonical`）无缝衔接 `jq` 等下游工具。

## 核心特性

- **纯 Go 单二进制，零 CGO**：基于 `go.mongodb.org/mongo-driver/v2` 构建（`CGO_ENABLED=0`），无需 Node.js 运行时，启动快，易于跨平台分发。
- **内嵌 JS 语法执行引擎**：基于纯 Go 的 `github.com/dop251/goja` 引擎，通过动态代理实现 `db.<collection>`，原生支持 JS 变量赋值、正则字面量（`/abc/i`）、表达式计算与链式游标调用。
- **内置类 SQL 查询引擎**：无需切换模式即可直接执行 `SELECT`、`WITH` CTE、子查询、`UNNEST`、`CASE WHEN` 与标量函数、`INSERT` / `ON CONFLICT` UPSERT、`UPDATE`、`DELETE`、`EXPLAIN` 及 `EXPLAIN ANALYZE`，支持 `table`/`json`/`csv`/`tsv`/`markdown`/`vertical`（类 MySQL `\G` 纵向展开）多格式输出（`\format`）、文件导出（`\out`）与耗时统计（`\timing`）。
- **兼容 `mongosh` 使用习惯**：
  - Shell 快捷命令：`show dbs/databases/collections/tables/indexes/users/roles/profile/log`、`DESCRIBE`/`DESC`/`\d <coll> [LIMIT n]`、`use <db>`、`it`（默认 20 条分页）、`cls`、`help` / `help("<topic>")`、`exit`/`quit`，以及运行时切换连接 `\connect [<mongodb-uri>]`、`\history [n]`、`\history clear`、`\e`（交互式 REPL 外部编辑器）、`\watch [--diff|--no-diff|--diff-only] [interval] [count]`。
  - BSON 构造函数：`ObjectId()`（同时支持 `new ObjectId()` 与静态 `ObjectId.isValid()`）、`ISODate()`、`NumberInt()`、`NumberLong()` / `Long()`、`NumberDecimal()` / `Decimal128()`、`UUID()`、`BinData()`、`Timestamp()`。
  - `mongosh` 兼容辅助 API：`ObjectId.isValid(value)` 严格按 bson 语义判断且永不抛异常；`db.getMongo()` 提供 `getDB(name)` 与 `getDBNames()`；`EJSON.stringify` / `EJSON.parse` 支持 `ObjectId`、`Date`、`Decimal128`、`Long` 等驱动常用类型的 relaxed/canonical 往返。完整支持清单、不支持入口与替代写法见 [mongosh 兼容性差异说明](docs/mongosh-compat.md)。
  - 完整的集合 CRUD、聚合管道、批量写入、索引管理，以及副本集（`rs.*`）和分片集群（`sh.*`）常用命令。
- **现代化交互式 REPL**：基于 `github.com/ergochat/readline` 实现 JS/SQL/Shell 实时输入语法高亮、命令历史持久化（`~/.mongo-go_history`，脱敏、权限 `0600`、保留 1000 条）、外部编辑器（`\e`）、多行括号/引号配对续行（`... `）、元命令、SQL/JS 上下文、库名/集合名/字段名/方法名及会话变量的 Tab 自动补全（见 [REPL 内 Tab 补全](#repl-内-tab-补全交互提示符)）、`Ctrl+C` 仅取消当前执行中的查询，以及 `rs0 [primary] test>` / `[mongos] test>` 风格提示符。
- **交互式分页器（`PAGER` / `\pset pager`）**：REPL 中的长输出或宽表通过 `PAGER`（默认 `less -SR`，支持带参数如 `less -S`）或 `\pset pager on|off|always|default|<命令>` 分页展示。仅在 TTY 交互模式下默认启用；管道/重定向/脚本/`--eval`/`-f`/非交互 stdin 自动禁用；不影响 `\out` 文件导出（纯数据）；pager 启动失败或异常退出会回退直出不丢数据；用 `q` 退出 pager 后会话状态保持。
- **实时查询监控（`\watch [interval] [count]`）**：按固定间隔重放上一条只读查询，`interval` 为秒（默认 2，支持 0.5 等小数，必须大于 0），`count` 为正整数；还支持 `--diff`（默认 auto：交互 TTY、启用颜色且输出格式为 `table`/`vertical` 时自动开启）、`--no-diff`、`--diff-only` 变化高亮。新增行绿色、变更行黄色，每轮末尾输出 `Added X, Changed Y, Removed Z` 与删除行标识；基线最多保留 10,000 行或 8 MiB。交互 TTY 每轮清屏并打印头部；非 TTY 不清屏、每轮输出一行头部加结果且必须显式给出 `count`。仅重放 SQL `SELECT`、`find`/`findOne`/`aggregate`/`count`、`EXPLAIN`；写操作、DDL、`$out`/`$merge` 一律拒绝。Ctrl-C 中断返回提示符，`\format`/`\limit`/`\timing` 每轮生效，`\out` 激活期间拒绝使用。
- **运行时切换连接（`\connect [<mongodb-uri>]`）**：使用 `\connect mongodb://...` 或 `mongodb+srv://...` 运行时切换连接/数据库（复用启动 URI 解析，URI 内认证/TLS 选项照常生效；不接受 profile/别名）。无参数打印脱敏连接摘要。新连接先 ping 校验再原子替换；失败或 Ctrl-C 保持旧连接、当前库、变量与设置不变。`\out` 激活时拒绝；成功后清空 `\watch` 上一条查询记录，旧游标/句柄调用给出明确“连接已切换/已关闭”错误；`--readonly`/`--dry-run` 等安全开关跨切换持续生效，`--nodb` 后可直接 `\connect` 接入真实连接。
- **脚本、连接配置与可观测性**：支持 `--eval`、`-f` / `--file`、位置参数 `.js`/`.sql` 脚本、`--shell`（执行初始化脚本/eval 后在同一连接与上下文中进入 REPL）、标准输入管道、`load("script.js")`、`--nodb` 无连接模式、连接 Profile 管理（`--profile`）、`--connect-timeout`、`--slow-query` 慢查询告警，以及 Extended JSON 输出（`--json=relaxed` / `--json=canonical`）。
- **外层 Shell 补全（`mongo-go completion bash|zsh|fish`）**：将确定性的外层 shell 补全脚本输出到 stdout 并以 0 退出，覆盖命令行参数、枚举值、文件/路径参数、`completion` 子命令，以及首个位置参数的 `.js`/`.sql` 文件或 MongoDB URI 前缀。完全离线可用（不解析/连接 MongoDB、不读取 URI 或环境连接参数、不加载 profile、不打印 banner、不依赖 `--nodb`），不修改任何 shell 配置文件，也不改变 REPL 内置 Tab 补全与高亮（见 [Shell 补全（外层命令行参数）](#shell-补全外层命令行参数)）。
- **统一写保护（`WriteGuard`）**：会话级唯一判定点将全部 JS/SQL/原始命令归类为只读、写入、破坏性、未知；支持 `--readonly`（拦截全部写入）、`--dry-run`（仅在 stderr 预览写入及 SQL `(matched: N)` 估算，不执行）与 `--yes` / `-y`（非交互模式确认破坏性操作）；交互式 REPL 对破坏性操作弹出确认。完整退出码 `0/1/2/3/4`。
- **字段画像与索引查看**：`DESCRIBE` / `DESC` / `\d <coll> [LIMIT n]` 基于有界采样展示字段类型、出现率与示例（默认采样 100，范围 1-10000；估算总数显示为 `~M`，并标注 `(full scan)`、`(partial scan)` 或 `(random sample)`）；`SHOW INDEXES [FROM|ON] <coll>` 输出列类型一致的索引表。不存在的集合返回 `Collection "<db>.<coll>" not found.` 且退出码为 1。

## 安装

### 下载预编译二进制（推荐）

前往 [GitHub Releases](https://github.com/wgzhao/mongo-go/releases) 下载对应平台的静态压缩包（支持 `linux/amd64`、`linux/arm64`、`darwin/amd64`、`darwin/arm64`、`windows/amd64`），解压后将 `mongo-go`（Windows 为 `mongo-go.exe`）放入 `PATH` 目录即可使用：

```bash
# 示例：Linux amd64（按需替换版本号、系统与架构）
tar -xzf mongo-go_v0.9.0_linux_amd64.tar.gz
sudo mv mongo-go /usr/local/bin/
mongo-go --version
```

Windows amd64：下载 `mongo-go_v0.9.0_windows_amd64.zip`，解压得到 `mongo-go.exe`，并将所在目录加入 `PATH`：

```powershell
# 示例（PowerShell）：解压并临时加入当前会话的 PATH
Expand-Archive -Path .\mongo-go_v0.9.0_windows_amd64.zip -DestinationPath .\mongo-go
$env:Path += ";$PWD\mongo-go"
mongo-go.exe --version
```

需要永久生效时，请将解压目录加入用户或系统环境变量 `PATH`。

可选 SHA-256 校验：先从 GitHub Releases 页面下载同版本的 `checksums.txt`，与下载的平台压缩包放在同一目录（例如 `mongo-go_v0.9.0_linux_amd64.tar.gz` 所在目录），再执行：

```bash
sha256sum -c --ignore-missing checksums.txt
```

macOS 改用 `shasum -a 256 -c --ignore-missing checksums.txt`。Windows 可在 Git Bash 或 WSL 中执行同一 `sha256sum` 命令，或在 PowerShell 中用 `(Get-FileHash .\mongo-go_v0.9.0_windows_amd64.zip -Algorithm SHA256).Hash` 与 `checksums.txt` 中对应行比对。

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

# 使用 mongosh 风格参数（-p 不带值时会交互式提示输入密码）
mongo-go --host <host> --port 27017 -u <user> -p --authenticationDatabase admin <db>

# 启用 TLS 连接
mongo-go --host <host> --tls --tlsCAFile <path-to-ca.pem>

# 无数据库连接模式（适合本地测试 JS/BSON 表达式）
mongo-go --nodb
```

### 首次连接提示（首次使用引导）

首次进入交互式 REPL 时，mongo-go 会在 banner 之后、提示符之前展示一次简短的五行的“下一步试试”引导（纯文本、无 ANSI 颜色、不含任何连接凭据或 host 细节）：

```text
Next steps (下一步试试):
  \? / \hints                     Show all shell commands / this guide again
  SELECT * FROM users LIMIT 5;    Run SQL; EXPLAIN ANALYZE SELECT ... shows execution stats
  \watch 2 5                      Re-run the last read-only query every 2s, 5 times
  Tab completes; \e edits input; \history shows history
```

- 随时可用 `\hints` 重新显示这份引导。
- 使用 `--quiet` 可关闭自动首次提示（同时静默 banner）；非 TTY/管道输入、脚本文件、`--eval`、`--shell` 初始化脚本以及 `completion` 子命令也不会输出提示或消费首次状态；`--shell` 成功进入交互式 REPL 时按正常首次启动处理。
- `--nodb` 进入 REPL 也算首次启动，提示中包含 `\connect <uri>` 用法。运行期 `\connect`、`use`、`\watch` 循环及分页器内不会重复触发提示；`--readonly`/`--dry-run` 下正常展示；提示文本不写入历史文件，不受 `\out` 重定向影响（激活时不写入导出文件），不调用 pager，在 `--no-color`/`NO_COLOR` 下不输出 ANSI 颜色。
- 首次状态按用户记录在 `os.UserConfigDir()/mongo-go/seen-hints`（目录 `0700`、文件 `0600`）；写入失败时静默降级为本次仍展示，不报错、不阻塞启动。
- `\hints` 已加入 `\?`、`help("shell")`、`--help` 与 shell 命令识别/timing 跳过表。

### 交互式操作示例

```javascript
// 切换数据库与查看集合
rs0 [primary] test> show dbs
rs0 [primary] test> use shop
switched to db shop
rs0 [primary] shop> show collections

// 新增（Create）：insertOne 与 insertMany
rs0 [primary] shop> db.users.insertOne({ name: "Alice", age: 28, role: "admin", balance: Decimal128("120.50"), createdAt: ISODate() })
rs0 [primary] shop> db.users.insertMany([
...   { name: "Bob", age: 24, role: "member" },
...   { name: "Albert", age: 35, role: "member" },
...   { name: "Charlie", age: 30, role: "member" }
... ])

// 查询（Read）：findOne、链式游标查询、it 分页与计数
rs0 [primary] shop> db.users.findOne({ name: "Alice" })
rs0 [primary] shop> db.users.find({ age: { $gt: 25 }, name: /^A/i }, { _id: 0, name: 1, age: 1 }).sort({ age: -1 }).limit(10)
rs0 [primary] shop> it
rs0 [primary] shop> db.users.countDocuments({ role: "member" })

// 更新（Update）：updateOne、updateMany 与 findOneAndUpdate
rs0 [primary] shop> db.users.updateOne({ name: "Bob" }, { $set: { age: 25 } })
rs0 [primary] shop> db.users.updateMany({ age: { $gte: 30 } }, { $set: { tier: "senior" } })
rs0 [primary] shop> db.users.findOneAndUpdate({ name: "Charlie" }, { $inc: { age: 1 } }, { returnDocument: "after" })

// 删除（Delete）：deleteOne 与 deleteMany
rs0 [primary] shop> db.users.deleteOne({ name: "Bob" })
rs0 [primary] shop> db.users.deleteMany({ role: "guest" })

// 聚合管道与索引
rs0 [primary] shop> db.orders.aggregate([
...   { $match: { status: "paid" } },
...   { $group: { _id: "$userId", total: { $sum: "$amount" } } },
...   { $sort: { total: -1 } }
... ])
rs0 [primary] shop> db.users.createIndex({ name: 1 }, { unique: true })
rs0 [primary] shop> db.users.find({ name: "Alice" }).explain()
```

### 类 SQL 查询

在 Shell 中（或通过 `--eval` / 管道）可直接执行 `SELECT` 与 `EXPLAIN SELECT`。
完整语法矩阵、`NULL`/缺失字段与 `_id` 语义、JOIN/子查询限制以及不支持语法的替代写法请见
[SQL 支持矩阵](docs/sql-support.md)。条件表达式覆盖 `LIKE`/`ILIKE`/`NOT LIKE`（支持可选 `ESCAPE`）、`[NOT] IN`/`BETWEEN`
的 SQL 三值 `NULL` 语义、多列 `GROUP BY`/`HAVING`，以及同库等值 `INNER`/`LEFT JOIN`
（超出范围语法会给出带行列号的明确错误并指向支持矩阵）。

```sql
-- 基础条件过滤、排序与分页（编译为 Find，默认以对齐表格展示）
SELECT name, age, role FROM users
WHERE age >= 25 AND name LIKE 'A%'
ORDER BY age DESC LIMIT 10 OFFSET 0;

-- 分组聚合与 HAVING（编译为 Aggregation Pipeline）
SELECT dept, COUNT(*) AS cnt, SUM(salary) AS total, AVG(salary) AS avg_sal
FROM employees
WHERE active = true
GROUP BY dept
HAVING COUNT(*) >= 2
ORDER BY total DESC;

-- 关联查询（INNER JOIN / LEFT JOIN 编译为 $lookup + $unwind）
SELECT u.name, o.amount, o.status
FROM users u
LEFT JOIN orders o ON u._id = o.userId
WHERE u.role = 'member'
ORDER BY o.amount DESC;

-- CASE WHEN 条件表达式 + 日期/字符串标量函数 + 表达式分组
SELECT YEAR(createdAt) AS yr,
       UPPER(TRIM(dept)) AS udept,
       SUM(CASE WHEN status = 'paid' THEN amount ELSE 0 END) AS paid_total
FROM orders
WHERE LOWER(status) IN ('paid', 'pending')
GROUP BY yr, udept
ORDER BY yr DESC;

-- UNNEST 数组展开（编译为 $unwind，支持 LEFT JOIN、WITH ORDINALITY / WITH OFFSET）
SELECT o.id, item.sku, SUM(item.qty) AS total_qty
FROM orders o
CROSS JOIN UNNEST(o.items) AS item
GROUP BY o.id, item.sku;

-- CTE（WITH ... AS (...)）与子查询（FROM/JOIN 派生表、WHERE [NOT] IN (SELECT ...)）
WITH paid AS (SELECT userId, SUM(amount) AS total FROM orders WHERE status = 'paid' GROUP BY userId)
SELECT u.name, p.total
FROM users u
LEFT JOIN paid p ON u._id = p.userId
WHERE u._id IN (SELECT userId FROM paid WHERE total >= 100);

-- 预览生成的 MongoDB Find / Pipeline（在 --nodb 离线模式下也可用）
EXPLAIN SELECT dept, COUNT(*) AS cnt FROM employees GROUP BY dept;

-- EXPLAIN ANALYZE SELECT ... 会真正执行只读的 Find/聚合查询并返回 MongoDB executionStats。
-- EXPLAIN 只编译预览命令；EXPLAIN ANALYZE 则实际执行并报告 executionTimeMillis、
-- nReturned、totalDocsExamined、totalKeysExamined、indexUsed（未使用索引时为 COLLSCAN）
-- 与 planStages（IXSCAN/COLLSCAN/$lookup/$group 等）。检测到 COLLSCAN 且存在真实等值/范围
-- 过滤条件时，会向 stderr 输出一行索引建议（如 "hint: no index used; consider creating an
-- index on: age"）；错误与警告同样走 stderr。建议仅针对 AND 合取的真实等值/范围过滤条件，
-- 遇到 $or 时不会合并生成误导性的联合索引建议（advice 留空）。\format json 输出包含上述固定字段与 advice
-- 的单个 JSON 对象；\out 导出纯数据。UPDATE/DELETE/INSERT 及含 $out/$merge 的语句会明确
-- 报错并提示不支持。LIMIT 0 与普通 SQL 一样短路：Find 与聚合两条路径都使用
-- queryPlanner with zero execution stats（获取真实计划与索引信息，不扫描文档、
-- 不执行完整聚合），执行统计（耗时/返回/扫描/索引键数）均为 0，且不会向 MongoDB
-- 发送 find limit:0（MongoDB 会将其解释为不限制）。
-- --readonly 允许执行，--dry-run 下正常执行且退出码为 0（不产生写预览）。
EXPLAIN ANALYZE SELECT name, age FROM users WHERE age >= 25;

-- DML 写入与修改：INSERT（单/多行、嵌套字段、ObjectId/ISODate）、UPSERT（ON CONFLICT）、UPDATE（$set/$inc）、DELETE
INSERT INTO users (name, age, profile.city, createdAt)
VALUES ('Alice', 28, 'Beijing', ISODate('2026-01-02T03:04:05Z')),
       ('Bob', 24, 'Shanghai', ISODate());

-- 建议为冲突列建立唯一索引（多行 UPSERT 通过 bulkWrite 顺序执行，非单事务原子操作）
INSERT INTO users (_id, name, visits)
VALUES (1, 'Alice', 1)
ON CONFLICT (_id) DO UPDATE SET name = EXCLUDED.name, visits = visits + 1;

UPDATE users SET profile.city = 'Shenzhen', age = age + 1 WHERE name = 'Alice';

-- 按 ObjectId 类型的 _id 查询/更新（WHERE _id 中直接写 24 位十六进制字符串也会自动转换并在结果后给出告警提示）
SELECT * FROM users WHERE _id = ObjectId('656565656565656565656565');
UPDATE users SET role = 'admin' WHERE _id = ObjectId('656565656565656565656565');

-- SQL 写保护：不带 WHERE，或 WHERE 为固定恒真形式（TRUE、1、1=1 及其括号/AND 组合）的
-- UPDATE/DELETE 会被 WriteGuard 判定为破坏性操作：非 REPL 场景需加 --yes 执行或
-- --dry-run 预览；REPL 中会先确认（除非指定 --yes）。
DELETE FROM users WHERE age < 18;
DELETE FROM users;          -- 破坏性操作：需要 --yes（或 REPL 确认）
EXPLAIN DELETE FROM users;

-- 集合字段画像（DESCRIBE / DESC / \d）与索引查看（SHOW INDEXES）
-- 默认采样 100 条（显式 LIMIT 合法范围 1-10000）。集合总数来自 MongoDB
-- EstimatedDocumentCount，这是估算值而非精确计数：当估算 M <= N 时最多读取 N+1 条
-- 以确认是否耗尽（仅确认耗尽时标注 "(full scan)" 与精确总数；若估算偏低实际存在
-- N+1 条，则只分析前 N 条并标注 "(partial scan)"，且 "~M" 不低于 N）；当 M > N 时使用
-- $sample(size=N) 随机抽样。估算总数统一显示为 "~M"（如 Sampled 3 of ~250 documents）。
-- 最多展开两层嵌套（a -> a.b -> a.b.c），示例值截断至 80 字符，最多展示 200 个字段。
-- json/csv/tsv 或任意 \out 文件重定向时，采样元信息统一输出到 stderr，保持纯数据导出。
-- 裸 DESC/DESCRIBE（仅含尾随分号/空白/注释）会识别为缺少集合名的语法错误并附带
-- 行列号与修复提示；desc = 1、desc()、desc.x、var desc = 1、print(desc)、
-- db.desc.find() 等 JS 表达式仍按 JS 执行。SHOW INDEXES 对不存在的集合报错
-- Collection "<db>.<coll>" not found.（退出码 1，与 DESCRIBE 一致），集合存在但无索引
-- 时输出友好空结果（退出码 0）。SHOW INDEXES 的 JSON 输出保持列类型一致：
-- unique/sparse/hidden 为布尔值（未设置时 false），v/expireAfterSeconds 为数字或 null，
-- partialFilterExpression 为 JSON 对象或 null；table/csv/tsv 仍保持人类可读展示。
DESCRIBE users;
DESC orders LIMIT 500;
\d users 200;
SHOW INDEXES FROM users;
SHOW INDEXES ON orders;

-- 切换 SQL 输出格式（table / json / csv / tsv / markdown / vertical，支持 md / v 别名）与文件导出
\format csv
\out users.csv
SELECT name, dept FROM users ORDER BY _id;
\out
\format table

-- 开启或关闭命令执行耗时统计
\timing on
```

### 非交互式与脚本执行

```bash
# 执行单条或多条表达式后退出
mongo-go mydb --quiet --eval 'db.users.countDocuments({ active: true })'

# 输出 Extended JSON（relaxed 或 canonical）
mongo-go mydb --quiet --json=relaxed --eval 'db.users.find().limit(5)'

# 执行 JS 脚本文件
mongo-go mydb -f seed.js -f verify.js
mongo-go mydb migrate.js

# 通过管道输入命令
echo 'db.users.findOne()' | mongo-go mydb --quiet

# 执行初始化脚本（或 --eval）后，在同一连接、数据库上下文、JS 变量与会话设置
# （use db、\format、\timing、\limit）中进入交互式 REPL：
mongo-go mydb --shell init.js
mongo-go mydb --shell --eval 'use shop; var threshold = 10'

# 初始化脚本/eval 失败时会打印错误并以非零码退出，不进入 REPL；
# 非 TTY 输入（管道/重定向）带 --shell 时按非交互处理退出，不会挂起等待输入。
```

### 初始化脚本后进入 REPL（`--shell`）

- `--shell <script.js>` / `--shell -f script.js` / `--shell --eval '...'` 通过既有文件/eval 入口执行初始化输入，随后在**同一**会话、引擎、数据库上下文、JS 变量与会话设置（`use`、`\format`、`\timing`、`\limit`）中进入 REPL。
- 初始化阶段按普通非 REPL 脚本默认值执行：SQL `SELECT` 行数上限默认**不限行**（除非指定 `--max-rows` 或脚本内显式设置 `\limit`），与 `mongo-go init.js` 一致。脚本成功进入 REPL 时，仅当既未指定 `--max-rows`、脚本也未设置 `\limit` 时才套用交互默认 `maxRows=1000`；脚本内的 `\limit 7` 在 REPL 中继续保持为 `7`。
- 初始化脚本沿用非 REPL 的写保护规则（`--readonly` / `--dry-run` / `--yes`，退出码 `0/1/2/3/4`）。脚本执行失败会打印 `Error: ...` 并以非零码退出（普通错误 `1`，安全拒绝 `3`），**不进入 REPL**；脚本中 `quit(n)`/`exit(n)` 同样直接退出，不进入 REPL。
- 不带脚本/`--eval` 的 `--shell` 与普通交互模式完全一致。非 TTY 输入（管道/重定向）带 `--shell` 时不会进入 REPL 或等待输入：执行脚本/eval（无脚本时按非交互读取 stdin）后退出。

#### 初始化脚本中切换连接（`\connect`）

初始化脚本（`--shell init.js`、`--shell --eval "..."`）可在进入 REPL 前执行一次或多次 `\connect <mongodb-uri>`，启动参数为 `--nodb` 时同样可以接入真实连接：

```js
// init.js（多条 shell 元命令用分号分隔）
\connect mongodb://alice:secret@db-b.example.com:27017/shop;
\connect mongodb://bob:secret@db-c.example.com:27017/reporting;
use reporting;
```

```bash
mongo-go --shell init.js
mongo-go --nodb --shell --eval '\connect mongodb://localhost:27017/shop; use shop'
```

- **最终连接**：每次成功的 `\connect` 都先 ping 校验再原子替换并关闭旧连接、使旧游标/句柄失效。`A -> B -> C` 多次切换后 REPL 处于最后一次成功的 `C` 连接与库，切换前后的查询都作用于当前连接的真实目标。初始化阶段的 `\connect` 失败会打印脱敏的 `Error: ...`、以非零码（`1`）退出且不进入 REPL，不留半切换状态，也不泄漏未使用的连接。
- **banner 与提示符**：`--shell` 的 banner 在初始化完成、确定最终目标后只打印一次，展示**最终**连接摘要（host、库名、用户名可见，密码一律脱敏为 `***`），REPL 提示符显示最终库名。若最终连接与启动连接相同，不重复打印摘要。初始化脚本内容不会写入历史；进入 REPL 后的交互输入（包括 `\connect`）正常记录且密码脱敏。
- **清空上一条查询**：进入 REPL 时清空供 `\watch` 使用的“上一条查询”记录，因此不能直接 `\watch` 重放初始化脚本里的查询，必须先在新会话中重新执行只读查询。脚本中设置的 `\limit`、`\timing`、`\format`、`\pset`、`use` 等客户端偏好继续保留。
- **关闭遗留 `\out`**：若初始化脚本结束时仍有 `\out <文件>` 生效，进入 REPL 前会 flush 并关闭该导出文件（文件内容保留），在 stderr 给出简短提示（不污染 stdout），随后 REPL 输出恢复写到 stdout，不会继续写入该文件。
- **只读等安全策略与全局选项**：`--readonly`、`--dry-run` 跨初始化阶段的 `\connect` 持续生效（只读下初始化脚本写操作按既有非零码 `3` 退出且不进入 REPL；`--dry-run` 同理预览后以 `4` 退出且不进入 REPL）。`--no-history`、`--no-color`、`MONGO_GO_HISTORY` 等全局选项在组合场景继续生效。非 TTY 输入带 `--shell` 时仍只执行初始化后直接退出，不读取 stdin。
- **Tab 补全**：进入 REPL 后 Tab 补全的库/集合/字段/方法候选基于最终连接与当前库重建，不残留启动连接的目录缓存（沿用 30 秒 TTL 与 `use`/`\connect` 失效规则）。

### 输出分页（`PAGER` / `\pset pager`）

在 TTY 交互式 REPL 中，超过终端高度或宽度（短输出不会分页）的结果会交由分页器显示。非 TTY 输出、管道、重定向、脚本、`--eval`、`-f` 与非交互 stdin 会自动禁用分页，避免输出被吞或挂起；即使执行 `\pset pager on` 也不会绕过非 TTY/非交互保护。

```bash
# 环境变量（支持参数；按空白拆分，支持引号）
PAGER='less -SR' mongo-go mydb
```

- `PAGER` 未设置时默认使用 `less -SR`（`-S` 让宽表不折行，`-R` 保留默认彩色 REPL 输出中的 ANSI 颜色）；设置为空字符串（或 `off`/`none`/`false`）表示关闭分页并直出。非空值会按空白拆分为可执行文件及参数并直接调用（不经过 shell），因此 `PAGER='less -S'` 会以 `-S` 参数运行 `less`。
- `\pset` 或 `\pset pager` 查看当前分页状态。
- `\pset pager on|off` 开启/关闭自动分页；`\pset pager always` 总是分页；`\pset pager default` 恢复由 `PAGER` 得到的初始命令**与启用状态**（因此 `PAGER=""` 或 `PAGER=off` 时执行后仍为关闭）；`\pset pager <命令>` 指定命令及参数（例如 `\pset pager less -S`）。
- 用 `q` 退出 pager 后回到 REPL，变量、当前数据库以及会话设置（`\format`、`\timing`、`\limit` 等）均保持不变。
- `\out <文件>` 导出保持纯数据：不分页、不包含分页控制字符，也不会把状态文本混入文件。所有 `\format` 格式（`table`、`json`、`csv`、`tsv`、`markdown`、`vertical`）遵循同一规则：长/宽结果才分页，短结果直接输出。
- pager 命令不存在或异常退出时回退为直接输出，不丢数据、不崩溃。
- 分页阈值从 `LINES` / `COLUMNS` 读取终端尺寸；未设置或无效时回退为 24 行 × 80 列。

### REPL 历史持久化（`\history`）

交互式 REPL 的输入默认保存到 `~/.mongo-go_history`（可用 `MONGO_GO_HISTORY=<路径>` 覆盖）。只记录交互式 REPL 的输入：非 TTY stdin、管道、`--eval`、`-f`/脚本文件、位置脚本以及 `--shell` 初始化脚本都不会写入历史；进入 REPL 后的交互输入正常保存。

- **路径与权限**：父目录不存在时自动创建（权限 `0700`），历史文件权限 `0600`；文件不存在或为空可正常启动。
- **旧路径迁移**：默认路径由旧版 `~/.mongo_go_history` 变更为 `~/.mongo-go_history`。REPL 启动时若新路径文件不存在而旧路径存在，会读取旧文件、脱敏后按相同的 `0600`/上限/去重规则迁移到新路径，并脱敏重写旧文件（权限 `0600`，失败时删除）确保旧文件不残留明文凭据；若新路径已存在则绝不覆盖新历史，只清理旧文件中的凭据；显式设置的 `MONGO_GO_HISTORY` 不会混入旧路径数据。
- **上限与安全写入**：默认保留最近 `1000` 条（超出丢弃最旧），连续重复命令只记录一次。追加写入使用 `O_APPEND` 并 `fsync`，同时用锁串行化更新，两个 `mongo-go` 同时打开同一历史文件也不会互相截断或写坏；中途 Ctrl-C 或进程退出不损坏已有历史文件。
- **损坏与写失败降级**：启动时跳过损坏行（非法 UTF-8/乱码）和超长行（>64 KiB）并只给一次警告；文件无法读取时降级为空历史并给一次警告。写失败（只读目录、磁盘满、权限被拒）同样只提示一次并继续可用（保留内存历史）。`MONGO_GO_HISTORY` 指向不可写路径时按同样方式降级，不阻塞启动。
- **关闭方式**：`--no-history` 同时关闭持久历史文件的读取与写入（会话内内存历史仍可使用）。
- **命令与展示**：`\history [n]` 显示最近 `n` 条（默认 `20`），遵循 `\pset pager`，输出中的凭据保持脱敏。`\history clear` 清空内存与历史文件并给出提示。`\history` 已加入 `\?` 与 `help("shell")` 帮助；`\watch` 循环期间不会重复追加历史，`\out` 等元命令照常记录。
- **脱敏策略**：写入前与展示时统一复用 `\connect` 脱敏逻辑并替换为 `***`：MongoDB URI 中的用户信息与 `?password=` 查询参数、单行 `db.auth(...)`、`--password`/`-p` 值以及 `MONGO_GO_PASSWORD`。启动时会原子清理已有历史中的明文凭据（权限 `0600`），`\history` 输出同样保持脱敏。

### 外部编辑器（`\e`）

`\e` 在交互式 TTY REPL 中打开当前输入缓冲区到外部编辑器。如果当前处于多行续行状态（例如未闭合的括号或跨行 SQL），初始文件内容就是已累积的缓冲区文本。保存退出后，编辑结果会按一次普通 REPL 输入提交：沿用现有语句拆分、SQL/JS 模式判定、元命令处理与多行语句执行；完整输入提交后清空当前缓冲区与续行状态，而编辑结果末尾仍不完整时（例如未闭合的 JavaScript 代码块、未闭合引号、缺少结尾分号的多行 SQL）会保留在 REPL 续行缓冲区中（`... ` 提示符，或用 `\e` 再次编辑），而不是报语法错误并丢弃；密码类内容在写入历史前仍按规则脱敏；只读查询会更新供 `\watch` 重放的上一条查询记录。`\e` 命令本身不会单独记入历史，避免上箭头重复。带参数或多余内容（例如 `\e file.js`，保留给后续可能的功能）会给出用法错误且不启动编辑器。

- **编辑器选择**：优先级为 `$VISUAL`，其次 `$EDITOR`，最后是平台默认编辑器（Unix 类系统为 `vi`，Windows 为 `notepad`）。空字符串或纯空白视为未设置并继续下一个。选中的编辑器不可用时会报错并说明如何设置 `EDITOR`（例如 `export EDITOR="vim"` 或 `export EDITOR="code --wait"`），保留当前缓冲区并回到提示符，不会挂起。
- **参数与引号**：编辑器命令支持带参数（如 `code --wait`、`vim -f`），按空白拆分并支持单引号/双引号，在 Unix 与 Windows 上都直接 `exec` 而不经过 shell。编辑器复用用户终端的 stdin/stdout/stderr，并继承环境变量（`$TERM` 等保持不变）。启动前会退出 raw/raw-mode、恢复回显与信号处理；编辑器退出后恢复 REPL 输入状态，即使编辑器非零退出或崩溃也不会把终端留在异常状态。
- **临时文件**：使用 `os.CreateTemp` 建在系统临时目录，权限 `0600`，文件名可辨识（`mongo-go-edit-*.js` 或 `mongo-go-edit-*.sql`）。只写入当前缓冲区内容（不写日志、不进历史），无论编辑器成功、失败还是被 Ctrl-C 中止都会清理临时文件。回读上限为 1 MiB（1048576 字节），超限时拒绝执行并提示，不会卡死或耗尽内存。
- **取消与非零退出**：统一换行符（`\r\n`/`\r` 转为 `\n`）。内容为空或只有空白、以及编辑器删除文件都视为取消：不执行、不修改上一条查询记录。编辑器非零退出时打印 `Editor exited with status N; nothing executed.`，不执行、不更新历史或上一条查询记录，并保留原缓冲区内容便于重新编辑。
- **安全与输出**：`--readonly` 与 `--dry-run` 对 `\e` 编辑出的内容照常生效（不能成为绕过入口）；`\out` 激活期间允许 `\e`，执行输出按 `\out` 规则写入文件；密码类内容仍遵循脱敏。
- **非交互拒绝**：脚本、`--eval`、非 TTY stdin/管道以及 `--shell` 初始化脚本调用 `\e` 会明确报错并拒绝启动编辑器（脚本中按失败非零退出）。

### 实时查询监控（`\watch [interval] [count]`）

`\watch` 按固定间隔重放上一条只读查询，用于持续观察数据变化而无需重复输入。完整语法为 `\watch [--diff|--no-diff|--diff-only] [interval] [count]`，三个差异选项互斥、位置不限，重复选项或未知选项报用法错误；不带选项的原有 `\watch [interval] [count]` 保持向下兼容。`interval` 单位为秒（默认 `2`，支持 `0.5` 等小数，必须大于 `0`，且转换后的间隔至少为 `1ns`，避免近似 0 的间隔无等待刷屏）；`count` 为正整数。交互 TTY 下省略 `count` 会持续循环直到 Ctrl-C；而管道、重定向、脚本、`--eval`、`--shell` 初始化阶段**必须**显式给出 `count`，否则直接报错说明需要次数，避免无限循环挂住调用方。`0`、负数、非数字、`count` 为 0/负数/小数、重复/互斥/未知选项或多余参数会给出可操作错误并回到提示符（脚本/`--eval` 中非零退出）。

```sql
SELECT name, active FROM users WHERE active = true;
\watch 0.5 5     -- 每 0.5 秒执行一次，共 5 轮后自动返回
\watch --diff 0.5 5       -- 显式开启变化高亮（新增绿色 / 变更黄色）
\watch --diff-only 0.5 5  -- 仅显示新增/变更行与摘要
\watch --no-diff 2 5      -- 在 TTY 上强制纯输出
```

- **差异模式与 auto 规则**：差异高亮默认 `auto`，仅在交互 TTY（stdin 与 stdout 均为终端）、启用颜色（`--no-color`、`NO_COLOR` 会关闭）且 `\format` 为 `table` 或 `vertical` 时开启。非 TTY 输出（管道、重定向、脚本、`--eval`、`--shell` 初始化）、`--no-color`、`NO_COLOR` 以及机读格式 `json`/`csv`/`tsv`/`markdown` 下自动关闭并保持原有纯输出，不会给机读输出混入 ANSI 或额外文本。非 TTY 或机读格式下显式传入 `--diff`/`--diff-only` 会在循环开始前直接报可操作的错误并回到提示符（脚本/`--eval` 非零退出），不会静默忽略。`--no-diff` 始终强制关闭差异。
- **差异语义**：第一轮只建立唯一一份基线并展示完整结果，不做任何高亮；从第二轮起与上一轮比较。结果包含 `_id` 时按 `_id` 匹配，否则按整行内容哈希匹配（`EXPLAIN ANALYZE` 的结果行同样参与基线、差异与 `--diff-only`）；同一 `_id` 其他字段变化记为**变更**，新出现的行记为**新增**，上一轮有而本轮没有的记为**删除**。展示规则：`--diff`（以及 auto 命中时）显示本轮完整结果，新增行绿色、变更行黄色，末尾一行摘要 `Added X, Changed Y, Removed Z`，摘要后以简短列表列出被删除行的标识（`_id` 或整行，最多前 10 条，超出写 `... and N more`）。`--diff-only` 只显示新增和变更行及摘要，不显示未变化行；本轮无变化时仍打印头部并输出 `No changes.`，用于确认监控仍在运行。`vertical` 格式按字段行高亮变化的字段（新增行整行绿色），不破坏原有键值排版。
- **大小上限与截断**：基线只保留一份。达到上限（10,000 行或 8 MiB）时本轮回退为完整纯输出并只提示一次 `diff disabled: result too large`，随后本次监控循环持续禁用差异，避免无限占用内存。`\limit` 截断后的结果参与差异计算，与实际展示保持一致。
- **基线重置边界**：新查询开始监控、`\connect` 成功切换连接、单次查询失败结束循环、Ctrl-C 退出循环时都会清空基线；循环中每轮查询成功时，即便在分页器里按 `q` 跳过本轮显示，基线仍更新为本轮结果，避免下一轮漏报真实变化。
- **仅重放只读查询**：上一条语句必须是成功执行的只读查询：SQL `SELECT`、`find`/`findOne`/`aggregate`/`count`（`countDocuments`、`count`、`estimatedDocumentCount`）或 `EXPLAIN`。刚启动、上一条是元命令（如 `\format`、`use`）或上一条是写操作/DDL 时明确报错、不进入循环。`INSERT`/`UPDATE`/`DELETE`、DDL 及包含 `$out`/`$merge` 的聚合管道一律拒绝，提示 `\watch 只重放只读查询`。
- **重放查询文本本身**：每轮重新求值变量与当前库上下文；`\watch` 自身不覆盖“上一条查询”记录，因此连续输入 `\watch` 或修改间隔仍监控同一查询。
- **时序与中断**：首轮立即执行，之后每轮在上一次执行**完成后**等待 `interval`，不会并发重叠。等待或循环期间按 Ctrl-C 立即中断并回到提示符，不退出 shell，`db`、变量、`\limit`、`\timing` 等状态保持不变。
- **TTY 与非 TTY 输出**：交互 TTY（stdin 与 stdout 均为终端）下每轮清屏并打印头部（间隔、UTC 时间戳、单行查询文本），避免把旧结果误当成新结果。非 TTY（包括 stdout 被重定向）不清屏，每轮输出一行相同的头部加结果，并强制要求显式 `count`；给出 `count` 时执行完自动返回。
- **错误处理**：任意一轮查询失败都会把错误输出到 stderr 并结束循环（非 TTY 场景以非零码退出），不会继续刷错误日志。
- **格式与限制**：`\format`（`table`/`json`/`csv`/`tsv`/`markdown`/`vertical`）、`\limit`、`\timing` 每轮生效。`\format json` 模式下每轮结果前都有独立的一行 `[watch] ...` 头部，多轮输出由该头部行分隔，**不会**合并为一个 JSON 数组。
- **`\out` 与分页器**：`\out` 激活期间拒绝 `\watch`，请先用 `\out` 关闭导出。TTY 下每轮按当前 `PAGER`/`\pset pager` 设置分页：在分页器里按 `q` 只跳过本轮显示、循环继续；Ctrl-C 退出循环。非 TTY 照既有规则禁用分页，`\pset pager off` 时直接输出。

### 运行时切换连接（`\connect [<mongodb-uri>]`）

`\connect <mongodb-uri>` 可在不退出 Shell 的情况下运行时切换连接。仅接受 `mongodb://` 与 `mongodb+srv://` URI，并复用启动时同一套 URI 解析入口（URI 中的 `authSource`、`authMechanism`、`tls`/`tlsCAFile`、`directConnection`、`readPreference`、超时等选项照常生效）。`\connect` 不支持 profile/别名；如需 profile 请在启动时使用 `--profile`。CLI 的进程级超时与 TLS 文件/放宽校验参数仅在 URI 未显式指定 `tls`/`ssl` 时继承；URI 显式指定 `tls`/`ssl` 时所有 TLS 选项以 URI 为准（例如 `?tls=false` 会清空继承的 CA/证书/放宽校验配置，避免被启动期参数重新强制开启 TLS）。凭据始终来自 URI 并直接交给驱动，不经过 shell。

```sql
\connect mongodb://localhost:27017/shop
\connect mongodb://alice:secret@db.example.com:27017/shop?authSource=admin
\connect mongodb+srv://cluster.example.net/shop
\connect                 -- 打印当前连接摘要（密码脱敏），不建立新连接
```

- **无参数摘要**：`\connect` 打印当前 scheme、host:port、库名、用户名、脱敏后的密码（`***`）及脱敏 URI，**不会**新建连接或改变当前库。
- **默认库规则**：URI 未指定库时按启动规则落默认库 `test`，绝不继承旧连接的库名；URI 带 `/<db>` 时切换到该库。允许 `\connect` 当前同一 URI，会按相同规则幂等重连并执行同样的连接级清理。
- **原子切换与失败处理**：先建立新连接并完成 ping（受 `--connect-timeout` / 驱动选主超时约束），成功后才替换会话并关闭旧连接。任何失败（URI 非法、认证失败、超时、DNS 等）都保持旧连接、当前库、JS 变量以及 `\format`/`\limit`/`\timing`/`\pset` 设置原样不变；错误输出到 stderr 并回到提示符。脚本、`--eval`、`--shell` 初始化中失败会以非零码退出并中止后续语句。连接过程中 Ctrl-C 只取消本次切换，旧连接保持可用，不会出现“旧连接已关、新连接未就绪”的半切换状态。
- **`\out` 保护**：`\out` 激活期间拒绝 `\connect`（与 `\watch` 一致），请先用 `\out` 关闭导出。
- **连接级状态重置范围**：切换成功后清空“上一条查询”记录（避免 `\watch` 把旧连接上的查询重放到新库），关闭旧连接上的游标；旧游标及旧 `db.getMongo()` / `db` / collection 句柄再次调用会抛出明确的 `connection switched/closed (连接已切换/已关闭)` 错误，而不是挂起或返回脏数据。普通 JS 变量按值保留，`\limit`/`\timing`/`\format`/`\pset` 等客户端偏好保留。切换成功后 REPL 提示符同步更新连接/库信息。
- **安全开关绑定进程**：`--readonly`、`--dry-run`、`--yes` 等进程级安全策略跨 `\connect` 持续生效（切换后写操作仍被 `--readonly` 拒绝、`--dry-run` 仍只预览）；`--nodb` 启动后可用 `\connect <uri>` 接入真实连接，接入后行为与正常连接一致。切换安全模式必须重启进程。
- **凭据脱敏与历史策略**：密码不会出现在 stdout、stderr、错误信息、连接摘要或提示符中。包含凭证的 `\connect` 命令在 REPL 历史中**脱敏保存**（例如 `mongodb://user:***@host/db`），启动时也会按同样规则清理已有历史中的凭据。

## 任务指南

按常见运维/开发任务整理的步骤化指南，命令可直接复制：

- [慢查询排查](docs/guides/zh/slow-query.md) — `EXPLAIN ANALYZE SELECT` 各列含义、`\format json` 字段、`COLLSCAN` 索引建议与 `\watch --diff`。
- [持续观察（`\watch`）](docs/guides/zh/watch.md) — 间隔/次数语法、TTY 差异高亮与 `--diff-only`、非 TTY 次数、`\out` 导出与机读格式。
- [初始化脚本与自动化](docs/guides/zh/init-automation.md) — `--shell init.js` 与 `--eval` 差异、失败退出码、初始化 `\connect`、遗留 `\out`、`--readonly` 与 `--no-history`。
- [多环境切换（`\connect`）](docs/guides/zh/connect.md) — 运行时 URI 切换、失败保留旧连接、TLS 以 URI 为准、凭据脱敏与 `\watch` 重置。
- [SQL 模式上手与迁移](docs/guides/zh/sql-migration.md) — mysql/psql 风格查询、三值 `NULL` 语义、等值 `JOIN` 限制、不支持语法与 [SQL 支持矩阵](docs/sql-support.md)。
- [REPL 效率](docs/guides/zh/repl-efficiency.md) — Tab 补全范围/缓存/采样、history、`\e`、`\hints`、`\?` 与 [mongosh 兼容性差异](docs/mongosh-compat.md)。
- [Shell 补全安装与排查](docs/guides/zh/shell-completion.md) — `mongo-go completion bash|zsh|fish` 临时/持久安装、外层与 REPL 补全区别、常见不生效排查。

English guides: [Task Guides](README.md#task-guides).

## 常用命令行参数

| 参数 | 说明 | 默认值 |
| --- | --- | --- |
| `--host` | MongoDB 服务器地址 | `localhost` |
| `--port` | MongoDB 端口 | `27017` |
| `-u, --username` | 认证用户名 | |
| `-p, --password` | 认证密码（`-p <值>` / `--password=<值>` 显式指定；裸 `-p` 交互提示，非 TTY 下直接退出码 1 且不回退 `MONGO_GO_PASSWORD`；未指定密码来源时回退 `MONGO_GO_PASSWORD`） | |
| `--authenticationDatabase` | 认证库（`authSource`） | 指定 `-u` 时默认 `admin` |
| `--authenticationMechanism` | 认证机制（`SCRAM-SHA-256`、`SCRAM-SHA-1`、`X509` 等） | |
| `--directConnection` | 强制直连单节点 | 单节点 seed 时默认 `true` |
| `--tls` | 启用 TLS 加密连接 | `false` |
| `--tlsCAFile` | CA 证书路径 | |
| `--tlsCertificateKeyFile` | 客户端 PEM 证书/密钥路径 | |
| `--tlsAllowInvalidCertificates` | 跳过服务端证书校验 | `false` |
| `--tlsAllowInvalidHostnames` | 跳过服务端主机名校验 | `false` |
| `--eval` | 执行 JS 表达式并退出（可重复指定） | |
| `-f, --file` | 执行 JS 脚本文件（可重复指定） | |
| `--shell` | 先执行 `--eval` / 脚本文件，再在同一连接与上下文中进入交互式 REPL；脚本失败以非零码退出且不进入 REPL；非 TTY 输入按非交互处理且不会挂起 | `false` |
| `--quiet` | 静默模式，不打印启动横幅 | `false` |
| `--nodb` | 不连接数据库直接启动 Shell | `false` |
| `--json[=mode]` | 以 Extended JSON 输出（`relaxed` 或 `canonical`） | |
| `--no-color` | 禁用输出与 REPL 语法高亮的 ANSI 彩色（也支持 `NO_COLOR` 环境变量） | `false` |
| `--profile` | 从已保存的连接配置（profile）加载连接参数（密码通过 `MONGO_GO_PASSWORD` 或 `-p` 提供） | |
| `--save-profile` | 将当前连接参数保存为指定名称的 profile 后退出（绝不保存明文密码） | |
| `--list-profiles` | 列出所有已保存的 profile（密码自动脱敏）后退出 | |
| `--delete-profile` | 删除指定的 profile 后退出 | |
| `--config` | 指定 profile 配置文件路径（也支持 `MONGO_GO_CONFIG` 环境变量） | `~/.mongo-go/profiles.json` |
| `--timeout` | 单次数据库操作默认超时时间 | `30s` |
| `--connect-timeout` | 初始连接与选主超时时间 | `10s` |
| `--slow-query` | 慢查询告警阈值（如 `500ms`、`1s`，超出后输出耗时告警） | `0`（关闭） |
| `--max-rows` | 无 `LIMIT` 的 SQL `SELECT` 默认最大返回行数（`0` 表示不限制，交互模式下配合 `\limit` 与 `it` 分页） | `1000`（交互模式）/ `0`（非交互模式） |
| `--readonly` | 客户端拦截全部写操作（读查询仍执行），优先级高于 `--dry-run` 与 `--yes` | `false` |
| `--dry-run` | 仅在 stderr 预览写操作而不执行，读查询正常运行 | `false` |
| `-y, --yes` | 非交互模式下确认破坏性操作，并跳过 REPL 交互确认 | `false` |
| `-v, --version` | 显示版本信息 | |
| `-h, --help` | 显示帮助信息 | |

### Shell 补全（外层命令行参数）

`mongo-go completion bash|zsh|fish` 只把**外层 shell 命令行**的补全脚本输出到 stdout，退出码为 `0`。命令可完全离线使用：不解析或连接 MongoDB，不读取 URI 或环境中的连接参数，不加载 profile，不打印启动 banner，也不需要 `--nodb`；相同参数重复执行输出一致。缺少 shell 名或传入不支持的 shell（如 `powershell`、`fishh`）属于用法错误：错误信息写入 stderr，退出码非零（`2`），stdout 保持为空。该命令绝不自动修改 `~/.bashrc`、`~/.zshrc` 或 fish 配置，不定义覆盖 `mongo-go` 行为的函数/别名，也不会触发交互模式、分页器或 `--shell` 副作用。

生成的补全脚本覆盖 `--help` 中列出的全部顶层 flag（含短参数），同时支持 `--flag=value` 与 `--flag value` 两种写法；静态可确定的枚举值直接补全（`--json relaxed|canonical`、`--authenticationMechanism ...`），文件/路径类参数使用文件补全（`--tlsCAFile`、`--tlsCertificateKeyFile`、`-f`/`--file`、`--config`），并补全 `completion bash|zsh|fish`。首个位置参数补全 `.js`/`.sql` 文件以及 `mongodb://`、`mongodb+srv://` 和 `completion`，后续位置参数做文件补全，不猜测主机名或数据库名。flag 候选与 `--help` 使用同一份定义生成，新增 flag 不会漂移漏掉。

外层补全与 REPL 内置的 Tab 补全/语法高亮（命令、数据库、集合、JS/SQL 方法）相互独立，后者行为保持不变；补全脚本只作用于在交互式 shell 中输入 `mongo-go` 命令行参数。

Bash 安装示例：

```bash
# 当前 shell 立即生效
source <(mongo-go completion bash)

# 或写入 bash 补全目录持久生效
mkdir -p ~/.local/share/bash-completion/completions
mongo-go completion bash > ~/.local/share/bash-completion/completions/mongo-go
# macOS Homebrew 示例：
# mongo-go completion bash > "$(brew --prefix)/etc/bash_completion.d/mongo-go"
```

Zsh 安装示例：

```zsh
# 当前 shell 立即生效（先初始化 compinit）
autoload -Uz compinit && compinit
source <(mongo-go completion zsh)

# 或以 _mongo-go 为名写入 $fpath 中的补全目录持久生效
mkdir -p ~/.zsh/completions
mongo-go completion zsh > ~/.zsh/completions/_mongo-go
# 在 ~/.zshrc 的 compinit 之前加入一次：
# fpath=(~/.zsh/completions $fpath)
# autoload -Uz compinit && compinit
```

Fish 安装示例：

```fish
# 当前 shell 立即生效
mongo-go completion fish | source

# 或写入 fish 补全目录持久生效
mkdir -p ~/.config/fish/completions
mongo-go completion fish > ~/.config/fish/completions/mongo-go.fish
```

### REPL 内 Tab 补全（交互提示符）

REPL 内 Tab 补全在交互式 REPL 提示符按 `Tab` 时触发（仅在 TTY 下启用），可补全：

- **元命令**：行首补全 `\connect`、`\watch`、`\history`、`\pset`、`\format`、`\out`、`\limit`、`\timing`、`\e`、`\?`、`\d`、`\o`、`\sql`，以及已知参数值（`\format table/json/csv/tsv/markdown/vertical`、`\watch --diff/--no-diff/--diff-only`、`\pset pager on/off/always/default`、`\history clear`、`\timing on/off`、`\limit`）。
- **SQL 模式**：关键字大小写不敏感匹配并补全为大写（`SELECT`、`FROM`、`WHERE`、`JOIN` 等），`FROM`/`JOIN`/`INTO`/`UPDATE` 后补集合名，能确定所属集合时补字段名（含 `alias.field` 限定形式）。
- **JS 模式**：`db.` 后补当前库集合名，`db.<集合>.` 后补方法名（`find`、`findOne`、`aggregate`、`insertOne`、`countDocuments` 等），`use ` 后补库名，`show ` 后补 `dbs`/`collections` 等目标，以及当前会话 JS 变量名。

目录元数据来自只读目录查询（`listDatabases`、`listCollections`、`listIndexes`）以及仅在索引信息不足时才进行的有限只读字段名采样。字段名补全优先使用 `listIndexes` 的索引键；索引不足时，每个集合在每个 30 秒缓存周期内最多采样一次，最多 20 条文档并带 `maxTimeMS`（不超过补全 200ms 预算），只提取字段名后立即丢弃内容（不缓存文档本体、不打日志、不参与展示；跳过 `system.*` 集合）。采样为只读操作（`--readonly` 下正常可用），不执行用户查询、不产生任何写操作；超时、失败或预算不足时静默降级为不补字段名，不影响静态候选与其他补全。补全不会执行当前行，也不会写库。候选与错误信息不包含密码或 URI 凭据；`\connect` 行上的补全不触发任何查询，也不会连接新服务器或借用旧连接猜测新目标。

元数据默认缓存 30 秒。`use` 或 `\connect` 成功会立即失效缓存并按新库/新连接重建，`\connect` 失败则保留旧缓存，切换连接后绝不会拿旧库候选去补新库。目录查询有 200ms 超时上限：超时或查询失败时静默降级为只补静态候选（元命令、关键字、方法名、变量），不会在终端刷错误；同一候选数据集的并发查询会合并为一次。

唯一候选直接补全到行内；多候选时补全公共前缀并列出确定性排序的候选列表（前缀匹配优先，其次字母序；集合名保持原大小写；含空格或特殊字符的名称按当前语法加引号/转义），展示数量限制为 50 条并附带剩余数量提示。`Tab` 不执行当前行、不插入换行，空行无动作，多行续行输入不会被破坏。补全仅在交互式 REPL 提示符由 `Tab` 触发：非 TTY 输入、管道、脚本、`--eval`、`--shell` 初始化脚本、分页器和 `\watch` 运行期间均不会触发。该能力与 `mongo-go completion bash|zsh|fish` 外层 shell 补全相互独立，后者只补全启动 `mongo-go` 之前的命令行参数。

## 写保护（`WriteGuard`）

所有写保护统一由单一判定点 `WriteGuard.Check(op, policy)` 决定；策略挂在会话/引擎层，跨 `db.getSiblingDB(...)`、`use` 与重连持续生效：

- **优先级**：`--readonly` > `--dry-run` > 破坏性确认（`--yes` / REPL）> 执行。
- **`--readonly`**（仅为客户端保护，不替代服务端只读账号）：所有写入、破坏性操作与未知服务端命令均被拒绝，stderr 包含 `write blocked by --readonly`，退出码 `3`；`--yes` 与 `--dry-run` 均无效。只读查询正常执行。
- **`--dry-run`**：只读查询正常执行；每条被拦截的写操作向 **stderr** 输出 `[dry-run] NOT EXECUTED: <操作摘要>` 及紧随其后的 `DRY-RUN: nothing executed`（stdout 永远只保留读查询数据）。JS 写方法返回 `{acknowledged:false, dryRun:true}`；被跳过的聚合 `$out`/`$merge` 结果同样支持 `toArray()`（返回 `[]`）与 `hasNext()`（返回 `false`），因此 `db.c.aggregate([{$out:"bak"}]).toArray()` 不会抛 `TypeError`。SQL DML 预览包含编译后的命令与 `(matched: N)` 行数估算（沿用 `--timeout`，超时/失败输出 `matched: unavailable (timeout)`）。未知服务端命令在 `--dry-run` 下同样拒绝（退出码 `3`），`--yes` 不能绕过 `--dry-run`。
- **破坏性确认**：仅交互式 REPL 会话弹出确认（stderr 输出 `WARNING: this will DELETE ALL DOCUMENTS in "<db>.<coll>". Continue? [y/N]: `，无时间戳）；仅 `y`/`yes`（不区分大小写）执行，其他输入/空输入/EOF 输出 `Cancelled: no changes were made.` 且零改动。非 REPL 场景（`-f`、`--eval`、位置脚本、stdin/管道）一律不弹确认——即使 stdin 是终端——破坏性操作无 `--yes` 时直接拒绝并返回退出码 `3`。`--yes` 只跳过确认：既不覆盖 `--readonly`，也不让 `--dry-run` 执行。被拒绝的操作本身不产生改动，但同一运行中此前已执行的语句不会回滚；只有 `--dry-run` 保证全程零改动。
- **服务端命令只读白名单（fail closed）**：放行 `find`、`count`、`distinct`、`explain`（递归校验内部命令）、`aggregate`（递归扫描 pipeline 及 `$unionWith`，无 `$out`/`$merge`）、`mapReduce`（仅文档形式 `out:{inline:<truthy>}` 且不含其他键时为只读；字符串 `out`（含 `"inline"`）代表目标集合名，归 Write）、`listDatabases`、`listCollections`、`listIndexes`、`dbStats`、`collStats`、`dataSize`、`buildInfo`、`hello`、`isMaster`、`ping`、`serverStatus`、`hostInfo`、`replSetGetStatus`、`replSetGetConfig`、`currentOp`、`connectionStatus`、`getParameter`、`getLog`、`getCmdLineOpts`、`usersInfo`、`rolesInfo`、`getMore`、`killCursors` 等；已知写入命令归 Write；`drop`、`dropDatabase`、`dropIndexes`（全删）、含 `$out` 的 `aggregate` 归 Destructive；未知命令归 Unknown，在 `--readonly` 与 `--dry-run` 下拒绝。
- **破坏性操作精确清单**：无参/`undefined`/`{}` 过滤的 `deleteMany`、`updateMany`、`remove`、`update(..., {multi:true})`；空过滤的 `findOneAndDelete`、`findOneAndUpdate`、`findOneAndReplace`；`bulkWrite` 及 `initializeOrderedBulkOp`/`initializeUnorderedBulkOp` `.execute()` 中含空过滤多文档 `deleteMany`/`updateMany`/`remove`/`update` 操作；`drop()`、`dropDatabase()`、`dropIndexes()` / `dropIndexes("*")`；聚合 `$out`（含 `$unionWith` 子管道）；SQL 无 `WHERE` 或恒真 `WHERE`（`TRUE`、`1`、`1=1` 及其括号/`AND` 组合）。普通写入（`insert*`、`save`、`updateOne`、`replaceOne`、`deleteOne`、带过滤的多文档写删、`$merge`、`createIndex(es)`、`dropIndex(name)`、`renameCollection`、`createView`、`createCollection`、`createUser`/`dropUser`、`setProfilingLevel`、`killOp`、SQL `INSERT`/UPSERT 与带过滤的 `UPDATE`/`DELETE`）不触发确认，但仍受 `--readonly`/`--dry-run` 约束。
- **SQL 迁移说明**：旧版“无 `WHERE` 直接报错”的硬阻断已移除；无 `WHERE` 的 `UPDATE`/`DELETE` 编译为空 filter 并交由 WriteGuard 按破坏性处理，非交互脚本请加 `--yes`（或 REPL 中确认），亦可用 `--dry-run` 预览。`_id != null`、`a = a`、`1 OR 0` 等非恒真条件仍归普通写入。
- **退出码规范**：`0` 成功（含 `--dry-run` 全程无写预览）；`1` 查询/语法/运行时/未知 help 主题/缺密码错误，或 `DESCRIBE`/`SHOW INDEXES` 针对不存在的集合；`2` 命令行参数或用法错误；`3` 安全拒绝（`--readonly`、`--dry-run` 未知命令、非 REPL 破坏性操作缺 `--yes`）；`4` `--dry-run` 至少预览过一次写操作。非交互 JS 即使通过 `try/catch` 捕获 `SecurityError`，进程最终仍返回 `3`（若仅发生 dry-run 预览则为 `4`）。REPL 内单条命令失败或取消不改变进程退出码。

## 认证、Profile 与凭据安全

密码来源按以下四级优先级解析：

1. 显式 `-p <值>` / `--password=<值>`
2. 裸 `-p`（明确要求交互提示输入密码）
3. `MONGO_GO_PASSWORD` 环境变量（加载 profile 或指定用户名需要密码时生效）
4. TTY 交互提示输入；非 TTY 环境下在发起连接前直接报错并返回退出码 `1`

裸 `-p`（第 2 级）明确要求交互式输入密码：在非 TTY 环境下直接报错并返回退出码 `1`，**不会**回退使用 `MONGO_GO_PASSWORD`。

Profile 不保存明文密码：`--save-profile` 会移除 profile 中的明文 `password` 字段与 URI 密码；仅在确实传入/剥离了密码时才在 stderr 提示使用 `MONGO_GO_PASSWORD` 或下次连接传 `-p`。旧的含明文密码 profile 仍可正常加载使用，但会向 stderr 输出一次性安全警告；重新 `--save-profile` 保存即去除明文密码。凭据脱敏（`***`）覆盖连接 URI、单行 `db.auth("u","p")` 调用（含字符串机制形式 `db.auth("u","p","SCRAM-SHA-256")`，以及 `db.getSiblingDB("admin").auth(...)` / `connect(...).auth(...)`）、profile 列表、启动横幅与驱动/服务端报错。第三参为对象的单行 `db.auth("u","p",{mechanism:...})` 与跨行 `.auth(` 调用尚未覆盖（见「已知边界」）。启动时（需要时）会将已有的 `~/.mongo-go_history`（或 `MONGO_GO_HISTORY` 指定路径）原子重写并脱敏（权限 `0600`），且每条 REPL 命令写入历史前都会先脱敏，覆盖 URI 用户信息、`?password=` 查询参数、`db.auth(...)`、`--password`/`-p` 与 `MONGO_GO_PASSWORD`。历史目录/文件权限（`0700`/`0600`）、1000 条上限、连续去重、`--no-history` 与 `\history` 行为详见 [REPL 历史持久化](#repl-历史持久化history)。历史脱敏按单行处理。

> `-p` 参数说明：`-p` 后紧跟非 flag 参数会被视为密码值（`-p <值>`）。如果同时要传脚本路径或位置参数，请用 `--` 分隔（例如 `mongo-go -u alice -p secret -- script.js`）；不带值的裸 `-p` 会交互提示输入密码。

## 帮助与错误引导

- `help()` 输出总览；`help("<topic>")`（不区分大小写，也支持 `help <topic>`）输出对应主题的简明说明与示例，支持 `sql`、`find`、`format`、`crud`、`index`、`describe`、`cluster`、`connect`、`watch`、`shell`、`pset`。未知主题在 stderr 输出 `Error: unknown help topic "<topic>"` 及稳定排序的可用主题列表（非交互退出码 `1`，REPL 回到提示符继续）。
- SQL 词法/语法错误统一输出 `Error: SQL syntax error at line L, column C: ...`，附带 `near:` 片段与 `hint:` 修复建议（包含关键字拼写纠错，如 `FORM → FROM`）。`-f` 文件与 stdin 使用整个文件/流的绝对行列号（多语句切分后叠加每条语句起始偏移），`--eval` 与 REPL 从当前字符串/语句块的 `1:1` 起算。完整支持范围、NULL/`_id` 语义、JOIN 限制与替代写法详见 [SQL 支持矩阵](docs/sql-support.md)（也可在 Shell 中执行 `help("sql")`）。
- 未知 JS 方法会给出拼写纠错候选（如 `Did you mean findOne?`）、对暂不支持的高频 `mongosh` API（change stream/watch、session/事务、GridFS、Node.js 运行时全局对象、`rs.*`/`sh.*` 管理操作）明确提示“暂不支持”及替代方案，或给出候选方法与 `db.runCommand(...)` 提示。调用已知不支持的 mongosh 专属入口时，统一在 stderr 输出一句可操作提示并指向 [docs/mongosh-compat.md](docs/mongosh-compat.md)，非交互脚本仍按非零退出码失败，stdout 保持纯数据。`db.users.x = 1`、`typeof db.users.nonExistent` 等自定义属性保持正常 JS 语义。

## 已知边界

- **凭据脱敏**：单行 `db.auth("u","p")` 与 `db.auth("u","p","SCRAM-SHA-256")`（第三参为字符串机制）已脱敏，但第三参为对象的 `db.auth("u","p",{ mechanism: "SCRAM-SHA-256" })` 以及跨行拆分的 `.auth(` 调用尚未覆盖；请避免将这类调用写入持久历史，或改用环境变量传递凭据。
- **独立 `desc` 标识符**：裸 `desc` 语句（或独占一行的 JS 变量 `desc`）会被解析为 `DESC` 查看命令并报缺少集合名的语法错误。查看集合请用 `DESCRIBE <coll>`，JS 变量请换名；`desc = 1`、`desc()`、`desc.x`、`var desc = 1`、`print(desc)`、`db.desc.find()` 等表达式仍按 JavaScript 执行。
- **破坏性确认覆盖范围**：空过滤的 `findOneAndDelete` / `findOneAndUpdate` / `findOneAndReplace` 触发确认；`$merge` **不**触发确认（按普通写入处理）；聚合 `$out` **会**触发确认。`deleteOne`、`updateOne`、`replaceOne`（即使过滤为空）、`dropIndex(name)`、`renameCollection`、`createIndex` 都是普通写入，不触发确认。
- **mongosh 兼容范围**：已支持 API、已知不支持特性（session/事务、change stream、GridFS、Node.js 运行时 API、分片/副本集管理辅助命令）及替代写法详见 [mongosh 兼容性差异说明](docs/mongosh-compat.md)。上述兼容 API 在 REPL、`--eval`、脚本文件、`--shell` 四种入口下行为一致。
- **拒绝不回滚**：只有 `--dry-run` 保证全程零改动。被拒绝的操作本身不会产生改动，但同一脚本/会话中此前已执行的语句不会回滚。
- **`--readonly` 只是客户端拦截**：它是会话级白名单保护（含 `explain`/`aggregate`/`mapReduce` 递归判定），不替代服务端只读 MongoDB 账号。`runCommand`/`adminCommand` 采用 fail-closed 只读白名单；`mapReduce` 仅文档形式 `out: {inline: <truthy>}` 且无其他键时为只读，字符串 `out`（包括代表集合名的 `"inline"`）一律按写处理。
- **确认仅限 REPL**：只有交互式 REPL 才会弹出确认；`-f`、`--eval`、位置脚本、stdin 与管道始终按非 REPL 规则处理（破坏性操作需要 `--yes`），即使 stdin 是终端。非交互 JS 即使通过 `try/catch` 捕获 `SecurityError`，进程退出码仍为 `3`。

## 目录结构

```text
mongo-go/
├── cmd/mongo-go/       # CLI 主入口
├── internal/
│   ├── bsonconv/       # JS 与 BSON 双向转换及 BSON 辅助函数
│   ├── client/         # MongoDB Driver v2 会话、TLS、认证与提示符状态
│   ├── completion/     # 外层 shell 补全脚本生成器（bash/zsh/fish）
│   ├── config/         # 兼容 mongosh 的参数与 URI 解析
│   ├── engine/         # Goja JS 引擎、Shell 预处理器及 db/collection/cursor/rs/sh 实现
│   ├── output/         # 彩色 Pretty 输出、Extended JSON 与 ASCII 表格格式化
│   ├── repl/           # Readline 交互层、多行续行与 Tab 补全
│   └── sql/            # 零依赖 SQL 词法/语法解析器与 MongoDB 编译器
├── Makefile
└── PLAN.md
```

## 参与贡献

欢迎提交 Issue 或 Pull Request！详情请参阅 [CONTRIBUTING.md](CONTRIBUTING.md)。

## 开源协议

本项目基于 [MIT License](LICENSE) 开源。
