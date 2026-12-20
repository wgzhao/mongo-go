package engine

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"strings"

	"go.mongodb.org/mongo-driver/v2/bson"

	"github.com/wgzhao/mongo-go/internal/output"
)

const (
	// watchBaselineMaxRows / watchBaselineMaxBytes bound the single retained
	// diff baseline. Larger results fall back to full plain output and disable
	// diff highlighting for the remainder of the watch loop.
	watchBaselineMaxRows  = 10000
	watchBaselineMaxBytes = 8 * 1024 * 1024
	// watchRemovedListMax caps how many removed row identifiers are listed.
	watchRemovedListMax = 10
	// watchDiffDisabledMessage is emitted once when a result exceeds the cap.
	watchDiffDisabledMessage = "diff disabled: result too large"
)

// watchDiffMode is the requested diff option for \watch.
type watchDiffMode int

const (
	watchDiffAuto watchDiffMode = iota
	watchDiffOff
	watchDiffForce
	watchDiffOnly
)

// watchDiffState lives for one \watch loop invocation. Starting a new watch
// loop, a query failure, Ctrl-C, or \connect discards/replaces it, which clears
// the baseline.
type watchDiffState struct {
	baseline *watchBaseline
	disabled bool
	warned   bool
}

func (s *watchDiffState) resetBaseline() {
	if s != nil {
		s.baseline = nil
	}
}

// watchBaseline keeps exactly one copy of the previous round's result.
type watchBaseline struct {
	raw    string
	isRaw  bool
	docs   []bson.D
	keys   []string
	hashes []string
}

// watchCollector captures the current watch round's result so it can be diffed
// before display. It never keeps more than the configured baseline limit; when
// the limit is exceeded it switches to streaming plain output and marks the
// round tooLarge.
type watchCollector struct {
	eng         *Engine
	format      string
	color       bool
	docs        []bson.D
	columns     []string
	hasColumns  bool
	rawText     string
	hasRaw      bool
	captured    bool
	bytes       int
	tooLarge    bool
	overflow    bool
	overflowTot int64
	overflowOut int64
	overflowBuf []bson.D
	overflowVW  *output.VerticalStreamWriter
	truncated   bool
	maxRows     int64
	warnings    []string
	moreNote    bool
	trailing    []string
}

func newWatchCollector(eng *Engine, format string, color bool) *watchCollector {
	return &watchCollector{eng: eng, format: format, color: color}
}

func (c *watchCollector) beginDocs(columns []string, hasColumns bool) {
	if c.captured {
		return
	}
	c.columns = append([]string(nil), columns...)
	c.hasColumns = hasColumns
	c.captured = true
}

func (c *watchCollector) AddSQLDoc(doc bson.D) {
	c.AddDoc(doc)
}

func (c *watchCollector) AddDoc(doc bson.D) {
	c.captured = true
	if c.hasRaw {
		return
	}
	size := len(doc)
	if b, err := bson.Marshal(doc); err == nil {
		size = len(b)
	}
	if !c.overflow {
		if len(c.docs)+1 > watchBaselineMaxRows || c.bytes+size > watchBaselineMaxBytes {
			c.startOverflow()
			c.emitOverflowDoc(doc)
			return
		}
		c.docs = append(c.docs, doc)
		c.bytes += size
		return
	}
	c.emitOverflowDoc(doc)
}

func (c *watchCollector) startOverflow() {
	if c.overflow {
		return
	}
	c.overflow = true
	c.tooLarge = true
	buffered := c.docs
	c.docs = nil
	c.bytes = 0
	if c.format == "vertical" {
		c.overflowVW = output.NewVerticalStreamWriter(c.eng.out, c.columns)
	}
	for _, doc := range buffered {
		c.emitOverflowDoc(doc)
	}
}

func (c *watchCollector) emitOverflowDoc(doc bson.D) {
	c.overflowTot++
	if c.overflowVW != nil {
		_ = c.overflowVW.Write(doc)
		return
	}
	c.overflowBuf = append(c.overflowBuf, doc)
	if len(c.overflowBuf) > nonInteractiveTableChunkSize {
		chunk := append([]bson.D(nil), c.overflowBuf[:nonInteractiveTableChunkSize]...)
		c.overflowBuf = append([]bson.D(nil), c.overflowBuf[nonInteractiveTableChunkSize:]...)
		c.flushTableChunk(chunk, false)
	}
}

