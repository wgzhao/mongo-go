package repl

import (
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"runtime"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/ergochat/readline"

	"github.com/wgzhao/mongo-go/internal/client"
	"github.com/wgzhao/mongo-go/internal/config"
	"github.com/wgzhao/mongo-go/internal/engine"
)

type completionProvider interface {
	DatabaseNames() []string
	CollectionNames() []string
}

type completer struct {
	provider completionProvider
}

var (
	topCommands = []string{
		"show dbs", "show databases", "show collections", "show tables", "show indexes from ",
		"show users", "show roles", "show profile", "show log",
		"use ", "help", "it", "cls", "exit", "quit",
		"\\format table", "\\format json", "\\format csv", "\\format tsv", "\\format markdown", "\\format vertical",
		"\\limit ", "\\timing", "\\out ", "\\pset ", "\\pset pager ", "\\sql", "\\d ", "\\watch ", "\\connect ", "\\?",
		"db.", "rs.", "sh.",
	}
	sqlTopCommands = []string{
		"SELECT ", "WITH ", "INSERT INTO ", "UPDATE ", "DELETE FROM ", "EXPLAIN ",
	}
	inspectTopCommands = []string{
		"DESCRIBE ", "DESC ",
	}
	showTargets = []string{
		"dbs", "databases", "collections", "tables", "indexes", "users", "roles", "profile", "log",
	}
	formatTargets     = []string{"table", "json", "csv", "tsv", "markdown", "md", "vertical", "v"}
	timingTargets     = []string{"on", "off"}
	limitTargets      = []string{"off", "0", "100", "1000"}
	psetPagerTargets  = []string{"on", "off", "always", "default"}
	sqlClauseKeywords = []string{
		"FROM ", "WHERE ", "GROUP BY ", "ORDER BY ", "HAVING ", "LIMIT ", "OFFSET ",
		"INNER JOIN ", "LEFT JOIN ", "LEFT OUTER JOIN ", "CROSS JOIN ", "JOIN ", "ON ",
		"UNNEST(", "WITH ORDINALITY", "WITH OFFSET",
		"CONFLICT (", "DO NOTHING", "DO UPDATE SET ", "CASE WHEN ",
		"SET ", "VALUES (", "DISTINCT ", "AND ", "OR ", "NOT ",
		"IN (", "BETWEEN ", "LIKE ", "ILIKE ", "IS NULL", "IS NOT NULL", "ASC", "DESC", "AS ",
	}
	sqlContextStarters = map[string]bool{
		"SELECT": true, "WITH": true, "INSERT": true, "UPDATE": true, "DELETE": true, "EXPLAIN": true,
		// Multi-line SQL continuation starters
		"FROM": true, "WHERE": true, "JOIN": true, "INNER": true, "LEFT": true,
		"OUTER": true, "CROSS": true, "UNNEST": true, "GROUP": true, "ORDER": true, "HAVING": true,
		"LIMIT": true, "OFFSET": true, "SET": true, "VALUES": true, "ON": true, "AND": true, "OR": true,
	}
	dbMethods = []string{
		"getName()", "getMongo()", "getSiblingDB(", "getCollection(", "getCollectionNames()",
		"getCollectionInfos()", "createCollection(", "createView(", "dropDatabase()",
		"runCommand(", "adminCommand(", "stats()", "version()",
		"serverStatus()", "hostInfo()", "hello()", "currentOp()", "killOp()",
		"getProfilingStatus()", "setProfilingLevel(", "getUsers()", "createUser(", "dropUser(",
	}
	rsMethods    = []string{"status()", "conf()", "hello()", "isMaster()"}
	shMethods    = []string{"status()", "getBalancerState()", "isBalancerRunning()"}
	ejsonMethods = []string{"stringify(", "parse("}
	collMethods  = []string{
		"find(", "findOne(", "insertOne(", "insertMany(", "insert(", "save(",
		"updateOne(", "updateMany(", "update(", "replaceOne(",
		"deleteOne(", "deleteMany(", "remove(", "bulkWrite(",
		"initializeOrderedBulkOp(", "initializeUnorderedBulkOp(",
		"findOneAndUpdate(", "findOneAndReplace(", "findOneAndDelete(",
		"countDocuments(", "count(", "estimatedDocumentCount()", "distinct(", "aggregate(", "mapReduce(",
		"createIndex(", "createIndexes(", "getIndexes()", "dropIndex(", "dropIndexes()",
		"drop()", "stats()", "dataSize()", "storageSize()", "totalIndexSize()",
		"totalSize()", "isCapped()", "validate()", "renameCollection(",
	}
)

