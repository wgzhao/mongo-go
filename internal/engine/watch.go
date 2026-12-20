package engine

import (
	"context"
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"

	"github.com/dop251/goja/ast"
	"github.com/dop251/goja/parser"

	"github.com/wgzhao/mongo-go/internal/sql"
)

const (
	defaultWatchIntervalSeconds = 2.0
	watchReadOnlyMessage        = `\watch 只重放只读查询`
)

type watchRecordState int

const (
	watchRecordNone watchRecordState = iota
	watchRecordReadOnly
	watchRecordNonReadOnly
)

type queryProbe struct {
	wrote bool
}

type watchOptions struct {
	interval        time.Duration
	intervalSeconds float64
	count           int
	hasCount        bool
	diff            watchDiffMode
}

func isWatchStatement(stmt string) bool {
	s := strings.TrimSpace(stmt)
	for strings.HasSuffix(s, ";") {
		s = strings.TrimSpace(strings.TrimSuffix(s, ";"))
	}
	fields := strings.Fields(s)
	return len(fields) > 0 && strings.EqualFold(fields[0], "\\watch")
}

func containsWatchInvocation(input string) bool {
	trimmed := strings.TrimSpace(input)
	if isWatchStatement(trimmed) {
		return true
	}
	spans := sql.SplitMixedWithSpans(trimmed)
	if len(spans) <= 1 {
		return false
	}
	for _, sp := range spans {
		if isWatchStatement(sp.Text) {
			return true
		}
	}
	return false
}

const watchUsage = `usage: \watch [interval] [count] or \watch [--diff|--no-diff|--diff-only] [interval] [count]`

func parseWatchArgs(args []string, interactive bool) (watchOptions, error) {
	opts := watchOptions{
		interval:        time.Duration(defaultWatchIntervalSeconds * float64(time.Second)),
		intervalSeconds: defaultWatchIntervalSeconds,
		diff:            watchDiffAuto,
	}
	positional := make([]string, 0, 2)
	seenOption := false
	for _, arg := range args {
		switch arg {
		case "--diff", "--no-diff", "--diff-only":
			if seenOption {
				modeName := "--diff"
				if opts.diff == watchDiffOff {
					modeName = "--no-diff"
				} else if opts.diff == watchDiffOnly {
					modeName = "--diff-only"
				}
				if modeName == arg {
					return opts, fmt.Errorf(`duplicate \watch option %q: options may be given at most once; %s`, arg, watchUsage)
				}
				return opts, fmt.Errorf(`\watch options %q and %q are mutually exclusive: %s`, modeName, arg, watchUsage)
			}
			seenOption = true
			switch arg {
			case "--diff":
				opts.diff = watchDiffForce
			case "--no-diff":
				opts.diff = watchDiffOff
			case "--diff-only":
				opts.diff = watchDiffOnly
			}
		default:
			if strings.HasPrefix(arg, "--") {
				return opts, fmt.Errorf(`unknown \watch option %q: expected --diff, --no-diff, or --diff-only; %s`, arg, watchUsage)
			}
			positional = append(positional, arg)
		}
	}
	if len(positional) > 2 {
		return opts, fmt.Errorf(`too many arguments for \watch: %s`, watchUsage)
	}
	if len(positional) >= 1 {
		v, err := strconv.ParseFloat(strings.TrimSpace(positional[0]), 64)
		if err != nil || math.IsNaN(v) || math.IsInf(v, 0) || v <= 0 {
			return opts, fmt.Errorf(`invalid \watch interval %q: expected a number of seconds greater than 0 (e.g. \watch 0.5 or \watch 2)`, positional[0])
		}
		if v > float64(math.MaxInt64)/float64(time.Second) {
			return opts, fmt.Errorf(`invalid \watch interval %q: value is too large`, positional[0])
		}
		dur := time.Duration(v * float64(time.Second))
		if dur < time.Nanosecond {
			return opts, fmt.Errorf(`invalid \watch interval %q: interval is too small; minimum is 1ns (0.000000001s)`, positional[0])
		}
		opts.intervalSeconds = v
		opts.interval = dur
	}
	if len(positional) >= 2 {
		raw := strings.TrimSpace(positional[1])
		n, err := strconv.Atoi(raw)
		if err != nil || n <= 0 {
			return opts, fmt.Errorf(`invalid \watch count %q: expected a positive integer (e.g. \watch 2 5)`, positional[1])
		}
		opts.count = n
		opts.hasCount = true
	}
	if !interactive && !opts.hasCount && (opts.diff == watchDiffAuto || opts.diff == watchDiffOff) {
		return opts, fmt.Errorf(`\watch requires an explicit count in non-interactive mode (scripts, pipes, --eval): usage: \watch [interval] <count>`)
	}
	return opts, nil
}