func (c *watchCollector) flushTableChunk(chunk []bson.D, last bool) {
	if len(chunk) == 0 {
		return
	}
	start := c.overflowOut + 1
	end := c.overflowOut + int64(len(chunk))
	c.overflowOut = end
	footer := fmt.Sprintf("(rows %d-%d)", start, end)
	if last {
		footer = fmt.Sprintf("(rows %d-%d, %d total)", start, end, end)
	}
	_ = writeAllOutput(c.eng.out, []byte(output.FormatTableWithFooter(chunk, c.columns, footer)+"\n"))
}

func (c *watchCollector) finish() {
	if !c.overflow {
		return
	}
	if c.overflowVW != nil {
		_ = c.overflowVW.Close()
		c.overflowVW = nil
		return
	}
	if len(c.overflowBuf) > 0 {
		c.flushTableChunk(c.overflowBuf, true)
		c.overflowBuf = nil
	}
}

func (c *watchCollector) AddRaw(text string) {
	c.captured = true
	if len(text) > watchBaselineMaxBytes {
		c.tooLarge = true
		c.hasRaw = true
		c.rawText = text
		return
	}
	c.hasRaw = true
	c.rawText = text
}

func (c *watchCollector) AddValue(v any) {
	switch val := v.(type) {
	case bson.D:
		c.beginDocs(nil, false)
		c.AddDoc(val)
	case []bson.D:
		c.beginDocs(nil, false)
		for _, doc := range val {
			c.AddDoc(doc)
		}
	case bson.A:
		if docs, ok := watchDocsFromSlice(val); ok {
			c.beginDocs(nil, false)
			for _, doc := range docs {
				c.AddDoc(doc)
			}
			return
		}
		c.AddRaw(c.eng.outFormatter.Format(v))
	case []any:
		if docs, ok := watchDocsFromSlice(val); ok {
			c.beginDocs(nil, false)
			for _, doc := range docs {
				c.AddDoc(doc)
			}
			return
		}
		c.AddRaw(c.eng.outFormatter.Format(v))
	default:
		c.AddRaw(c.eng.outFormatter.Format(v))
	}
}

func watchDocsFromSlice(items []any) ([]bson.D, bool) {
	if len(items) == 0 {
		return nil, true
	}
	docs := make([]bson.D, 0, len(items))
	for _, item := range items {
		doc, ok := asBsonDoc(item)
		if !ok {
			return nil, false
		}
		docs = append(docs, doc)
	}
	return docs, true
}

func (e *Engine) captureWatchSQLCursor(sc *SQLCursor) error {
	defer sc.Close()
	col := e.watchCollector
	col.beginDocs(sc.columns, len(sc.columns) > 0)
	ctx, cancel := sc.opContext()
	defer cancel()
	for {
		doc, ok, err := sc.nextDocWithCtx(ctx)
		if err != nil {
			return err
		}
		if !ok {
			break
		}
		col.AddSQLDoc(doc)
	}
	col.truncated = sc.truncated
	col.maxRows = sc.maxRows
	if len(sc.warnings) > 0 {
		col.warnings = append(col.warnings, sc.warnings...)
	}
	return nil
}

func (e *Engine) captureWatchCursor(cur *ShellCursor) error {
	col := e.watchCollector
	col.beginDocs(nil, false)
	docs, hasMore, err := cur.NextBatch()
	if err != nil {
		return err
	}
	for _, doc := range docs {
		col.AddDoc(doc)
	}
	col.moreNote = hasMore
	return nil
}

// watchDiffAllowedFormat reports whether the current output format can carry
// diff highlighting. Machine-readable formats are always excluded.
func (e *Engine) watchDiffAllowedFormat() bool {
	if e.formatter != nil && e.formatter.Mode != output.ModePretty {
		return false
	}
	return e.sqlFormat == "table" || e.sqlFormat == "vertical"
}

func (e *Engine) watchColorEnabled() bool {
	return e.formatter != nil && e.formatter.Color
}

func (e *Engine) resolveWatchDiffMode(setting watchDiffMode) watchDiffMode {
	switch setting {
	case watchDiffOff:
		return watchDiffOff
	case watchDiffForce:
		if e.watchDiffAllowedFormat() {
			return watchDiffForce
		}
		return watchDiffOff
	case watchDiffOnly:
		if e.watchDiffAllowedFormat() {
			return watchDiffOnly
		}
		return watchDiffOff
	default: // auto
		if e.watchOutputTTY() && e.watchColorEnabled() && e.watchDiffAllowedFormat() {
			return watchDiffForce
		}
		return watchDiffOff
	}
}

