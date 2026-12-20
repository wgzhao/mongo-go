package engine

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo/options"

	"github.com/wgzhao/mongo-go/internal/output"
	"github.com/wgzhao/mongo-go/internal/sql"
)

func (e *Engine) handleShellCommand(line string) (bool, error) {
	return e.handleShellCommandAt(line, 1, 1)
}

func (e *Engine) handleShellCommandAt(line string, baseLine, baseCol int) (bool, error) {
	if sql.IsSQLQuery(line) || sql.LooksLikeMisspelledSQL(line) {
		return true, e.handleSQLAt(line, baseLine, baseCol)
	}
	if cmd, matched, err := parseDescribeCommand(line); matched {
		if err != nil {
			return true, adjustInspectErrorPosition(err, baseLine, baseCol)
		}
		return true, e.handleDescribe(cmd)
	}
	if collName, matched, err := parseShowIndexesCommand(line); matched {
		if err != nil {
			return true, adjustInspectErrorPosition(err, baseLine, baseCol)
		}
		return true, e.handleShowIndexes(collName)
	}
	if topic, matched, err := parseHelpCommand(line); matched {
		if err != nil {
			return true, err
		}
		return true, e.printHelpTopic(topic)
	}
	clean := strings.TrimRight(line, "; ")
	fields := strings.Fields(clean)
	if len(fields) == 0 {
		return true, nil
	}

	cmd := strings.ToLower(fields[0])
	switch cmd {
	case "\\format":
		return true, e.handleFormatCommand(fields[1:])
	case "\\sql":
		return true, e.handleSQLMetaCommand(fields[1:])
	case "\\timing":
		return true, e.handleTimingCommand(fields[1:])
	case "\\limit":
		return true, e.handleLimitCommand(fields[1:])
	case "\\out", "\\o":
		return true, e.handleOutCommand(strings.TrimSpace(clean[len(fields[0]):]))
	case "\\pset":
		return true, e.handlePsetCommand(strings.TrimSpace(clean[len(fields[0]):]))
	case "\\watch":
		return true, e.handleWatchCommand(fields[1:])
	case "\\connect":
		return true, e.handleConnectCommand(strings.TrimSpace(clean[len(fields[0]):]))
	case "\\history":
		return true, e.handleHistoryCommand(fields[1:])
	case "\\hints":
		if len(fields) > 1 {
			return true, fmt.Errorf("usage: \\hints")
		}
		return true, e.PrintHints()
	case "\\e":
		if len(fields) > 1 {
			return true, fmt.Errorf(`usage: \e (opens the current input buffer in an external editor; no arguments are accepted)`)
		}
		return true, fmt.Errorf(`\e is only available in the interactive REPL; it cannot launch an external editor in scripts, --eval, pipes, or non-TTY input. Set VISUAL or EDITOR to an installed editor (for example export EDITOR="vim" or export EDITOR="code --wait") and run \e at the interactive prompt.`)
	case "\\?":
		topic := ""
		if len(fields) >= 2 {
			topic = fields[1]
		}
		return true, e.printHelpTopic(topic)
	case "exit", "quit":
		e.exitReq = true
		if len(fields) >= 2 {
			if code, err := strconv.Atoi(fields[1]); err == nil {
				e.exitCode = code
			}
		}
		return true, nil
	case "cls":
		fmt.Fprint(e.baseOut, "\033[H\033[2J")
		return true, nil
	case "help":
		e.printHelp()
		return true, nil
	case "it":
		if e.lastSQLCursor != nil {
			return true, e.printSQLCursorPage(e.lastSQLCursor)
		}
		if e.lastCursor == nil {
			fmt.Fprintln(e.baseOut, "no cursor")
			return true, nil
		}
		return true, e.printCursorBatch(e.lastCursor)
	case "use":
		if len(fields) < 2 {
			return true, fmt.Errorf("usage: use <database>")
		}
		rest := strings.TrimSpace(clean[len(fields[0]):])
		if rest == "" {
			return true, fmt.Errorf("usage: use <database>")
		}
		dbName := rest
		if len(rest) >= 2 && ((rest[0] == '"' && rest[len(rest)-1] == '"') || (rest[0] == '\'' && rest[len(rest)-1] == '\'')) {
			dbName = rest[1 : len(rest)-1]
		}
		e.session.UseDB(dbName)
		e.invalidateCache()
		fmt.Fprintf(e.baseOut, "switched to db %s\n", dbName)
		return true, nil
	case "show":
		if len(fields) < 2 {
			return true, fmt.Errorf("usage: show <dbs|databases|collections|tables|indexes|users|roles|profile|log>")
		}
		arg := ""
		if len(fields) >= 3 {
			arg = fields[2]
		}
		return true, e.handleShow(strings.ToLower(fields[1]), arg)
	}
	return false, nil
}

