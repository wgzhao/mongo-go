# mongo-go 与 mongosh 的兼容性差异说明

本文档列出 `mongo-go` 对官方 `mongosh` 风格的兼容范围：**已支持**的常用 API、**已知不支持**的入口及替代写法，以及不支持特性被调用时的统一行为。

所有兼容 API 在四种入口下行为一致：**交互式 REPL**、`--eval`、脚本文件（`-f` / 位置参数）以及 `--shell`（先执行初始化脚本再进入 REPL）。错误沿用既有 `Error: ...` 输出到 stderr、非零退出的约定，不会污染 stdout 数据。

## 一、已支持

### 1. `ObjectId.isValid(value)`

`ObjectId.isValid` 为静态方法，按驱动 `bson` 语义判断：

| 输入 | 结果 |
| --- | --- |
| 24 位十六进制字符串（大小写均可，如 `507f1f77bcf86cd799439011` / `507F1F77BCF86CD799439011`） | `true` |
| `ObjectId(...)` 或 `new ObjectId(...)` 返回的 ObjectId 实例 | `true` |
| 长度 23 / 25、非十六进制、空字符串 | `false` |
| `null`、`undefined`、省略参数、数字、布尔、数组、普通对象（含循环引用） | `false` |

非法输入只返回 `false`，**不会抛出异常**。同时保留 `ObjectId(...)` 函数调用与 `new ObjectId()` 构造两种写法，`ObjectId.isValid` 作为静态属性挂在构造函数上。

示例：

```js
ObjectId.isValid("507f1f77bcf86cd799439011"); // true
ObjectId.isValid("507F1F77BCF86CD799439011"); // true
ObjectId.isValid(ObjectId());                 // true
ObjectId.isValid("507f1f77bcf86cd79943901");  // false (23 chars)
ObjectId.isValid(null);                       // false
ObjectId.isValid({});                         // false
new ObjectId().toString();                    // 24 位十六进制
```

### 2. `db.getMongo()`

`db.getMongo()` 返回可用的连接句柄，至少支持：

- `getDB(name)`：返回指定数据库的固定库对象，行为与当前 `db` 一致（可查询、可调用 `getCollection` 等），并且**不会**因为之后执行 `use <other>` 而改变目标库。
- `getDBNames()`：返回当前连接上的数据库名数组（已排序）。
- `toString()`：返回句柄描述。

示例：

```js
var m = db.getMongo();
var shop = m.getDB("shop");
shop.users.findOne({ _id: ObjectId("507f1f77bcf86cd799439011") });
use other;                     // 当前 db 切换为 other
shop.users.find({}).toArray(); // 仍查询 shop.users
m.getDBNames();                // 例如 ["admin", "other", "shop"]
```

未实现的方法（如 `setReadPref`、`startSession`、`watch` 等或任意未知方法）调用时会抛出明确错误并给出替代方案与本文档链接，例如：

```text
TypeError: Mongo.setReadPref is not supported yet (暂不支持); Mongo read preference helpers are not available; set readPreference in the connection URI or use db.runCommand(...) instead; see docs/mongosh-compat.md for supported alternatives
```

`--nodb` 离线模式下 `getDB(name).getName()` 仍可用；实际查询或 `getDBNames()` 会返回明确的 `not connected to a MongoDB server (--nodb mode)` 错误，而不是 `undefined` 或静默空值。`getDB()` 缺少参数、非字符串或空字符串同样会给出明确错误。

### 3. `EJSON.stringify` / `EJSON.parse`

支持 mongosh 风格的 Extended JSON 往返，覆盖驱动常用类型：`ObjectId`、`Date` / `ISODate`、`Decimal128`、`Long` / `NumberLong`、`NumberInt`、`BinData`、`Timestamp`、正则表达式，以及嵌套文档/数组。

#### `EJSON.stringify(value, options?)`