func (e *Engine) validateWatchDiffArgs(opts watchOptions) error {
	if opts.diff != watchDiffForce && opts.diff != watchDiffOnly {
		return nil
	}
	optName := "--diff"
	if opts.diff == watchDiffOnly {
		optName = "--diff-only"
	}
	if !e.watchOutputTTY() {
		return fmt.Errorf(`\watch %s requires an interactive TTY (non-TTY, piped, redirected, or script output cannot display diff highlights); use plain \watch [interval] <count> or --no-diff instead`, optName)
	}
	if !e.watchDiffAllowedFormat() {
		format := e.sqlFormat
		if e.formatter != nil && e.formatter.Mode != output.ModePretty {
			format = string(e.formatter.Mode)
		}
		return fmt.Errorf(`\watch %s is not supported with machine-readable output format %q; use \format table or \format vertical (or --no-diff)`, optName, format)
	}
	return nil
}

func watchRowKey(doc bson.D, baseCounts map[string]int) (string, string) {
	hash := watchDocHash(doc)
	base := "hash:" + hash
	if id, ok := watchTopLevelID(doc); ok {
		base = "id:" + watchIDKey(id)
	}
	n := baseCounts[base]
	baseCounts[base] = n + 1
	return fmt.Sprintf("%s#%d", base, n), hash
}

func watchTopLevelID(doc bson.D) (any, bool) {
	for _, elem := range doc {
		if elem.Key == "_id" {
			return elem.Value, true
		}
	}
	return nil, false
}

func watchIDKey(id any) string {
	if b, err := bson.MarshalExtJSON(bson.D{{Key: "_id", Value: id}}, true, false); err == nil {
		return string(b)
	}
	return fmt.Sprintf("%T:%v", id, id)
}

