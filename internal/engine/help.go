package engine

import (
	"fmt"
	"sort"
	"strings"
)

type helpTopic struct {
	summary  string
	examples []string
}

var helpTopics = map[string]helpTopic{
	"connect": {
		summary: "Switch the live connection at runtime with \\connect <mongodb-uri>. Only mongodb:// and mongodb+srv:// URIs are accepted, parsed through the same startup URI entry (so URI options such as authSource/authMechanism, tls*/ssl, directConnection, readPreference and timeouts work as usual); profiles/aliases are not accepted by \\connect (use --profile at startup). \\connect with no arguments prints the current connection summary (scheme, host:port, database, username, password masked as ***) without opening a new connection. A URI without a database selects the default database test (the old connection's database is never inherited); a URI with /<db> switches to that database. Connecting to the current URI is allowed and reconnects idempotently with the same connection-level cleanup. The new connection is established and pinged (bounded by --connect-timeout / server selection timeout) before the session is swapped; on any failure (invalid URI, authentication failure, timeout, DNS) the old connection, current database, JS variables, and \\format/\\limit/\\timing/\\pset settings stay untouched, the error goes to stderr, and the REPL returns to the prompt. In scripts, --eval, and --shell init, a failed \\connect exits non-zero and aborts later statements. Ctrl-C during the switch cancels only that attempt and keeps the old connection usable; no half-switched state is exposed. \\connect is refused while \\out is active (close the export with \\out first). On success the previous-query record for \\watch is cleared so old queries are never replayed against the new server/database; old cursors and old db.getMongo()/db/collection handles become invalid and throw an explicit 'connection switched/closed (连接已切换/已关闭)' error instead of hanging or returning stale data, while their server cursors and the old connection are closed. Ordinary JS variables are preserved by value; client preferences \\limit, \\timing, \\format, and \\pset/pager stay in effect. Process-level safety switches --readonly/--dry-run/--yes (and --nodb startup) persist across reconnects: --readonly still rejects writes and --dry-run still only previews after \\connect; --nodb allows \\connect <uri> to attach a real connection and behave normally; changing safety mode requires restarting the process. Password/credential redaction (***) applies to stdout/stderr/errors/summary/prompt, and \\connect URIs containing passwords are saved to REPL history redacted (for example user:***@host); passwords are handed directly to the driver without a shell. The REPL prompt updates to the new connection/database after a successful switch. In --shell init scripts/--eval, \\connect can run one or more times (including from --nodb): the REPL starts on the last successful connection/database, earlier connections are closed by the normal switch rules, and --readonly/--dry-run/--yes plus other preferences persist. A failed init \\connect prints a redacted error, exits non-zero, and never enters the REPL. When the REPL starts, the banner/prompt reflect the final connection (password masked; host, database, username visible) and the init previous-query record is cleared so \\watch must wait for a fresh read-only query; a \\out export left active by init is flushed/closed with a short stderr notice and its file content preserved. Init script contents are never written to history; interactive \\connect commands are saved redacted.",
		examples: []string{
			"\\connect mongodb://localhost:27017/shop",
			"\\connect mongodb://alice:secret@db.example.com:27017/shop?authSource=admin",
			"\\connect mongodb+srv://cluster.example.net/shop",
			"\\connect",
		},
	},
	"watch": {
		summary: "Re-run the previous read-only query on an interval with \\watch [interval] [count] or \\watch [--diff|--no-diff|--diff-only] [interval] [count]. interval is seconds (default 2, decimals such as 0.5 allowed, must be > 0 and yield at least 1ns); count is a positive integer (0/negative/non-numeric/extra arguments report an actionable error and return to the prompt; scripts/--eval exit non-zero). Diff options are mutually exclusive, may appear in any position, and duplicates/unknown options report a usage error; plain \\watch [interval] [count] remains backward compatible. Default diff mode is auto: diff highlighting is enabled only on an interactive TTY (stdin and stdout terminals), with color enabled, and when \\format is table or vertical. Non-TTY output, --no-color, NO_COLOR, and json/csv/tsv/markdown formats automatically turn diff off and keep the original plain output with no ANSI or extra text added to machine-readable output; explicit --diff/--diff-only in non-TTY or machine-readable formats reports an actionable error before the loop and returns to the prompt (non-zero in scripts/--eval). --no-diff disables diff even on a TTY. The first round only establishes the baseline and shows the full result without highlighting; from round two the current round is compared with the previous one. Rows are matched by _id when the result has _id, otherwise by a hash of the full row content: same _id with changed fields is Changed, new rows are Added, missing previous rows are Removed. --diff (and auto) shows the full current result with added rows in green and changed rows in yellow, then a final summary line Added X, Changed Y, Removed Z followed by a short list of removed-row identifiers (_id or full row, first 10 entries, then ... and N more). --diff-only shows only added/changed rows plus the summary and does not display unchanged rows; when there are no changes it still prints the header and No changes. so the user can confirm the monitor is running. In vertical format changed fields are highlighted in yellow (added rows green) without breaking the existing key=value layout. Exactly one baseline copy is kept (capped at 10,000 rows or 8 MiB); exceeding the cap falls back to full plain output for that round and prints diff disabled: result too large once, then diff stays disabled for the rest of that watch loop. \\limit truncation participates in diffing so the baseline matches what is displayed. The baseline is cleared when a new watch starts, \\connect succeeds, a query error ends the loop, or Ctrl-C exits; a successful round still updates the baseline even when pressing q in the pager skips its display. Only read-only queries are replayed: SQL SELECT, find/findOne/aggregate/count (find, aggregate, countDocuments, count, estimatedDocumentCount), and EXPLAIN. Writes (INSERT/UPDATE/DELETE), DDL, and aggregation pipelines containing $out/$merge are rejected with the message \\watch 只重放只读查询; a fresh shell, a previous meta-command, or a previous write/DDL also refuses to enter the loop. The query text itself is replayed every round so variables and the current database context are re-evaluated; \\watch never overwrites the previous-query record, so consecutive \\watch commands or changing the interval keep monitoring the same query. The first round runs immediately; each later round waits interval after the previous round completes (no overlap). Ctrl-C during the wait or loop interrupts immediately and returns to the prompt without exiting the shell, preserving db, variables, \\limit, \\timing, and other settings. In an interactive TTY (both stdin and stdout terminals) each round clears the screen and prints a header with interval, timestamp, and query text; non-TTY output (pipes, stdout redirection, scripts, --eval, --shell init) never clears the screen and prints one header line plus results. Non-TTY runs must pass an explicit count or they error instead of looping forever; with count they finish and return automatically. A query error in any round is written to stderr, ends the loop (non-TTY exits non-zero), and does not spam further errors. \\format (table/json/csv/tsv/markdown/vertical), \\limit, and \\timing apply on every round; in JSON mode each round has its own [watch] header line and JSON result (rounds are separated by the header line and are not merged into one JSON array). \\watch is refused while \\out is active; close the export with \\out first. On a TTY each round is paged according to PAGER/\\pset pager: pressing q in the pager skips only the current round and the loop continues, Ctrl-C exits the loop; non-TTY never pages and \\pset pager off prints directly.",
		examples: []string{
			"SELECT name FROM users WHERE active = true",
			"\\watch",
			"\\watch 0.5",
			"\\watch 2 5",
			"\\watch --diff 0.5 5",
			"\\watch 0.5 5 --diff-only",
			"\\watch --no-diff 2 5",
			"db.users.find({ active: true }).sort({ _id: -1 })",
			"\\watch 1 3",
		},
	},
	"sql": {
		summary: "Run SQL-like queries directly in the shell (compiled to MongoDB Find / Aggregation pipelines).\nSupports SELECT (projection expressions/aliases, DISTINCT, CASE WHEN, scalar functions), WHERE (=, !=, <>, <, <=, >, >=, AND/OR/NOT with SQL three-valued logic, IS [NOT] NULL, [NOT] IN values/SELECT, BETWEEN, LIKE/ILIKE/NOT LIKE with optional ESCAPE), GROUP BY (multiple columns/expressions/aliases), COUNT/SUM/AVG/MIN/MAX, HAVING, ORDER BY multi-column ASC/DESC, LIMIT/OFFSET, dotted fields, same-database INNER/LEFT JOIN with equality ON and AS aliases, UNNEST, non-recursive WITH CTEs, FROM/JOIN derived tables, IN subqueries, INSERT/ON CONFLICT, UPDATE, DELETE, EXPLAIN, and EXPLAIN ANALYZE.\nNULL semantics: BSON null and missing fields both mean SQL NULL; comparisons/NOT with NULL follow three-valued logic; NOT IN with a NULL list item or NULL subquery result never matches; LIKE uses anchored regex with % and _ wildcards and quoted regex metacharacters; 24-char hex strings on _id auto-convert to ObjectId with a warning. Unsupported syntax (window functions, RIGHT/FULL JOIN, UNION/INTERSECT/EXCEPT, non-equi/complex or cross-database JOIN, stored procedures/DDL/transactions, WITH RECURSIVE, correlated subqueries) returns a positioned error with a SQL support matrix hint.\nSee docs/sql-support.md (查询 SQL 支持矩阵) for the complete syntax matrix, NULL/_id/join semantics, and alternatives.\nEXPLAIN only previews the compiled Find/Aggregation command (works offline with --nodb); EXPLAIN ANALYZE SELECT actually runs the read-only query with MongoDB executionStats and reports timing, returned/examined counts, index used, plan stages, and index advice (errors/warnings/advice go to stderr; unsupported write statements and $out/$merge pipelines are rejected; works for all supported SELECT features including JOIN, LIKE, HAVING, OFFSET, and three-valued filters). LIMIT 0 uses queryPlanner with zero execution stats (real plan/index info, while executionTimeMillis/nReturned/totalDocsExamined/totalKeysExamined are 0; find never sends limit: 0, which MongoDB interprets as unlimited).",
		examples: []string{
			"SELECT name, age FROM users WHERE age >= 25 ORDER BY age DESC LIMIT 10;",
			"SELECT name FROM users WHERE name LIKE 'A!%' ESCAPE '!' AND deletedAt IS NULL AND role NOT IN ('guest', 'bot');",
			"SELECT dept, COUNT(*) AS cnt FROM employees WHERE active = true GROUP BY dept HAVING COUNT(*) >= 2;",
			"EXPLAIN SELECT dept, COUNT(*) AS cnt FROM employees GROUP BY dept;",
			"EXPLAIN ANALYZE SELECT name FROM users WHERE age = 30;",
		},
	},
	"find": {
		summary: "Query documents with find() / findOne() and chain cursor helpers such as sort, limit, skip, and project.",
		examples: []string{
			"db.users.find({ age: { $gte: 25 } }, { _id: 0, name: 1 }).sort({ age: -1 }).limit(10)",
			"db.users.findOne({ name: \"Alice\" })",
		},
	},
	"format": {
		summary: "Choose how SQL and query results are rendered, and optionally redirect output to a file.",
		examples: []string{
			"\\format json",
			"\\format csv",
		},
	},
	"crud": {
		summary: "Create, read, update, and delete documents with collection helpers.",
		examples: []string{
			"db.users.insertOne({ name: \"Alice\", age: 28 })",
			"db.users.updateOne({ name: \"Alice\" }, { $set: { age: 29 } })",
		},
	},
	"index": {
		summary: "Create, inspect, and drop collection indexes.",
		examples: []string{
			"db.users.createIndex({ name: 1 }, { unique: true })",
			"db.users.getIndexes()",
		},
	},
	"describe": {
		summary: "Profile a collection's schema with DESCRIBE / DESC / \\d <coll> [LIMIT n] and inspect indexes with SHOW INDEXES [FROM|ON] <coll>. Default sample limit is 100 (valid range 1-10000). Totals come from EstimatedDocumentCount and are shown as ~M; M<=N is labeled (full scan) with an exact M only when exhausted, an underestimated M truncated at N is labeled (partial scan) with ~M, and M>N uses $sample labeled (random sample). Sampling notes go to stderr for json/csv/tsv and any \\out export. A nonexistent collection prints Collection \"<db>.<coll>\" not found. and exits 1 (an existing collection with no indexes returns a friendly empty result and exits 0). Missing DESCRIBE arguments or invalid LIMIT report line:column with a usage hint. A bare JS variable named desc is treated as the DESCRIBE command and reports a missing-collection error.",
		examples: []string{
			"DESCRIBE users",
			"DESC orders LIMIT 500",
			"\\d users 200",
			"SHOW INDEXES FROM users",
		},
	},
	"cluster": {
		summary: "Inspect replica set and sharded cluster topology.",
		examples: []string{
			"rs.status()",
			"sh.status()",
		},
	},
	"pset": {
		summary: "Control interactive output paging. PAGER sets the initial pager command (for example PAGER='less -SR'; unset defaults to 'less -SR' with -S for wide lines and -R for ANSI colors; empty or off/none/false disables paging). Paging is enabled by default only on a TTY in the interactive REPL and is automatically disabled for pipes, redirection, scripts, --eval, -f, and non-interactive stdin, even after \\pset pager on. \\pset and \\pset pager show the current status; \\pset pager on enables automatic paging for long or wide output; \\pset pager off disables it; \\pset pager always always uses the pager; \\pset pager default restores the initial PAGER-derived command and enabled state (so PAGER empty/off resets to disabled); \\pset pager <command> sets a command with arguments (for example \\pset pager less -S). Pager commands are split on whitespace (respecting quotes) and executed directly without a shell. The paging threshold uses LINES/COLUMNS when set and falls back to 24x80 otherwise. Quitting the pager with q returns to the REPL with variables, current database, and session settings preserved. \\out file exports remain pure data and are never paged. If the pager cannot start or exits abnormally, output falls back to direct printing instead of being lost.",
		examples: []string{
			"\\pset pager",
			"\\pset pager off",
			"\\pset pager on",
			"\\pset pager less -S",
			"PAGER='less -SR' mongo-go mydb",
		},
	},
	"shell": {
		summary: "Shell navigation, database switching, profiles, history, the external editor, and local helpers. External editor \\e (interactive REPL only): opens the current input buffer (including accumulated multi-line continuation text) in an external editor, then after save and exit submits the edited text once as ordinary REPL input (statement splitting, SQL/JS detection, meta-commands, multi-line statements); the \\e command itself is never recorded in history, while the edited content is saved redacted and updates the previous-query record for \\watch when read-only; usage arguments or extra content report a usage error without launching an editor. Editor selection priority: $VISUAL, then $EDITOR, then platform default (vi on Unix-like systems, notepad on Windows); empty or whitespace-only values are treated as unset and skipped; if the selected editor is unavailable a clear error explains how to set EDITOR and the buffer is kept, returning to the prompt without hanging. Editor commands may include arguments (for example code --wait or vim -f), are split respecting quotes, and are executed directly without a shell on both Unix and Windows; the editor shares the user terminal stdin/stdout/stderr and inherits the environment (TERM unchanged). Before launch the terminal is restored to cooked mode and saved termios state is restored afterward even if the editor exits non-zero or crashes. The temporary file is created with os.CreateTemp in the system temp directory with mode 0600 and a recognizable mongo-go-edit-*.js or .sql name, contains only the current buffer, and is always removed after success, failure, or Ctrl-C; read-back is capped at 1 MiB and oversized content is rejected without executing or exhausting memory. Newlines are normalized; empty/whitespace-only or deleted files cancel without executing or changing the previous-query record. A non-zero editor exit prints Editor exited with status N; nothing executed., does not execute, does not update history or the previous-query record, and preserves the original buffer for retry. Complete edited content clears the buffer/continuation state after submission, while edited content that still ends in an incomplete statement (for example an unclosed JS block or multi-line SQL without its semicolon) stays in the REPL `... ` continuation buffer instead of reporting a syntax error and discarding it; honors --readonly/--dry-run, works while \\out is active, and applies password redaction. Scripts, --eval, non-TTY stdin, and --shell init inputs reject \\e with an error (non-zero exit in scripts) and never launch the editor. mongosh compatibility helpers: ObjectId.isValid(v) validates 24-character hex strings and ObjectId instances without throwing; db.getMongo() returns a connection handle with getDB(name) (a fixed-DB object) and getDBNames(); EJSON.stringify(value, {relaxed?, canonical?}) and EJSON.parse(text, {relaxed?, canonical?}) round-trip ObjectId, Date, Decimal128, Long, and other BSON types (relaxed is the default; canonical:true or relaxed:false selects canonical stringify; parse with relaxed:false (or canonical:true) parses BSON wrappers as canonical while plain JSON scalars remain accepted and relaxed BSON wrappers are rejected; Long and JS integers outside int32 stay $numberLong to preserve type/precision). Unsupported mongosh entry points print an actionable hint pointing to docs/mongosh-compat.md on stderr and make scripts exit non-zero. --shell runs --eval/-f/positional init scripts first and then enters the REPL on the same connection, database context, JS variables, and session settings; init scripts use normal non-REPL defaults (unlimited SELECT rows unless --max-rows or \\limit is given), and when entering the REPL the interactive maxRows=1000 default is applied only if neither --max-rows nor a script \\limit set it; script errors exit non-zero (1, or 3 for safety refusals) without entering the REPL, and non-TTY stdin with --shell stays non-interactive and never hangs. Init scripts/--eval may also run \\connect (including from --nodb): the REPL starts on the last successful connection and database, the banner is printed once for the final connection/target with credentials masked (host, database, username visible), and earlier connections follow the normal close/invalidation rules. A failed init \\connect exits non-zero without entering the REPL. Entering the REPL clears the init previous-query record so \\watch cannot replay an init-script query until a fresh read-only query runs, flushes and closes any leftover \\out export (file contents kept, stdout restored, short stderr notice), and preserves \\limit/\\timing/\\format/\\pset plus --readonly/--dry-run/--yes and --no-history/MONGO_GO_HISTORY. Init scripts are never recorded in history; interactive input including \\connect is recorded redacted. Interactive paging uses PAGER or \\pset pager: \\pset and \\pset pager show current status; \\pset pager on|off enables/disables auto paging; \\pset pager always forces paging; \\pset pager default restores the initial PAGER-derived state (including disabled when PAGER is empty/off); \\pset pager <command> sets a command with args (for example \\pset pager less -S, see help(\"pset\")). Default pager is less -SR (-R preserves ANSI colors); threshold uses LINES/COLUMNS or falls back to 24x80. Quitting the pager with q preserves session state, while non-TTY runs and \\out exports never page. \\watch [interval] [count] (or \\watch [--diff|--no-diff|--diff-only] [interval] [count], options mutually exclusive and allowed in any position; duplicates/unknown options are usage errors) re-runs the previous read-only query every interval seconds (default 2; decimals such as 0.5 allowed, must be > 0 with at least a 1ns effective duration; count is a positive integer; invalid values/extra args report an actionable error and scripts/--eval exit non-zero). Diff defaults to auto: only an interactive TTY with color enabled and \\format table or vertical highlights changes; non-TTY, --no-color, NO_COLOR, and json/csv/tsv/markdown formats keep the original plain output with no ANSI or extra text, while explicit --diff/--diff-only in non-TTY or machine-readable formats errors before the loop (non-zero in scripts). The first round establishes the single baseline and prints the full result without highlighting; later rounds match rows by _id (else full-row content hash) and classify Added green / Changed yellow / Removed. --diff prints the full result plus Added X, Changed Y, Removed Z and lists up to 10 removed identifiers after the summary (... and N more beyond that); --diff-only prints only added/changed rows and the summary, printing the header plus No changes. when nothing changed; vertical highlights changed fields. Baselines are capped at 10,000 rows or 8 MiB and exceeding the cap falls back to plain output with diff disabled: result too large printed once; \\limit participates in diffing; pager q still updates the baseline; new watch, successful \\connect, round failure, and Ctrl-C clear it. It accepts only SQL SELECT, find/findOne/aggregate/count, and EXPLAIN; writes (INSERT/UPDATE/DELETE), DDL, and $out/$merge are rejected with \\watch 只重放只读查询, and a fresh shell/previous meta-command/previous write also refuses to start. It replays the query text itself (variables and current db re-evaluated each round), never overwrites the previous-query record, runs the first round immediately then waits interval after completion without overlap, and Ctrl-C interrupts the wait or loop back to the prompt while preserving db, variables, \\limit, and \\timing. TTY rounds (stdin and stdout both terminals) clear the screen and print a header (interval, timestamp, query); non-TTY output including stdout redirection prints one header line plus results and requires an explicit count (scripts/--eval/--shell init error without it), then exits automatically after count or the first query error (error to stderr, non-zero non-TTY exit). \\format/\\limit/\\timing apply every round; JSON rounds are separated by the [watch] header line and not merged into one array. \\out active rejects \\watch (close export first). TTY rounds page via PAGER/\\pset pager: q skips only the current round and continues, Ctrl-C exits the loop; non-TTY and \\pset pager off print directly. \\connect [<mongodb-uri>] switches the live connection at runtime. Only mongodb:// and mongodb+srv:// URIs are accepted and are parsed through the same startup URI parser (URI auth/TLS/directConnection/readPreference options apply; profiles/aliases are not accepted by \\connect); \\connect without arguments prints the current connection summary (scheme, host:port, database, username, password masked) without connecting. A URI without a database defaults to test (never inherits the old database); the same URI can be reconnected idempotently. The new connection is pinged (connect timeout/server selection) before the session is swapped; any failure or Ctrl-C cancellation preserves the old connection, database, variables, and settings (error on stderr, REPL continues; scripts/--eval/--shell init exit non-zero and abort remaining statements). \\connect is refused while \\out is active. On success the previous-query record for \\watch is cleared, old cursors/handles throw a clear connection switched/closed (连接已切换/已关闭) error, old cursors and the old connection are closed, JS variables are preserved by value, and \\limit/\\timing/\\format/\\pset preferences are kept. --readonly/--dry-run/--yes stay bound to the process across \\connect (writes remain blocked/previewed); --nodb can \\connect <uri> to attach a real connection; changing safety mode requires restarting the process. Passwords are masked everywhere (stdout/stderr/errors/summary/prompt), \\connect URIs with credentials are stored in history redacted (user:***@host), and the password is passed directly to the driver. Password priority: explicit -p <value> > bare -p interactive prompt > MONGO_GO_PASSWORD > TTY prompt (non-TTY errors with exit 1; a bare -p in non-TTY does not fall back to MONGO_GO_PASSWORD). Profiles never store plaintext passwords; legacy profiles with plaintext passwords load with a one-time stderr warning and are cleaned by re-saving. REPL history persists in ~/.mongo-go_history by default (override with MONGO_GO_HISTORY), replacing the legacy ~/.mongo_go_history: the directory is created with mode 0700 and the history file with mode 0600. On startup, if the new default file is missing and ~/.mongo_go_history exists, its entries are redacted and migrated with the same 0600/limit/dedupe rules and the legacy file is rewritten redacted so no plaintext remains; if the new file already exists it is never overwritten and the legacy file is only scrubbed. The most recent 1000 entries are retained, consecutive duplicate commands are stored once, writes append with O_APPEND and fsync, and concurrent sessions serialize file updates with a lock so they never truncate each other. Only interactive REPL inputs are recorded (non-TTY stdin, pipes, scripts, --eval, and --shell init scripts are never written); --no-history disables both loading and writing the history file. \\hints re-displays the short first-run \"Next steps\" guide at any time (also listed in \\? and help(\"shell\")); the guide itself is never written to history, bypasses \\out and the pager, and uses no ANSI color. On the first interactive REPL startup (after the banner, before the prompt) the same guide is shown once and remembered in a per-user state file under os.UserConfigDir()/mongo-go/seen-hints (directory 0700, file 0600); --quiet, non-TTY stdin, scripts, --eval, --shell init scripts, pipes, and completion subcommands never show it or consume the first-run state, while --nodb interactive startup shows it once with a \\connect <uri> line. If the state file cannot be written, startup still shows the guide silently. Missing or empty history files start normally, corrupt/oversized lines are skipped with a one-time warning, and read/write failures degrade to in-memory history with a one-time warning. \\history [n] shows the last n entries (default 20), follows the pager (\\pset pager), and stays redacted, while \\history clear empties both in-memory and on-disk history. Credentials are redacted (***) before saving and when displaying history: MongoDB URI userinfo and ?password= query parameters, single-line db.auth(...), --password/-p, and MONGO_GO_PASSWORD; existing history is atomically rewritten with credentials redacted (mode 0600) on startup. Write safety: --readonly blocks all writes client-side (exit 3); --dry-run previews writes on stderr as \"[dry-run] NOT EXECUTED: ...\" plus \"DRY-RUN: nothing executed\" and returns exit 4 if any write was previewed; --yes / -y confirms destructive operations in non-REPL runs and skips REPL prompts (it never overrides --readonly or --dry-run). Priority: --readonly > --dry-run > confirmation (--yes / REPL) > execute. Confirmation only happens in the interactive REPL; -f/--eval/positional scripts/stdin/pipes use non-REPL rules. Destructive operations include empty-filter deleteMany/updateMany/remove/findOneAnd*, empty-filter multi-doc bulk writes, drop/dropDatabase/dropIndexes, aggregate $out, and SQL UPDATE/DELETE without WHERE or with a tautological WHERE. $merge, deleteOne, updateOne, replaceOne, dropIndex(name), renameCollection and createIndex do not prompt. A refused operation changes nothing, but earlier executed statements are not rolled back; only --dry-run guarantees zero changes. Exit codes: 0 success (including --dry-run with no write previews); 1 query/syntax/runtime/unknown help topic/missing password/DESCRIBE or SHOW INDEXES missing collection; 2 CLI usage error; 3 safety refusal (--readonly, unknown command under --dry-run, destructive without --yes; non-interactive JS try/catch still exits 3); 4 --dry-run previewed at least one write. Interactive REPL Tab completion (only at the interactive TTY prompt; disabled for non-TTY stdin, pipes, scripts, --eval, --shell init scripts, the pager, and \\watch loops): at line start completes all meta-command names (\\connect, \\watch, \\history, \\hints, \\pset, \\format, \\out, \\limit, \\timing, \\e, \\?, \\d, \\o, \\sql) and known argument values (\\format table/json/csv/tsv/markdown/vertical, \\watch --diff/--no-diff/--diff-only, \\pset pager on/off/always/default, \\history clear, \\timing on/off, \\limit); SQL keywords are matched case-insensitively and completed uppercase, collections complete after FROM/JOIN/INTO/UPDATE, and fields complete when the owning collection is unambiguous; JS completes db. collections, db.<collection>. methods, use databases, show dbs/collections, and current session JS variables. Field candidates prefer listIndexes index keys; when index information is insufficient, each collection may be sampled at most once per 30s cache period with a bounded read-only sample of at most 20 documents using maxTimeMS within the 200ms completion budget, extracting field names only and immediately discarding contents (document bodies are never cached, logged, or displayed; system.* collections are skipped), and timeout/failure/insufficient budget silently drops field candidates without affecting static candidates or other completion. Sampling is read-only (works under --readonly), never executes user queries, and never writes. Catalog metadata (listDatabases/listCollections/listIndexes) is cached for 30s and invalidated after a successful use or \\connect (a failed \\connect keeps the old cache) so switching connections never reuses old-database candidates; \\connect lines trigger no queries at all (never connect or query the old connection), and completion candidates/errors never include URI credentials or passwords. Catalog lookups cap at 200ms and silently fall back to static candidates (meta commands, keywords, methods, variables) on timeout or failure; concurrent lookups of the same dataset coalesce. One candidate completes inline; multiple candidates complete the common prefix and list deterministic candidates (prefix match then alphabetical, original collection case preserved, special/space names quoted per syntax) capped at 50 with a remaining-count marker; Tab never runs the line or inserts a newline, empty lines do nothing, multi-line input is preserved, and completion works under --readonly without writes. This is the REPL built-in Tab completion, separate from the outer-shell mongo-go completion bash|zsh|fish command (CLI arguments only).",
		examples: []string{
			"show dbs",
			"use shop",
			"\\pset pager less -S",
			"help(\"pset\")",
			"help(\"describe\")",
			"\\history 10",
			"\\history clear",
			"\\hints",
			"\\e",
			"mongo-go --readonly --eval 'db.users.find()' (CLI flag)",
			"mongo-go --dry-run --eval 'db.users.insertOne({a:1})' (CLI flag)",
		},
	},
}