func (e *Engine) handleShow(target, arg string) error {
	if !e.session.Connected() {
		return fmt.Errorf("not connected to a MongoDB server (--nodb mode)")
	}
	ctx, cancel := e.session.OpContext()
	defer cancel()

	switch target {
	case "dbs", "databases":
		res, err := e.session.Client().ListDatabases(ctx, bson.D{})
		if err != nil {
			return err
		}
		maxLen := 0
		for _, db := range res.Databases {
			if len(db.Name) > maxLen {
				maxLen = len(db.Name)
			}
		}
		for _, db := range res.Databases {
			fmt.Fprintf(e.out, "%-*s  %s\n", maxLen, db.Name, humanBytes(db.SizeOnDisk))
		}
		return nil
	case "collections", "tables":
		names, err := e.session.Database().ListCollectionNames(ctx, bson.D{})
		if err != nil {
			return err
		}
		sort.Strings(names)
		for _, name := range names {
			fmt.Fprintln(e.out, name)
		}
		return nil
	case "users":
		var res bson.D
		if err := e.session.Database().RunCommand(ctx, bson.D{{Key: "usersInfo", Value: 1}}).Decode(&res); err != nil {
			return err
		}
		e.outFormatter.Print(res)
		return nil
	case "roles":
		var res bson.D
		if err := e.session.Database().RunCommand(ctx, bson.D{{Key: "rolesInfo", Value: 1}}).Decode(&res); err != nil {
			return err
		}
		e.outFormatter.Print(res)
		return nil
	case "profile":
		cur, err := e.session.Database().Collection("system.profile").Find(
			ctx,
			bson.D{},
			options.Find().SetSort(bson.D{{Key: "ts", Value: -1}}).SetLimit(5),
		)
		if err != nil {
			return err
		}
		defer cur.Close(ctx)
		var docs []bson.D
		if err := cur.All(ctx, &docs); err != nil {
			return err
		}
		e.outFormatter.Print(docs)
		return nil
	case "log", "logs":
		logName := "global"
		if arg != "" {
			logName = arg
		}
		var res struct {
			Log []string `bson:"log"`
		}
		if err := e.session.SiblingDB("admin").RunCommand(ctx, bson.D{{Key: "getLog", Value: logName}}).Decode(&res); err != nil {
			return err
		}
		for _, l := range res.Log {
			fmt.Fprintln(e.out, l)
		}
		return nil
	default:
		return fmt.Errorf("unsupported show target %q", target)
	}
}

