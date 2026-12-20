# REPL 效率

[English](../en/repl-efficiency.md) | 简体中文

## 适用场景

- 在交互式提示符中更快地工作：Tab 补全、持久历史、外部编辑器、提示和帮助查询。
- 需要了解 Tab 补全能看到的范围、字段采样与缓存 TTL、历史文件位置。
- 需要先编辑多行 SQL/JS 再执行，或为隐私关闭/迁移历史。

## 前置条件

- `mongo-go` 在 `PATH` 中；交互特性需要 TTY 提示符（非 TTY stdin、管道、脚本、`--eval`、`--shell` 初始化、分页器和 `\watch` 循环不触发）。
- 可写的 home/config 目录以保存历史与首次提示状态；也可使用 `--no-history`、`MONGO_GO_HISTORY`、`--quiet` 或 `--nodb`。
- 上下文补全示例使用集合 `users`（**示例集合名，请替换为你的集合**）。

## 可复制命令

帮助与首次提示：

```sql
\?
\? watch
help("sql")
help("shell")
\hints
```

上下文感知 Tab 补全（输入前缀后按 `Tab`，此处用标注示意）：

```text
\format <Tab>
\watch --d<Tab>
SELECT * FROM us<Tab>
db.users.fi<Tab>
use <Tab>
```

持久历史及控制：

```bash
# 本次运行使用自定义历史路径
MONGO_GO_HISTORY=/tmp/mongo-go-history mongo-go --quiet mongodb://127.0.0.1:27017/demo

# 关闭持久历史读写（会话内内存历史仍可用）
mongo-go --no-history --quiet mongodb://127.0.0.1:27017/demo
```

```sql
\history
\history 10
\history clear
```

外部编辑器 `\e`：

```bash
export EDITOR="vim"
# 或带参数与引号的命令
export VISUAL="code --wait"
```

```text
# 在交互式提示符执行（也可在已输入多行缓冲区后执行）：
\e
```

分页器默认值与控制：

```sql
\pset
\pset pager off
\pset pager on
\pset pager always
\pset pager default
\pset pager less -S
```

```bash
PAGER='less -SR' mongo-go --quiet mongodb://127.0.0.1:27017/demo
```

## 预期效果（脱敏示例）

`\?`/`help()` 输出总览与主题；`\? watch` 或 `help("watch")` 输出对应说明和示例：

```text
Help: watch
Re-run the previous read-only query on an interval with \watch [interval] [count] ...
```

`\hints` 重新显示五行首次引导（不写入历史，绕过 `\out` 和分页器）：

```text
Next steps (下一步试试):
  \? / \hints                     Show all shell commands / this guide again
  SELECT * FROM users LIMIT 5;    Run SQL; EXPLAIN ANALYZE SELECT ... shows execution stats
  \watch 2 5                      Re-run the last read-only query every 2s, 5 times
  Tab completes; \e edits input; \history shows history
```

历史输出保持脱敏：

```text
\history 10
\history clear
History cleared.
```

补全候选确定性排序（最多 50 条）并带剩余数量提示：

```text
\format
table  json  csv  tsv  markdown  vertical
```

`\pset` 显示分页状态与命令（`PAGER` 未设置时默认 `less -SR`）：

```text
Pager: on (command: less -SR)
```

## 参数/默认值要点

### Tab 补全（REPL 内）

