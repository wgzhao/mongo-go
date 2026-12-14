package engine

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/dop251/goja"
	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/mongo/options"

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

type Engine struct {
	session       *client.Session
	vm            *goja.Runtime
	formatter     *output.Formatter
	baseOut       io.Writer
	baseColor     bool
	out           io.Writer
	outFile       *os.File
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
		session:     session,
		vm:          vm,
		formatter:   formatter,
		baseOut:     formatter.Out,
		baseColor:   formatter.Color,
		out:         formatter.Out,
		sqlFormat:   "table",
		sqlPageSize: defaultSQLPageSize,
	}
	e.registerGlobals()
	return e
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

func (e *Engine) closeOutFile() error {
	if e.outFile != nil {
		err := e.outFile.Close()
		e.outFile = nil
		e.out = e.baseOut
		e.formatter.Out = e.baseOut
		e.formatter.Color = e.baseColor
		return err
	}
	return nil
}

// Close releases any open cursors and flushes/closes any active \out output file.
func (e *Engine) Close() error {
	e.closeActiveCursors()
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
			e.formatter.Print(bsonconv.JSToBSON(vm, arg))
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
			if sql.IsSQLQuery(stmt) {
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
				w = os.Stderr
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

	e.formatter.Print(bsonconv.JSToBSON(e.vm, val))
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
	if !isSQLFile && !strings.HasSuffix(lowerPath, ".js") && sql.IsSQLQuery(content) {
		if stmts := sql.SplitStatements(content); len(stmts) > 0 {
			if _, perr := sql.ParseStmt(stmts[0]); perr == nil {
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
	e.formatter.Print(docs)
	if hasMore {
		fmt.Fprintln(e.out, `Type "it" for more`)
	}
	return nil
}

func (e *Engine) printSQLCursorPage(sc *SQLCursor) error {
	docs, startRow, endRow, hasMore, truncated, err := sc.NextPage()
	if err != nil {
		sc.Close()
		if e.lastSQLCursor == sc {
			e.lastSQLCursor = nil
		}
		return err
	}
	if startRow == 1 && !hasMore {
		if sc.format == "markdown" {
			fmt.Fprintln(e.out, output.FormatMarkdown(docs, sc.columns))
			if len(docs) == 1 {
				fmt.Fprintln(e.out, "(1 row)")
			} else if len(docs) > 1 {
				fmt.Fprintf(e.out, "(%d rows)\n", len(docs))
			}
		} else {
			fmt.Fprintln(e.out, output.FormatTable(docs, sc.columns))
		}
	} else {
		footer := fmt.Sprintf("(rows %d-%d)", startRow, endRow)
		if !hasMore {
			footer = fmt.Sprintf("(rows %d-%d, %d total)", startRow, endRow, endRow)
		}
		if sc.format == "markdown" {
			fmt.Fprintln(e.out, output.FormatMarkdown(docs, sc.columns))
			fmt.Fprintln(e.out, footer)
		} else {
			fmt.Fprintln(e.out, output.FormatTableWithFooter(docs, sc.columns, footer))
		}
	}
	if hasMore {
		e.emitPlanWarnings(sc)
		fmt.Fprintln(e.out, `Type "it" for more`)
		return nil
	}
	sc.Close()
	if e.lastSQLCursor == sc {
		e.lastSQLCursor = nil
	}
	if truncated {
		e.printTruncationWarning(sc.maxRows)
	}
	e.emitPlanWarnings(sc)
	return nil
}

func (e *Engine) emitPlanWarnings(sc *SQLCursor) {
	if len(sc.warnings) > 0 {
		e.printPlanWarnings(sc.warnings)
		sc.warnings = nil
	}
}

func (e *Engine) handleShellCommand(line string) (bool, error) {
	if sql.IsSQLQuery(line) {
		return true, e.handleSQL(line)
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
		dbName := fields[1]
		e.session.UseDB(dbName)
		e.invalidateCache()
		fmt.Fprintf(e.baseOut, "switched to db %s\n", dbName)
		return true, nil
	case "show":
		if len(fields) < 2 {
			return true, fmt.Errorf("usage: show <dbs|databases|collections|tables|users|roles|profile|log>")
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
		e.formatter.Print(res)
		return nil
	case "roles":
		var res bson.D
		if err := e.session.Database().RunCommand(ctx, bson.D{{Key: "rolesInfo", Value: 1}}).Decode(&res); err != nil {
			return err
		}
		e.formatter.Print(res)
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
		e.formatter.Print(docs)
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

func (e *Engine) handleSQL(query string) error {
	stmt, err := sql.ParseStmt(query)
	if err != nil {
		return fmt.Errorf("SQL parse error: %w", err)
	}
	plan, err := sql.CompileStmt(stmt)
	if err != nil {
		return fmt.Errorf("SQL compile error: %w", err)
	}

	if stmt.IsExplain() {
		fmt.Fprintln(e.out, plan.FormatExplain())
		e.printPlanWarnings(plan.Warnings)
		return nil
	}

	if !e.session.Connected() {
		return fmt.Errorf("not connected to a MongoDB server (--nodb mode)")
	}

	ctx, cancel := e.session.OpContext()
	defer cancel()

	coll := e.session.Database().Collection(plan.Collection)

	switch plan.Kind {
	case sql.PlanFind, sql.PlanAggregate:
		var (
			mc               *mongo.Cursor
			effectiveMaxRows int64
			emptyRow         bson.D
		)
		if plan.Limit == nil || *plan.Limit > 0 {
			if plan.Limit == nil && e.maxRows > 0 {
				effectiveMaxRows = e.maxRows
			}
			if plan.Kind == sql.PlanFind {
				findOpts := options.Find()
				if len(plan.Projection) > 0 {
					findOpts.SetProjection(plan.Projection)
				}
				if len(plan.Sort) > 0 {
					findOpts.SetSort(plan.Sort)
				}
				if plan.Skip != nil {
					findOpts.SetSkip(*plan.Skip)
				}
				if plan.Limit != nil {
					findOpts.SetLimit(*plan.Limit)
				} else if effectiveMaxRows > 0 {
					findOpts.SetLimit(effectiveMaxRows + 1)
				}
				mc, err = coll.Find(ctx, plan.Filter, findOpts)
				if err != nil {
					return err
				}
			} else {
				pipeline := plan.Pipeline
				if effectiveMaxRows > 0 {
					pipeline = append(append([]bson.D(nil), plan.Pipeline...), bson.D{{Key: "$limit", Value: effectiveMaxRows + 1}})
				}
				mc, err = coll.Aggregate(ctx, pipeline)
				if err != nil {
					return err
				}
				if len(plan.EmptyAggregateRow) > 0 && (plan.Skip == nil || *plan.Skip == 0) {
					emptyRow = plan.EmptyAggregateRow
				}
			}
		}
		var iter docIterator
		if mc != nil {
			iter = mc
		}
		cancel()
		sqlCur := newSQLCursor(e, iter, plan.Columns, e.sqlFormat, e.sqlPageSize, effectiveMaxRows, emptyRow, plan.Warnings)
		return e.streamSQLCursor(sqlCur)
	case sql.PlanInsert:
		if len(plan.Documents) == 1 {
			res, err := coll.InsertOne(ctx, plan.Documents[0])
			if err != nil {
				return err
			}
			e.printSQLValue(bson.D{
				{Key: "acknowledged", Value: res.Acknowledged},
				{Key: "insertedId", Value: res.InsertedID},
			})
			e.printPlanWarnings(plan.Warnings)
			return nil
		}
		inputs := make([]any, len(plan.Documents))
		for i, d := range plan.Documents {
			inputs[i] = d
		}
		res, err := coll.InsertMany(ctx, inputs)
		if err != nil {
			return err
		}
		ids := make(bson.D, 0, len(res.InsertedIDs))
		for i, id := range res.InsertedIDs {
			ids = append(ids, bson.E{Key: strconv.Itoa(i), Value: id})
		}
		e.printSQLValue(bson.D{
			{Key: "acknowledged", Value: res.Acknowledged},
			{Key: "insertedCount", Value: countVal(int64(len(res.InsertedIDs)))},
			{Key: "insertedIds", Value: ids},
		})
		e.printPlanWarnings(plan.Warnings)
		return nil
	case sql.PlanUpsert:
		if len(plan.UpsertOps) == 1 {
			op := plan.UpsertOps[0]
			res, err := coll.UpdateOne(ctx, op.Filter, op.Update, options.UpdateOne().SetUpsert(true))
			if err != nil {
				return err
			}
			e.printSQLValue(updateResultDoc(res))
			e.printPlanWarnings(plan.Warnings)
			return nil
		}
		models := make([]mongo.WriteModel, 0, len(plan.UpsertOps))
		for _, op := range plan.UpsertOps {
			models = append(models, mongo.NewUpdateOneModel().SetFilter(op.Filter).SetUpdate(op.Update).SetUpsert(true))
		}
		res, err := coll.BulkWrite(ctx, models)
		if err != nil {
			return err
		}
		upsertedIDs := make(bson.D, 0, len(res.UpsertedIDs))
		idxs := make([]int64, 0, len(res.UpsertedIDs))
		for idx := range res.UpsertedIDs {
			idxs = append(idxs, idx)
		}
		sort.Slice(idxs, func(i, j int) bool { return idxs[i] < idxs[j] })
		for _, idx := range idxs {
			upsertedIDs = append(upsertedIDs, bson.E{Key: strconv.FormatInt(idx, 10), Value: res.UpsertedIDs[idx]})
		}
		e.printSQLValue(bson.D{
			{Key: "acknowledged", Value: res.Acknowledged},
			{Key: "matchedCount", Value: countVal(res.MatchedCount)},
			{Key: "modifiedCount", Value: countVal(res.ModifiedCount)},
			{Key: "upsertedCount", Value: countVal(res.UpsertedCount)},
			{Key: "upsertedIds", Value: upsertedIDs},
		})
		e.printPlanWarnings(plan.Warnings)
		return nil
	case sql.PlanUpdate:
		res, err := coll.UpdateMany(ctx, plan.Filter, plan.Update)
		if err != nil {
			return err
		}
		e.printSQLValue(updateResultDoc(res))
		e.printPlanWarnings(plan.Warnings)
		return nil
	case sql.PlanDelete:
		res, err := coll.DeleteMany(ctx, plan.Filter)
		if err != nil {
			return err
		}
		e.printSQLValue(bson.D{
			{Key: "acknowledged", Value: res.Acknowledged},
			{Key: "deletedCount", Value: countVal(res.DeletedCount)},
		})
		e.printPlanWarnings(plan.Warnings)
		return nil
	}

	return nil
}

type rowStreamWriter interface {
	Write(bson.D) error
	Close() error
}

func (e *Engine) writeSQLStream(sc *SQLCursor, w rowStreamWriter) error {
	defer sc.Close()
	for {
		doc, ok, err := sc.nextDoc()
		if err != nil {
			return err
		}
		if !ok {
			break
		}
		if err := w.Write(doc); err != nil {
			return err
		}
	}
	if err := w.Close(); err != nil {
		return err
	}
	if sc.truncated {
		e.printTruncationWarning(sc.maxRows)
	}
	e.printPlanWarnings(sc.warnings)
	return nil
}

func (e *Engine) streamSQLCursor(sc *SQLCursor) error {
	if e.isSQLJSONMode() {
		canonical := e.formatter.Mode == output.ModeCanonical
		return e.writeSQLStream(sc, output.NewJSONStreamWriter(e.out, canonical))
	}

	switch sc.format {
	case "csv":
		return e.writeSQLStream(sc, output.NewCSVStreamWriter(e.out, sc.columns))
	case "tsv":
		return e.writeSQLStream(sc, output.NewTSVStreamWriter(e.out, sc.columns))
	case "markdown":
		if e.interactive && e.outFile == nil {
			e.closeActiveCursors()
			e.lastSQLCursor = sc
			return e.printSQLCursorPage(sc)
		}
		return e.writeSQLStream(sc, output.NewMarkdownStreamWriter(e.out, sc.columns))
	default:
		if e.interactive && e.outFile == nil {
			e.closeActiveCursors()
			e.lastSQLCursor = sc
			return e.printSQLCursorPage(sc)
		}
		defer sc.Close()
		var total int64
		chunkNum := 0
		for {
			chunk := make([]bson.D, 0, nonInteractiveTableChunkSize)
			for len(chunk) < nonInteractiveTableChunkSize {
				doc, ok, err := sc.nextDoc()
				if err != nil {
					return err
				}
				if !ok {
					break
				}
				chunk = append(chunk, doc)
			}
			if len(chunk) == 0 {
				if chunkNum == 0 {
					fmt.Fprintln(e.out, "(0 rows)")
				}
				break
			}
			startRow := total + 1
			total += int64(len(chunk))
			chunkNum++
			more, err := sc.hasMore()
			if err != nil {
				return err
			}
			if chunkNum == 1 && !more {
				fmt.Fprintln(e.out, output.FormatTable(chunk, sc.columns))
			} else {
				footer := fmt.Sprintf("(rows %d-%d)", startRow, total)
				if !more {
					footer = fmt.Sprintf("(rows %d-%d, %d total)", startRow, total, total)
				}
				fmt.Fprintln(e.out, output.FormatTableWithFooter(chunk, sc.columns, footer))
			}
			if !more {
				break
			}
		}
		if sc.truncated {
			e.printTruncationWarning(sc.maxRows)
		}
		e.printPlanWarnings(sc.warnings)
		return nil
	}
}

func (e *Engine) isSQLJSONMode() bool {
	return e.formatter.Mode == output.ModeRelaxed || e.formatter.Mode == output.ModeCanonical || e.sqlFormat == "json"
}

func (e *Engine) isStructuredSQLMode() bool {
	return e.isSQLJSONMode() || e.sqlFormat == "csv" || e.sqlFormat == "tsv"
}

func (e *Engine) printSQLValue(v any) {
	if e.formatter.Mode == output.ModeRelaxed || e.formatter.Mode == output.ModeCanonical {
		e.formatter.Print(v)
		return
	}
	if e.sqlFormat == "json" {
		output.New(e.out, "relaxed", false).Print(v)
		return
	}
	e.formatter.Print(v)
}

func (e *Engine) printPlanWarnings(warnings []string) {
	if len(warnings) == 0 {
		return
	}
	w := e.out
	if e.isStructuredSQLMode() {
		w = os.Stderr
	}
	for _, msg := range warnings {
		fmt.Fprintln(w, msg)
	}
}

func (e *Engine) printTruncationWarning(limit int64) {
	msg := fmt.Sprintf("Warning: result truncated at %d rows (use explicit LIMIT or \\limit 0 for all rows).", limit)
	w := e.out
	if e.isStructuredSQLMode() {
		w = os.Stderr
	}
	fmt.Fprintln(w, msg)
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
		fmt.Fprintln(e.baseOut, "SQL default row limit set to unlimited (0)")
		return nil
	}
	n, err := strconv.ParseInt(arg, 10, 64)
	if err != nil || n < 0 {
		return fmt.Errorf("invalid limit %q: expected a non-negative integer or 'off'", args[0])
	}
	e.maxRows = n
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
	if mode == "md" {
		mode = "markdown"
	}
	switch mode {
	case "table", "json", "csv", "tsv", "markdown":
		e.sqlFormat = mode
		fmt.Fprintf(e.baseOut, "SQL output format set to %s\n", mode)
		return nil
	default:
		return fmt.Errorf("invalid format %q: expected table, json, csv, tsv, or markdown", args[0])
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
	e.formatter.Out = f
	e.formatter.Color = false
	fmt.Fprintf(e.baseOut, "Output redirected to %s\n", path)
	return nil
}

func (e *Engine) handleSQLMetaCommand(args []string) error {
	if len(args) > 0 {
		return e.handleFormatCommand(args)
	}
	fmt.Fprintf(e.baseOut, "SQL queries are active directly (format: %s). Run SELECT ..., EXPLAIN SELECT ..., or \\format table|json|csv|tsv|markdown.\n", e.sqlFormat)
	return nil
}

func (e *Engine) printHelp() {
	fmt.Fprint(e.baseOut, `Shell Help:
  show dbs / show databases    Show database names and sizes
  use <db>                     Switch current database
  show collections / tables    Show collections in current database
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
  UPDATE <coll> SET ... WHERE  Update documents ($set / $inc; WHERE required by default)
  DELETE FROM <coll> WHERE ... Delete documents (WHERE required; use WHERE 1 = 1 for all)
  EXPLAIN <SQL>                Print the compiled MongoDB command / Aggregation Pipeline
  \format [table|json|csv|tsv|markdown]  Switch SQL output format (alias: md)
  \limit [N|off]               Set default row cap for SQL SELECT without LIMIT (0/off = unlimited)
  \timing [on|off]             Toggle execution timing for queries and commands
  \out [file] / \o [file]      Redirect query output to a file (omit file to restore stdout)

Common DB / Collection / Cluster Methods:
  db / db.getName()            Current database name
  db.stats()                   Current database statistics
  db.getCollectionInfos()      Detailed collection metadata
  db.runCommand({...})         Run a raw database command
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
`)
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

var jsRegexPrefixKeywords = map[string]bool{
	"return":     true,
	"throw":      true,
	"case":       true,
	"in":         true,
	"instanceof": true,
	"typeof":     true,
	"void":       true,
	"delete":     true,
	"new":        true,
	"of":         true,
	"yield":      true,
	"await":      true,
	"else":       true,
	"do":         true,
}

func isJSIdentStart(r rune) bool {
	return r == '_' || r == '$' || unicode.IsLetter(r)
}

func isJSIdentPart(r rune) bool {
	return isJSIdentStart(r) || unicode.IsDigit(r)
}

func isSQLSegment(seg string, prevWasSQL bool) bool {
	if sql.IsSQLQuery(seg) {
		return true
	}
	trimmed := strings.TrimSpace(seg)
	if !strings.HasPrefix(trimmed, "--") {
		return false
	}
	if prevWasSQL || len(trimmed) == 2 {
		return true
	}
	r, _ := utf8.DecodeRuneInString(trimmed[2:])
	return !isJSIdentStart(r)
}

type codeScanResult struct {
	stmts      []string
	incomplete bool
}

// scanCode scans JS and SQL input with shared comment, string, template literal,
// and JS regex literal rules for both IsIncomplete and splitTopLevelStatements.
func scanCode(code string) codeScanResult {
	var (
		stmts                 []string
		start                 int
		curly, paren, bracket int
		inSingle, inDouble    bool
		inBacktick            bool
		inLineComment         bool
		inBlockComment        bool
		inRegex, inRegexClass bool
		escaped               bool
		templateExprDepths    []int
		prevWasSQL            bool
	)

	runes := []rune(code)
	isSQLStmt := isSQLSegment(code, false)
	canStartRegex := true
	afterDot := false

	for i := 0; i < len(runes); i++ {
		r := runes[i]
		next := rune(0)
		if i+1 < len(runes) {
			next = runes[i+1]
		}

		if inLineComment {
			if r == '\n' {
				inLineComment = false
			}
			continue
		}
		if inBlockComment {
			if r == '*' && next == '/' {
				inBlockComment = false
				i++
			}
			continue
		}
		if inRegex {
			if escaped {
				escaped = false
				continue
			}
			if r == '\\' {
				escaped = true
				continue
			}
			if r == '\n' || r == '\r' {
				inRegex = false
				inRegexClass = false
				canStartRegex = true
				continue
			}
			if inRegexClass {
				if r == ']' {
					inRegexClass = false
				}
				continue
			}
			if r == '[' {
				inRegexClass = true
				continue
			}
			if r == '/' {
				inRegex = false
				canStartRegex = false
				for i+1 < len(runes) && ((runes[i+1] >= 'a' && runes[i+1] <= 'z') || (runes[i+1] >= 'A' && runes[i+1] <= 'Z')) {
					i++
				}
			}
			continue
		}
		if inSingle {
			if escaped {
				escaped = false
				continue
			}
			if r == '\\' {
				escaped = true
				continue
			}
			if r == '\'' {
				if isSQLStmt && next == '\'' {
					i++
					continue
				}
				inSingle = false
				canStartRegex = false
			}
			continue
		}
		if inDouble {
			if escaped {
				escaped = false
				continue
			}
			if r == '\\' && !isSQLStmt {
				escaped = true
				continue
			}
			if r == '"' {
				inDouble = false
				canStartRegex = false
			}
			continue
		}
		if inBacktick {
			if isSQLStmt {
				if r == '`' {
					inBacktick = false
					canStartRegex = false
				}
				continue
			}
			if escaped {
				escaped = false
				continue
			}
			if r == '\\' {
				escaped = true
				continue
			}
			if r == '$' && next == '{' {
				templateExprDepths = append(templateExprDepths, curly)
				curly++
				inBacktick = false
				canStartRegex = true
				i++
				continue
			}
			if r == '`' {
				inBacktick = false
				canStartRegex = false
			}
			continue
		}

		if r == '/' && next == '/' {
			inLineComment = true
			i++
			continue
		}
		if r == '/' && next == '*' {
			inBlockComment = true
			i++
			continue
		}
		if isSQLStmt && r == '-' && next == '-' {
			inLineComment = true
			i++
			continue
		}

		if unicode.IsSpace(r) {
			continue
		}

		if r == '/' {
			afterDot = false
			if !isSQLStmt && canStartRegex {
				inRegex = true
				inRegexClass = false
			} else {
				canStartRegex = true
			}
			continue
		}

		if (r == '+' && next == '+') || (r == '-' && next == '-') {
			// Preserve whether ++/-- is postfix (after value) vs prefix (before value).
			afterDot = false
			i++
			continue
		}

		if isJSIdentStart(r) {
			end := i + 1
			for end < len(runes) && isJSIdentPart(runes[end]) {
				end++
			}
			word := string(runes[i:end])
			if afterDot {
				canStartRegex = false
				afterDot = false
			} else {
				canStartRegex = jsRegexPrefixKeywords[word]
			}
			i = end - 1
			continue
		}

		if r >= '0' && r <= '9' {
			end := i + 1
			for end < len(runes) && (isJSIdentPart(runes[end]) || runes[end] == '.') {
				end++
			}
			afterDot = false
			canStartRegex = false
			i = end - 1
			continue
		}

		switch r {
		case '\'':
			afterDot = false
			inSingle = true
		case '"':
			afterDot = false
			inDouble = true
		case '`':
			afterDot = false
			inBacktick = true
		case '{':
			afterDot = false
			curly++
			canStartRegex = true
		case '}':
			afterDot = false
			if len(templateExprDepths) > 0 && curly-1 == templateExprDepths[len(templateExprDepths)-1] {
				curly--
				templateExprDepths = templateExprDepths[:len(templateExprDepths)-1]
				inBacktick = true
			} else {
				curly--
				canStartRegex = true
			}
		case '(':
			afterDot = false
			paren++
			canStartRegex = true
		case ')':
			afterDot = false
			paren--
			canStartRegex = false
		case '[':
			afterDot = false
			bracket++
			canStartRegex = true
		case ']':
			afterDot = false
			bracket--
			canStartRegex = false
		case '.':
			afterDot = true
			canStartRegex = false
		case ';':
			afterDot = false
			canStartRegex = true
			if curly == 0 && paren == 0 && bracket == 0 {
				if part := strings.TrimSpace(string(runes[start:i])); part != "" {
					stmts = append(stmts, part)
					prevWasSQL = sql.IsSQLQuery(part) || (prevWasSQL && sql.IsSQLCommentOrBlank(part))
				}
				start = i + 1
				isSQLStmt = isSQLSegment(string(runes[start:]), prevWasSQL)
			}
		default:
			afterDot = false
			canStartRegex = true
		}
	}

	if tail := strings.TrimSpace(string(runes[start:])); tail != "" {
		stmts = append(stmts, tail)
	}

	incomplete := curly > 0 || paren > 0 || bracket > 0 ||
		inSingle || inDouble || inBacktick || inBlockComment ||
		len(templateExprDepths) > 0
	return codeScanResult{
		stmts:      stmts,
		incomplete: incomplete,
	}
}

// IsIncomplete checks whether brackets, parens, quotes, template literals, or block comments remain unclosed.
func IsIncomplete(code string) bool {
	if scanCode(code).incomplete {
		return true
	}
	return sql.IsIncompleteSQL(code)
}

// NeedsSQLLookahead reports whether buf is a complete-looking SQL statement without
// a terminating semicolon that might be continued on a following line.
func NeedsSQLLookahead(buf string) bool {
	trimmed := strings.TrimSpace(buf)
	return sql.IsSQLQuery(trimmed) && !strings.HasSuffix(trimmed, ";")
}

// IsSQLContinuation reports whether nextLine continues an unterminated SQL statement in buf.
func IsSQLContinuation(buf, nextLine string) bool {
	if !NeedsSQLLookahead(buf) {
		return false
	}
	return sql.IsContinuationLine(nextLine)
}

// IsSQLCommentOrBlank reports whether a line contains only whitespace and/or SQL comments.
func IsSQLCommentOrBlank(line string) bool {
	return sql.IsSQLCommentOrBlank(line)
}

func isShellCommand(stmt string) bool {
	if sql.IsSQLQuery(stmt) {
		return true
	}
	clean := strings.TrimRight(strings.TrimSpace(stmt), "; ")
	fields := strings.Fields(clean)
	if len(fields) == 0 {
		return false
	}
	switch strings.ToLower(fields[0]) {
	case "show", "use", "it", "cls", "help", "exit", "quit", "\\format", "\\sql", "\\timing", "\\limit", "\\out", "\\o":
		return true
	}
	return false
}

func isTimingSkippedCommand(stmt string) bool {
	clean := strings.TrimRight(strings.TrimSpace(stmt), "; ")
	fields := strings.Fields(clean)
	if len(fields) == 0 {
		return true
	}
	switch strings.ToLower(fields[0]) {
	case "\\timing", "\\format", "\\sql", "\\limit", "\\out", "\\o", "help", "cls", "exit", "quit":
		return true
	}
	return false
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

func containsShellCommand(stmts []string) bool {
	for _, s := range stmts {
		if isShellCommand(s) {
			return true
		}
	}
	return false
}

func splitTopLevelStatements(code string) []string {
	return scanCode(code).stmts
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
