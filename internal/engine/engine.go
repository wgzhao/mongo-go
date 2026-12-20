package engine

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/dop251/goja"
	"go.mongodb.org/mongo-driver/v2/bson"

	"github.com/wgzhao/mongo-go/internal/bsonconv"
	"github.com/wgzhao/mongo-go/internal/client"
	"github.com/wgzhao/mongo-go/internal/config"
	"github.com/wgzhao/mongo-go/internal/output"
	"github.com/wgzhao/mongo-go/internal/sql"
)

const (
	cacheTTL = 30 * time.Second

	// DefaultInteractiveMaxRows is the default SQL SELECT row cap in interactive REPL mode.
	DefaultInteractiveMaxRows int64 = 1000

	nonInteractiveTableChunkSize = 1000

	maxJSCallStackSize = 1024
	maxFileReadBytes   = 16 << 20 // 16 MiB cap for cat() and load()/EvalFile()
	maxLoadDepth       = 32
)

var errJSInterrupted = errors.New("operation cancelled")

type collCacheKey struct {
	dbName   string
	collName string
}

type outputState struct {
	formatter    *output.Formatter // immutable caller-provided console formatter
	outFormatter *output.Formatter // active output formatter (swapped during \out redirection)
	baseOut      io.Writer
	rawOut       io.Writer // original console output, never redirected by \out or pager capture
	out          io.Writer
	errOut       io.Writer
	outFile      *os.File
	pager        *output.Pager
}

type watchState struct {
	// \watch state: the last successfully executed read-only query, whether
	// the last statement was an unsafe write/DDL, and per-iteration loop state.
	lastQuery             string
	lastQueryState        watchRecordState
	queryProbe            *queryProbe
	watchReplaying        bool
	watchMu               sync.Mutex
	watchCancel           func()
	watchNow              func() time.Time
	watchWait             func(context.Context, time.Duration) bool
	watchRunQueryOverride func(context.Context, string) (bool, error)
	watchCollector        *watchCollector
	stdoutTTY             bool
	stdoutTTYSet          bool
	pagerConfigured       bool
}

type guardState struct {
	// Session-level write safety (WriteGuard). Policy is attached to the
	// Engine, not to a single connection, so it persists across db switches
	// and reconnects.
	guard           *WriteGuard
	policy          SafetyPolicy
	dryRunPreviewed bool
	securityBlocked bool
	guardSkipped    bool
	confirmInput    io.Reader
	confirmBuf      *bufio.Reader
	confirmMu       sync.Mutex
}

type catalogCache struct {
	cacheMu       sync.Mutex
	cachedDB      string
	cachedColls   []string
	cachedCollsAt time.Time
	cachedDBs     []string
	cachedDBsAt   time.Time
}

type jsExecState struct {
	jsMu         sync.Mutex
	jsExecDepth  int
	jsInterruptC chan struct{}
	loadDepth    int
	varsMu       sync.RWMutex
	declaredVars map[string]struct{}
	trackJSVars  bool
}

type Engine struct {
	session *client.Session
	inspect InspectBackend
	vm      *goja.Runtime

	outputState
	watchState
	guardState
	catalogCache
	jsExecState

	collCache       map[collCacheKey]*goja.Object
	openCursors     map[*ShellCursor]struct{}
	lastCursor      *ShellCursor
	lastSQLCursor   *SQLCursor
	sqlFormat       string
	interactive     bool
	maxRows         int64
	maxRowsExplicit bool
	sqlPageSize     int
	timing          bool
	slowThreshold   time.Duration
	exitReq         bool
	exitCode        int
	evalDepth       int

	explainAnalyzeFn explainAnalyzeRunner

	mongoObj    *goja.Object
	mongoObjGen uint64

	connectBase *config.Options
	connector   Connector
	history     HistoryProvider
}

