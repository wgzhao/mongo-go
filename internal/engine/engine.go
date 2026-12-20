package engine

import (
	"fmt"
	"io"
	"os"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/dop251/goja"
	"go.mongodb.org/mongo-driver/v2/bson"

	"github.com/wgzhao/mongo-go/internal/bsonconv"
	"github.com/wgzhao/mongo-go/internal/client"
	"github.com/wgzhao/mongo-go/internal/output"
	"github.com/wgzhao/mongo-go/internal/sql"
)

const (
	cacheTTL = 5 * time.Second

	// DefaultInteractiveMaxRows is the default SQL SELECT row cap in interactive REPL mode.
	DefaultInteractiveMaxRows int64 = 1000

	nonInteractiveTableChunkSize = 1000
)

type collCacheKey struct {
	dbName   string
	collName string
}

type Engine struct {
	session       *client.Session
	inspect       InspectBackend
	vm            *goja.Runtime
	formatter     *output.Formatter // immutable caller-provided console formatter
	outFormatter  *output.Formatter // active output formatter (swapped during \out redirection)
	baseOut       io.Writer
	out           io.Writer
	errOut        io.Writer
	outFile       *os.File
	collCache     map[collCacheKey]*goja.Object
	openCursors   map[*ShellCursor]struct{}
	lastCursor    *ShellCursor
	lastSQLCursor *SQLCursor
	sqlFormat     string
	interactive   bool
	maxRows       int64
	sqlPageSize   int
	timing        bool
	slowThreshold time.Duration
	exitReq       bool
	exitCode      int

	cacheMu       sync.Mutex
	cachedDB      string
	cachedColls   []string
	cachedCollsAt time.Time
	cachedDBs     []string
	cachedDBsAt   time.Time
}

func New(session *client.Session, formatter *output.Formatter) *Engine {
	vm := goja.New()
	e := &Engine{
		session:      session,
		vm:           vm,
		formatter:    formatter,
		outFormatter: formatter,
		baseOut:      formatter.Out,
		out:          formatter.Out,
		errOut:       os.Stderr,
		collCache:    make(map[collCacheKey]*goja.Object),
		openCursors:  make(map[*ShellCursor]struct{}),
		sqlFormat:    "table",
		sqlPageSize:  defaultSQLPageSize,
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

func (e *Engine) registerGlobals() {
	vm := e.vm
	bsonconv.RegisterHelpers(vm)

	_ = vm.Set("db", e.newDBObject(""))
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
		if ms > 0 {
			time.Sleep(time.Duration(ms) * time.Millisecond)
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
		b, err := os.ReadFile(path)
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
	trimmed := strings.TrimSpace(input)
	if trimmed == "" {
		return false, nil
	}

	// Support multiple semicolon-separated statements on one line when a shell
	// command (e.g. `show dbs; print("after")` or `use db; db.getName()`) is present.
	if stmts := splitTopLevelStatements(trimmed); len(stmts) > 1 && containsShellCommand(stmts) {
		sawSQL := false
		for _, stmt := range stmts {
			if sawSQL && sql.IsSQLCommentOrBlank(stmt) {
				continue
			}
			if sql.IsSQLQuery(stmt) || IsDescribeCommand(stmt) || IsShowIndexesCommand(stmt) {
				sawSQL = true
			}
			exit, err := e.evalSingle(stmt)
			if err != nil || exit {
				return exit, err
			}
		}
		return false, nil
	}

	return e.evalSingle(trimmed)
}

func (e *Engine) evalSingle(trimmed string) (bool, error) {
	trimmed = strings.TrimSpace(trimmed)
	if trimmed == "" {
		return false, nil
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
			if isSlow {
				fmt.Fprintf(e.baseOut, "Time: %s (SLOW)\n", formatDuration(elapsed))
			} else {
				fmt.Fprintf(e.baseOut, "Time: %s\n", formatDuration(elapsed))
			}
			return
		}
		if isSlow {
			w := e.baseOut
			if e.isStructuredSQLMode() {
				w = e.errWriter()
			}
			fmt.Fprintf(w, "Warning: slow query (%s)\n", formatDuration(elapsed))
		}
	}

	if handled, err := e.handleShellCommand(trimmed); handled {
		if err == nil && !e.exitReq {
			printTiming()
		}
		return e.exitReq, err
	}

	val, err := e.vm.RunString(trimmed)
	if err != nil {
		return false, err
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
		err = e.printCursorBatch(cur)
		if err == nil {
			printTiming()
		}
		return false, err
	}

	bsonVal, err := bsonconv.JSToBSON(e.vm, val)
	if err != nil {
		return false, err
	}
	e.outFormatter.Print(bsonVal)
	printTiming()
	return false, nil
}

func (e *Engine) EvalFile(path string) error {
	data, err := os.ReadFile(path)
	if err != nil {
		return fmt.Errorf("load %s: %w", path, err)
	}
	content := string(data)
	lowerPath := strings.ToLower(path)
	isSQLFile := strings.HasSuffix(lowerPath, ".sql")
	if !isSQLFile && !strings.HasSuffix(lowerPath, ".js") {
		if stmts := sql.SplitStatements(content); len(stmts) > 0 {
			if sql.IsSQLQuery(stmts[0]) {
				if _, perr := sql.ParseStmt(stmts[0]); perr == nil {
					isSQLFile = true
				}
			} else if IsDescribeCommand(stmts[0]) || IsShowIndexesCommand(stmts[0]) {
				isSQLFile = true
			}
		}
	}
	if isSQLFile {
		for _, stmt := range sql.SplitStatements(content) {
			exit, err := e.Eval(stmt)
			if err != nil {
				return err
			}
			if exit {
				return nil
			}
		}
		return nil
	}
	_, err = e.vm.RunString(content)
	return err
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
