package main

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"github.com/wgzhao/mongo-go/internal/client"
	"github.com/wgzhao/mongo-go/internal/completion"
	"github.com/wgzhao/mongo-go/internal/config"
	"github.com/wgzhao/mongo-go/internal/engine"
	"github.com/wgzhao/mongo-go/internal/hints"
	"github.com/wgzhao/mongo-go/internal/output"
	"github.com/wgzhao/mongo-go/internal/repl"
)

var (
	version   = "0.9.0"
	commit    = "none"
	buildTime = "unknown"
)

func main() {
	os.Exit(run())
}

func run() int {
	if compArgs, ok := config.CompletionCommandArgs(os.Args[1:]); ok {
		return handleCompletionArgs(compArgs, os.Stdout, os.Stderr)
	}

	opts, fs, err := config.Parse(os.Args[1:])
	if err != nil {
		fmt.Fprintf(os.Stderr, "Error: %s\n", config.RedactText(err.Error()))
		return 2
	}

	if opts.Help {
		fmt.Println("Usage: mongo-go [options] [connection string or db] [file.js ...]")
		fmt.Println("\nOptions:")
		fs.PrintDefaults()
		fmt.Println(`
Authentication & password priority:
  1. Explicit -p <value> / --password=<value>
  2. Bare -p (prompts for a password interactively; non-TTY exits 1 and does not
     fall back to MONGO_GO_PASSWORD)
  3. MONGO_GO_PASSWORD environment variable (when a profile/username needs a password)
  4. Interactive prompt on a TTY; non-TTY exits with code 1 without connecting
  A -p followed by a non-flag argument is treated as the password value; use --
  to separate it from a script path or positional target.
  -p <value> > bare -p > MONGO_GO_PASSWORD > TTY prompt / non-TTY error.

Profiles & secrets:
  Profiles never store plaintext passwords. --save-profile strips URI passwords and
  omits the password field; use MONGO_GO_PASSWORD or -p when connecting. Legacy
  profiles with plaintext passwords still load with a one-time stderr warning, and
  re-saving removes the secret. Credentials in URIs, db.auth(...) calls (single-line
  forms; see known boundaries), profile output, banners and errors are masked as ***.

REPL History (persistent, default ~/.mongo-go_history):
  Path & permissions  Interactive REPL input is saved to ~/.mongo-go_history by
               default (override with MONGO_GO_HISTORY=<path>). A missing parent
               directory is created with mode 0700; the history file is mode 0600.
               Migration: when the default ~/.mongo-go_history does not exist but
               the legacy ~/.mongo_go_history does, its entries are redacted and
               migrated with the same 0600/limit/dedupe rules and the legacy file
               is rewritten redacted (or removed) so no plaintext credentials remain;
               if ~/.mongo-go_history already exists it is never overwritten (the
               legacy file is only scrubbed of credentials).
               Only interactive REPL inputs are recorded: non-TTY stdin, pipes,
               --eval, -f/script files, positional scripts, and --shell init scripts
               are never written to history; inputs typed after entering the REPL are.
  Limit & writes     The most recent 1000 entries are retained (oldest dropped);
               consecutive duplicate commands are stored once. Appends use O_APPEND
               + fsync and are serialized with a lock so concurrent mongo-go
               processes never truncate or corrupt each other; Ctrl-C/exit leaves
               existing history intact. Startup skips corrupt/oversized lines (or
               degrades to empty history) with a one-time warning; read/write failures
               (read-only directory, disk full, permission denied) warn once and keep
               the shell usable with in-memory history.
  Commands           \history [n]  Show the last n entries (default 20); follows
               \pset pager and prints redacted entries. \history clear empties both
               memory and the history file and confirms. \history is listed in \?
               and help("shell"). \watch loops do not append duplicates; \out and
               other meta-commands are recorded normally.
  Redaction          Credentials never reach disk in plaintext: MongoDB URI userinfo
               and ?password= query parameters, single-line db.auth(...) calls,
               --password/-p values, and MONGO_GO_PASSWORD are masked as *** before
               saving (same redaction used by \connect and startup history cleanup);
               existing history is atomically scrubbed on startup. \history output
               stays redacted.
  Disable            --no-history disables both loading and writing the history file
               (session-only in-memory history remains). MONGO_GO_HISTORY pointing at
               an unwritable path degrades with one warning and never blocks startup.

Inspection (DESCRIBE / SHOW INDEXES):
  DESCRIBE <coll> [LIMIT n] / DESC <coll> [LIMIT n] / \d <coll> [n]
               Profile fields (types, presence, examples). Default n=100, valid range
               1-10000. Total comes from EstimatedDocumentCount and is shown as "~M"
               (estimate). M<=N reads N+1 docs and only labels "(full scan)" with an
               exact M when exhausted; if the estimate was low and N+1 docs exist it
               reports "(partial scan)" with "~M" (>= N); M>N uses $sample and reports
               "Sampled N of ~M documents (random sample)". Nested paths expand to 2
               levels, examples truncate at 80 chars, display caps at 200 fields.
               Sampling notes go to stderr for json/csv/tsv and any \out export.
               Nonexistent collection prints Collection "<db>.<coll>" not found. and
               exits 1. Missing args / invalid LIMIT report line:col plus a usage hint.
  SHOW INDEXES [FROM|ON] <coll>
               Show name, key, unique, sparse, expireAfterSeconds,
               partialFilterExpression, v, hidden. Nonexistent collection errors with
               Collection "<db>.<coll>" not found. (exit 1); an existing collection
               with no indexes prints a friendly empty result (exit 0).

SQL EXPLAIN ANALYZE:
  EXPLAIN ANALYZE SELECT ...   Run the read-only Find/Aggregation query with MongoDB
               executionStats and print stable fields: executionTimeMillis, nReturned,
               totalDocsExamined, totalKeysExamined, indexUsed (COLLSCAN when no index),
               and planStages. With \format json it prints one JSON object with those
               fields plus advice. Errors, warnings, and the COLLSCAN index hint go to
               stderr; \out exports pure data. EXPLAIN only previews the compiled command
               (works in --nodb); EXPLAIN ANALYZE executes the read-only query.
               UPDATE/DELETE/INSERT and pipelines containing $out/$merge are rejected.
               LIMIT 0 uses queryPlanner with zero execution stats (executionTimeMillis,
               nReturned, totalDocsExamined, totalKeysExamined are 0; find never sends
               limit: 0, which MongoDB treats as unlimited).
               --readonly allows it; --dry-run runs it without a write preview (exit 0).
               Works with all supported SELECT features (expressions/aliases, DISTINCT,
               three-valued WHERE/NOT/IN/BETWEEN/LIKE, GROUP BY/HAVING, ORDER BY/LIMIT/
               OFFSET, INNER/LEFT JOIN, UNNEST, CTEs/subqueries).
               See docs/sql-support.md for the complete SQL syntax matrix, NULL/missing
               field and _id semantics, JOIN/subquery limits, and unsupported-syntax
               rewrite guidance (also available via help("sql")).

Init scripts & --shell:
  mongo-go --shell init.js    Execute --eval / -f / positional script file(s) first,
               then enter the interactive REPL on the same connection, database
               context, JS variables, and session settings (use db, \format, \timing,
               \limit). Init scripts use normal non-REPL defaults (SELECT row limit
               unlimited unless --max-rows or \limit is given); when entering the REPL,
               the interactive default maxRows=1000 is applied only if neither
               --max-rows nor a script's \limit set the limit (a script \limit 7 stays
               7). Scripts execute through the normal file/eval entry points with
               non-REPL write safety rules. A script/eval error prints Error: ... and
               exits non-zero (1, or 3 for safety refusals) without entering the REPL;
               quit(n) also exits without entering the REPL. --shell --eval "..." works
               the same way. --shell without scripts is identical to ordinary
               interactive mode. On non-TTY stdin (pipe/redirect) --shell never waits
               for interactive input: it stays non-interactive and exits after scripts
               or stdin, so scripted calls never hang.
  \connect in init scripts
               Init scripts/--eval may run \connect <mongodb-uri> one or more times
               (including from --nodb); the REPL starts on the last successful
               connection and database, with earlier connections closed by the normal
               switch rules and the final read-only/safety state preserved. A failed
               init \connect prints a redacted Error: ..., exits non-zero (1), and does
               not enter the REPL. The startup banner is printed once after init on the
               final connection (redacted; host, database, username visible). Entering
               the REPL clears the previous-query record, so \watch cannot replay an
               init-script query until a new read-only query runs. A \out export left
               active by init is flushed and closed before the REPL, with a short notice
               on stderr (the file content is kept and REPL output returns to stdout).
               Init scripts are never written to history; interactive REPL input is
               saved normally with \connect credentials redacted.

Pager (PAGER / \pset pager):
  PAGER env      Pager command with optional arguments (for example PAGER='less -SR').
                 Unset defaults to 'less -SR' (-S wide lines, -R passes ANSI color
                 through). An empty value or off/none/false disables paging. Commands
                 are split on whitespace (quotes supported) and invoked directly without
                 a shell.
  \pset          Show current pager status (same as \pset pager).
  \pset pager    Show current pager status.
  \pset pager on | off | always | default | <command>
                 Enable auto paging (long/wide output), disable, always page, restore the
                 initial PAGER-derived state (including disabled when PAGER is empty/off),
                 or set a command with arguments (for example \pset pager less -S).
  Terminal size  Pagination threshold uses LINES/COLUMNS when set, otherwise falls
                 back to 24x80.
  Paging is enabled by default only in the interactive REPL on a TTY; pipes,
  redirection, scripts, --eval, -f, and non-interactive stdin never page (even if
  \pset pager on). \out file exports stay pure data and are never paged. Quitting the
  pager with q preserves shell variables, current database, and session settings.
  Pager launch failures fall back to direct output without losing data.

External Editor (\e, interactive REPL only):
  \e           Open the current input buffer (including accumulated multi-line
               continuation text) in an external editor. After saving and exiting,
               the edited content is submitted once as ordinary REPL input (statement
               splitting, SQL/JS detection, meta-commands, multi-line statements).
               Arguments or extra content report a usage error without launching an
               editor. \e itself is never recorded in history; edited content enters
               history redacted and updates the previous read-only query for \watch.
               Successful complete submissions clear the buffer/continuation state; if
               edited content still ends in an incomplete statement it stays in the
               REPL continuation buffer ("... " prompt or another \e edit) instead of
               reporting a syntax error and discarding it.
  Selection    Priority: $VISUAL -> $EDITOR -> platform default (vi on Unix-like
               systems, notepad on Windows). Empty or whitespace-only values count as
               unset and fall through. If the selected editor is unavailable, \e reports
               an error explaining how to set EDITOR (for example export EDITOR="vim"
               or export EDITOR="code -w"), preserves the buffer, and returns to the
               prompt without hanging.
  Arguments    Editor commands may include arguments (code -w, vim -f); commands
               are split on whitespace respecting quotes and executed directly without
               a shell on Unix and Windows. The editor reuses the user terminal
               stdin/stdout/stderr and inherits the environment (TERM unchanged).
  Terminal     Before launch terminal raw mode is exited and echo/signal handling is
               restored; after the editor exits the REPL input state is restored even
               on non-zero exit or crash.
  Temp file    os.CreateTemp in the system temp directory with mode 0600 and a
               recognizable mongo-go-edit-*.js or .sql name; only the current buffer
               is written (no logs/history). Always removed after success, failure, or
               Ctrl-C. Read-back is capped at 1 MiB; oversized content is rejected with
               an error and never executed.
  Cancel/Exit  Newlines are normalized. Empty/whitespace-only or deleted files cancel
               without executing or changing the previous-query record. A non-zero
               editor exit prints "Editor exited with status N; nothing executed." and
               preserves the original buffer without executing or updating history/last
               query.
  Execution    Edited content follows normal input rules: --readonly/--dry-run apply
               (no bypass), \out active writes output to the export file, and password
               redaction still applies. Scripts, --eval, non-TTY stdin, and --shell init
               inputs reject \e with an explicit error (non-zero exit in scripts) and
               never launch an editor.

Runtime Connect (\connect [<mongodb-uri>]):
  \connect <mongodb-uri>
               Reconnect live at runtime. Only mongodb:// and mongodb+srv:// URIs
               are accepted, parsed by the same startup URI parser (URI auth/TLS/
               directConnection/readPreference options apply; profiles/aliases are
               not accepted by \connect). A URI without a database selects test
               (never inherits the old database); same-URI reconnect is idempotent.
               The new connection is pinged before swapping; any failure (invalid
               URI/auth/timeout/DNS) or Ctrl-C keeps the old connection, database,
               variables, and \format/\limit/\timing/\pset settings unchanged.
               Errors go to stderr and return to the REPL prompt; scripts/--eval/
               --shell init abort with non-zero exit and stop later statements.
  \connect    With no argument prints the current connection summary (scheme,
               host:port, database, username; password masked) without connecting.
               Refused while \out is active (close the export first).
               On success the previous-query record for \watch is cleared, old
               cursors and db.getMongo()/db/collection handles are invalidated with
               an explicit "connection switched/closed (连接已切换/已关闭)" error,
               the old connection is closed, JS variables are kept by value, and
               \limit/\timing/\format/\pset preferences are preserved.
               --readonly/--dry-run/--yes remain bound to the process across \connect
               (writes stay blocked/previewed); --nodb can \connect to a real server;
               changing safety mode requires restarting the process. Passwords are
               masked in all output/errors/summary/prompt; \connect URIs are saved
               to history redacted (user:***@host); passwords go directly to the
               driver without a shell.

REPL Tab completion (interactive TTY prompt only):
  Trigger        Press Tab at the interactive REPL prompt (REPL Tab completion). Disabled for non-TTY stdin,
                 pipes, scripts, --eval, --shell init scripts, the pager, and \watch
                 loops; completion never performs database writes (works under --readonly).
  Coverage       Meta-command names at line start (\connect, \watch, \history, \hints, \pset,
                 \format, \out, \limit, \timing, \?, \d, \o, \sql) and known args
                 (\format table/json/csv/tsv/markdown/vertical, \pset pager
                 on/off/always/default, \history clear, \timing on/off, \limit). SQL
                 keywords match case-insensitively and complete uppercase, collections
                 complete after FROM/JOIN/INTO/UPDATE, and fields complete when the
                 owning collection is unambiguous. JS completes db. collections,
                 db.<collection>. methods, use databases, show dbs/collections, and
                 current session JS variables.
  Source/cache   Field candidates prefer listIndexes index keys; when index information is
                 insufficient, each collection may be sampled at most once per 30s cache
                 period with a bounded read-only sample of at most 20 documents using
                 maxTimeMS within the 200ms completion budget, extracting field names only
                 and immediately discarding contents (document bodies never cached/logged/
                 displayed; system.* collections skipped). Timeout/failure/insufficient
                 budget silently drops field candidates without affecting static candidates.
                 Sampling works under --readonly, executes no user queries, and never writes.
                 Catalog metadata (listDatabases/listCollections/listIndexes) is cached for
                 30s and invalidated by successful use or \connect (failed \connect keeps old
                 cache) so old-database candidates are never reused; \connect lines trigger
                 no queries at all; candidates/errors never include passwords or URI
                 credentials.
  Timeout        Catalog lookups cap at 200ms; timeout/failure silently degrades to
                 static candidates (meta commands, keywords, methods, variables);
                 duplicate concurrent lookups share one query.
  Display        One candidate completes inline; multiple complete the common prefix and
                 list deterministic candidates (prefix match then alphabetical, original
                 case preserved, special/space names quoted per syntax) capped at 50 with
                 a remaining-count marker; Tab never executes the line or inserts a
                 newline; empty lines do nothing and multi-line input is preserved.
  Distinct from  Outer shell completion below: mongo-go completion bash|zsh|fish only
                 completes CLI arguments before mongo-go starts.

Shell completion (outer CLI arguments only; separate from REPL Tab completion):
  mongo-go completion bash|zsh|fish
               Print a completion script for mongo-go CLI flags/arguments to stdout
               and exit 0 without loading profiles, reading connection settings, or
               connecting to MongoDB. Missing or unsupported shell names print usage
               to stderr and exit 2 with empty stdout. The scripts never edit rc files,
               define mongo-go wrappers/aliases, or invoke interactive/--shell modes.
               bash: source <(mongo-go completion bash)
                     or write to ~/.local/share/bash-completion/completions/mongo-go
               zsh:  source <(mongo-go completion zsh)
                     or write to a $fpath dir as _mongo-go, e.g.
                     ~/.zsh/completions/_mongo-go
               fish: mongo-go completion fish | source
                     or mongo-go completion fish > ~/.config/fish/completions/mongo-go.fish

Watch (\watch [interval] [count]):
  \watch [interval] [count]
               Re-run the previous read-only query every interval seconds (default 2;
               decimals such as 0.5 are accepted, interval must be > 0 with at least a 1ns effective duration; count is a
               positive integer). Invalid interval/count values or extra arguments
               report an actionable error and return to the prompt; scripts/--eval
               exit non-zero. Only read-only queries are replayed: SQL SELECT,
               find/findOne/aggregate/count, and EXPLAIN. INSERT/UPDATE/DELETE, DDL,
               and $out/$merge are rejected with "\watch 只重放只读查询"; a fresh
               shell, previous meta-command, or previous write/DDL also refuses to
               start. The query text itself is replayed each round so variables and
               the current database context are re-evaluated; \watch never
               overwrites the previous-query record, so repeated \watch or changing
               the interval keeps monitoring the same query. The first round runs
               immediately; each later round waits interval after the previous one
               completes (no overlap). Ctrl-C during the wait or loop immediately
               interrupts and returns to the prompt without exiting the shell,
               preserving db, variables, \limit, \timing, and other state. In an
               interactive TTY (both stdin and stdout terminals) each round clears the
               screen and prints a header with interval, timestamp, and query text;
               non-TTY output, including redirected stdout, never clears the screen,
               prints one header line plus results, and requires an explicit count. Non-TTY entry points
               (pipes, redirection, scripts, --eval, --shell init) must pass count
               explicitly or they error instead of hanging; with count they exit
               automatically. A query error in a round goes to stderr, ends the loop
               (non-TTY exits non-zero), and does not continue logging errors.
               \format (table/json/csv/tsv/markdown/vertical), \limit, and \timing
               apply on every round; in JSON mode rounds are separated by the [watch]
               header line and are not merged into one JSON array. \watch is refused
               while \out is active (close the export with \out first). TTY rounds
               page according to PAGER/\pset pager: q in the pager skips only the
               current round and continues, Ctrl-C exits the loop; non-TTY never
               pages and \pset pager off prints directly.
  \? [topic]   Alias for help / help("<topic>") (for example \? watch).

Write safety (--readonly / --dry-run / --yes):
  --readonly   Block every write operation client-side (exit 3). This is a client-side
               allowlist guard, not a substitute for a server-side read-only DB user.
               runCommand/adminCommand use a read-only whitelist; explain, aggregate
               and mapReduce are classified recursively. mapReduce is read-only only
               for out:{inline:<truthy>} (no other keys); string out (including
               "inline") is treated as a write.
  --dry-run    Preview writes on stderr ("[dry-run] NOT EXECUTED: ..." followed by
               "DRY-RUN: nothing executed") without executing them; read queries run.
               JS write methods return {acknowledged:false, dryRun:true}; aggregate
               $out/$merge skip values support toArray()/hasNext(). stdout stays pure
               query data. Unknown server commands are refused (exit 3).
  --yes, -y    Confirm destructive operations in non-interactive runs (-f/--eval/stdin/
               positional scripts/pipes) and skip REPL confirmation prompts.
               --yes only skips confirmation: it never overrides --readonly and never
               lets --dry-run execute.
  Priority: --readonly > --dry-run > destructive confirmation (--yes / REPL) > execute.
  Confirmation only happens inside the interactive REPL. -f, --eval, positional
  scripts, stdin and pipes always follow non-REPL rules even if stdin is a terminal.
  A refused operation makes no change, but earlier executed statements are not rolled
  back; only --dry-run guarantees zero changes for the whole run.
  Destructive: empty-filter deleteMany/updateMany/remove/findOneAnd*,
  bulkWrite/initialize*BulkOp().execute() containing empty-filter multi-doc writes,
  drop()/dropDatabase()/dropIndexes(), aggregate $out, and SQL UPDATE/DELETE without
  WHERE or with a tautological WHERE (TRUE, 1, 1=1 and their AND combinations).
  Ordinary writes (deleteOne, updateOne, replaceOne even with empty filters, $merge,
  dropIndex(name), renameCollection, createIndex, ...) do not prompt.
  Non-REPL destructive ops without --yes are refused with exit 3; --yes executes.

Exit codes:
  0  success (including --dry-run runs that previewed no writes)
  1  query / syntax / runtime / unknown help topic / missing password / DESCRIBE or
     SHOW INDEXES on a nonexistent collection
  2  command-line usage error (unknown flag, invalid flag value)
  3  safety refusal (--readonly, unknown command under --dry-run, destructive without
     --yes). A JS script that catches SecurityError in try/catch still exits 3 in
     non-interactive runs.
  4  --dry-run previewed at least one write operation

Known boundaries:
  * Single-line db.auth("u","p") and db.auth("u","p","SCRAM-SHA-256") are redacted;
    db.auth("u","p",{mechanism:...}) (object options) and multi-line .auth( calls are
    not covered.
  * A standalone JS variable named desc is parsed as a DESCRIBE command and reports a
    missing-collection error (use a different variable name or DESCRIBE <coll>).
  * findOneAnd* with an empty filter prompts; $merge does not prompt; $out does.
  * --readonly is a client-side guard and does not replace server-side read-only users.

First-run hints (\hints):
  First interactive REPL startup shows a short "Next steps" guide once after the
  banner and before the prompt (plain text, no ANSI colors, no credentials/host
  details, never written to history). It is remembered per user in
  os.UserConfigDir()/mongo-go/seen-hints (directory 0700, file 0600); later starts
  stay quiet. --nodb startup shows the guide with \connect <uri>. --quiet, non-TTY
  stdin/pipes, scripts, --eval, --shell init scripts, and completion subcommands
  never show it or consume the first-run state; --shell that enters the interactive
  REPL counts as a normal startup. If the state file cannot be written, the guide
  is still shown once without error and startup continues. \hints re-displays the
  guide on demand and works while \out is active (the guide never goes to the
  export file, is never paged, and never repeats on \connect/use/\watch/pager).

Interactive help:
  help() / help("<topic>")     Show overview or topic help
  Topics: sql, find, format, crud, index, describe, cluster, connect, shell, pset, watch
  Shell history: \history [n] (default 20), \history clear; --no-history disables persistence
  External editor: \e (interactive REPL only; $VISUAL/$EDITOR/default; 0600 temp file; 1 MiB read limit)
  First-run hints: \hints (show the "Next steps" guide again; auto-shown once on first interactive startup)`)
		return 0
	}

	if opts.Version {
		fmt.Printf("mongo-go %s (commit %s, built %s)\n", version, commit, buildTime)
		return 0
	}

	for _, warning := range opts.SecurityWarnings {
		fmt.Fprintf(os.Stderr, "Warning: %s\n", warning)
	}

	if handled, code := handleProfileActions(opts); handled {
		return code
	}

	if err := resolveAuth(opts, os.Getenv, promptPassword, isTerminal(os.Stdin)); err != nil {
		fmt.Fprintf(os.Stderr, "Error: %s\n", config.RedactText(err.Error()))
		return 1
	}

	stdinTTY := isTerminal(os.Stdin)
	ctx := context.Background()
	session, err := client.Connect(ctx, opts)
	if err != nil {
		fmt.Fprintf(os.Stderr, "Error: %s\n", config.RedactText(err.Error()))
		return 1
	}
	defer session.Close(context.Background())

	stdoutTTY := isTerminal(os.Stdout)
	useColor := shouldUseColor(opts.NoColor, stdoutTTY, os.Getenv("NO_COLOR"))
	formatter := output.New(os.Stdout, opts.JSON, useColor)
	eng := engine.New(session, formatter)
	defer eng.Close()
	eng.SetErrOut(os.Stderr)
	eng.SetPager(output.NewPager(os.LookupEnv, stdoutTTY))
	eng.SetStdoutTTY(stdoutTTY)
	eng.SetConnectBase(opts)
	eng.SetConnector(func(ctx context.Context, connectOpts *config.Options) (*client.Session, error) {
		if err := resolveAuth(connectOpts, os.Getenv, promptPassword, isTerminal(os.Stdin)); err != nil {
			return nil, err
		}
		return client.Connect(ctx, connectOpts)
	})

	printBanner := func() {
		writeBanner(os.Stdout, version, opts, session)
	}
	runREPL := func(s *client.Session, e *engine.Engine, useColor bool) error {
		return repl.RunWithOptions(s, e, repl.RunOptions{
			UseColor:  useColor,
			NoHistory: opts.NoHistory,
			Stdin:     os.Stdin,
			Stdout:    os.Stdout,
			Stderr:    os.Stderr,
		})
	}
	return runSessionIOWithHints(session, eng, opts, os.Stdin, os.Stderr, stdinTTY, useColor, printBanner, runREPL, startupHints{
		Enabled:   true,
		StatePath: hints.DefaultStatePath(),
		Out:       os.Stdout,
	})
}