func sortedHelpTopics() []string {
	keys := make([]string, 0, len(helpTopics))
	for k := range helpTopics {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

// parseHelpCommand recognizes help, help(), help("topic"), help('topic'), and
// help topic (case-insensitive topic) without swallowing JS identifiers such
// as helper() or helper variables.
func parseHelpCommand(line string) (topic string, matched bool, err error) {
	trimmed := strings.TrimSpace(line)
	for strings.HasSuffix(trimmed, ";") {
		trimmed = strings.TrimSpace(strings.TrimSuffix(trimmed, ";"))
	}
	if len(trimmed) < 4 || !strings.EqualFold(trimmed[:4], "help") {
		return "", false, nil
	}
	rest := trimmed[4:]
	if rest == "" {
		return "", true, nil
	}
	switch rest[0] {
	case ' ', '\t', '\n', '\r':
		inner := strings.TrimSpace(rest)
		if inner == "" {
			return "", true, nil
		}
		if inner[0] == '=' || inner[0] == '+' || inner[0] == '-' || inner[0] == '*' || inner[0] == '/' || inner[0] == '.' || inner[0] == '[' {
			return "", false, nil
		}
		if topic, ok := unquoteHelpTopic(inner); ok {
			return topic, true, nil
		}
		return inner, true, nil
	case '(':
		if !strings.HasSuffix(rest, ")") {
			return "", true, fmt.Errorf("invalid help call: expected help() or help(\"<topic>\")")
		}
		inner := strings.TrimSpace(rest[1 : len(rest)-1])
		if inner == "" {
			return "", true, nil
		}
		if topic, ok := unquoteHelpTopic(inner); ok {
			return topic, true, nil
		}
		if strings.ContainsAny(inner, ",()") {
			return "", true, fmt.Errorf("invalid help call: expected help() or help(\"<topic>\")")
		}
		return inner, true, nil
	default:
		return "", false, nil
	}
}

func unquoteHelpTopic(s string) (string, bool) {
	if len(s) >= 2 && ((s[0] == '"' && s[len(s)-1] == '"') || (s[0] == '\'' && s[len(s)-1] == '\'')) {
		return s[1 : len(s)-1], true
	}
	return "", false
}

const helpWrapWidth = 80

func (e *Engine) printHelpTopic(topic string) error {
	t := strings.ToLower(strings.TrimSpace(topic))
	if t == "" {
		e.printHelp()
		return nil
	}
	entry, ok := helpTopics[t]
	if !ok {
		return fmt.Errorf("unknown help topic %q\nAvailable topics: %s", topic, strings.Join(sortedHelpTopics(), ", "))
	}
	fmt.Fprintf(e.baseOut, "Help: %s\n%s\n\nExamples:\n", t, wrapHelpText(entry.summary, helpWrapWidth))
	for _, ex := range entry.examples {
		fmt.Fprintf(e.baseOut, "  %s\n", ex)
	}
	return nil
}

// wrapHelpText wraps prose lines to at most width terminal columns while
// preserving explicit newlines, blank lines, and leading indentation.
// Aligned two-column command lines wrap continuation lines under the
// description column when it fits cleanly.
func wrapHelpText(s string, width int) string {
	if width <= 0 {
		return s
	}
	lines := strings.Split(s, "\n")
	out := make([]string, 0, len(lines))
	for _, line := range lines {
		if strings.TrimSpace(line) == "" || helpDisplayWidth(line) <= width {
			out = append(out, line)
			continue
		}
		out = append(out, wrapHelpLine(line, width)...)
	}
	return strings.Join(out, "\n")
}

func wrapHelpLine(line string, width int) []string {
	trimmed := strings.TrimLeft(line, " ")
	leading := len(line) - len(trimmed)
	prefix := strings.Repeat(" ", leading)
	contPrefix := prefix

	// Detect aligned two-column layout: "  <cmd>   <description>"
	// Use the start column of the description as continuation indent when
	// there is still plenty of room (>= 36 columns) for text.
	if idx := findColumnGap(trimmed); idx > 0 {
		descStart := leading + idx
		if descStart <= 32 && width-descStart >= 36 {
			contPrefix = strings.Repeat(" ", descStart)
			head := prefix + strings.TrimRight(trimmed[:idx], " ")
			gap := strings.Repeat(" ", descStart-helpDisplayWidth(head))
			body := trimmed[idx:]
			return wrapWords(head+gap, contPrefix, body, width)
		}
	}

	return wrapWords(prefix, contPrefix, trimmed, width)
}

func findColumnGap(s string) int {
	// Look for 2+ consecutive spaces separating a command token/signature from
	// its description, ignoring leading spaces already stripped.
	run := 0
	for i := 0; i < len(s); i++ {
		if s[i] == ' ' {
			run++
		} else {
			if run >= 2 && i > run {
				return i
			}
			run = 0
		}
	}
	return -1
}

func wrapWords(firstPrefix, contPrefix, text string, width int) []string {
	words := strings.Fields(text)
	if len(words) == 0 {
		return []string{strings.TrimRight(firstPrefix, " ")}
	}
	var lines []string
	cur := firstPrefix
	curW := helpDisplayWidth(cur)
	hasWord := false

	for _, w := range words {
		ww := helpDisplayWidth(w)
		if !hasWord {
			cur += w
			curW += ww
			hasWord = true
			continue
		}
		if curW+1+ww <= width {
			cur += " " + w
			curW += 1 + ww
			continue
		}
		lines = append(lines, cur)
		cur = contPrefix + w
		curW = helpDisplayWidth(cur)
	}
	lines = append(lines, cur)
	return lines
}

func helpDisplayWidth(s string) int {
	w := 0
	for _, r := range s {
		if isHelpWideRune(r) {
			w += 2
		} else {
			w++
		}
	}
	return w
}

func isHelpWideRune(r rune) bool {
	return (r >= 0x1100 && r <= 0x115F) ||
		(r >= 0x2E80 && r <= 0xA4CF) ||
		(r >= 0xAC00 && r <= 0xD7A3) ||
		(r >= 0xF900 && r <= 0xFAFF) ||
		(r >= 0xFE10 && r <= 0xFE19) ||
		(r >= 0xFE30 && r <= 0xFE6F) ||
		(r >= 0xFF00 && r <= 0xFF60) ||
		(r >= 0xFFE0 && r <= 0xFFE6) ||
		(r >= 0x20000 && r <= 0x3FFFD)
}
