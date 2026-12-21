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
  show dbs / show databases    List databases and sizes
  use <db>                     Switch current database
  show collections / tables    List collections in current database
  show indexes [from|on] <c>   List indexes on a collection
  DESCRIBE / \d <c> [LIMIT n]  Profile collection schema (default n=20; SAMPLE for random)
  show users / roles           List users or roles in current database
  show profile                 Show 5 recent system.profile entries
  show log [global|rs]         Show recent server log entries
  it                           Iterate next batch of current cursor
  cls                          Clear screen
  load("<file.js>")            Execute a JavaScript file
  pwd() / ls() / cat("<f>")    Local filesystem helpers
  exit / quit                  Exit the shell

SQL Queries & DML:
  SELECT ... FROM <coll>       Query documents (WHERE/GROUP BY/JOIN/LIMIT)
  WITH cte AS (...) SELECT ... CTEs and subqueries (FROM/JOIN/IN)
  INSERT INTO <coll> (...)     Insert or upsert documents
  UPDATE <coll> SET ...        Update documents (no WHERE is destructive)
  DELETE FROM <coll> ...       Delete documents (no WHERE is destructive)
  EXPLAIN [ANALYZE] <SQL>      Preview plan or run with executionStats

Meta-Commands:
  \connect [uri]               Switch or show live connection
  \watch [opts] [int] [cnt]    Re-run last read-only query (--diff/--no-diff/
                               --diff-only; default interval 2s)
  \format [fmt]                table | json | csv | tsv | markdown | vertical
  \limit [N|off]               Default row cap for SELECT without LIMIT
  \timing [on|off]             Toggle execution timing
  \out [file] / \o [file]      Redirect output to file (omit to restore stdout)
  \pset pager [mode|cmd]       on | off | always | default | <command>
  \history [n|clear]           Show last n entries (default 20) or clear
  \e                           Edit input buffer in $VISUAL / $EDITOR
  \hints                       Show the first-run "Next steps" guide again
  \? [topic]                   Show this overview or topic help

Shortcuts:
  Ctrl+R / Ctrl+S              Reverse / forward history search
  Ctrl+L / Tab                 Clear screen / Auto-complete

More Help:
  help("<topic>")              Focused help with examples (also: help <topic>)
  Topics: cluster, connect, crud, describe, find, format, index, pset, shell,
          sql, watch
  Docs:   docs/guides/, docs/sql-support.md, docs/mongosh-compat.md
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