func (e *Engine) handleWatchCommand(args []string) error {
	opts, err := parseWatchArgs(args, e.watchOutputTTY())
	if err != nil {
		return err
	}
	if e.outFile != nil {
		return fmt.Errorf(`\watch cannot run while \out is active; close the output file first with \out (请先关闭 \out 导出)`)
	}
	if err := e.validateWatchDiffArgs(opts); err != nil {
		return err
	}
	var query string
	switch e.lastQueryState {
	case watchRecordReadOnly:
		if e.lastQuery == "" {
			return fmt.Errorf(`\watch: no previous executable read-only query; run a SELECT, find/aggregate/count query, or EXPLAIN first`)
		}
		query = e.lastQuery
	case watchRecordNonReadOnly:
		return fmt.Errorf(`%s (\watch only replays read-only queries): the previous statement was a write, DDL, or contained $out/$merge`, watchReadOnlyMessage)
	default:
		return fmt.Errorf(`\watch: no previous executable read-only query; run a SELECT, find/aggregate/count query, or EXPLAIN first`)
	}
	if !isReadOnlyQueryText(query) {
		return fmt.Errorf(`%s (\watch only replays read-only queries)`, watchReadOnlyMessage)
	}
	return e.runWatchCommand(opts, query)
}

func (e *Engine) runWatchCommand(opts watchOptions, query string) error {
	ctx, cancel := context.WithCancel(context.Background())
	e.watchMu.Lock()
	e.watchCancel = cancel
	e.watchMu.Unlock()
	defer func() {
		cancel()
		e.watchMu.Lock()
		if e.watchCancel != nil {
			e.watchCancel = nil
		}
		e.watchMu.Unlock()
	}()

	state := &watchDiffState{}
	for iteration := 1; ; iteration++ {
		if ctx.Err() != nil {
			state.resetBaseline()
			return nil
		}
		header := formatWatchHeader(e.watchNowTime(), opts.intervalSeconds, query)
		mode := e.resolveWatchDiffMode(opts.diff)
		if mode == watchDiffOff || state.disabled {
			state.resetBaseline()
			mode = watchDiffOff
		}
		var err error
		if mode == watchDiffOff {
			err = e.runWatchRound(ctx, header, query)
		} else {
			err = e.runWatchRoundDiff(ctx, header, query, mode, state)
		}
		if ctx.Err() != nil {
			state.resetBaseline()
			return nil
		}
		if err != nil {
			state.resetBaseline()
			return err
		}
		if opts.hasCount && iteration >= opts.count {
			return nil
		}
		if !e.waitWatchInterval(ctx, opts.interval) {
			state.resetBaseline()
			return nil
		}
	}
}

// InterruptWatch requests that the active \watch loop stops. It is called by
// the REPL Ctrl-C handler and is safe to call when no watch loop is running.
func (e *Engine) InterruptWatch() bool {
	e.watchMu.Lock()
	cancel := e.watchCancel
	e.watchMu.Unlock()
	if cancel == nil {
		return false
	}
	cancel()
	return true
}

// SetStdoutTTY records whether stdout is a terminal. \watch clears the screen
// and allows an implicit unlimited loop only when both stdin (interactive REPL)
// and stdout are terminals; redirected stdout is treated as non-TTY.
func (e *Engine) SetStdoutTTY(v bool) {
	e.stdoutTTY = v
	e.stdoutTTYSet = true
}

func (e *Engine) watchOutputTTY() bool {
	if !e.interactive {
		return false
	}
	if e.stdoutTTYSet {
		return e.stdoutTTY
	}
	if e.pagerConfigured && e.pager != nil {
		return e.pager.IsTTY()
	}
	// Backward-compatible fallback for callers that only set interactive mode
	// without configuring a pager or explicit stdout TTY state.
	return true
}

