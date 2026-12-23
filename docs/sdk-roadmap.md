# Go SDK Roadmap & Design Draft / Go SDK 演进路线与设计草案

Status: **Phase 1 & Phase 2 Implemented (`mongosql` + `mongosql/driver`)**  
Target: `v1.1.0`+ (Phase 1 `mongosql` 与 Phase 2 `mongosql/driver` 已实现，Phase 3 保持按需评估)

## 1. 背景与定位（Why SDK, and Why Not Another ODM）

Go 生态中已有多个成熟的 MongoDB 驱动与 ODM 封装（官方 `mongo-go-driver`、`qmgo`、`mgm`、`go-mongox`），它们聚焦于 Go struct / BSON 层的 CRUD 与 Hook 封装，**均不提供 SQL 能力**。

`mongo-go` 的核心差异化资产在于：
1. **独立的 SQL-to-MongoDB 编译器（`internal/sql`）**：零终端/CLI 依赖，支持 `SELECT`、聚合、`GROUP BY`/`HAVING`、同库等值 `INNER`/`LEFT JOIN`、非递归 `WITH` CTE、派生表、单列 `IN (SELECT ...)` 子查询、严格 SQL 三值 `NULL` 语义、`INSERT ... ON CONFLICT`、`UPDATE`、`DELETE` 及离线 `EXPLAIN`。
2. **完整的 `mongosh` 执行引擎与写保护（`internal/engine`）**：内置 `goja` 运行时与 `WriteGuard`（只读拦截、破坏性写入保护、`dry-run`）。

因此，公开 Go SDK 的定位**不是**再造一个 ODM，而是面向 **BI/报表后端、DBA 管控平台、Text-to-SQL / AI Agent、数据工具**，提供 Go 生态稀缺的 **嵌入式 MongoDB SQL 引擎**（以及按需提供的无头 Shell 执行器）。

## 2. 现有代码耦合度审计

| 模块 | 当前非标准库依赖 | 与 CLI/终端耦合度 | 开放为 SDK 的改造工作量 |
| :--- | :--- | :--- | :--- |
| `internal/sql` | 仅 `mongo-driver/v2/bson` + `internal/bsonutil` | **零耦合** | **极小（1–2 天）** |
| `internal/engine/sql_exec.go` | `mongo-driver/v2`、`internal/sql`、`internal/output` | 执行逻辑与表格/JSON 渲染混写，核心执行约 150 行 | **小（1–2 天）** |
| `internal/engine`（整体） | `goja`、`client`、`config`(`pflag`)、`output`(`os/exec`)、`bsonconv` | **高耦合**（绑定 pager、`\out`、`\watch`、TTY 确认及本地文件函数 `cat`/`ls`/`pwd`/`load`） | **中大（1–2 周）** |

## 3. 分阶段演进路线

### Phase 0: `v1.0.0-rc1` → `v1.0.0`（CLI GA，当前阶段）

- 保持所有实现位于 `internal/` 下，**不对外暴露任何公开 Go 包**。
- 冻结并稳定 CLI 契约（flags、元命令 `\...`、退出码、输出格式、配置文件与历史路径）。
- 集中修复稳定性与边界 Bug，完成 GA 发布。

### Phase 1: `v1.1.0` — 公开 `mongosql` 包（SQL 编译 + 原生执行） ✅ 已实现

**目标**：提供极轻量、零终端依赖的 SQL 编译与执行 SDK；调用方引入该子包时仅依赖 `mongo-driver/v2`，**不拉取 `goja`、`readline`、`pflag`**。

#### 核心重构项
1. 从 `internal/engine/sql_exec.go` 抽离纯执行逻辑（`PlanFind` / `PlanAggregate` / `PlanInsert` / 两阶段 `PlanUpsert` / `PlanUpdate` / `PlanDelete` + `EmptyAggregateRow` 补齐），返回 Go 原生值；CLI `engine` 改为复用该执行器。
2. 为 SQL 解析与编译器增加**参数占位符支持**（`?` 或 `$1` 绑定），避免业务代码手动拼接 SQL 字符串。
3. 导出顶层子包 `mongosql`（内部复用 `internal/sql`，对外仅暴露精简、稳定的类型与方法）。

#### 建议 API 草案