func New(session *client.Session, formatter *output.Formatter) *Engine {
	vm := goja.New()
	vm.SetMaxCallStackSize(maxJSCallStackSize)
	e := &Engine{
		session: session,
		vm:      vm,
		outputState: outputState{
			formatter:    formatter,
			outFormatter: formatter,
			baseOut:      formatter.Out,
			rawOut:       formatter.Out,
			out:          formatter.Out,
			errOut:       os.Stderr,
			pager:        output.NewPager(nil, false),
		},
		guardState: guardState{
			guard: NewWriteGuard(),
		},
		collCache:   make(map[collCacheKey]*goja.Object),
		openCursors: make(map[*ShellCursor]struct{}),
		sqlFormat:   "table",
		sqlPageSize: defaultSQLPageSize,
	}
	e.registerGlobals()
	return e
}

// SetErrOut configures the writer used for out-of-band warnings and diagnostics
// in structured output modes (defaults to os.Stderr when nil).
func (e *Engine) SetErrOut(w io.Writer) {
	if w == nil {
		e.errOut = os.Stderr
		return
	}
	e.errOut = w
}

func (e *Engine) errWriter() io.Writer {
	if e.errOut != nil {
		return e.errOut
	}
	return os.Stderr
}

// SetSlowThreshold configures a duration threshold above which slow query warnings are emitted.
func (e *Engine) SetSlowThreshold(d time.Duration) {
	e.slowThreshold = d
}

// SetInteractive enables or disables interactive pagination for SQL table/markdown output.
func (e *Engine) SetInteractive(v bool) {
	e.interactive = v
}

// SetTrackJSVars enables or disables AST parsing of JS declarations for REPL
// Tab completion. When false and the engine is non-interactive, recordJSVariables
// skips parser.ParseFile to avoid overhead on script/--eval/pipe runs.
func (e *Engine) SetTrackJSVars(v bool) {
	e.trackJSVars = v
}

// SetMaxRows configures the default row cap for SQL SELECT queries without an explicit LIMIT (0 = unlimited).
func (e *Engine) SetMaxRows(n int64) {
	if n < 0 {
		n = 0
	}
	e.maxRows = n
}

// MaxRows returns the current default SQL SELECT row cap (0 = unlimited).
func (e *Engine) MaxRows() int64 {
	return e.maxRows
}

// MaxRowsExplicit reports whether \limit explicitly changed the row cap in
// this session (for example from an init script). Programmatic defaults from
// --max-rows or the REPL default do not count as explicit.
func (e *Engine) MaxRowsExplicit() bool {
	return e.maxRowsExplicit
}

// SetSQLPageSize configures the page size used for interactive SQL "it" pagination.
func (e *Engine) SetSQLPageSize(n int) {
	if n > 0 {
		e.sqlPageSize = n
	}
}

func (e *Engine) getCollectionObject(dbName, collName string) *goja.Object {
	key := collCacheKey{dbName: dbName, collName: collName}
	if obj, ok := e.collCache[key]; ok {
		return obj
	}
	obj := e.newCollectionObject(dbName, collName)
	e.collCache[key] = obj
	return obj
}

func (e *Engine) trackCursor(c *ShellCursor) {
	if c == nil {
		return
	}
	if e.openCursors == nil {
		e.openCursors = make(map[*ShellCursor]struct{})
	}
	e.openCursors[c] = struct{}{}
}

func (e *Engine) untrackCursor(c *ShellCursor) {
	if c == nil || e.openCursors == nil {
		return
	}
	delete(e.openCursors, c)
}

func (e *Engine) closeActiveCursors() {
	if e.lastCursor != nil {
		e.lastCursor.Close()
		e.lastCursor = nil
	}
	if e.lastSQLCursor != nil {
		e.lastSQLCursor.Close()
		e.lastSQLCursor = nil
	}
}

func (e *Engine) closeAllTrackedCursors() {
	if len(e.openCursors) == 0 {
		return
	}
	cursors := make([]*ShellCursor, 0, len(e.openCursors))
	for c := range e.openCursors {
		cursors = append(cursors, c)
	}
	for _, c := range cursors {
		c.Close()
	}
	clear(e.openCursors)
}