func (e *Engine) handleLimitCommand(args []string) error {
	if len(args) == 0 {
		if e.maxRows == 0 {
			fmt.Fprintln(e.baseOut, "SQL default row limit: unlimited (0)")
		} else {
			fmt.Fprintf(e.baseOut, "SQL default row limit: %d (0 = unlimited)\n", e.maxRows)
		}
		return nil
	}
	arg := strings.ToLower(args[0])
	if arg == "off" || arg == "none" || arg == "unlimited" {
		e.maxRows = 0
		e.maxRowsExplicit = true
		fmt.Fprintln(e.baseOut, "SQL default row limit set to unlimited (0)")
		return nil
	}
	n, err := strconv.ParseInt(arg, 10, 64)
	if err != nil || n < 0 {
		return fmt.Errorf("invalid limit %q: expected a non-negative integer or 'off'", args[0])
	}
	e.maxRows = n
	e.maxRowsExplicit = true
	if n == 0 {
		fmt.Fprintln(e.baseOut, "SQL default row limit set to unlimited (0)")
	} else {
		fmt.Fprintf(e.baseOut, "SQL default row limit set to %d\n", n)
	}
	return nil
}

func (e *Engine) handleFormatCommand(args []string) error {
	if len(args) == 0 {
		fmt.Fprintf(e.baseOut, "SQL output format: %s\n", e.sqlFormat)
		return nil
	}
	mode := strings.ToLower(args[0])
	switch mode {
	case "md":
		mode = "markdown"
	case "v":
		mode = "vertical"
	}
	switch mode {
	case "table", "json", "csv", "tsv", "markdown", "vertical":
		e.sqlFormat = mode
		fmt.Fprintf(e.baseOut, "SQL output format set to %s\n", mode)
		return nil
	default:
		return fmt.Errorf("invalid format %q: expected table, json, csv, tsv, markdown, or vertical", args[0])
	}
}

func (e *Engine) handleTimingCommand(args []string) error {
	if len(args) == 0 {
		e.timing = !e.timing
	} else {
		switch strings.ToLower(args[0]) {
		case "on", "true", "1":
			e.timing = true
		case "off", "false", "0":
			e.timing = false
		default:
			return fmt.Errorf("invalid timing option %q: expected on or off", args[0])
		}
	}
	if e.timing {
		fmt.Fprintln(e.baseOut, "Timing is on.")
	} else {
		fmt.Fprintln(e.baseOut, "Timing is off.")
	}
	return nil
}

func (e *Engine) handleOutCommand(rawPath string) error {
	path := strings.TrimSpace(rawPath)
	if len(path) >= 2 && ((path[0] == '"' && path[len(path)-1] == '"') || (path[0] == '\'' && path[len(path)-1] == '\'')) {
		path = path[1 : len(path)-1]
	}
	if path == "" {
		if e.outFile == nil {
			fmt.Fprintln(e.baseOut, "Output is already stdout")
			return nil
		}
		err := e.closeOutFile()
		fmt.Fprintln(e.baseOut, "Output restored to stdout")
		return err
	}
	if strings.HasPrefix(path, "~/") {
		if home, err := os.UserHomeDir(); err == nil {
			path = filepath.Join(home, path[2:])
		}
	}
	f, err := os.Create(path)
	if err != nil {
		return fmt.Errorf("open output file %q: %w", path, err)
	}
	if e.outFile != nil {
		_ = e.outFile.Close()
	}
	e.outFile = f
	e.out = f
	e.outFormatter = &output.Formatter{
		Mode:  e.formatter.Mode,
		Color: false,
		Out:   f,
	}
	fmt.Fprintf(e.baseOut, "Output redirected to %s\n", path)
	return nil
}

func (e *Engine) handlePsetCommand(raw string) error {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		fmt.Fprintf(e.baseOut, "Pager: %s\n", e.pager.Describe())
		return nil
	}
	parts := strings.Fields(trimmed)
	name := strings.ToLower(parts[0])
	if name != "pager" {
		return fmt.Errorf("unsupported \\pset parameter %q: only 'pager' is supported", parts[0])
	}
	rest := strings.TrimSpace(trimmed[len(parts[0]):])
	if rest == "" {
		fmt.Fprintf(e.baseOut, "Pager: %s\n", e.pager.Describe())
		return nil
	}
	switch strings.ToLower(rest) {
	case "on", "true", "1", "yes":
		e.pager.EnableAuto()
	case "off", "false", "0", "no":
		e.pager.Disable()
	case "always":
		e.pager.EnableAlways()
	case "default":
		e.pager.ResetDefault()
	default:
		cmd := rest
		if len(cmd) >= 2 && ((cmd[0] == '\'' && cmd[len(cmd)-1] == '\'') || (cmd[0] == '"' && cmd[len(cmd)-1] == '"')) {
			cmd = strings.TrimSpace(cmd[1 : len(cmd)-1])
		}
		if cmd == "" {
			return fmt.Errorf("usage: \\pset pager [on|off|always|default|<command>]")
		}
		e.pager.SetCommand(cmd)
	}
	fmt.Fprintf(e.baseOut, "Pager: %s\n", e.pager.Describe())
	return nil
}