// startupHints configures the one-time first-run REPL hints printed after the
// banner and before the prompt. The zero value disables automatic hints (used
// by tests that call runSessionIO directly). Out defaults to os.Stdout.
type startupHints struct {
	Enabled   bool
	StatePath string
	Out       io.Writer
}

// resolveRunMode determines whether the initial script/eval phase is
// non-interactive and whether the session should enter the interactive REPL.
// stdinIsTTY is injected so unit tests do not depend on a real terminal.
func resolveRunMode(opts *config.Options, stdinIsTTY bool) (nonInteractive, enterREPL bool) {
	hasInit := len(opts.Eval) > 0 || len(opts.Files) > 0
	nonInteractive = hasInit || !stdinIsTTY
	enterREPL = stdinIsTTY && (opts.Shell || !hasInit)
	return nonInteractive, enterREPL
}

// runSessionIO executes optional --eval / file init inputs, optional stdin, and
// the interactive REPL with injectable input, terminal state, banner, and REPL
// runner. It returns the process exit code.
func runSessionIO(
	session *client.Session,
	eng *engine.Engine,
	opts *config.Options,
	stdin io.Reader,
	stderr io.Writer,
	stdinIsTTY bool,
	useColor bool,
	printBanner func(),
	runREPL func(*client.Session, *engine.Engine, bool) error,
) int {
	return runSessionIOWithHints(session, eng, opts, stdin, stderr, stdinIsTTY, useColor, printBanner, runREPL, startupHints{})
}