func (e *Engine) watchNowTime() time.Time {
	if e.watchNow != nil {
		return e.watchNow()
	}
	return time.Now()
}

func (e *Engine) waitWatchInterval(ctx context.Context, d time.Duration) bool {
	if e.watchWait != nil {
		return e.watchWait(ctx, d)
	}
	if d <= 0 {
		return ctx.Err() == nil
	}
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-timer.C:
		return true
	}
}

func formatWatchHeader(now time.Time, intervalSeconds float64, query string) string {
	oneLine := strings.Join(strings.Fields(query), " ")
	return fmt.Sprintf("[watch] interval=%ss | %s | %s",
		strconv.FormatFloat(intervalSeconds, 'f', -1, 64),
		now.UTC().Format(time.RFC3339Nano),
		oneLine)
}

func (e *Engine) watchShouldClearScreen() bool {
	return e.watchOutputTTY() && e.watchDiffAllowedFormat()
}

func (e *Engine) runWatchRound(ctx context.Context, header, query string) error {
	if e.watchShouldClearScreen() {
		// Clear screen before each iteration only when both input and output are
		// terminals, so redirecting stdout never writes escape sequences to a file.
		fmt.Fprint(e.baseOut, "\033[H\033[2J")
	}
	scope := e.beginPagerCaptureContext(ctx)
	fmt.Fprintln(e.baseOut, header)
	_, err := e.runWatchQuery(ctx, query)
	scope.finishContext(e, ctx)
	return err
}

func (e *Engine) runWatchRoundDiff(ctx context.Context, header, query string, mode watchDiffMode, state *watchDiffState) error {
	if e.watchShouldClearScreen() {
		fmt.Fprint(e.baseOut, "\033[H\033[2J")
	}
	scope := e.beginPagerCaptureContext(ctx)
	fmt.Fprintln(e.baseOut, header)
	col := newWatchCollector(e, e.sqlFormat, e.watchColorEnabled())
	prevCollector := e.watchCollector
	e.watchCollector = col
	defer func() { e.watchCollector = prevCollector }()
	_, err := e.runWatchQuery(ctx, query)
	e.watchCollector = prevCollector
	if err != nil {
		scope.finishContext(e, ctx)
		state.resetBaseline()
		return err
	}
	col.finish()
	if col.tooLarge {
		if col.hasRaw && !col.overflow {
			e.renderWatchRaw(col, mode, state)
		} else if !state.disabled {
			if !state.warned {
				fmt.Fprintln(e.out, watchDiffDisabledMessage)
				state.warned = true
			}
			state.disabled = true
			state.resetBaseline()
		}
		col.emitTrailing(e)
		scope.finishContext(e, ctx)
		return nil
	}
	switch {
	case col.hasRaw:
		e.renderWatchRaw(col, mode, state)
	case col.captured:
		e.renderWatchDocs(col, mode, state)
	}
	col.emitTrailing(e)
	scope.finishContext(e, ctx)
	return nil
}

func (e *Engine) runWatchQuery(ctx context.Context, query string) (bool, error) {
	if e.watchRunQueryOverride != nil {
		return e.watchRunQueryOverride(ctx, query)
	}
	prev := e.watchReplaying
	e.watchReplaying = true
	defer func() { e.watchReplaying = prev }()
	return e.evalSingleAt(query, 1, 1)
}

func isReadOnlyQueryText(text string) bool {
	if sql.IsSQLQuery(text) {
		return isReadOnlySQLQuery(text)
	}
	return isReadOnlyJSQuery(text)
}

func isReadOnlySQLQuery(text string) bool {
	stmt, err := sql.ParseStmt(text)
	if err != nil {
		return false
	}
	if _, ok := stmt.(*sql.SelectStmt); !ok {
		return false
	}
	plan, err := sql.CompileStmt(stmt)
	if err != nil {
		return false
	}
	if plan.Kind != sql.PlanFind && plan.Kind != sql.PlanAggregate {
		return false
	}
	if plan.Kind == sql.PlanAggregate && classifyPipeline(plan.Pipeline) != OpRead {
		return false
	}
	return true
}

type jsChainStep struct {
	name string
	call bool
}