- 默认 output 为 **relaxed** Extended JSON。
- `{ relaxed: true }`：显式使用 relaxed。
- `{ canonical: true }` 或 `{ relaxed: false }`：使用 **canonical** Extended JSON。
- 同时显式指定 `relaxed: true` 与 `canonical: true` 会报明确错误。
- 为保持 `Long` 类型往返，relaxed 输出中的 64 位整数（`Long` / `NumberLong`）同样使用 `{"$numberLong":"..."}`（这是合法的 relaxed Extended JSON），避免退化为 JS `number` 丢失类型与精度。
- 期望取舍：现有 JS→BSON 转换会把超出 int32 范围的普通 JS 整数转为 int64，因此 `EJSON.stringify` 对这类数字也输出 `{"$numberLong":"..."}`，`EJSON.parse` 后得到 `Long` 对象（可用 `toString()` / `toNumber()`）而不是普通 JS `number`；int32 范围内的整数按 int32 输出（canonical 下为 `$numberInt`）。这是为了保留 64 位整数精度与类型的预期行为。

```js
EJSON.stringify({
  _id: ObjectId("507f1f77bcf86cd799439011"),
  at: ISODate("2024-01-02T03:04:05.678Z"),
  amount: Decimal128("19.99"),
  big: NumberLong("9007199254740993")
});
// {"_id":{"$oid":"507f1f77bcf86cd799439011"},"at":{"$date":"2024-01-02T03:04:05.678Z"},"amount":{"$numberDecimal":"19.99"},"big":{"$numberLong":"9007199254740993"}}

EJSON.stringify({ n: NumberInt(7), ratio: 1.5 }, { canonical: true });
// {"n":{"$numberInt":"7"},"ratio":{"$numberDouble":"1.5"}}
```

#### `EJSON.parse(text, options?)`

- 默认接受 **relaxed + canonical** 两种输入。
- `{ relaxed: true }`：接受 relaxed 与 canonical。
- `{ relaxed: false }`（或 `{ canonical: true }`）：BSON 类型包装按 canonical 解析（例如 `{"$date":{"$numberLong":"..."}}`）；普通 JSON 标量/数字与普通文档仍可接受，但遇到 relaxed 风格的 BSON 包装（如 `"$date": "2024-..."` 字符串）会报明确错误。
- 支持顶层文档、数组以及顶层标量包装（例如 `{"$oid":"..."}`、`{"$numberLong":"123"}`）。
- 解析结果保留 BSON 类型并可直接作为查询条件使用：

```js
db.users.find(EJSON.parse('{"_id":{"$oid":"507f1f77bcf86cd799439011"}}'));
var doc = EJSON.parse(EJSON.stringify({ big: NumberLong("9007199254740993") }));
doc.big.toString(); // "9007199254740993"（仍是 Long）

EJSON.parse('{"at":{"$date":"2024-01-02T03:04:05.678Z"}}');                    // 默认可用
EJSON.parse('{"at":{"$date":"2024-01-02T03:04:05.678Z"}}', { relaxed: false }); // 报错：canonical 模式拒绝 relaxed 的 $date 字符串包装
```

#### 错误行为

以下情况返回明确错误（`Error:` 输出到 stderr、退出码非零），不会静默输出空对象或错误类型：

- `EJSON.stringify` 传入 `undefined`、`function` 等不支持类型，或对象/数组存在循环引用；嵌套不支持类型会指出字段/下标。
- `EJSON.stringify` 的 `options` 不是对象或选项值不是布尔值，或 `relaxed`/`canonical` 冲突。
- `EJSON.parse` 的输入不是字符串、JSON 非法、或按 canonical 模式解析 relaxed 风格的 BSON 包装失败。

### 4. 其他已支持入口与辅助函数