// runSessionIOWithHints is runSessionIO with configurable first-run hints
// state/output so tests can inject a temporary state path without touching the
// real user config directory.
func runSessionIOWithHints(
	session *client.Session,
	eng *engine.Engine,
	opts *config.Options,
	stdin io.Reader,
	stderr io.Writer,
	stdinIsTTY bool,
	useColor bool,
	printBanner func(),
	runREPL func(*client.Session, *engine.Engine, bool) error,
	startup startupHints,
) int {
	nonInteractive, enterREPL := resolveRunMode(opts, stdinIsTTY)
	hasInit := len(opts.Eval) > 0 || len(opts.Files) > 0

	eng.SetErrOut(stderr)
	eng.SetConnectBase(opts)
	eng.SetSafetyPolicy(engine.SafetyPolicy{
		ReadOnly: opts.ReadOnly,
		DryRun:   opts.DryRun,
		Yes:      opts.Yes,
	})
	eng.SetInteractive(!nonInteractive)
	eng.SetTrackJSVars(enterREPL)
	eng.SetREPL(false)
	if opts.MaxRowsSet {
		eng.SetMaxRows(opts.MaxRows)
	}
	if opts.SlowQuery > 0 {
		eng.SetSlowThreshold(opts.SlowQuery)
	}

	if code, done := evalExprsTo(eng, opts.Eval, stderr); done {
		return code
	}

	if len(opts.Files) > 0 {
		if code, done := evalFilesTo(eng, opts.Files, stderr); done {
			return code
		}
	}
	if hasInit {
		if !enterREPL || eng.SecurityBlocked() || eng.DryRunPreviewed() {
			return eng.FinalExitCode()
		}
	}

	if !enterREPL {
		if !hasInit && !stdinIsTTY {
			return evalStdinTo(stdin, eng, stderr)
		}
		return eng.FinalExitCode()
	}

	// Init scripts run with normal non-REPL defaults (unlimited SELECT rows
	// unless --max-rows or a script \limit set it). Apply the interactive
	// default only once the REPL is actually entered, and never overwrite an
	// explicit --max-rows or script \limit value.
	if !opts.MaxRowsSet && !eng.MaxRowsExplicit() {
		eng.SetMaxRows(engine.DefaultInteractiveMaxRows)
	}
	if hasInit {
		eng.SetInteractive(true)
	}
	// Init-script leftovers transition before the REPL starts: a \out export
	// is flushed and closed so REPL output returns to stdout, and the
	// previous-query record is cleared so \watch cannot replay init queries.
	if path, closed, err := eng.CloseOutForREPL(); closed {
		if err != nil {
			fmt.Fprintf(stderr, "Warning: failed to close \\out output file from init script before entering REPL: %s\n", config.RedactText(err.Error()))
		} else {
			fmt.Fprintf(stderr, "Note: closed \\out output file from init script before entering REPL (%s)\n", config.RedactText(path))
		}
	}
	eng.ResetPreviousQueryForREPL()
	if printBanner != nil {
		printBanner()
	}
	if startup.Enabled && !opts.Quiet && hints.Claim(startup.StatePath) {
		hintOut := startup.Out
		if hintOut == nil {
			hintOut = os.Stdout
		}
		fmt.Fprint(hintOut, engine.HintsText(session != nil && session.Connected()))
	}
	// Only the interactive REPL session may prompt for destructive confirmation.
	eng.SetREPL(true)
	if err := runREPL(session, eng, useColor); err != nil {
		fmt.Fprintf(stderr, "Error: %s\n", config.RedactText(err.Error()))
		return 1
	}
	return eng.FinalExitCode()
}