func (c *completer) Do(line []rune, pos int) ([][]rune, int) {
	if pos > len(line) {
		pos = len(line)
	}
	prefix := currentStatementPrefix(string(line[:pos]))
	trimmedLeft := strings.TrimLeftFunc(prefix, unicode.IsSpace)

	// Case-insensitive "use <db>"
	if rest, ok := trimKeywordPrefix(trimmedLeft, "use"); ok {
		return matchCandidates(c.provider.DatabaseNames(), rest, false)
	}

	// Case-insensitive "show <target>" (including "show indexes [from|on] <coll>")
	if rest, ok := trimKeywordPrefix(trimmedLeft, "show"); ok {
		if results, length, handled := c.completeShowIndexes(rest); handled {
			return results, length
		}
		return matchCandidates(showTargets, rest, true)
	}

	// Case-insensitive "DESCRIBE <coll> [LIMIT n]", "DESC <coll> [LIMIT n]", "\d <coll> [n]"
	if results, length, handled := c.completeDescribe(trimmedLeft); handled {
		return results, length
	}

	// Case-insensitive "\format <mode>"
	if rest, ok := trimKeywordPrefix(trimmedLeft, "\\format"); ok {
		return matchCandidates(formatTargets, rest, true)
	}

	// Case-insensitive "\timing <on|off>"
	if rest, ok := trimKeywordPrefix(trimmedLeft, "\\timing"); ok {
		return matchCandidates(timingTargets, rest, true)
	}

	// Case-insensitive "\limit <N|off>"
	if rest, ok := trimKeywordPrefix(trimmedLeft, "\\limit"); ok {
		return matchCandidates(limitTargets, rest, true)
	}

	// Case-insensitive "\pset pager [on|off|always|default|<command>]"
	if rest, ok := trimKeywordPrefix(trimmedLeft, "\\pset"); ok {
		if after, ok := trimKeywordPrefix(rest, "pager"); ok {
			return matchCandidates(psetPagerTargets, after, true)
		}
		return matchCandidates([]string{"pager "}, rest, true)
	}

	switch {
	case strings.HasPrefix(trimmedLeft, "db.getMongo()."):
		return matchCandidates([]string{"getDB(", "getDBNames()", "toString()"}, strings.TrimPrefix(trimmedLeft, "db.getMongo()."), false)
	case strings.HasPrefix(trimmedLeft, "ObjectId."):
		return matchCandidates([]string{"isValid("}, strings.TrimPrefix(trimmedLeft, "ObjectId."), false)
	case strings.HasPrefix(trimmedLeft, "EJSON."):
		return matchCandidates(ejsonMethods, strings.TrimPrefix(trimmedLeft, "EJSON."), false)
	case strings.HasPrefix(trimmedLeft, "rs."):
		return matchCandidates(rsMethods, strings.TrimPrefix(trimmedLeft, "rs."), false)
	case strings.HasPrefix(trimmedLeft, "sh."):
		return matchCandidates(shMethods, strings.TrimPrefix(trimmedLeft, "sh."), false)
	case strings.HasPrefix(trimmedLeft, "db."):
		rest := strings.TrimPrefix(trimmedLeft, "db.")
		if idx := strings.LastIndex(rest, "."); idx >= 0 {
			return matchCandidates(collMethods, rest[idx+1:], false)
		}
		candidates := append(append([]string{}, dbMethods...), c.provider.CollectionNames()...)
		return matchCandidates(candidates, rest, false)
	}

	// SQL context completion (collections after FROM/JOIN/INTO/UPDATE and SQL clauses)
	if results, length, handled := c.completeSQL(trimmedLeft); handled {
		return results, length
	}

	// Top-level commands: exact prefix match for shell/JS commands + case-insensitive SQL/inspect verbs
	results, _ := matchCandidates(topCommands, trimmedLeft, false)
	sqlResults, _ := matchCandidates(sqlTopCommands, trimmedLeft, true)
	inspectResults, _ := matchCandidates(inspectTopCommands, trimmedLeft, true)
	results = append(results, sqlResults...)
	results = append(results, inspectResults...)
	return results, len([]rune(trimmedLeft))
}