func (e *Engine) closeOutFile() error {
	if e.outFile != nil {
		err := e.outFile.Close()
		e.outFile = nil
		e.out = e.baseOut
		e.outFormatter = e.formatter
		return err
	}
	return nil
}

// Close releases all open cursors (including tracked JS cursors), clears cached
// collection wrappers, and flushes/closes any active \out output file.
func (e *Engine) Close() error {
	e.closeActiveCursors()
	e.closeAllTrackedCursors()
	clear(e.collCache)
	return e.closeOutFile()
}

// ResetPreviousQueryForREPL clears the previous-query record used by \watch
// when an init script phase finishes and the interactive REPL starts. This
// prevents a read-only query executed by --eval/init scripts from being
// replayed by the first \watch in the new interactive session.
func (e *Engine) ResetPreviousQueryForREPL() {
	e.lastQuery = ""
	e.lastQueryState = watchRecordNone
	e.queryProbe = nil
}

// CloseOutForREPL flushes and closes any \out output file left active by an
// init script before entering the REPL. It returns the closed path (when a file
// was active) so the caller can print a short notice without polluting stdout.
func (e *Engine) CloseOutForREPL() (path string, closed bool, err error) {
	if e.outFile == nil {
		return "", false, nil
	}
	path = e.outFile.Name()
	if syncErr := e.outFile.Sync(); syncErr != nil {
		err = syncErr
	}
	if closeErr := e.closeOutFile(); err == nil {
		err = closeErr
	}
	return path, true, err
}

func (e *Engine) registerGlobals() {
	vm := e.vm
	bsonconv.RegisterHelpers(vm)

	_ = vm.Set("db", e.newGlobalDBObject())
	_ = vm.Set("rs", e.newRSObject())
	_ = vm.Set("sh", e.newSHObject())

	_ = vm.Set("print", func(call goja.FunctionCall) goja.Value {
		parts := make([]string, 0, len(call.Arguments))
		for _, arg := range call.Arguments {
			parts = append(parts, arg.String())
		}
		fmt.Fprintln(e.out, strings.Join(parts, " "))
		return goja.Undefined()
	})
	_ = vm.Set("printjson", func(call goja.FunctionCall) goja.Value {
		for _, arg := range call.Arguments {
			val, err := bsonconv.JSToBSON(vm, arg)
			if err != nil {
				panic(vm.NewTypeError("printjson: %v", err))
			}
			e.outFormatter.Print(val)
		}
		return goja.Undefined()
	})
	_ = vm.Set("sleep", func(ms int64) {
		if ms <= 0 {
			return
		}
		timer := time.NewTimer(time.Duration(ms) * time.Millisecond)
		defer timer.Stop()
		ch := e.currentJSInterruptC()
		if ch == nil {
			<-timer.C
			return
		}
		select {
		case <-timer.C:
		case <-ch:
			e.vm.Interrupt(errJSInterrupted)
		}
	})
	_ = vm.Set("load", func(path string) bool {
		if err := e.EvalFile(path); err != nil {
			panic(vm.NewGoError(err))
		}
		return true
	})
	_ = vm.Set("pwd", func() string {
		dir, err := os.Getwd()
		if err != nil {
			panic(vm.NewGoError(err))
		}
		return dir
	})
	_ = vm.Set("ls", func(call goja.FunctionCall) goja.Value {
		dir := "."
		if len(call.Arguments) > 0 && !goja.IsUndefined(call.Arguments[0]) {
			dir = call.Arguments[0].String()
		}
		entries, err := os.ReadDir(dir)
		if err != nil {
			panic(vm.NewGoError(err))
		}
		names := make([]string, 0, len(entries))
		for _, ent := range entries {
			name := ent.Name()
			if ent.IsDir() {
				name += "/"
			}
			names = append(names, name)
		}
		return vm.ToValue(names)
	})
	_ = vm.Set("cat", func(path string) string {
		b, err := readBoundedFile(path, maxFileReadBytes)
		if err != nil {
			panic(vm.NewGoError(err))
		}
		return string(b)
	})
	_ = vm.Set("version", func() string {
		if info := e.session.ServerInfo(); info.Version != "" {
			return info.Version
		}
		return "nodb"
	})
	_ = vm.Set("cls", func() {
		fmt.Fprint(e.baseOut, "\033[H\033[2J")
	})
	exitFn := func(call goja.FunctionCall) goja.Value {
		e.exitReq = true
		if len(call.Arguments) > 0 && !goja.IsUndefined(call.Arguments[0]) && !goja.IsNull(call.Arguments[0]) {
			e.exitCode = int(call.Arguments[0].ToInteger())
		}
		return goja.Undefined()
	}
	_ = vm.Set("quit", exitFn)
	_ = vm.Set("exit", exitFn)
	_ = vm.Set("help", func(call goja.FunctionCall) goja.Value {
		topic := ""
		if len(call.Arguments) > 0 && !goja.IsUndefined(call.Arguments[0]) && !goja.IsNull(call.Arguments[0]) {
			topic = call.Arguments[0].String()
		}
		if err := e.printHelpTopic(topic); err != nil {
			panic(vm.NewGoError(err))
		}
		return goja.Undefined()
	})
}