// writeBanner prints the startup banner using the session's final connection
// state (after any --shell init scripts have run, including \connect switches).
// Passwords are always redacted; host, database, and username remain visible.
func writeBanner(w io.Writer, ver string, opts *config.Options, session *client.Session) {
	if opts != nil && opts.Quiet {
		return
	}
	fmt.Fprintf(w, "mongo-go %s (pure Go MongoDB Shell)\n", ver)
	if session != nil && session.Connected() {
		info := session.ConnectionInfo()
		uri := info.RedactedURI
		if uri == "" && opts != nil {
			uri = opts.RedactedURI()
		}
		fmt.Fprintf(w, "Connecting to:  %s\n", config.RedactText(uri))
		host := info.Host
		if host == "" && opts != nil {
			host = opts.Host
		}
		if host != "" {
			fmt.Fprintf(w, "Host:           %s\n", config.RedactText(host))
		}
		fmt.Fprintf(w, "Database:       %s\n", config.RedactText(session.CurrentDB()))
		username := info.Username
		if username == "" {
			username = "(none)"
		}
		fmt.Fprintf(w, "Username:       %s\n", config.RedactText(username))
		if sinfo := session.ServerInfo(); sinfo.Version != "" {
			fmt.Fprintf(w, "Using MongoDB:  %s\n", sinfo.Version)
		}
	} else {
		fmt.Fprintln(w, "Running in --nodb mode")
	}
	fmt.Fprintln(w, `Type "help" for help, "exit" to quit.`)
}