func (c *completer) completeShowIndexes(afterShow string) ([][]rune, int, bool) {
	var rest string
	if r, ok := trimKeywordPrefix(afterShow, "indexes"); ok {
		rest = r
	} else if r, ok := trimKeywordPrefix(afterShow, "index"); ok {
		rest = r
	} else {
		return nil, 0, false
	}

	if collPart, ok := trimKeywordPrefix(rest, "from"); ok {
		res, length := matchCandidates(c.provider.CollectionNames(), collPart, false)
		return res, length, true
	}
	if collPart, ok := trimKeywordPrefix(rest, "on"); ok {
		res, length := matchCandidates(c.provider.CollectionNames(), collPart, false)
		return res, length, true
	}

	// Offer FROM / ON keywords alongside direct collection names.
	kwRes, length := matchCandidates([]string{"FROM ", "ON "}, rest, true)
	collRes, _ := matchCandidates(c.provider.CollectionNames(), rest, false)
	return append(kwRes, collRes...), length, true
}

func (c *completer) completeDescribe(trimmedLeft string) ([][]rune, int, bool) {
	var (
		rest    string
		matched bool
	)
	for _, kw := range []string{"describe", "desc", "\\d"} {
		if r, ok := trimKeywordPrefix(trimmedLeft, kw); ok {
			rest = r
			matched = true
			break
		}
	}
	if !matched {
		return nil, 0, false
	}
	if rest != "" {
		r, _ := utf8.DecodeRuneInString(rest)
		if !(r == '_' || r == '`' || r == '"' || unicode.IsLetter(r) || unicode.IsDigit(r)) {
			return nil, 0, false
		}
	}

	lastRune, _ := utf8.DecodeLastRuneInString(trimmedLeft)
	endsWithSpace := unicode.IsSpace(lastRune)
	fields := strings.Fields(rest)

	// Still completing collection name (e.g. "DESC ", "DESC us", "\d o").
	if len(fields) == 0 || (len(fields) == 1 && !endsWithSpace) {
		curWord := ""
		if len(fields) == 1 {
			curWord = fields[0]
		}
		res, length := matchCandidates(c.provider.CollectionNames(), curWord, false)
		return res, length, true
	}

	// After collection name + space (e.g. "DESC users ", "DESCRIBE users li"): complete LIMIT.
	if (len(fields) == 1 && endsWithSpace) || (len(fields) == 2 && !endsWithSpace) {
		curWord := ""
		if len(fields) == 2 {
			curWord = fields[1]
		}
		res, length := matchCandidates([]string{"LIMIT "}, curWord, true)
		return res, length, true
	}

	return nil, 0, true
}

// currentStatementPrefix returns the substring after the last unquoted semicolon
// so multi-statement lines (e.g. "use test; select * from us") complete the active statement.
func currentStatementPrefix(s string) string {
	var inSingle, inDouble, escaped bool
	lastSemi := -1
	for i, r := range s {
		if escaped {
			escaped = false
			continue
		}
		if r == '\\' && (inSingle || inDouble) {
			escaped = true
			continue
		}
		switch r {
		case '\'':
			if !inDouble {
				inSingle = !inSingle
			}
		case '"':
			if !inSingle {
				inDouble = !inDouble
			}
		case ';':
			if !inSingle && !inDouble {
				lastSemi = i
			}
		}
	}
	if lastSemi >= 0 {
		return s[lastSemi+1:]
	}
	return s
}

func (c *completer) completeSQL(prefix string) ([][]rune, int, bool) {
	if prefix == "" {
		return nil, 0, false
	}

	lastRune, _ := utf8.DecodeLastRuneInString(prefix)
	endsWithSpace := unicode.IsSpace(lastRune)
	fields := strings.Fields(prefix)
	if len(fields) == 0 {
		return nil, 0, false
	}

	firstUpper := strings.ToUpper(fields[0])
	if !sqlContextStarters[firstUpper] {
		return nil, 0, false
	}

	// Single incomplete token at start (e.g. "SELECT" without space yet): let top-level complete it.
	if len(fields) == 1 && !endsWithSpace {
		return nil, 0, false
	}

	var prevToken, curWord string
	if endsWithSpace {
		prevToken = fields[len(fields)-1]
		curWord = ""
	} else {
		prevToken = fields[len(fields)-2]
		curWord = fields[len(fields)-1]
	}

	switch strings.ToUpper(prevToken) {
	case "FROM", "JOIN", "INTO", "UPDATE":
		res, length := matchCandidates(c.provider.CollectionNames(), curWord, false)
		return res, length, true
	case "EXPLAIN":
		candidates := append([]string{"ANALYZE "}, sqlTopCommands[:len(sqlTopCommands)-1]...)
		res, length := matchCandidates(candidates, curWord, true)
		return res, length, true
	case "ANALYZE":
		res, length := matchCandidates([]string{"SELECT ", "WITH "}, curWord, true)
		return res, length, true
	case "INSERT":
		res, length := matchCandidates([]string{"INTO "}, curWord, true)
		return res, length, true
	case "DELETE":
		res, length := matchCandidates([]string{"FROM "}, curWord, true)
		return res, length, true
	case "GROUP", "ORDER":
		res, length := matchCandidates([]string{"BY "}, curWord, true)
		return res, length, true
	case "LEFT":
		res, length := matchCandidates([]string{"JOIN ", "OUTER JOIN "}, curWord, true)
		return res, length, true
	case "INNER", "OUTER", "CROSS":
		res, length := matchCandidates([]string{"JOIN "}, curWord, true)
		return res, length, true
	}

	if curWord != "" {
		res, length := matchCandidates(sqlClauseKeywords, curWord, true)
		return res, length, true
	}
	return nil, 0, true
}

