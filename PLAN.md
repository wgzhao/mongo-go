定位: 纯 Go 单二进制替代 Node.js 版 mongosh，再叠加类 SQL 查询，正是目前社区的空白点。

第一阶段：纯 Go mongosh 核心架构

⚬ 驱动层：go.mongodb.org/mongo-driver/v2（纯 Go，零 CGO）。
⚬ 语法执行层：使用纯 Go JS 引擎 [github.com/dop251/goja](https://github.com/dop251/goja)，而不是手写脆弱的正则解析器。
  ⚬ 通过 goja.DynamicObject 实现 db.<collection> 动态代理，直接支持 { age: { $gt: 25 } }、正则字面量 /abc/i、链式游标（.sort().skip().limit().toArray() / .forEach() / .explain()）、变量赋值、--eval 和 -f script.js。
  ⚬ 顶层加一层轻量 Shell 预处理器，拦截 show dbs/databases/collections/tables/users/roles、use <db>、it（默认 20 条分页）、cls、help、exit/quit。
⚬ 交互层：[github.com/ergochat/readline](https://github.com/ergochat/readline) 实现历史记录、多行括号配对续行、集合名与方法 Tab 补全，以及 rs0 [primary] test> 风格的提示符。

第二阶段：类 SQL 查询引擎（internal/sql/）

⚬ 在 Shell 中直接识别 SELECT ... / EXPLAIN SELECT ...（或提供 \sql 切换模式）：
  ⚬ 基础查询（SELECT / WHERE / ORDER BY / LIMIT / OFFSET）编译为 Find 或 $match/$project/$sort/$limit；
  ⚬ 分组聚合（GROUP BY / HAVING / COUNT/SUM/AVG/MIN/MAX）编译为 Aggregation Pipeline；
  ⚬ 关联查询（LEFT JOIN / INNER JOIN）编译为 $lookup + $unwind；
  ⚬ EXPLAIN SELECT ... 直接打印生成的 MongoDB Pipeline 便于核对与调优，结果支持表格（Table）和 JSON 两种视图。