// exitCodeForError maps engine errors to the CLI exit-code contract:
// WriteGuard safety refusals return 3, all other errors return 1.
func exitCodeForError(err error) int {
	if engine.IsSecurityError(err) {
		return 3
	}
	return 1
}

func handleCompletionArgs(args []string, stdout, stderr io.Writer) int {
	if len(args) != 1 {
		fmt.Fprintln(stderr, "Error: usage: mongo-go completion <bash|zsh|fish>")
		return 2
	}
	script, err := completion.Generate(args[0])
	if err != nil {
		fmt.Fprintf(stderr, "Error: %s\n", err.Error())
		fmt.Fprintln(stderr, "Usage: mongo-go completion <bash|zsh|fish>")
		return 2
	}
	if _, err := io.WriteString(stdout, script); err != nil {
		fmt.Fprintf(stderr, "Error: failed to write completion script: %s\n", err.Error())
		return 1
	}
	return 0
}

func shouldUseColor(noColorFlag bool, stdoutIsTTY bool, noColorEnv string) bool {
	if noColorFlag || !stdoutIsTTY {
		return false
	}
	return noColorEnv == ""
}

func isTerminal(f *os.File) bool {
	fi, err := f.Stat()
	if err != nil {
		return false
	}
	if (fi.Mode() & os.ModeCharDevice) == 0 {
		return false
	}
	// /dev/null (and the Windows NUL device) is a character device but is not
	// an interactive terminal; treat it as non-TTY so redirected/empty stdin
	// never hangs waiting for a password prompt.
	if devNull, err := os.Stat(os.DevNull); err == nil && os.SameFile(fi, devNull) {
		return false
	}
	return true
}

