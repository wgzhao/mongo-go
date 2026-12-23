<div align="center">

# mongo-go

[![badge](https://github.com/wgzhao/mongo-go/actions/workflows/ci.yml/badge.svg)](https://github.com/wgzhao/mongo-go/actions/workflows/ci.yml)
[![GitHub Downloads](https://img.shields.io/github/downloads/wgzhao/mongo-go/total?logo=github)](https://github.com/wgzhao/mongo-go/releases)
[![badge](https://img.shields.io/badge/Go-1.24%2B-00ADD8?logo=go&logoColor=white)](https://go.dev/)
[![Go Reference](https://pkg.go.dev/badge/github.com/wgzhao/mongo-go/mongosql.svg)](https://pkg.go.dev/github.com/wgzhao/mongo-go/mongosql)
[![badge](https://img.shields.io/badge/MongoDB-7%20%7C%208%20Tested-47A248?logo=mongodb&logoColor=white)](https://www.mongodb.com/)
[![badge](https://img.shields.io/badge/CGO-0%20Static%20Binary-2EA44F)](#安装)
[![badge](https://img.shields.io/badge/License-MIT-blue.svg)](LICENSE)
[![badge](https://img.shields.io/badge/SQL%20Playground-Live%20WASM-10B981?logo=webassembly&logoColor=white)](https://wgzhao.github.io/mongo-go/#playground)

**纯 Go、零 CGO 单二进制 MongoDB Shell —— 轻量替代 Node.js 版 `mongosh`，内置类 SQL 查询引擎。**

[English](README.md) | [简体中文](README_zh.md)

![mongo-go SQL 查询演示](site/assets/demo.gif)

</div>

## 为什么选择 mongo-go？

官方 `mongosh` 内嵌完整 Node.js 运行时，在精简 Linux 容器、Kubernetes 调试 Pod、CI Runner 与离线堡垒机上体积大、部署繁琐且冷启动慢。

**mongo-go** 基于 `mongo-driver/v2` 与纯 Go JS 引擎 `goja` 构建，编译为**单个约 17 MB 的零 CGO 静态二进制**。丢到任意 Linux、macOS 或 Windows 环境即可毫秒级启动，同时支持 `mongosh` JS 语法与标准类 SQL 查询（`SELECT` / `GROUP BY` / `JOIN` / `EXPLAIN ANALYZE`）。

| 对比维度 | `mongo-go` | 官方 `mongosh` |
| --- | --- | --- |
| **运行时与分发** | 单文件静态二进制（约 17 MB，零 CGO） | 内嵌 Node.js + V8 运行时 |
| **冷启动速度** | 毫秒级即时启动 | 存在 Node.js 冷启动开销 |
| **容器与堡垒机部署** | 复制单文件即可运行（适配 `alpine`/`scratch`） | 镜像层大或需安装完整依赖包 |
| **查询语言** | 兼容 `mongosh` JS（`goja`）+ 内置类 SQL 引擎 | 完整 JavaScript / `mongosh` API |
| **版本兼容** | 支持 MongoDB 4.0+（CI 覆盖 MongoDB 7 & 8 副本集） | MongoDB 4.0+（官方全量特性矩阵） |

## 核心亮点

- **`mongosh` 兼容 JS**：支持 `db.<coll>` CRUD、聚合、索引、`rs.*`/`sh.*` 以及 `ObjectId`、`ISODate`、`Decimal128`、`Long`、`UUID`、`EJSON` 等 BSON 辅助函数。
- **内置类 SQL 引擎**：支持 `SELECT`、`WITH` CTE、`JOIN`、`UNNEST`、`INSERT`/`ON CONFLICT`、`UPDATE`、`DELETE`、`EXPLAIN ANALYZE`、`DESCRIBE`、`SHOW INDEXES`，以及 `table`/`json`/`csv`/`tsv`/`markdown`/`vertical` 输出（`\format`）与文件导出（`\out`）。
- **现代化交互式 REPL**：JS/SQL 实时高亮、上下文 Tab 补全、脱敏历史（`\history`）、外部编辑器（`\e`）、TTY 分页器（`\pset pager`）、变化高亮轮询（`\watch --diff`）与运行时切换连接（`\connect`）。
- **写保护与认证**：会话级 `--readonly` / `--dry-run` 拦截预览、破坏性操作确认（非交互 `--yes`）、明确退出码（`0/1/2/3/4`）以及连接 Profile（`--profile`，可选本机绑定加密 `--save-password`）。
- **自动化友好**：支持 `--eval`、`-f script.js`、`--shell init.js`、stdin 管道、Extended JSON（`--json`）及离线 `completion bash|zsh|fish`。

## 安装

### 下载预编译二进制（推荐）

前往 [GitHub Releases](https://github.com/wgzhao/mongo-go/releases) 下载对应平台静态压缩包（`linux/amd64`、`linux/arm64`、`darwin/amd64`、`darwin/arm64`、`windows/amd64`），解压并将 `mongo-go` 放入 `PATH`：

```bash
# Linux（Debian / Ubuntu）
sudo apt install ./mongo-go_0.9.0_amd64.deb

# Linux（RHEL / CentOS / Fedora）
sudo dnf install ./mongo-go-0.9.0-1.x86_64.rpm

# Linux / macOS 压缩包（按需替换版本号、系统与架构）
tar -xzf mongo-go_v0.9.0_linux_amd64.tar.gz
sudo mv mongo-go /usr/local/bin/
mongo-go --version
```

```powershell
# Windows (PowerShell)
Expand-Archive -Path .\mongo-go_v0.9.0_windows_amd64.zip -DestinationPath .\mongo-go
$env:Path += ";$PWD\mongo-go"
mongo-go.exe --version
```

可选使用 `checksums.txt` 做 SHA-256 校验：`sha256sum -c --ignore-missing checksums.txt`（Linux）或 `shasum -a 256 -c --ignore-missing checksums.txt`（macOS）。

### 从源码编译

```bash
make build   # 生成 CGO_ENABLED=0 静态二进制 bin/mongo-go
make install
```

## 快速开始

### 连接、Profile 与写保护

```bash
# 默认连接、URI 或 mongosh 风格参数（裸 -p 在 stderr 提示输入且无回显）
mongo-go
mongo-go "mongodb+srv://<cluster-host>/<db>" -u <user> -p
mongo-go --host <host> --port 27017 -u <user> -p --authenticationDatabase admin <db>

# 保存常用 Profile（默认不存密码；加 --save-password 可启用本机绑定 AES-256-GCM 加密保存）
mongo-go --host <host> -u <user> --authenticationDatabase admin --save-profile prod --save-password
mongo-go --profile prod --readonly
```

执行 `mongo-go --help` 查看全部命令行参数、环境变量与退出码说明。

### 交互式操作与类 SQL 查询

```javascript
rs0 [primary] test> use shop
rs0 [primary] shop> db.users.find({ age: { $gt: 25 } }, { _id: 0, name: 1, age: 1 }).sort({ age: -1 }).limit(10)
rs0 [primary] shop> db.orders.aggregate([{ $match: { status: "paid" } }, { $group: { _id: "$userId", total: { $sum: "$amount" } } }])
```

```sql
-- 标准 SQL 自动编译为 MongoDB Find 或聚合管道执行
SELECT u.name, COUNT(*) AS orders, SUM(o.amount) AS total
FROM users u LEFT JOIN orders o ON u._id = o.userId
WHERE u.active = true GROUP BY u.name ORDER BY total DESC LIMIT 10;

EXPLAIN ANALYZE SELECT name, age FROM users WHERE age >= 25;
DESCRIBE users LIMIT 200;
```

在 Shell 内输入 `help()` 或 `\? [主题]` 可随时查看命令与 API 用法（`\hints` 可重看首次引导）。

### 脚本自动化与外层 Shell 补全

```bash
# 非交互执行、Extended JSON、写预演与初始化脚本 + REPL
mongo-go mydb --quiet --json=relaxed --eval 'db.users.find().limit(5)'
mongo-go mydb --dry-run --eval 'DELETE FROM users WHERE age < 18;'
mongo-go mydb --shell init.js

# 外层 Shell 补全（bash / zsh / fish）
source <(mongo-go completion bash)     # 或 zsh / fish | source
```

## 文档导航

| 指南 | 核心内容 |
| --- | --- |
| [SQL 模式上手与迁移](docs/guides/zh/sql-migration.md) | SQL 查询、`JOIN`、`UNNEST`、三值 `NULL`、`DESCRIBE` |
| [慢查询排查](docs/guides/zh/slow-query.md) | `EXPLAIN ANALYZE`、`COLLSCAN` 建议、`\watch --diff` |
| [写保护、认证与 Profile 管理](docs/guides/zh/safety-and-auth.md) | `--readonly`、`--dry-run`、`--yes`、密码优先级、`--save-password` |
| [REPL 效率指南](docs/guides/zh/repl-efficiency.md) | Tab 补全、`\history`、`\e`、`\pset pager`、`\hints`、`\?` |
| [持续观察（`\watch`）](docs/guides/zh/watch.md) | 定时轮询、变化高亮、`\out` 导出 |
| [多环境切换（`\connect`）](docs/guides/zh/connect.md) | 运行时切换 URI、TLS 优先级、凭据脱敏 |
| [初始化脚本与自动化](docs/guides/zh/init-automation.md) | `--eval`、`-f`、`--shell init.js`、退出码与非 TTY 行为 |
| [Shell 补全安装与排查](docs/guides/zh/shell-completion.md) | `bash`/`zsh`/`fish` 持久化配置与排查 |

参考文档：[SQL 支持矩阵](docs/sql-support.md) · [mongosh 兼容性差异](docs/mongosh-compat.md) · [Go SDK 设计与路线图](docs/sdk-roadmap.md) · [English Docs](README.md#documentation)

## Go SDK（`mongosql` 与 `database/sql` 驱动）

可在 Go 应用中直接嵌入 SQL-to-MongoDB 编译器与执行引擎（仅依赖 `mongo-driver/v2`，零 JS/终端依赖）：

```go
// 1. 离线 SQL 编译 / EXPLAIN（无需数据库连接）
explain, _ := mongosql.Explain("SELECT name, age FROM users WHERE age >= ? LIMIT ?", 18, 10)

// 2. 原生执行器 + 安全护栏
exec := mongosql.New(mongoDB, mongosql.WithReadOnly(true), mongosql.WithMaxRows(1000))
res, _ := exec.Query(ctx, "SELECT name, age FROM users WHERE dept = $1", "eng")

// 3. 标准 database/sql 驱动（"mongogo"）
// import _ "github.com/wgzhao/mongo-go/mongosql/driver"
db, _ := sql.Open("mongogo", "mongodb://localhost:27017/mydb?readOnly=true&maxRows=1000")
```

## 参与贡献与许可证

欢迎贡献代码，项目目录结构与开发规范请见 [CONTRIBUTING.md](CONTRIBUTING.md)。本项目基于 [MIT License](LICENSE) 开源。