- Shell 命令：`show dbs/collections/indexes/users/roles/profile/log`、`use`、`it`、`cls`、`help`、`\?`、`exit`/`quit`、`\format`、`\limit`、`\timing`、`\out`/`\o`、`\pset pager`、`\watch [interval] [count]` / `\watch [--diff|--no-diff|--diff-only] [interval] [count]`（按间隔重放上一条只读查询；差异高亮默认 auto，仅交互 TTY、启用颜色且 `table`/`vertical` 时开启，非 TTY/`--no-color`/`NO_COLOR`/`json`/`csv`/`tsv`/`markdown` 保持纯输出，非 TTY 或机读格式显式 `--diff`/`--diff-only` 在循环前报错；首轮建基线不高亮，按 `_id` 或整行哈希识别新增/变更/删除，摘要 `Added X, Changed Y, Removed Z` 后最多列 10 条删除标识，`--diff-only` 无变化输出 `No changes.`；基线上限 10,000 行或 8 MiB，超限回退完整输出并只提示一次 `diff disabled: result too large`；非 TTY 需显式 `count`，`\out` 激活时拒绝）、`\connect [<mongodb-uri>]`（运行时切换连接/数据库；仅支持 `mongodb://`/`mongodb+srv://` URI，复用启动 URI 解析；失败或 Ctrl-C 保留旧连接；`\out` 激活时拒绝；成功后清空上一条查询并让旧游标/旧句柄报“连接已切换/已关闭”；`--readonly`/`--dry-run` 跨切换生效；`--nodb` 后可接入真实连接；含密码 URI 在历史中脱敏为 `user:***@host`；`--shell` 初始化脚本中可多次 `\connect`，REPL 进入最后一次成功连接、先清空初始化上一条查询并关闭遗留 `\out`，banner/prompt 显示最终连接、初始化失败不进入 REPL）、`DESCRIBE`/`DESC`/`\d`、`SHOW INDEXES`。
- BSON 辅助函数：`ObjectId`（含 `ObjectId.isValid`）、`ISODate`、`NumberInt`、`NumberLong`/`Long`、`NumberDecimal`/`Decimal128`、`UUID`、`BinData`、`Timestamp`、`EJSON`。
- 本地辅助函数：`print`、`printjson`、`sleep`、`load("script.js")`、`pwd`、`ls`、`cat`、`version`。
- `db.*`：`getName`、`getMongo`、`getSiblingDB`、`getCollection`、`getCollectionNames`、`getCollectionInfos`、`createCollection`、`createView`、`dropDatabase`、`runCommand`、`adminCommand`、`stats`、`version`、`serverStatus`、`hostInfo`、`hello`、`currentOp`、`killOp`、`getProfilingStatus`、`setProfilingLevel`、`getUsers`、`createUser`、`dropUser`。
- 集合与游标 CRUD、聚合、索引管理、批量写入，以及多格式输出和 SQL 查询/DML。
- `sh.*`：`sh.status()`、`sh.getBalancerState()`、`sh.isBalancerRunning()`。
- `rs.*`：`rs.status()`、`rs.conf()`、`rs.hello()`、`rs.isMaster()`。

## 二、已知不支持及替代写法

调用下列已知的 mongosh 专属入口时，不会只抛出原始 `ReferenceError`，而是输出一句可操作提示并指向本文档；提示固定写入 **stderr**，非交互脚本仍以**非零退出码**失败，stdout 保持干净数据。