- **触发**：仅在交互式 TTY REPL 提示符按 `Tab`。非 TTY stdin、管道、脚本、`--eval`、`--shell` 初始化、分页器与 `\watch` 循环不触发。`Tab` 不执行当前行、不插入换行，空行无动作，多行续行输入保持不变。
- **覆盖范围**：元命令名（`\connect`、`\watch`、`\history`、`\hints`、`\pset`、`\format`、`\out`、`\limit`、`\timing`、`\e`、`\?`、`\d`、`\o`、`\sql`）及已知参数（`\format table/json/csv/tsv/markdown/vertical`、`\watch --diff/--no-diff/--diff-only`、`\pset pager on/off/always/default`、`\history clear`、`\timing on/off`、`\limit`）；SQL 关键字大小写不敏感匹配并补全为大写，`FROM`/`JOIN`/`INTO`/`UPDATE` 后补集合名，能确定所属集合时补字段名（含 `alias.field`）；JS 补 `db.` 集合、`db.<集合>.` 方法、`use ` 库名、`show ` 目标及当前会话 JS 变量。
- **元数据与缓存**：目录元数据来自只读 `listDatabases`、`listCollections`、`listIndexes`，默认缓存 `30s`，成功的 `use` 或 `\connect` 会失效缓存（失败的 `\connect` 保留旧缓存）。`\connect` 行不触发任何查询，不连接新服务器也不查旧服务器。目录查询上限 `200ms`，超时/失败静默降级为静态候选；同一数据集并发查询合并为一次。
- **字段采样**：字段候选优先使用 `listIndexes` 索引键。索引不足（没有或仅 `_id`）时，每个集合在每个 `30s` 缓存周期最多采样一次，最多读取 `20` 条文档，`maxTimeMS` 受 `200ms` 补全预算约束；只提取字段名后立即丢弃内容（不缓存、不打日志、不展示文档本体），跳过 `system.*`。采样为只读操作（`--readonly` 下可用），不执行用户查询、不写入；超时/失败/预算不足时静默丢弃字段候选。**当前构建限制**：带 deadline 的补全上下文会让驱动再注入一个 `maxTimeMS`，与采样命令自身的 `maxTimeMS` 冲突，MongoDB 7/8 返回 `IDLDuplicateField`，导致采样字段候选被静默丢弃（跟踪于 issue #43）；索引键字段与静态候选仍可用。
- **展示**：唯一候选直接补全行内；多候选补全公共前缀并列出确定性候选（前缀匹配优先，其次字母序；保留原大小写；含空格/特殊字符按当前语法加引号/转义），最多 50 条并带剩余数量提示。候选与错误不包含密码或 URI 凭据。
- **与外层补全独立**：这与 `mongo-go completion bash|zsh|fish` 不同，后者只补全启动 `mongo-go` 前的命令行参数；见 [Shell 补全安装与排查](shell-completion.md)。

### 历史

- **路径与权限**：默认 `~/.mongo-go_history`，可用 `MONGO_GO_HISTORY=<路径>` 覆盖。缺少父目录时创建权限 `0700`，历史文件权限 `0600`；文件不存在或为空可正常启动。
- **旧路径迁移**：默认路径由 `~/.mongo_go_history` 改为 `~/.mongo-go_history`。REPL 启动时若新默认路径不存在而旧文件存在，会读取旧条目、脱敏并按同样 `0600`/1000 条/去重规则迁移到新路径，旧文件脱敏重写（`0600`）或删除。新文件已存在时绝不覆盖，只清理旧文件中的凭据。显式 `MONGO_GO_HISTORY` 不与旧路径混合。
- **上限与安全写入**：保留最近 `1000` 条（丢弃最旧），连续重复命令只存一次。追加写入使用 `O_APPEND` + `fsync` 并用锁串行化，多个进程同时打开不会互相截断或写坏；Ctrl-C/退出保留已有历史。
- **损坏与失败降级**：启动跳过损坏/超长（`>64 KiB`）行并给一次警告；文件不可读/不可写时降级为内存历史并给一次警告，不阻塞启动。
- **记录范围**：只记录交互式 REPL 输入。非 TTY stdin、管道、`--eval`、`-f`/脚本文件、位置脚本及 `--shell` 初始化脚本不记录；进入 REPL 后的输入正常保存。`\watch` 循环不重复追加，`\out`/元命令正常记录。
- **关闭方式**：`--no-history` 同时关闭持久历史读取与写入，会话内内存历史仍可用。
- **命令**：`\history [n]` 显示最近 `n` 条（默认 `20`），遵循 `\pset pager`，输出保持脱敏；`\history clear` 清空内存与文件并给出提示。
- **脱敏**：写入前与展示时把凭据替换为 `***`：MongoDB URI 用户信息与 `?password=` 查询参数、单行 `db.auth(...)`、`--password`/`-p` 值以及 `MONGO_GO_PASSWORD`。启动时原子清理已有历史中的凭据（权限 `0600`）。