func watchDocHash(doc bson.D) string {
	var raw []byte
	if b, err := bson.MarshalExtJSON(doc, true, false); err == nil {
		raw = b
	} else if b, err := bson.Marshal(doc); err == nil {
		raw = b
	} else {
		raw = []byte(fmt.Sprintf("%#v", doc))
	}
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

func watchRawHash(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}

func watchRowCountFooter(n int) string {
	switch n {
	case 0:
		return "(0 rows)"
	case 1:
		return "(1 row)"
	default:
		return fmt.Sprintf("(%d rows)", n)
	}
}

func (e *Engine) renderWatchRaw(col *watchCollector, mode watchDiffMode, state *watchDiffState) {
	text := strings.TrimRight(col.rawText, "\n")
	plainPrint := func() {
		if text == "" {
			return
		}
		fmt.Fprintln(e.out, text)
	}
	stateWarnOnce := func() {
		if !state.warned {
			fmt.Fprintln(e.out, watchDiffDisabledMessage)
			state.warned = true
		}
	}
	if col.tooLarge {
		plainPrint()
		if !state.disabled {
			stateWarnOnce()
		}
		state.disabled = true
		state.resetBaseline()
		return
	}
	hash := watchRawHash(text)
	if state.baseline == nil || !state.baseline.isRaw {
		plainPrint()
		state.baseline = &watchBaseline{raw: text, isRaw: true, hashes: []string{hash}}
		return
	}
	changed := state.baseline.hashes[0] != hash
	prevText := state.baseline.raw
	if !changed {
		if mode == watchDiffOnly {
			fmt.Fprintln(e.out, "No changes.")
		} else {
			plainPrint()
			fmt.Fprintln(e.out, "Added 0, Changed 0, Removed 0")
		}
		state.baseline = &watchBaseline{raw: text, isRaw: true, hashes: []string{hash}}
		return
	}
	display := text
	if col.color {
		display = output.ANSIGreen + text + output.ANSIReset
	}
	if display != "" {
		fmt.Fprintln(e.out, display)
	}
	fmt.Fprintln(e.out, "Added 1, Changed 0, Removed 1")
	prevLine := strings.TrimSpace(strings.ReplaceAll(prevText, "\n", " "))
	if prevLine != "" {
		fmt.Fprintln(e.out, "Removed:")
		fmt.Fprintln(e.out, "  "+prevLine)
	}
	state.baseline = &watchBaseline{raw: text, isRaw: true, hashes: []string{hash}}
}

type watchCurrentRow struct {
	key   string
	hash  string
	doc   bson.D
	style output.RowHighlight
}

func (e *Engine) renderWatchDocs(col *watchCollector, mode watchDiffMode, state *watchDiffState) {
	docs := col.docs
	columns := col.columns
	if !col.hasColumns {
		columns = nil
	}
	// First round (or after a baseline reset): show the complete result with
	// no highlighting and establish the baseline.
	if state.baseline == nil {
		e.renderWatchPlainResult(col, docs, columns)
		state.baseline = buildWatchBaseline(docs)
		return
	}

	counts := make(map[string]int, len(docs))
	current := make([]watchCurrentRow, len(docs))
	for i, doc := range docs {
		key, hash := watchRowKey(doc, counts)
		current[i] = watchCurrentRow{key: key, hash: hash, doc: doc}
	}

	prevIndex := make(map[string]int, len(state.baseline.keys))
	for i, key := range state.baseline.keys {
		prevIndex[key] = i
	}
	seen := make(map[string]bool, len(current))
	added, changed := 0, 0
	displayIdx := make([]int, 0, len(current))
	statuses := make([]output.RowHighlight, len(current))
	for i := range current {
		row := &current[i]
		if prev, ok := prevIndex[row.key]; ok {
			seen[row.key] = true
			if state.baseline.hashes[prev] == row.hash {
				row.style = output.HighlightNone
			} else {
				row.style = output.HighlightChanged
				changed++
			}
		} else {
			row.style = output.HighlightAdded
			added++
		}
		statuses[i] = row.style
		if mode == watchDiffOnly && row.style == output.HighlightNone {
			continue
		}
		displayIdx = append(displayIdx, i)
	}
	removedIdx := make([]int, 0)
	for i, key := range state.baseline.keys {
		if !seen[key] {
			removedIdx = append(removedIdx, i)
		}
	}
	removed := len(removedIdx)

	if mode == watchDiffOnly && added == 0 && changed == 0 && removed == 0 {
		fmt.Fprintln(e.out, "No changes.")
		state.baseline = buildWatchBaseline(docs)
		return
	}

	displayDocs := make([]bson.D, 0, len(displayIdx))
	highlights := make([]output.RowHighlight, 0, len(displayIdx))
	changedFields := make([]map[string]bool, 0, len(displayIdx))
	for _, idx := range displayIdx {
		displayDocs = append(displayDocs, current[idx].doc)
		highlights = append(highlights, statuses[idx])
		if statuses[idx] == output.HighlightChanged {
			prev := prevIndex[current[idx].key]
			changedFields = append(changedFields, output.ChangedDocFields(state.baseline.docs[prev], current[idx].doc, columns))
		} else {
			changedFields = append(changedFields, nil)
		}
	}

	if len(displayDocs) > 0 {
		footer := watchRowCountFooter(len(displayDocs))
		if mode != watchDiffOnly {
			footer = watchRowCountFooter(len(docs))
		}
		var rendered string
		if col.format == "vertical" {
			rendered = output.FormatVerticalDiff(displayDocs, columns, highlights, changedFields, footer, col.color)
		} else {
			rendered = output.FormatTableDiff(displayDocs, columns, highlights, footer, col.color)
		}
		fmt.Fprintln(e.out, rendered)
	} else if mode != watchDiffOnly {
		e.renderWatchPlainResult(col, docs, columns)
	}

	fmt.Fprintf(e.out, "Added %d, Changed %d, Removed %d\n", added, changed, removed)
	if removed > 0 {
		fmt.Fprintln(e.out, "Removed:")
		limit := removed
		if limit > watchRemovedListMax {
			limit = watchRemovedListMax
		}
		for _, idx := range removedIdx[:limit] {
			fmt.Fprintf(e.out, "  %s\n", output.FormatRowIdentifier(state.baseline.docs[idx], columns))
		}
		if removed > watchRemovedListMax {
			fmt.Fprintf(e.out, "  ... and %d more\n", removed-watchRemovedListMax)
		}
	}
	state.baseline = buildWatchBaseline(docs)
}

func buildWatchBaseline(docs []bson.D) *watchBaseline {
	bl := &watchBaseline{
		docs:   append([]bson.D(nil), docs...),
		keys:   make([]string, len(docs)),
		hashes: make([]string, len(docs)),
	}
	counts := make(map[string]int, len(docs))
	for i, doc := range docs {
		bl.keys[i], bl.hashes[i] = watchRowKey(doc, counts)
	}
	return bl
}

func (e *Engine) renderWatchPlainResult(col *watchCollector, docs []bson.D, columns []string) {
	if len(docs) == 0 {
		fmt.Fprintln(e.out, "(0 rows)")
		return
	}
	// Columns for SQL are kept as passed; JS docs discover their columns in
	// the output package.
	if col != nil && col.format == "vertical" {
		fmt.Fprintln(e.out, output.FormatVertical(docs, columns))
		return
	}
	fmt.Fprintln(e.out, output.FormatTable(docs, columns))
}

func (c *watchCollector) emitTrailing(e *Engine) {
	if c.truncated {
		e.printTruncationWarning(c.maxRows)
	}
	if len(c.warnings) > 0 {
		e.printPlanWarnings(c.warnings)
	}
	if c.moreNote {
		fmt.Fprintln(e.out, `Type "it" for more`)
	}
	for _, line := range c.trailing {
		fmt.Fprint(e.baseOut, line)
	}
}