```go
package mongosql

import (
	"context"

	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
)

// Compile 离线解析并编译 SQL 为 MongoDB 执行计划（无需数据库连接）。
func Compile(query string, args ...any) (*Plan, error)

// Explain 返回人类可读的等效 MongoDB Find/Aggregate/DML 计划文本。
func Explain(query string, args ...any) (string, error)

// Option 控制执行期安全护栏与行为。
type Option func(*execOptions)

func WithReadOnly(v bool) Option         // 拒绝 INSERT/UPSERT/UPDATE/DELETE
func WithAllowDestructive(v bool) Option // 默认拒绝无 WHERE 或恒真 WHERE 的 UPDATE/DELETE
func WithMaxRows(n int64) Option         // SELECT 未指定 LIMIT 时的最大返回行数

// QueryResult 表示只读查询结果。
type QueryResult struct {
	Columns   []string // 显式投影的列顺序（SELECT * 时为空）
	Rows      []bson.D // 结果文档
	Truncated bool     // 是否被 MaxRows 截断
	Warnings  []string // 非致命编译警告（如 _id 自动转 ObjectId）
}

// ExecResult 表示 DML 写入结果。
type ExecResult struct {
	MatchedCount  int64
	ModifiedCount int64
	DeletedCount  int64
	UpsertedCount int64
	InsertedIDs   []any
	Warnings      []string
}

// Query 执行只读 SELECT SQL 并返回结构化文档。
func Query(ctx context.Context, db *mongo.Database, query string, args []any, opts ...Option) (*QueryResult, error)

// Exec 执行 INSERT / UPSERT / UPDATE / DELETE SQL。
func Exec(ctx context.Context, db *mongo.Database, query string, args []any, opts ...Option) (*ExecResult, error)
```

### Phase 2: `v1.2.0` — 标准 `database/sql` 驱动（`mongosql/driver`） ✅ 已实现

**目标**：基于 Phase 1 执行器实现 Go 标准库 `database/sql/driver` 接口，支持 `sql.Open("mongogo", uri)`，无缝接入 BI、报表、数据同步工具与现有 `database/sql` 生态。

#### 关键设计问题（实现前需敲定）
- **`SELECT *` 动态列推断**：MongoDB 集合无固定 Schema，需约定列发现策略（例如：显式投影直接使用 `Plan.Columns`；`SELECT *` 缓存前 N 行合并字段名，或提供连接参数选择单列 JSON 模式）。
- **BSON 到 `driver.Value` 的类型映射**：标量（`string`/`int64`/`float64`/`bool`/`time.Time`/`nil`）直接映射；`bson.ObjectID`、`bson.Decimal128` 映射为规范字符串；嵌套文档与数组默认序列化为 JSON 字符串/字节切片。
- **连接池复用**：驱动底层复用 `mongo.Client` 连接池，支持通过 URI 参数传递 `readOnly`、`maxRows` 等安全选项。

### Phase 3: 按需评估（`v1.3.0+`）— 无头 `engine` SDK（JS + Shell + SQL）

**触发条件**：仅当有明确的外部需求（如 Web DBA 控制台、数据库审计平台需要在 Go 中执行含 `goja` 脚本的 `mongosh` 命令）时启动。

#### 关键重构项
- 拆分 `internal/engine` 为无头核心层与 CLI 交互层，彻底移除 `output`、`pager`、`watch`、`pflag` 依赖。
- 提供结构化返回结果（`Result{Operation, Value []any, Warnings []string}`），而非直接写入 `io.Writer`。
- **安全沙箱化**：默认禁用宿主机交互类全局函数（`cat`、`ls`、`pwd`、`load`、`cls`、`quit`/`exit`），仅允许通过显式 Option 注入受控能力。

## 4. 版本与兼容性原则

- **SemVer 约束**：所有新增公开包在 `v1.1.0`+ 以向后兼容方式增量引入；在 API 完全定型前，可考虑在文档中标注实验性阶段，待真实业务验证后锁定长期兼容承诺。
- **依赖隔离**：`mongosql` 与 `mongosql/driver` 严格不依赖 `goja` 和终端库；若未来提供无头 `engine`，保持为独立子包（必要时独立 `go.mod`），确保轻量用户零额外依赖负担。