// ExitRequested reports whether quit() or exit() has been invoked.
func (e *Engine) ExitRequested() bool {
	return e.exitReq
}

// ExitCode returns the exit code requested by quit(n) / exit(n).
func (e *Engine) ExitCode() int {
	return e.exitCode
}

func (e *Engine) Eval(input string) (bool, error) {
	return e.EvalAt(input, 1, 1)
}

// EvalAt evaluates input whose first rune is at 1-based (baseLine, baseCol) in
// the original source. SQL syntax errors report absolute line/column positions
// combining that base with the offset inside input (for multi-statement files,
// stdin, and scripts).
func (e *Engine) EvalAt(input string, baseLine, baseCol int) (bool, error) {
	if e.evalDepth > 0 {
		return e.evalAtInner(input, baseLine, baseCol)
	}
	e.evalDepth++
	if containsWatchInvocation(input) {
		// \watch pages each iteration independently; an outer capture would
		// merge all rounds into a single pager invocation.
		exit, err := e.evalAtInner(input, baseLine, baseCol)
		e.evalDepth--
		return exit, err
	}
	scope := e.beginPagerCapture()
	exit, err := e.evalAtInner(input, baseLine, baseCol)
	e.evalDepth--
	scope.finish(e)
	return exit, err
}

func (e *Engine) evalAtInner(input string, baseLine, baseCol int) (bool, error) {
	start := 0
	for start < len(input) {
		r, size := utf8.DecodeRuneInString(input[start:])
		if !unicode.IsSpace(r) {
			break
		}
		start += size
	}
	end := len(input)
	for end > start {
		r, size := utf8.DecodeLastRuneInString(input[:end])
		if !unicode.IsSpace(r) {
			break
		}
		end -= size
	}
	trimmed := input[start:end]
	if trimmed == "" {
		return false, nil
	}
	relLine, relCol := sql.LineColumnAt(input, start)
	effLine, effCol := sql.CombineLineCol(baseLine, baseCol, relLine, relCol)

	// Support multiple semicolon-separated statements on one line when a shell
	// command (e.g. `show dbs; print("after")` or `use db; db.getName()`) is present.
	spans := sql.SplitMixedWithSpans(trimmed)
	if len(spans) > 1 {
		stmts := make([]string, len(spans))
		for i, sp := range spans {
			stmts[i] = sp.Text
		}
		if containsShellCommand(stmts) {
			sawSQL := false
			for _, sp := range spans {
				stmt := sp.Text
				if sawSQL && sql.IsSQLCommentOrBlank(stmt) {
					continue
				}
				if sql.IsSQLQuery(stmt) || sql.LooksLikeMisspelledSQL(stmt) || IsDescribeCommand(stmt) || IsShowIndexesCommand(stmt) {
					sawSQL = true
				}
				line, col := sql.CombineLineCol(effLine, effCol, sp.Line, sp.Column)
				exit, err := e.evalSingleAt(stmt, line, col)
				if err != nil || exit {
					return exit, err
				}
			}
			return false, nil
		}
	}

	return e.evalSingleAt(trimmed, effLine, effCol)
}