// trimKeywordPrefix matches "<kw><whitespace+><rest>" case-insensitively.
func trimKeywordPrefix(s, kw string) (string, bool) {
	if len(s) <= len(kw) {
		return "", false
	}
	if !strings.EqualFold(s[:len(kw)], kw) {
		return "", false
	}
	rest := s[len(kw):]
	r, size := utf8.DecodeRuneInString(rest)
	if size == 0 || !unicode.IsSpace(r) {
		return "", false
	}
	return strings.TrimLeftFunc(rest, unicode.IsSpace), true
}

// matchCandidates returns completion suffixes for readline.AutoCompleter.
// When caseInsensitive is true, suffixes preserve the user's lowercase style if matchPrefix is lowercase.
func matchCandidates(candidates []string, matchPrefix string, caseInsensitive bool) ([][]rune, int) {
	var results [][]rune
	prefixRunes := []rune(matchPrefix)
	lowerPrefix := strings.ToLower(matchPrefix)
	preferLower := matchPrefix != "" && matchPrefix == lowerPrefix && matchPrefix != strings.ToUpper(matchPrefix)

	for _, cand := range candidates {
		if !caseInsensitive {
			if strings.HasPrefix(cand, matchPrefix) {
				results = append(results, []rune(strings.TrimPrefix(cand, matchPrefix)))
			}
			continue
		}
		if strings.HasPrefix(strings.ToLower(cand), lowerPrefix) {
			candRunes := []rune(cand)
			suffix := string(candRunes[len(prefixRunes):])
			if preferLower {
				suffix = strings.ToLower(suffix)
			}
			results = append(results, []rune(suffix))
		}
	}
	return results, len(prefixRunes)
}

// filterInputRune maps macOS Option-key composed characters to GNU Readline
// Meta editing commands so Option+F/B/D/H work even when Terminal.app or
// iTerm2 is not configured to send Esc+ for the Option key.
func filterInputRune(r rune) (rune, bool) {
	switch r {
	case 'ƒ': // macOS Option+F -> forward-word
		return readline.MetaForward, true
	case '∫': // macOS Option+B -> backward-word
		return readline.MetaBackward, true
	case '∂': // macOS Option+D -> kill-word
		return readline.MetaDelete, true
	case '˙': // macOS Option+H -> backward-kill-word
		return readline.MetaBackspace, true
	default:
		return r, true
	}
}

func startInterruptHandler(sigCh <-chan os.Signal, session *client.Session, errOut io.Writer, engines ...*engine.Engine) func() {
	done := make(chan struct{})
	exited := make(chan struct{})
	var eng *engine.Engine
	if len(engines) > 0 {
		eng = engines[0]
	}
	go func() {
		defer close(exited)
		for {
			select {
			case <-done:
				return
			case <-sigCh:
				if eng != nil {
					eng.InterruptWatch()
				}
				if session.CancelActiveOp() {
					fmt.Fprintln(errOut, "\nOperation cancelled.")
				}
			}
		}
	}()
	return func() {
		close(done)
		<-exited
	}
}

// RunOptions configures the interactive REPL. Zero values preserve the
// default terminal, os.Stdin/Stdout/Stderr, and persistent history behavior.
type RunOptions struct {
	UseColor bool
	// NoHistory disables loading and saving the persistent history file while
	// keeping in-session (in-memory) history usable.
	NoHistory bool
	// HistoryPath overrides the default/MONGO_GO_HISTORY path when non-empty.
	HistoryPath string
	// HistoryLimit overrides the default 1000-entry limit when > 0.
	HistoryLimit int

	Stdin  io.Reader
	Stdout io.Writer
	Stderr io.Writer

	// Optional terminal/test hooks. When nil, readline uses its defaults.
	IsTerminal func() bool
	MakeRaw    func() error
	ExitRaw    func() error
}