func (e *Engine) handleSQLMetaCommand(args []string) error {
	if len(args) > 0 {
		return e.handleFormatCommand(args)
	}
	fmt.Fprintf(e.baseOut, "SQL queries are active directly (format: %s). Run SELECT ..., EXPLAIN SELECT ..., EXPLAIN ANALYZE SELECT ..., or \\format table|json|csv|tsv|markdown|vertical.\n", e.sqlFormat)
	return nil
}

func (e *Engine) printHelp() {
	fmt.Fprint(e.baseOut, wrapHelpText(`Shell Help:
  show dbs / show databases    Show database names and sizes
  use <db>                     Switch current database
  show collections / tables    Show collections in current database
  show indexes [from|on] <c>   Show indexes on a collection (columns: name, key, unique, sparse, expireAfterSeconds, partialFilterExpression, v, hidden); nonexistent collection errors with Collection "<db>.<coll>" not found. (exit 1); existing collection with no indexes returns a friendly empty result (exit 0)
  DESCRIBE / DESC / \d <c> [LIMIT n]  Profile collection schema (default n=100, range 1-10000). Total comes from EstimatedDocumentCount and is shown as "~M"; M<=N reads N+1 docs and labels "(full scan)" with exact M only when exhausted; underestimated M truncated at N labels "(partial scan)" with "~M"; M>N uses $sample and labels "Sampled N of ~M documents (random sample)". Sampling notes go to stderr for json/csv/tsv and any \out export. Max 2 nested levels, 80-char examples, max 200 fields; nonexistent collection errors with Collection "<db>.<coll>" not found. (exit 1); missing args/invalid LIMIT report line:col and hint. A standalone JS variable named desc triggers the missing-collection error (known trade-off).
  show users / roles           Show users or roles in current database
  show profile                 Show 5 most recent system.profile entries
  show log [global|rs]         Show recent server log entries
  it                           Iterate next batch of current cursor
  cls                          Clear screen
  load("<file.js>")            Execute a JavaScript file
  pwd() / ls() / cat("<f>")    Local filesystem helpers
  exit / quit                  Exit the shell

SQL Queries & DML:
  SELECT ... FROM <coll>       Run SQL query (WHERE, CASE WHEN, UNNEST, GROUP BY, HAVING, JOIN, ORDER BY, LIMIT)
  WITH cte AS (...) SELECT ... Common Table Expressions (CTEs) and subqueries (FROM/JOIN/IN)
  INSERT INTO <coll> (...)     Insert or upsert documents (VALUES (...), ON CONFLICT ... DO NOTHING/UPDATE)
  UPDATE <coll> SET ... [WHERE] Update documents ($set / $inc; without WHERE is destructive)
  DELETE FROM <coll> [WHERE]   Delete documents (without WHERE or with WHERE TRUE/1/1=1 is destructive)
  EXPLAIN <SQL>                Print the compiled MongoDB command / Aggregation Pipeline
  EXPLAIN ANALYZE SELECT ...   Execute the read-only SQL query with MongoDB executionStats (timing, counts, index, plan stages, index advice; write statements and $out/$merge rejected; LIMIT 0 uses queryPlanner with zero execution stats; supports all SELECT features including JOIN/LIKE/HAVING/OFFSET/three-valued predicates)
  SQL support matrix           docs/sql-support.md (also help("sql")) lists supported syntax, NULL/missing field and _id semantics, same-database equality JOIN limits, and unsupported-syntax alternatives; unsupported-syntax errors report line/column plus a matrix hint
  \format [table|json|csv|tsv|markdown|vertical]  Switch SQL output format (aliases: md, v)
  \limit [N|off]               Set default row cap for SQL SELECT without LIMIT (0/off = unlimited)
  \timing [on|off]             Toggle execution timing for queries and commands
  \out [file] / \o [file]      Redirect query output to a file (omit file to restore stdout)
  \history [n]                Show the last n REPL history entries (default 20, max retained 1000); \history clear empties memory and the history file. Entries are redacted (credentials masked as ***).
  \hints                      Show the short first-run "Next steps" guide again (same text shown once at the first interactive REPL startup; auto output is skipped by --quiet and never shown for scripts/--eval/non-TTY).
  \e                          Interactive REPL only: edit the current input buffer (including multi-line continuation text) in an external editor; on save+exit the edited content is submitted as REPL input. Editor priority: $VISUAL, then $EDITOR, then platform default (vi on Unix-like systems, notepad on Windows); empty/whitespace values are skipped. Commands with arguments (for example code --wait or vim -f) are split respecting quotes and executed directly without a shell. Temp files use system temp dir mongo-go-edit-*.js/.sql with mode 0600 and are always removed; read-back is capped at 1 MiB. Empty/whitespace or deleted files cancel; non-zero exit reports status and preserves the buffer; edited content is redacted and added to history (\e itself is not), updates the previous query for \watch, honors --readonly/--dry-run/\out, and keeps incomplete edited content in the REPL continuation buffer instead of erroring. Non-interactive entry points reject \e.
  \connect [<mongodb-uri>]    Switch the live connection at runtime (mongodb:// or mongodb+srv:// only, parsed with the startup URI parser; profiles/aliases unsupported). No argument prints the current connection summary (scheme, host:port, database, username; password masked) without reconnecting. URI without database defaults to test; same URI reconnect is idempotent. New connection is pinged before swapping: failures or Ctrl-C keep the old connection/db/variables/format/paging unchanged (errors on stderr, REPL continues; scripts/--eval/--shell init abort non-zero). Refused while \out is active. Success clears the previous-query record used by \watch, closes old cursors, and invalidates old db.getMongo()/db/collection/cursor handles with a connection switched/closed (连接已切换/已关闭) error; JS variables and \limit/\timing/\format/\pset are preserved. --readonly/--dry-run/--yes persist across \connect; --nodb can \connect to attach a real connection; restart the process to change safety mode. In --shell init scripts/--eval, multiple \connect commands leave the REPL on the last successful connection/db (earlier connections closed); a failed init \connect exits non-zero without entering the REPL. At REPL entry the banner/prompt show the final connection/target (credentials masked; host, database, username visible), the init previous-query record is cleared so \watch cannot replay init queries, any leftover \out export is flushed/closed (short stderr notice, file content kept), and \limit/\timing/\format/\pset and --readonly/--dry-run remain in effect. Init scripts are never written to history; interactive \connect URIs are saved redacted (user:***@host); passwords go directly to the driver without a shell.
  \watch [interval] [count]    Re-run the previous read-only query every interval seconds (default 2; decimals like 0.5 allowed, minimum effective 1ns; count is a positive integer). Non-TTY/scripts/--eval/--shell init must pass count. Optional mutually exclusive diff flags --diff, --no-diff, --diff-only may appear in any position: \watch [--diff|--no-diff|--diff-only] [interval] [count] (duplicates/unknown options are usage errors). Diff defaults to auto: only an interactive TTY with color enabled and \format table or vertical highlights changes; non-TTY, --no-color, NO_COLOR, and json/csv/tsv/markdown keep the original plain output without added ANSI or text, while explicit --diff/--diff-only in non-TTY or machine formats errors before the loop. First round builds the single baseline (max 10,000 rows or 8 MiB) and shows the full result unhighlighted; later rounds match by _id (else full-row content hash) and mark added rows green, changed rows yellow, removed rows. --diff shows the full result plus Added X, Changed Y, Removed Z and up to 10 removed identifiers (... and N more beyond that); --diff-only shows only added/changed rows plus the summary and prints the header plus No changes. when nothing changed; vertical highlights changed fields. Too-large results fall back to plain output with diff disabled: result too large printed once; \limit participates in diffing; pager q still updates the baseline; new watch, successful \connect, round failure, and Ctrl-C clear it. Replays only SQL SELECT, find/findOne/aggregate/count, or EXPLAIN; writes, DDL, $out/$merge are rejected (\watch 只重放只读查询). First run is immediate, then waits interval after each run; Ctrl-C stops and returns to the prompt with db/variables/\limit/\timing preserved. TTY (stdin+stdout terminals) clears screen and prints a header each iteration; non-TTY (including redirected stdout) prints one header line plus results and requires count. \format/\limit/\timing apply every round; JSON rounds are separated by the [watch] header line (not merged into one array). Refused while \out is active. TTY rounds page via PAGER/\pset pager: q skips the current round and continues, Ctrl-C exits the loop; non-TTY/\pset pager off print directly.
  \pset / \pset pager          Show current pager status (view status)
  \pset pager on|off|always     Enable auto paging, disable paging, or always page
  \pset pager default           Restore initial PAGER-derived state (off if PAGER empty/off)
  \pset pager <command>         Set pager command with arguments (e.g. \pset pager less -S)
                               Default less -SR; PAGER env supported; disabled on non-TTY
                               and for \out; size uses LINES/COLUMNS or falls back to 24x80

Common DB / Collection / Cluster Methods:
  db / db.getName()            Current database name
  db.getMongo()                Connection handle (getDB(name), getDBNames())
  db.stats()                   Current database statistics
  db.getCollectionInfos()      Detailed collection metadata
  db.runCommand({...})         Run a raw database command
  ObjectId / ObjectId.isValid Construct ObjectId; validate 24-char hex string or ObjectId instance
  EJSON.stringify/parse        Extended JSON round-trip (relaxed default, optional canonical/relaxed:false)
  mongosh differences          See docs/mongosh-compat.md; unsupported mongosh entries print an
                               actionable hint on stderr (scripts exit non-zero)
  db.<coll>.find({...})        Query documents (.sort/.limit/.skip/.toArray/.explain)
  db.<coll>.findOne({...})     Find a single document
  db.<coll>.insertOne/Many     Insert document(s) (legacy: insert)
  db.<coll>.updateOne/Many     Update document(s) (legacy: update)
  db.<coll>.deleteOne/Many     Delete document(s) (legacy: remove)
  db.<coll>.bulkWrite([...])   Execute bulk write operations
  db.<coll>.countDocuments(f)  Count matching documents (legacy: count)
  db.<coll>.aggregate([...])   Run an aggregation pipeline
  db.<coll>.createIndex({...}) Create an index (getIndexes/dropIndex)
  rs.status() / rs.conf()      Replica set status and config
  sh.status()                  Sharded cluster status

Authentication, Profiles & Secrets:
  Password priority:           explicit -p <value> > bare -p prompt > MONGO_GO_PASSWORD > TTY prompt
                               (non-TTY exits 1; bare -p in non-TTY does not use MONGO_GO_PASSWORD)
  Profiles never store passwords; --save-profile strips URI passwords and omits the field.
                               Legacy profiles with plaintext passwords load with a one-time
                               stderr warning; re-saving removes the secret.
  --list-profiles              Redacted summaries only.
                               REPL history persists in ~/.mongo-go_history (override with
                               MONGO_GO_HISTORY; legacy ~/.mongo_go_history is migrated/redacted
                               when the new default is missing, never overwriting an existing
                               new file; directory 0700, file 0600, default limit 1000,
                               consecutive duplicates collapsed; --no-history disables both
                               reading and writing). Only interactive REPL inputs are recorded
                               (pipes, scripts, --eval and --shell init are never saved).
                               Credentials are redacted before saving (***) - URI userinfo and
                               ?password= query parameters, db.auth(...), --password/-p and
                               MONGO_GO_PASSWORD. Existing history is cleaned on startup; corrupt
                               lines are skipped with one warning and write failures warn once.
                               Single-line db.auth("u","p") and db.auth("u","p","SCRAM-SHA-256")
                               are masked; object-option db.auth("u","p",{mechanism:...}) and
                               multi-line .auth( are not covered.

Write Safety:
  --readonly                   Block all writes client-side (exit 3); reads still work. Client-side
                               allowlist guard, not a substitute for a server-side read-only user.
                               runCommand/adminCommand use a read-only whitelist; explain/aggregate/
                               mapReduce are classified recursively; mapReduce is read-only only for
                               out:{inline:<truthy>} (no other keys); string out (including "inline")
                               is treated as a write.
  --dry-run                    Preview writes on stderr: "[dry-run] NOT EXECUTED: <summary>" followed
                               by "DRY-RUN: nothing executed"; reads still run; stdout stays pure data.
                               JS writes return {acknowledged:false, dryRun:true}; aggregate $out/$merge
                               skip values support toArray()/hasNext(). Unknown commands refused (exit 3).
  --yes / -y                   Confirm destructive ops in non-REPL runs; skip REPL confirmation prompts.
                               Never overrides --readonly and never makes --dry-run execute.
  REPL destructive prompts:    y/yes to proceed; anything else/EOF cancels with no changes.
  Priority: --readonly > --dry-run > confirmation (--yes / REPL) > execute.
  Confirmation only occurs in the interactive REPL; -f/--eval/positional scripts/stdin/pipes use
  non-REPL rules even when stdin is a terminal. A refused op changes nothing, but earlier executed
  statements are not rolled back; only --dry-run guarantees zero changes.
  Destructive: empty-filter deleteMany/updateMany/remove/findOneAnd*; empty-filter multi-doc
  bulkWrite/initialize*BulkOp().execute(); drop()/dropDatabase()/dropIndexes(); aggregate $out;
  SQL UPDATE/DELETE without WHERE or with tautological WHERE (TRUE, 1, 1=1 and AND combinations).
  Ordinary writes (deleteOne/updateOne/replaceOne even with empty filters, $merge, dropIndex(name),
  renameCollection, createIndex, ...) do not prompt; non-REPL destructive without --yes exits 3.

Exit Codes:
  0  success (including --dry-run with no write previews)
  1  query / syntax / runtime / unknown help topic / missing password /
     DESCRIBE or SHOW INDEXES on a nonexistent collection
  2  CLI usage or flag error
  3  safety refusal (--readonly, unknown command under --dry-run, destructive without --yes;
     a non-interactive JS script that catches SecurityError in try/catch still exits 3)
  4  --dry-run previewed at least one write operation

Line Editing Shortcuts (Readline):
  Ctrl+A / Ctrl+E              Move cursor to start / end of line
  Ctrl+B / Ctrl+F              Move cursor back / forward one character
  Alt+B  / Alt+F               Move cursor back / forward one word
  Ctrl+H / Backspace           Delete character before cursor
  Ctrl+W / Alt+Backspace       Delete word before cursor (macOS: Option+H)
  Alt+D                        Delete word after cursor
  Ctrl+U / Ctrl+K              Kill to start / end of line
  Ctrl+Y / Ctrl+_              Yank (paste) killed text / Undo
  Ctrl+R / Ctrl+S              Reverse / forward history search (case-insensitive)
  Ctrl+L / Tab                 Clear screen / Auto-complete (DBs, collections, SQL, methods)

REPL Tab completion (interactive TTY prompt only):
  Trigger        Press Tab at the interactive REPL prompt. Disabled for non-TTY stdin,
                 pipes, scripts, --eval, --shell init scripts, the pager, and \watch loops.
  Coverage       Meta-command names at line start (\connect, \watch, \history, \hints, \pset,
                 \format, \out, \limit, \timing, \e, \?, \d, \o, \sql) and known argument
                 values (\format table/json/csv/tsv/markdown/vertical, \pset pager
                 on/off/always/default, \history clear, \timing on/off, \limit). SQL
                 keywords match case-insensitively and complete uppercase, collections
                 complete after FROM/JOIN/INTO/UPDATE, and fields complete when one
                 collection is unambiguous. JS completes db. collections,
                 db.<collection>. methods, use databases, show dbs/collections, and current
                 session JS variables.
  Source & cache Field candidates prefer listIndexes index keys; when index information is
                 insufficient, each collection may be sampled at most once per 30s cache
                 period with a bounded read-only sample of at most 20 documents using
                 maxTimeMS within the 200ms completion budget, extracting field names only
                 and immediately discarding contents (document bodies never cached/logged/
                 displayed; system.* collections skipped). Timeout/failure/insufficient
                 budget silently drops field candidates without affecting static candidates.
                 Sampling works under --readonly, executes no user queries, and never writes.
                 Catalog metadata (listDatabases/listCollections/listIndexes) is cached for
                 30s and invalidated after successful use or \connect (failed \connect keeps
                 the old cache); \connect lines trigger no queries at all; candidates/errors
                 never contain passwords or URI credentials.
  Timeout        Catalog lookups cap at 200ms; timeout/failure silently degrades to static
                 candidates (meta commands, keywords, methods, variables); concurrent
                 lookups of the same dataset share one query.
  Display        1 candidate completes inline; multiple complete the common prefix and list
                 deterministic candidates (prefix match then alphabetical, original case,
                 special/space names quoted per syntax) capped at 50 with a remaining-count
                 marker; Tab never executes the line or inserts a newline; empty lines do
                 nothing and multi-line input is preserved.
  Separate from  the outer-shell completion command: mongo-go completion bash|zsh|fish
                 only completes CLI arguments before mongo-go starts (see --help / README).

Topic Help:
  help("<topic>")              Focused help with examples (also: help <topic>)
  Topics: cluster, connect, crud, describe, find, format, index, pset, shell, sql, watch
  \history [n] / \history clear  Show recent REPL history (default 20) or clear memory and file
  \e                          Edit the current REPL input buffer in $VISUAL/$EDITOR/default editor (interactive only)
  \hints                      Show the first-run "Next steps" guide again
  --no-history                 Disable REPL history loading and saving (also MONGO_GO_HISTORY path)
  \? [topic]                   Alias for help / help("<topic>")
`, helpWrapWidth))
}

func humanBytes(b int64) string {
	const unit = 1024.0
	f := float64(b)
	switch {
	case f >= unit*unit*unit:
		return fmt.Sprintf("%.2f GiB", f/(unit*unit*unit))
	case f >= unit*unit:
		return fmt.Sprintf("%.2f MiB", f/(unit*unit))
	case f >= unit:
		return fmt.Sprintf("%.2f KiB", f/unit)
	default:
		return fmt.Sprintf("%d B", b)
	}
}

func adjustInspectErrorPosition(err error, baseLine, baseCol int) error {
	var se *inspectSyntaxError
	if errors.As(err, &se) {
		line, col := sql.CombineLineCol(baseLine, baseCol, se.line, se.column)
		cp := *se
		cp.line = line
		cp.column = col
		return &cp
	}
	var sqlErr *sql.SyntaxError
	if errors.As(err, &sqlErr) {
		line, col := sql.CombineLineCol(baseLine, baseCol, sqlErr.Line, sqlErr.Column)
		cp := *sqlErr
		cp.Line = line
		cp.Column = col
		return &cp
	}
	return err
}