func (e *Engine) evalSingle(trimmed string) (bool, error) {
	return e.evalSingleAt(strings.TrimSpace(trimmed), 1, 1)
}

func (e *Engine) evalSingleAt(trimmed string, baseLine, baseCol int) (exit bool, retErr error) {
	if trimmed == "" {
		return false, nil
	}

	watchCmd := isWatchStatement(trimmed)
	if !e.watchReplaying && !watchCmd {
		candidate := isReadOnlyQueryText(trimmed)
		nonReadOnly := !candidate && isKnownNonReadOnlyStatement(trimmed)
		var probe *queryProbe
		if candidate {
			probe = &queryProbe{}
			e.queryProbe = probe
		}
		defer func() {
			if e.queryProbe == probe {
				e.queryProbe = nil
			}
			if e.watchReplaying || watchCmd {
				return
			}
			switch {
			case probe != nil && probe.wrote:
				e.lastQuery = ""
				e.lastQueryState = watchRecordNonReadOnly
			case candidate && (retErr != nil || exit):
				e.lastQuery = ""
				e.lastQueryState = watchRecordNone
			case candidate:
				e.lastQuery = trimmed
				e.lastQueryState = watchRecordReadOnly
			case nonReadOnly:
				e.lastQuery = ""
				e.lastQueryState = watchRecordNonReadOnly
			case isConnectStatement(trimmed) && retErr != nil:
				// Failed \connect leaves session state, including the previous
				// query record for \watch, untouched.
			default:
				e.lastQuery = ""
				e.lastQueryState = watchRecordNone
			}
		}()
	}

	shouldMeasure := (e.timing || e.slowThreshold > 0) && !isTimingSkippedCommand(trimmed)
	start := time.Now()
	printTiming := func() {
		if !shouldMeasure {
			return
		}
		elapsed := time.Since(start)
		isSlow := e.slowThreshold > 0 && elapsed >= e.slowThreshold
		if e.timing {
			line := fmt.Sprintf("Time: %s\n", formatDuration(elapsed))
			if isSlow {
				line = fmt.Sprintf("Time: %s (SLOW)\n", formatDuration(elapsed))
			}
			if e.watchCollector != nil {
				e.watchCollector.trailing = append(e.watchCollector.trailing, line)
				return
			}
			fmt.Fprint(e.baseOut, line)
			return
		}
		if isSlow {
			line := fmt.Sprintf("Warning: slow query (%s)\n", formatDuration(elapsed))
			if e.watchCollector != nil {
				e.watchCollector.trailing = append(e.watchCollector.trailing, line)
				return
			}
			w := e.baseOut
			if e.isStructuredSQLMode() {
				w = e.errWriter()
			}
			fmt.Fprint(w, line)
		}
	}

	if handled, err := e.handleShellCommandAt(trimmed, baseLine, baseCol); handled {
		if err != nil {
			err = sanitizeEngineError(err)
		}
		if err == nil && !e.exitReq {
			printTiming()
		}
		return e.exitReq, err
	}

	e.guardSkipped = false
	doneJS := e.beginJSExec()
	val, err := e.vm.RunString(trimmed)
	doneJS()
	if err != nil {
		e.guardSkipped = false
		var intErr *goja.InterruptedError
		if errors.As(err, &intErr) {
			return false, errJSInterrupted
		}
		if orig := extractGoError(err); IsSecurityError(orig) {
			return false, sanitizeEngineError(orig)
		}
		err = enrichJSError(err, trimmed)
		return false, sanitizeEngineError(err)
	}
	e.recordJSVariables(trimmed)
	if e.guardSkipped {
		// A write was skipped by --dry-run or cancelled at the REPL prompt:
		// keep the returned {acknowledged:false,...} object available to JS,
		// but do not echo anything to stdout.
		e.guardSkipped = false
		printTiming()
		return false, nil
	}
	if e.exitReq {
		return true, nil
	}
	if val == nil || goja.IsUndefined(val) {
		printTiming()
		return false, nil
	}

	if d := extractDB(val); d != nil {
		fmt.Fprintln(e.out, d.activeName())
		printTiming()
		return false, nil
	}

	if cur := extractCursor(val); cur != nil {
		e.closeActiveCursors()
		e.lastCursor = cur
		if e.watchCollector != nil {
			err = e.captureWatchCursor(cur)
		} else {
			err = e.printCursorBatch(cur)
		}
		if err == nil {
			printTiming()
		}
		return false, err
	}

	bsonVal, err := bsonconv.JSToBSON(e.vm, val)
	if err != nil {
		return false, err
	}
	if e.watchCollector != nil {
		e.watchCollector.AddValue(bsonVal)
		printTiming()
		return false, nil
	}
	e.outFormatter.Print(bsonVal)
	printTiming()
	return false, nil
}