### 外部编辑器（`\e`）

- **仅交互式**：`\e` 在交互式 TTY REPL 可用；脚本、`--eval`、非 TTY stdin 与 `--shell` 初始化会明确报错拒绝（脚本中非零退出）。带参数（`\e file.js`）报用法错误且不启动编辑器。
- **选择顺序**：`$VISUAL`，其次 `$EDITOR`，最后平台默认（Unix 类系统 `vi`，Windows `notepad`）；空值或纯空白视为未设置并继续下一个。编辑器不可用时提示如何设置 `EDITOR`，保留当前缓冲区并回到提示符，不会挂起。
- **参数与终端**：编辑器命令支持参数（`code --wait`、`vim -f`），按空白并尊重引号拆分，直接执行不经过 shell；复用用户终端 stdin/stdout/stderr 并继承环境变量。启动前恢复 cooked/回显/信号处理，退出后（即使非零退出或崩溃）恢复 REPL 终端状态。
- **临时文件与 1 MiB 上限**：在系统临时目录用 `os.CreateTemp` 创建，权限 `0600`，名称 `mongo-go-edit-*.js` 或 `.sql`；只写入当前缓冲区，无论成功、失败或 Ctrl-C 都会删除。回读上限 `1 MiB`（`1048576` 字节），超限报错且绝不执行。
- **提交/取消**：统一换行符（`\r\n`/`\r` 转 `\n`）。内容为空/仅空白或文件被删除视为取消，不改变上一条查询记录。编辑器非零退出打印 `Editor exited with status N; nothing executed.`，不执行、不更新历史或上一条查询记录，并保留缓冲区。完整内容按一次普通 REPL 输入提交；仍不完整的内容留在 `... ` 续行缓冲区而不是报错。
- **安全与历史**：`--readonly`/`--dry-run` 对编辑内容生效；`\out` 激活时执行输出写入导出文件；密码内容仍脱敏。`\e` 本身不记入历史；编辑后的内容脱敏保存，只读查询会更新供 `\watch` 使用的上一条查询记录。

### 提示、帮助与分页器

- **`\hints` 与首次引导**：首次交互式启动在 banner 后、提示符前展示一次五行“Next steps”引导，并记录在 `os.UserConfigDir()/mongo-go/seen-hints`（目录 `0700`、文件 `0600`）。`--quiet` 抑制展示；非 TTY stdin、管道、脚本、`--eval`、`--shell` 初始化与 completion 命令不展示也不消费首次状态；`--nodb` 交互启动包含 `\connect <uri>` 行。`\hints` 可随时重新显示，绕过 `\out` 与分页器、不使用 ANSI 颜色、不写入历史，在 `--readonly`/`--dry-run` 下正常；状态文件写失败时仍静默展示一次且不阻塞启动。
- **帮助**：`help()` 输出总览；`help("<topic>")`（大小写不敏感，也支持 `help <topic>`）支持 `sql`、`find`、`format`、`crud`、`index`、`describe`、`cluster`、`connect`、`watch`、`shell`、`pset`；`\? [topic]` 为别名。未知主题输出到 stderr 并列出排序后的可用主题（非交互退出码 `1`，REPL 回到提示符）。
- **分页器**：`PAGER` 未设置默认 `less -SR`（`-S` 宽表不折行，`-R` 保留 ANSI 颜色）；设置为空或 `off`/`none`/`false` 关闭分页。`\pset`/`\pset pager` 查看状态；`\pset pager on|off` 开关自动分页；`always` 强制分页；`default` 恢复由 `PAGER` 得到的初始命令与启用状态（空/`off` 仍为关闭）；`\pset pager <命令>` 设置带参数命令。分页仅在交互式 TTY REPL 生效，对管道/重定向/脚本/`--eval`/`-f`/非交互 stdin 自动禁用（即使 `\pset pager on`），绝不影响 `\out` 导出；阈值读取 `LINES`/`COLUMNS`，缺失时回退 `24x80`；按 `q` 后保持会话状态；分页器无法启动或异常退出时回退直出。