func evalExprsTo(eng *engine.Engine, exprs []string, stderr io.Writer) (int, bool) {
	for _, expr := range exprs {
		exit, err := eng.Eval(expr)
		if err != nil {
			fmt.Fprintf(stderr, "Error: %s\n", config.RedactText(err.Error()))
			return exitCodeForError(err), true
		}
		if exit {
			return eng.FinalExitCode(), true
		}
	}
	return 0, false
}

func evalFilesTo(eng *engine.Engine, files []string, stderr io.Writer) (int, bool) {
	for _, path := range files {
		if err := eng.EvalFile(path); err != nil {
			fmt.Fprintf(stderr, "Error: %s\n", config.RedactText(err.Error()))
			return exitCodeForError(err), true
		}
		if eng.ExitRequested() {
			return eng.FinalExitCode(), true
		}
	}
	return eng.FinalExitCode(), false
}

func evalStdin(r io.Reader, eng *engine.Engine) int {
	return evalStdinTo(r, eng, os.Stderr)
}

func evalStdinTo(r io.Reader, eng *engine.Engine, stderr io.Writer) int {
	const sqlLookaheadTimeout = 20 * time.Millisecond

	type stdinLine struct {
		text string
		line int
		err  error
	}

	lineCh := make(chan stdinLine, 16)
	doneCh := make(chan struct{})
	readerDone := make(chan struct{})
	defer func() {
		close(doneCh)
		select {
		case <-readerDone:
		default:
			if c, ok := r.(io.Closer); ok {
				_ = c.Close()
				select {
				case <-readerDone:
				case <-time.After(100 * time.Millisecond):
				}
			}
		}
	}()
	go func() {
		defer close(readerDone)
		defer close(lineCh)
		br := bufio.NewReader(r)
		lineNo := 0
		for {
			line, err := br.ReadString('\n')
			if err != nil && err != io.EOF {
				select {
				case lineCh <- stdinLine{err: err}:
				case <-doneCh:
				}
				return
			}
			if len(line) > 0 {
				lineNo++
				line = strings.TrimSuffix(line, "\n")
				line = strings.TrimSuffix(line, "\r")
				select {
				case lineCh <- stdinLine{text: line, line: lineNo}:
				case <-doneCh:
					return
				}
			}
			if err == io.EOF {
				return
			}
		}
	}()

	type pendingLine struct {
		text string
		line int
	}
	var pending []pendingLine
	nextLine := func() (string, int, bool, error) {
		if len(pending) > 0 {
			l := pending[0]
			pending = pending[1:]
			return l.text, l.line, true, nil
		}
		item, ok := <-lineCh
		if !ok {
			return "", 0, false, nil
		}
		if item.err != nil {
			return "", 0, false, item.err
		}
		return item.text, item.line, true, nil
	}

	peekLine := func(timeout time.Duration) (string, int, bool, bool, error) {
		if len(pending) > 0 {
			l := pending[0]
			pending = pending[1:]
			return l.text, l.line, true, true, nil
		}
		timer := time.NewTimer(timeout)
		defer timer.Stop()
		select {
		case item, ok := <-lineCh:
			if !ok {
				return "", 0, false, true, nil
			}
			if item.err != nil {
				return "", 0, false, true, item.err
			}
			return item.text, item.line, true, true, nil
		case <-timer.C:
			return "", 0, false, false, nil
		}
	}

	var buf strings.Builder
	stmtLine := 0
	for {
		line, lineNo, ok, err := nextLine()
		if err != nil {
			fmt.Fprintf(stderr, "Error reading stdin: %v\n", err)
			return 1
		}
		if !ok {
			break
		}
		if buf.Len() == 0 && engine.IsSQLCommentOrBlank(line) {
			continue
		}
		if buf.Len() == 0 {
			stmtLine = lineNo
		} else {
			buf.WriteByte('\n')
		}
		buf.WriteString(line)

		if engine.IsIncomplete(buf.String()) {
			continue
		}

		if engine.NeedsSQLLookahead(buf.String()) {
			var skipped []string
			continued := false
			for {
				next, nextLineNo, hasNext, ready, perr := peekLine(sqlLookaheadTimeout)
				if perr != nil {
					fmt.Fprintf(stderr, "Error reading stdin: %v\n", perr)
					return 1
				}
				if !ready || !hasNext {
					break
				}
				if engine.IsSQLCommentOrBlank(next) {
					skipped = append(skipped, next)
					continue
				}
				if engine.IsSQLContinuation(buf.String(), next) {
					for _, s := range skipped {
						buf.WriteByte('\n')
						buf.WriteString(s)
					}
					buf.WriteByte('\n')
					buf.WriteString(next)
					continued = true
				} else {
					pending = append([]pendingLine{{text: next, line: nextLineNo}}, pending...)
				}
				break
			}
			if continued && (engine.IsIncomplete(buf.String()) || engine.NeedsSQLLookahead(buf.String())) {
				continue
			}
		}

		stmt := buf.String()
		buf.Reset()
		if engine.IsSQLCommentOrBlank(stmt) {
			stmtLine = 0
			continue
		}
		exit, err := eng.EvalAt(stmt, stmtLine, 1)
		stmtLine = 0
		if err != nil {
			fmt.Fprintf(stderr, "Error: %s\n", config.RedactText(err.Error()))
			return exitCodeForError(err)
		}
		if exit {
			return eng.FinalExitCode()
		}
	}

	if buf.Len() > 0 {
		stmt := buf.String()
		if !engine.IsSQLCommentOrBlank(stmt) {
			if stmtLine == 0 {
				stmtLine = 1
			}
			exit, err := eng.EvalAt(stmt, stmtLine, 1)
			if err != nil {
				fmt.Fprintf(stderr, "Error: %s\n", config.RedactText(err.Error()))
				return exitCodeForError(err)
			}
			if exit {
				return eng.FinalExitCode()
			}
		}
	}
	return eng.FinalExitCode()
}