// Run starts the interactive REPL with default options.
func Run(session *client.Session, eng *engine.Engine, useColor bool) error {
	return RunWithOptions(session, eng, RunOptions{UseColor: useColor})
}

// RunWithOptions starts the interactive REPL. Persistent history is loaded only
// here (interactive REPL entry), never for pipes, scripts, --eval, or --shell
// init inputs. --no-history (NoHistory) skips loading and writing the file.
func RunWithOptions(session *client.Session, eng *engine.Engine, opts RunOptions) error {
	stdin := opts.Stdin
	if stdin == nil {
		stdin = os.Stdin
	}
	stdout := opts.Stdout
	if stdout == nil {
		stdout = os.Stdout
	}
	stderr := opts.Stderr
	if stderr == nil {
		stderr = os.Stderr
	}

	var store *HistoryStore
	if opts.NoHistory {
		store = NewHistoryStore("", opts.HistoryLimit, nil)
	} else {
		histFile := opts.HistoryPath
		if histFile == "" {
			histFile = HistoryPath()
		}
		store = NewHistoryStore(histFile, opts.HistoryLimit, func(msg string) {
			fmt.Fprintln(stderr, msg)
		})
	}
	eng.SetHistory(store)

	var buf strings.Builder
	var cachedHighlight atomicHighlightState

	cfg := &readline.Config{
		Prompt:                 session.Prompt(),
		HistoryFile:            "",
		HistoryLimit:           1000,
		HistorySearchFold:      true,
		DisableAutoSaveHistory: true,
		AutoComplete:           &completer{provider: eng},
		Undo:                   true,
		InterruptPrompt:        "^C",
		EOFPrompt:              "exit",
		Stdin:                  stdin,
		Stdout:                 stdout,
		Stderr:                 stderr,
	}
	if opts.HistoryLimit > 0 {
		cfg.HistoryLimit = opts.HistoryLimit
	}
	if opts.IsTerminal != nil {
		cfg.FuncIsTerminal = opts.IsTerminal
	}
	if opts.MakeRaw != nil {
		cfg.FuncMakeRaw = opts.MakeRaw
	}
	if opts.ExitRaw != nil {
		cfg.FuncExitRaw = opts.ExitRaw
	}
	if opts.UseColor {
		cfg.Painter = func(line []rune, _ int) []rune {
			return highlightLine(line, cachedHighlight.Load())
		}
		cfg.Listener = repaintOnInsertListener
	}
	if runtime.GOOS == "darwin" {
		cfg.FuncFilterInputRune = filterInputRune
	}

	rl, err := readline.NewFromConfig(cfg)
	if err != nil {
		return fmt.Errorf("init readline: %w", err)
	}
	defer rl.Close()

	// Seed readline's in-memory history from the validated/redacted store so
	// arrow-up and Ctrl+R work without readline touching the history file.
	for _, entry := range store.Entries() {
		_ = rl.SaveToHistory(entry)
	}
	store.SetResetHook(func() { rl.ResetHistory() })

	// Ctrl+C during an active database operation cancels only that operation.
	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, os.Interrupt)
	stopSig := startInterruptHandler(sigCh, session, stderr, eng)
	defer func() {
		signal.Stop(sigCh)
		stopSig()
	}()

	for {
		if buf.Len() == 0 {
			rl.SetPrompt(session.Prompt())
		} else {
			rl.SetPrompt("... ")
		}

		line, err := rl.ReadLine()
		if err != nil {
			if errors.Is(err, readline.ErrInterrupt) {
				buf.Reset()
				cachedHighlight.Store(highlightState{})
				continue
			}
			if errors.Is(err, io.EOF) {
				return nil
			}
			return err
		}

		// Redact credentials before recording in memory/persistent history.
		// Keep readline's in-memory history in sync only when the store
		// actually recorded the line (so consecutive duplicates do not appear
		// twice in up-arrow history).
		_ = recordHistoryIfNew(store, rl.SaveToHistory, line)

		if buf.Len() > 0 {
			buf.WriteByte('\n')
		}
		buf.WriteString(line)

		code := buf.String()
		if engine.IsIncomplete(code) {
			if opts.UseColor {
				cachedHighlight.Store(scanHighlightState(code))
			}
			continue
		}
		buf.Reset()
		cachedHighlight.Store(highlightState{})

		shouldExit, evalErr := eng.Eval(code)
		if evalErr != nil {
			fmt.Fprintf(stderr, "Error: %s\n", config.RedactText(evalErr.Error()))
		}
		if shouldExit {
			return nil
		}
	}
}