## 常见错误与排查

- **Tab 补全没有库/集合/字段候选**：补全只在交互式 TTY 提示符运行；非 TTY/脚本/`--eval`/分页器/`\watch` 不触发；`\connect` 行有意不查询。超时/失败/预算不足时静态候选仍可用，字段候选静默丢弃。
- **新集合字段补不出来**：目录元数据缓存 30s；成功执行 `use`/`\connect` 或等待 TTL 过期。字段名优先取索引键，无可用索引时使用有界采样（最多 20 条 / 200ms），`system.*` 或失败会跳过采样。当前构建中 deadline 上下文可能触发 issue #43 的 `IDLDuplicateField` 采样失败，此时只剩索引键字段与静态关键字候选。
- **启动前补全不知道主机/库名**：外层命令行参数用 `mongo-go completion bash|zsh|fish`，连接后 REPL 内用 Tab；两套补全独立。见 [Shell 补全安装与排查](shell-completion.md)。
- **历史文件没有更新**：只记录交互式 REPL 输入；检查 `--no-history`、`MONGO_GO_HISTORY`、不可写路径（一次警告后转内存历史），以及是否通过管道/`--eval`/脚本/`--shell` 初始化执行（不记录）。
- **看不到旧历史条目**：仅当新默认文件不存在时从旧路径迁移；显式 `MONGO_GO_HISTORY` 不与旧数据混合；新文件已存在时绝不覆盖。
- **`\e` 报编辑器非零退出/不存在**：设置已安装编辑器的 `VISUAL` 或 `EDITOR`（例如 `export EDITOR="vim"`、`export EDITOR="code --wait"`）；空/纯空白值会被忽略。脚本/`--eval`/非 TTY/初始化中不可用。
- **`\e` 拒绝超限内容**：回读上限 1 MiB，请缩小内容；临时文件 `0600` 且自动删除。
- **`\e` 非零退出提示**：`Editor exited with status N; nothing executed.`，缓冲区保留且未执行；空内容或删除文件则静默取消。
- **第二次启动没有出现提示**：首次引导按用户记录在 `os.UserConfigDir()/mongo-go/seen-hints` 中只展示一次；用 `\hints` 重新显示；`--quiet` 会抑制自动提示。
- **分页器挂起或脚本被分页**：分页仅 TTY 生效；`\pset pager off`、`PAGER=""` 或 `PAGER=off` 可关闭；`\out` 导出永不分页。
- **未知帮助主题**：用 `\?` 查看主题列表（大小写不敏感；非交互未知主题退出码 `1`）。

## 相关命令与帮助入口

- Shell 内：`\?`、`\? shell`、`help("shell")`、`help("pset")`、`help("watch")`、`help("sql")`、`\hints`。
- 任务指南：[Shell 补全安装与排查](shell-completion.md)、[持续观察](watch.md)、[多环境切换](connect.md)、[初始化脚本与自动化](init-automation.md)。
- 兼容性差异：[mongosh 兼容性差异说明](../../mongosh-compat.md)。
- 项目文档：[README](../../../README_zh.md)。
- 其他语言：[REPL Productivity](../en/repl-efficiency.md)。