func handleProfileActions(opts *config.Options) (bool, int) {
	return handleProfileActionsTo(opts, os.Stdout, os.Stderr)
}

func handleProfileActionsTo(opts *config.Options, stdout, stderr io.Writer) (bool, int) {
	if !opts.ListProfiles && opts.SaveProfile == "" && opts.DeleteProfile == "" {
		return false, 0
	}

	cfgPath, err := config.ResolveProfilePath(opts.ConfigFile)
	if err != nil {
		fmt.Fprintf(stderr, "Error: %s\n", config.RedactText(err.Error()))
		return true, 1
	}

	if opts.ListProfiles {
		store, err := config.LoadProfileStore(cfgPath)
		if err != nil {
			fmt.Fprintf(stderr, "Error: %s\n", config.RedactText(err.Error()))
			return true, 1
		}
		names := store.Names()
		if len(names) == 0 {
			fmt.Fprintf(stdout, "No saved profiles in %s\n", cfgPath)
			return true, 0
		}
		maxLen := 0
		for _, n := range names {
			if len(n) > maxLen {
				maxLen = len(n)
			}
		}
		for _, n := range names {
			fmt.Fprintf(stdout, "%-*s  %s\n", maxLen, n, store.Profiles[n].RedactedSummary())
		}
		return true, 0
	}

	if opts.SaveProfile != "" {
		if err := config.ValidateProfileName(opts.SaveProfile); err != nil {
			fmt.Fprintf(stderr, "Error: %s\n", config.RedactText(err.Error()))
			return true, 2
		}
		store, err := config.LoadProfileStore(cfgPath)
		if err != nil {
			fmt.Fprintf(stderr, "Error: %s\n", config.RedactText(err.Error()))
			return true, 1
		}
		p := config.ProfileFromOptions(opts)
		store.Profiles[opts.SaveProfile] = p
		if err := config.SaveProfileStore(cfgPath, store); err != nil {
			fmt.Fprintf(stderr, "Error: %s\n", config.RedactText(err.Error()))
			return true, 1
		}
		fmt.Fprintf(stdout, "Saved profile %q (%s) to %s\n", opts.SaveProfile, p.RedactedSummary(), cfgPath)
		if opts.HasPasswordToStrip() {
			fmt.Fprintln(stderr, "Warning: password was not saved to profile; set the MONGO_GO_PASSWORD environment variable or pass -p when connecting.")
		}
		return true, 0
	}

	if opts.DeleteProfile != "" {
		store, err := config.LoadProfileStore(cfgPath)
		if err != nil {
			fmt.Fprintf(stderr, "Error: %s\n", config.RedactText(err.Error()))
			return true, 1
		}
		if _, ok := store.Profiles[opts.DeleteProfile]; !ok {
			fmt.Fprintf(stderr, "Error: profile %q not found in %s\n", opts.DeleteProfile, cfgPath)
			return true, 1
		}
		delete(store.Profiles, opts.DeleteProfile)
		if err := config.SaveProfileStore(cfgPath, store); err != nil {
			fmt.Fprintf(stderr, "Error: %s\n", config.RedactText(err.Error()))
			return true, 1
		}
		fmt.Fprintf(stdout, "Deleted profile %q from %s\n", opts.DeleteProfile, cfgPath)
		return true, 0
	}

	return false, 0
}