func (e *Engine) beginJSExec() func() {
	e.jsMu.Lock()
	e.jsExecDepth++
	if e.jsExecDepth == 1 {
		e.vm.ClearInterrupt()
		e.jsInterruptC = make(chan struct{})
	}
	e.jsMu.Unlock()
	return func() {
		e.jsMu.Lock()
		e.jsExecDepth--
		if e.jsExecDepth == 0 {
			e.vm.ClearInterrupt()
			e.jsInterruptC = nil
		}
		e.jsMu.Unlock()
	}
}

func (e *Engine) currentJSInterruptC() <-chan struct{} {
	e.jsMu.Lock()
	defer e.jsMu.Unlock()
	return e.jsInterruptC
}

// InterruptJS interrupts any currently running Goja JavaScript execution or
// sleep() call. It returns true when JS execution was active.
func (e *Engine) InterruptJS() bool {
	e.jsMu.Lock()
	defer e.jsMu.Unlock()
	if e.jsExecDepth == 0 {
		return false
	}
	if e.jsInterruptC != nil {
		select {
		case <-e.jsInterruptC:
		default:
			close(e.jsInterruptC)
		}
	}
	e.vm.Interrupt(errJSInterrupted)
	return true
}

func readBoundedFile(path string, maxBytes int64) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if !fi.Mode().IsRegular() {
		return nil, fmt.Errorf("%s is not a regular file", path)
	}
	if fi.Size() > maxBytes {
		return nil, fmt.Errorf("%s exceeds maximum allowed size (%d bytes)", path, maxBytes)
	}
	data, err := io.ReadAll(io.LimitReader(f, maxBytes+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > maxBytes {
		return nil, fmt.Errorf("%s exceeds maximum allowed size (%d bytes)", path, maxBytes)
	}
	return data, nil
}

func (e *Engine) EvalFile(path string) error {
	if e.loadDepth >= maxLoadDepth {
		return fmt.Errorf("load %s: maximum nesting depth (%d) exceeded", path, maxLoadDepth)
	}
	e.loadDepth++
	defer func() { e.loadDepth-- }()

	data, err := readBoundedFile(path, maxFileReadBytes)
	if err != nil {
		return fmt.Errorf("load %s: %w", path, err)
	}
	content := string(data)
	lowerPath := strings.ToLower(path)
	isSQLFile := strings.HasSuffix(lowerPath, ".sql")
	spans := sql.SplitStatementsWithSpans(content)
	if !isSQLFile && len(spans) > 0 {
		first := spans[0].Text
		if sql.IsSQLQuery(first) || sql.LooksLikeMisspelledSQL(first) {
			isSQLFile = true
		} else if !strings.HasSuffix(lowerPath, ".js") && (IsDescribeCommand(first) || IsShowIndexesCommand(first)) {
			isSQLFile = true
		}
	}
	if isSQLFile {
		for _, span := range spans {
			exit, err := e.EvalAt(span.Text, span.Line, span.Column)
			if err != nil {
				return err
			}
			if exit {
				return nil
			}
		}
		return nil
	}
	// JavaScript files may also contain top-level shell commands (for example
	// `use shop;` or `\timing on;`). Run those mixed files statement by statement
	// through EvalAt so shell commands, variables, and session settings share the
	// same engine as the REPL, while pure JavaScript files keep whole-file execution.
	mixedSpans := sql.SplitMixedWithSpans(content)
	mixedStmts := make([]string, len(mixedSpans))
	for i, span := range mixedSpans {
		mixedStmts[i] = span.Text
	}
	if len(mixedSpans) > 0 && containsShellCommand(mixedStmts) {
		for _, span := range mixedSpans {
			exit, err := e.EvalAt(span.Text, span.Line, span.Column)
			if err != nil {
				return err
			}
			if exit {
				return nil
			}
		}
		return nil
	}
	doneJS := e.beginJSExec()
	_, err = e.vm.RunString(content)
	doneJS()
	if err != nil {
		var intErr *goja.InterruptedError
		if errors.As(err, &intErr) {
			return errJSInterrupted
		}
		if orig := extractGoError(err); IsSecurityError(orig) {
			return sanitizeEngineError(orig)
		}
		err = enrichJSError(err, content)
		return sanitizeEngineError(err)
	}
	e.recordJSVariables(content)
	return nil
}

func (e *Engine) printCursorBatch(cur *ShellCursor) error {
	docs, hasMore, err := cur.NextBatch()
	if err != nil {
		return err
	}
	if len(docs) == 0 {
		return nil
	}
	e.outFormatter.Print(docs)
	if hasMore {
		fmt.Fprintln(e.out, `Type "it" for more`)
	}
	return nil
}

func (e *Engine) invalidateCache() {
	e.cacheMu.Lock()
	defer e.cacheMu.Unlock()
	e.cachedCollsAt = time.Time{}
	e.cachedDBsAt = time.Time{}
}

func (e *Engine) CollectionNames() []string {
	if !e.session.Connected() {
		return nil
	}
	curDB := e.session.CurrentDB()
	e.cacheMu.Lock()
	if e.cachedDB == curDB && time.Since(e.cachedCollsAt) < cacheTTL {
		out := append([]string(nil), e.cachedColls...)
		e.cacheMu.Unlock()
		return out
	}
	e.cacheMu.Unlock()

	ctx, cancel := e.session.OpContext()
	defer cancel()
	names, err := e.session.Database().ListCollectionNames(ctx, bson.D{})
	if err != nil {
		return nil
	}
	sort.Strings(names)

	e.cacheMu.Lock()
	e.cachedDB = curDB
	e.cachedColls = names
	e.cachedCollsAt = time.Now()
	e.cacheMu.Unlock()
	return names
}

func (e *Engine) DatabaseNames() []string {
	if !e.session.Connected() {
		return nil
	}
	e.cacheMu.Lock()
	if time.Since(e.cachedDBsAt) < cacheTTL {
		out := append([]string(nil), e.cachedDBs...)
		e.cacheMu.Unlock()
		return out
	}
	e.cacheMu.Unlock()

	ctx, cancel := e.session.OpContext()
	defer cancel()
	names, err := e.session.Client().ListDatabaseNames(ctx, bson.D{})
	if err != nil {
		return nil
	}
	sort.Strings(names)

	e.cacheMu.Lock()
	e.cachedDBs = names
	e.cachedDBsAt = time.Now()
	e.cacheMu.Unlock()
	return names
}

func formatDuration(d time.Duration) string {
	switch {
	case d < time.Millisecond:
		return fmt.Sprintf("%d µs", d.Microseconds())
	case d < time.Second:
		return fmt.Sprintf("%.2f ms", float64(d.Microseconds())/1000.0)
	default:
		return fmt.Sprintf("%.2f s", d.Seconds())
	}
}