| 不支持的能力 / 入口 | 行为与替代写法 |
| --- | --- |
| 会话与事务：`startSession()`、`startTransaction()`、`commitTransaction()`、`abortTransaction()`、`endSession()`、`withTransaction()`，以及 `Mongo.startSession()` | 每次操作直接执行；使用 `db.runCommand(...)` 执行所需命令 |
| 变更流：`db.collection.watch()`、`db.watch()`、`Mongo.watch()` | 改用 `db.runCommand(...)` 或轮询集合 |
| GridFS：`GridFSBucket`、`GridFS`、`GridFSFile` | 直接操作 `fs.files` 与 `fs.chunks` 集合，或使用 `db.runCommand(...)` |
| 交互式连接的 Node 驱动入口：`connect()`、`new Mongo(...)`、`MongoConnection` | Shell 内切换连接使用 Shell 命令 `\connect <mongodb-uri>`（仅 `mongodb://`/`mongodb+srv://`，不支持 profile/别名；无参数打印脱敏连接摘要）；也可在启动时通过连接 URI、`--host/--port` 等命令行参数连接；当前连接句柄使用 `db.getMongo()` |
| Node.js 运行时 API：`require()`、`process`、`Buffer`、`fs`、`setTimeout`、`setInterval`、`clearTimeout`、`clearInterval` | 脚本用 `load("script.js")`；本地文件用 `ls()`/`cat()`；延迟用 `sleep(ms)`；二进制用 `BinData`/`UUID` |
| 分片管理：`sh.addShard`、`sh.removeShard`、`sh.enableSharding`、`sh.shardCollection`、`sh.split`/`splitAt`、`sh.moveChunk`、`sh.balancerStart`/`balancerStop`、`sh.getShardMap` | 仅支持 `sh.status()`、`sh.getBalancerState()`、`sh.isBalancerRunning()`；其他操作使用 `db.runCommand(...)`（如 `addShard`、`enableSharding`、`shardCollection` 等） |
| 副本集管理：`rs.initiate`、`rs.reconfig`、`rs.add`、`rs.remove`、`rs.addArb`、`rs.stepDown`、`rs.freeze`/`unfreeze`、`rs.syncFrom`、`rs.secondaryOk` | 仅支持 `rs.status()`、`rs.conf()`、`rs.hello()`、`rs.isMaster()`；其他运维操作使用 `db.runCommand(...)`（如 `replSetInitiate`、`replSetReconfig`、`replSetStepDown`） |
| 未注册的辅助类型/函数：`Int32`、`Double`、`DBRef`、`Code`、`MinKey`、`MaxKey`、`HexData`、`MD5`、`BSONRegExp`、`BSONSymbol`、`BSON` 命名空间、`printjsononeline` | `Int32` 用 `NumberInt(n)`；`Double` 用普通 JS 数字；`HexData` 用 `BinData(subtype, base64)`；正则用 `/pattern/flags`；`printjsononeline` 用 `print(EJSON.stringify(value))`；DBRef/Code 等用普通文档或字符串存储 |
| `Mongo` 连接句柄上的其他方法（如 `setReadPref`、`setReadConcern`、`setWriteConcern`、`close`、`getCollection` 等） | 读/写关注通过连接 URI 或 `db.runCommand(...)` 配置；关闭 shell 用 `exit()`/`quit()`；取集合用 `db.getCollection(name)` |

## 三、错误与提示格式

不支持特性统一输出到 stderr，非交互入口退出码为 `1`（写保护拒绝仍为 `3`）：

```text
Error: TypeError: connect is not supported yet (暂不支持); interactive connect() is not available; use the shell command \connect <mongodb-uri> (or pass a connection URI/--host when starting mongo-go); see docs/mongosh-compat.md for supported alternatives
```

交互式 REPL 中打印同样错误后回到提示符继续工作；`--eval`、脚本文件、`--shell` 初始化脚本中则立即失败并以非零退出码结束（`--shell` 不会在初始化失败后进入 REPL）。stdout 不会出现提示文本，便于管道和 `--json=...` 输出保持纯数据。

## 四、迁移示例

```js
// mongosh:
const conn = new Mongo("mongodb://localhost:27017");
const db2 = conn.getDB("shop");

// mongo-go：
// - 启动时传入连接参数，或交互式执行 Shell 命令（非 JS connect()）：
//   \connect mongodb://localhost:27017/shop
// - 当前连接句柄：
const m = db.getMongo();
const db2 = m.getDB("shop");

// 读写 Extended JSON：
const doc = EJSON.parse('{"_id":{"$oid":"507f1f77bcf86cd799439011"},"at":{"$date":"2024-01-02T03:04:05.678Z"}}');
db2.users.findOne(doc);
print(EJSON.stringify(doc, { canonical: true }));

// mongosh 事务 -> mongo-go 直接执行或 db.runCommand(...)：
// startSession() / withTransaction(...) 不支持；
// 使用 db.runCommand({ ... }) 执行需要显式命令的操作。
```