func parseJSChain(text string) (base string, steps []jsChainStep, ok bool) {
	program, err := parser.ParseFile(nil, "", text, 0)
	if err != nil || program == nil {
		return "", nil, false
	}
	var expr ast.Expression
	for _, st := range program.Body {
		if _, empty := st.(*ast.EmptyStatement); empty {
			continue
		}
		es, isExpr := st.(*ast.ExpressionStatement)
		if !isExpr || expr != nil {
			return "", nil, false
		}
		expr = es.Expression
	}
	if expr == nil {
		return "", nil, false
	}
	var rev []jsChainStep
	cur := expr
	for {
		switch n := cur.(type) {
		case *ast.CallExpression:
			dot, isDot := n.Callee.(*ast.DotExpression)
			if !isDot {
				return "", nil, false
			}
			rev = append(rev, jsChainStep{name: string(dot.Identifier.Name), call: true})
			cur = dot.Left
		case *ast.DotExpression:
			rev = append(rev, jsChainStep{name: string(n.Identifier.Name), call: false})
			cur = n.Left
		case *ast.Identifier:
			steps = make([]jsChainStep, len(rev))
			for i := range rev {
				steps[i] = rev[len(rev)-1-i]
			}
			return string(n.Name), steps, true
		default:
			return "", nil, false
		}
	}
}

var watchCursorChainMethods = map[string]bool{
	"sort": true, "limit": true, "skip": true, "projection": true,
	"batchSize": true, "hint": true, "comment": true, "maxTimeMS": true,
	"pretty": true, "toArray": true, "count": true, "hasNext": true,
	"next": true, "explain": true,
}

var jsWriteMethods = map[string]bool{
	"insertOne": true, "insertMany": true, "insert": true, "save": true,
	"updateOne": true, "updateMany": true, "update": true, "replaceOne": true,
	"deleteOne": true, "deleteMany": true, "remove": true,
	"findOneAndUpdate": true, "findOneAndReplace": true, "findOneAndDelete": true,
	"bulkWrite": true, "initializeOrderedBulkOp": true, "initializeUnorderedBulkOp": true,
	"mapReduce": true, "createIndex": true, "createIndexes": true,
	"dropIndex": true, "dropIndexes": true, "drop": true, "renameCollection": true,
	"createCollection": true, "createView": true, "dropDatabase": true,
	"createUser": true, "dropUser": true, "updateUser": true, "setProfilingLevel": true,
	"killOp": true,
}

func isReadOnlyJSQuery(text string) bool {
	base, steps, ok := parseJSChain(text)
	if !ok || base != "db" || len(steps) < 2 {
		return false
	}
	idx := 0
	switch {
	case steps[0].name == "getCollection" && steps[0].call:
		idx = 1
	case steps[0].name == "getSiblingDB" && steps[0].call:
		if len(steps) < 3 {
			return false
		}
		if steps[1].name == "getCollection" && steps[1].call {
			idx = 2
		} else if !steps[1].call {
			idx = 2
		} else {
			return false
		}
	case steps[0].name == "getMongo" && steps[0].call:
		if len(steps) < 4 || steps[1].name != "getDB" || !steps[1].call {
			return false
		}
		if steps[2].name == "getCollection" && steps[2].call {
			idx = 3
		} else if !steps[2].call {
			idx = 3
		} else {
			return false
		}
	default:
		if steps[0].call {
			return false
		}
		idx = 1
	}
	if idx >= len(steps) || !steps[idx].call {
		return false
	}
	switch steps[idx].name {
	case "find", "aggregate":
		for _, st := range steps[idx+1:] {
			if !st.call || !watchCursorChainMethods[st.name] {
				return false
			}
		}
		return true
	case "findOne", "countDocuments", "count", "estimatedDocumentCount":
		return idx+1 == len(steps)
	default:
		return false
	}
}

func isKnownNonReadOnlyStatement(text string) bool {
	if sql.IsSQLQuery(text) {
		if stmt, err := sql.ParseStmt(text); err == nil {
			_, ok := stmt.(*sql.SelectStmt)
			return !ok
		}
		upper := strings.ToUpper(strings.TrimSpace(text))
		for _, kw := range []string{"INSERT", "UPDATE", "DELETE"} {
			if strings.HasPrefix(upper, kw) {
				return true
			}
		}
	}
	if _, steps, ok := parseJSChain(text); ok {
		for _, st := range steps {
			if jsWriteMethods[st.name] {
				return true
			}
		}
	}
	return false
}
