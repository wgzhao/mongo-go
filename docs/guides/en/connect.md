# Multi-Environment Switching (`\connect`)

English | [简体中文](../zh/connect.md)

## Applicable Scenarios

- Switch between dev/staging/production MongoDB hosts or databases at runtime without quitting the shell.
- Preserve JS variables and session settings while changing the live connection, or attach a connection after starting with `--nodb`.
- Verify TLS options, credential redaction, and that old queries are not replayed after a switch.

## Prerequisites

- `mongo-go` on your `PATH` and reachable MongoDB 4.0+ targets.
- Only `mongodb://` and `mongodb+srv://` URIs are accepted by `\connect`; saved profiles/aliases are not accepted there (use `--profile` at startup).
- Credentials must be embedded in the URI or supplied by the URI's auth options; passwords are never passed through a shell.
- Example collection `users` (**example collection name, replace it with your collection**).

## Copyable Commands

Interactive runtime switch (database comes from `/<db>`; a URI without a database defaults to `test`):

```bash
mongo-go --quiet mongodb://127.0.0.1:27017/shop
```

```sql
\connect mongodb://127.0.0.1:27017/shop
\connect mongodb://alice:secret@db.example.com:27017/shop?authSource=admin
\connect mongodb+srv://cluster.example.net/shop
\connect
```

Print the redacted current connection summary without reconnecting:

```sql
\connect
```

Use `\connect` in an init script (semicolons separate shell commands in the current build):

```javascript
\connect mongodb://127.0.0.1:27017/shop;
\connect mongodb://127.0.0.1:27018/reporting;
use reporting;
```

```bash
mongo-go --shell init.js
mongo-go --nodb --shell --eval '\connect mongodb://127.0.0.1:27017/shop; use shop'
```

An explicit URI `tls`/`ssl` setting is authoritative for all TLS options; `?tls=false` clears inherited startup CA/certificate/allow-invalid flags:

```bash
mongo-go --nodb --tls --tlsCAFile /nonexistent/ca.pem --eval '\connect mongodb://127.0.0.1:27017/shop?tls=false; db.users.countDocuments()'
```

## Expected Output (Redacted)

No-argument summary (never opens a new connection; passwords masked as `***`):

```text
Current connection:
  scheme:   mongodb
  host:     localhost:27017
  database: guides_demo
  username: (none)
  password: (none)
  uri:      mongodb://localhost:27017/guides_demo
```

With a credentialed URI, output and history are redacted:

```text
Connected to mongodb://alice:***@db.example.com:27017/shop (database: shop)
```

A failed switch preserves the old connection and reports a redacted error:

```text
Error: \connect failed; existing connection preserved: failed to connect to MongoDB: ... 127.0.0.1:1 ...
```

Successful TLS override with `?tls=false` connects even when startup had CA/TLS flags:

```text
Connected to mongodb://127.0.0.1:27017/shop?tls=false (database: shop)
5
```

## Parameters & Defaults

- **Accepted input**: `\connect` with no arguments prints the summary (no new connection, no database change). `\connect <mongodb-uri>` accepts only `mongodb://` and `mongodb+srv://` parsed through the same startup URI parser; profiles/aliases are rejected.
- **Database defaulting**: URI with `/<db>` switches to that database; a URI without a database selects `test` and never inherits the previous connection's database. Reconnecting to the same URI is allowed and idempotent.
- **Atomic switch & failure preservation**: the new connection is created and pinged (bounded by `--connect-timeout` / driver server selection timeout) before swapping. Any failure or Ctrl-C keeps the old connection, database, JS variables, and `\format`/`\limit`/`\timing`/`\pset` settings untouched. In scripts, `--eval`, and `--shell` init, a failed `\connect` exits non-zero and aborts later statements.
- **State reset on success**: previous-query record for `\watch` is cleared (old queries are never replayed on the new server/database), old server cursors are closed, and old cursors plus old `db.getMongo()`/`db`/collection handles throw `connection switched/closed (连接已切换/已关闭)`. Ordinary JS variables are preserved by value; `\limit`, `\timing`, `\format`, `\pset`/pager are preserved; prompt updates to the new connection/database.
- **TLS inheritance**: process-level timeouts and TLS file/allow flags from startup are inherited only when the URI has no explicit `tls`/`ssl` key. When the URI specifies `tls`/`ssl` (for example `?tls=false`), that setting is authoritative and clears inherited CA/certificate/allow-invalid helpers so TLS cannot be forced back on.
- **Safety flags persist**: `--readonly`, `--dry-run`, and `--yes` are process-level and remain active after `\connect`; writes stay blocked/previewed. `--nodb` can be followed by `\connect <uri>` to attach a real connection. Changing safety mode requires restarting the process.
- **`\out` guard**: `\connect` is refused while `\out` is active; close the export first.
- **Redaction & history**: passwords never appear in stdout, stderr, errors, summary, or prompt. `\connect` URIs are saved to REPL history redacted (`mongodb://user:***@host/db`, `?password=***`), and existing history entries are scrubbed on startup. `--no-history` disables persistent history loading/saving.
- **Init behavior**: multiple init `\connect` calls leave the REPL on the last successful connection/database; banner/prompt show the final target; a failed init `\connect` exits non-zero without entering the REPL. Entering the REPL clears the init previous-query record and closes leftover `\out` with a stderr notice.

## Common Errors & Troubleshooting

- **`Error: invalid \connect URI: only mongodb:// and mongodb+srv:// URIs are supported`**: pass a full URI; profiles/aliases and bare host/db forms are not accepted by `\connect`.
- **`Error: \connect failed; existing connection preserved: ...`**: check host/port/DNS/auth/TLS. Because the switch is atomic, the old connection remains usable; in REPL you return to the prompt, while in scripts/init the process exits non-zero.
- **Connected to the wrong database**: a URI without `/<db>` intentionally selects `test`; include the database path.
- **`tls configuration error` after switching**: the URI omitted `tls`/`ssl`, so startup TLS flags were inherited. Set `?tls=false` for plaintext or provide matching URI TLS options.
- **`Error: \connect cannot run while \out is active`**: close the export with `\out` first.
- **`connection switched/closed (连接已切换/已关闭)`**: old cursors/handles belong to the previous connection; re-acquire `db`/collection/cursor after switching.
- **`\watch: no previous executable read-only query` after switching**: `\connect` clears the previous-query record by design; run a new read-only query before `\watch`.
- **Write still blocked after switching**: `--readonly`/`--dry-run` persist across `\connect`; restart the process to change safety flags.
- **Summary shows `password: ***`**: expected redaction; the actual secret is never printed.

## Related Commands & Help

- In the shell: `help("connect")`, `help("shell")`, `help("watch")`, `\?`, `\? connect`.
- Task guides: [Init Scripts & Automation](init-automation.md), [Continuous Observation](watch.md), [REPL Efficiency](repl-efficiency.md).
- Project documentation: [README](../../../README.md), [mongosh compatibility differences](../../mongosh-compat.md).
- Other languages: [多环境切换](../zh/connect.md).
