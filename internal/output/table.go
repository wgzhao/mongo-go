package output

import (
	"bytes"
	"encoding/csv"
	"encoding/hex"
	"fmt"
	"io"
	"math"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"go.mongodb.org/mongo-driver/v2/bson"
)

func extractTableData(docs []bson.D, columns []string, preserveNewlines bool) ([]string, [][]string) {
	cols := columns
	if len(cols) == 0 {
		cols = discoverColumns(docs)
	}
	if len(cols) == 0 {
		return nil, nil
	}

	rows := make([][]string, len(docs))
	var rowIndex map[string]any
	for rIdx, doc := range docs {
		rowIndex = indexDocFields(rowIndex, doc)
		rows[rIdx] = extractRowCellsFromIndex(rowIndex, cols, preserveNewlines)
	}
	return cols, rows
}

// FormatTable renders a slice of BSON documents as an aligned ASCII table.
// If columns is non-empty, those columns are displayed in order; otherwise
// columns are discovered in first-seen document order.
func FormatTable(docs []bson.D, columns []string) string {
	footer := fmt.Sprintf("(%d rows)", len(docs))
	if len(docs) == 1 {
		footer = "(1 row)"
	}
	return FormatTableWithFooter(docs, columns, footer)
}

// FormatTableWithFooter renders docs as an aligned ASCII table with a custom footer line.
func FormatTableWithFooter(docs []bson.D, columns []string, footer string) string {
	if len(docs) == 0 {
		return "(0 rows)"
	}

	cols, rows := extractTableData(docs, columns, false)
	if len(cols) == 0 {
		return "(0 rows)"
	}

	widths := make([]int, len(cols))
	for i, c := range cols {
		widths[i] = displayWidth(c)
	}
	for _, row := range rows {
		for cIdx, cell := range row {
			if w := displayWidth(cell); w > widths[cIdx] {
				widths[cIdx] = w
			}
		}
	}

	var buf bytes.Buffer
	writeBorder := func() {
		buf.WriteByte('+')
		for _, w := range widths {
			buf.WriteString(strings.Repeat("-", w+2))
			buf.WriteByte('+')
		}
		buf.WriteByte('\n')
	}

	writeRow := func(cells []string) {
		buf.WriteByte('|')
		for i, cell := range cells {
			buf.WriteByte(' ')
			buf.WriteString(cell)
			pad := widths[i] - displayWidth(cell)
			if pad > 0 {
				buf.WriteString(strings.Repeat(" ", pad))
			}
			buf.WriteString(" |")
		}
		buf.WriteByte('\n')
	}

	writeBorder()
	writeRow(cols)
	writeBorder()
	for _, row := range rows {
		writeRow(row)
	}
	writeBorder()

	if footer != "" {
		buf.WriteString(footer)
	}
	return buf.String()
}

// FormatCSV renders a slice of BSON documents as RFC 4180 CSV.
func FormatCSV(docs []bson.D, columns []string) string {
	cols, rows := extractTableData(docs, columns, true)
	if len(cols) == 0 {
		return ""
	}
	var buf bytes.Buffer
	w := csv.NewWriter(&buf)
	_ = w.Write(cols)
	for _, row := range rows {
		_ = w.Write(row)
	}
	w.Flush()
	return strings.TrimSuffix(buf.String(), "\n")
}

// FormatTSV renders a slice of BSON documents as tab-separated values.
func FormatTSV(docs []bson.D, columns []string) string {
	cols, rows := extractTableData(docs, columns, false)
	if len(cols) == 0 {
		return ""
	}
	var buf bytes.Buffer
	buf.WriteString(strings.Join(cols, "\t"))
	for _, row := range rows {
		buf.WriteByte('\n')
		buf.WriteString(strings.Join(row, "\t"))
	}
	return buf.String()
}

// FormatMarkdown renders a slice of BSON documents as a GitHub-Flavored Markdown table.
func FormatMarkdown(docs []bson.D, columns []string) string {
	if len(docs) == 0 {
		return "(0 rows)"
	}
	cols, rows := extractTableData(docs, columns, false)
	if len(cols) == 0 {
		return "(0 rows)"
	}
	mdReplacer := strings.NewReplacer(`\`, `\\`, `|`, `\|`)
	esc := func(s string) string {
		return mdReplacer.Replace(s)
	}
	var buf bytes.Buffer
	writeRow := func(cells []string) {
		buf.WriteString("| ")
		for i, c := range cells {
			if i > 0 {
				buf.WriteString(" | ")
			}
			buf.WriteString(esc(c))
		}
		buf.WriteString(" |")
	}
	writeRow(cols)
	buf.WriteByte('\n')
	seps := make([]string, len(cols))
	for i := range seps {
		seps[i] = "---"
	}
	writeRow(seps)
	for _, row := range rows {
		buf.WriteByte('\n')
		writeRow(row)
	}
	return buf.String()
}

const verticalRowBanner = "***************************"

// FormatVertical renders a slice of BSON documents in MySQL \G vertical style
// (1-based row headers with right-aligned column names).
func FormatVertical(docs []bson.D, columns []string) string {
	footer := fmt.Sprintf("(%d rows)", len(docs))
	if len(docs) == 1 {
		footer = "(1 row)"
	}
	return FormatVerticalWithFooter(docs, columns, 1, footer)
}

// FormatVerticalWithFooter renders docs in MySQL \G vertical style starting at
// 1-based row number startRow, followed by an optional footer line.
func FormatVerticalWithFooter(docs []bson.D, columns []string, startRow int64, footer string) string {
	if len(docs) == 0 {
		return "(0 rows)"
	}
	if startRow < 1 {
		startRow = 1
	}

	var buf bytes.Buffer
	colWidth := maxDisplayWidth(columns)
	var rowIndex map[string]any
	for i, doc := range docs {
		if len(columns) > 0 {
			rowIndex = indexDocFields(rowIndex, doc)
			writeVerticalRowWithCols(&buf, startRow+int64(i), rowIndex, columns, colWidth)
		} else {
			writeVerticalDoc(&buf, startRow+int64(i), doc)
		}
	}
	if footer != "" {
		buf.WriteString(footer)
		return buf.String()
	}
	return strings.TrimSuffix(buf.String(), "\n")
}

func maxDisplayWidth(names []string) int {
	w := 0
	for _, n := range names {
		if dw := displayWidth(n); dw > w {
			w = dw
		}
	}
	return w
}

func writeVerticalHeader(buf *bytes.Buffer, rowNum int64) {
	fmt.Fprintf(buf, "%s %d. row %s\n", verticalRowBanner, rowNum, verticalRowBanner)
}

func writeVerticalKV(buf *bytes.Buffer, key, val string, maxKeyWidth int) {
	if pad := maxKeyWidth - displayWidth(key); pad > 0 {
		buf.WriteString(strings.Repeat(" ", pad))
	}
	buf.WriteString(key)
	buf.WriteString(": ")
	buf.WriteString(val)
	buf.WriteByte('\n')
}

func writeVerticalRowWithCols(buf *bytes.Buffer, rowNum int64, rowIndex map[string]any, cols []string, maxKeyWidth int) {
	writeVerticalHeader(buf, rowNum)
	for _, col := range cols {
		val, ok := lookupIndexedField(rowIndex, col)
		cell := ""
		if ok {
			cell = formatCellValue(val)
		}
		writeVerticalKV(buf, col, cell, maxKeyWidth)
	}
}

func writeVerticalDoc(buf *bytes.Buffer, rowNum int64, doc bson.D) {
	writeVerticalHeader(buf, rowNum)
	maxW := 0
	for _, elem := range doc {
		if dw := displayWidth(elem.Key); dw > maxW {
			maxW = dw
		}
	}
	for _, elem := range doc {
		writeVerticalKV(buf, elem.Key, formatCellValue(elem.Value), maxW)
	}
}

const defaultHeaderSampleSize = 100

func extractRowCells(doc bson.D, cols []string, preserveNewlines bool) []string {
	return extractRowCellsFromIndex(indexDocFields(nil, doc), cols, preserveNewlines)
}

func extractRowCellsFromIndex(top map[string]any, cols []string, preserveNewlines bool) []string {
	row := make([]string, len(cols))
	for i, col := range cols {
		val, ok := lookupIndexedField(top, col)
		if !ok {
			row[i] = ""
		} else if preserveNewlines {
			row[i] = formatRawCellValue(val)
		} else {
			row[i] = formatCellValue(val)
		}
	}
	return row
}

func discoverColumns(docs []bson.D) []string {
	var cols []string
	seen := make(map[string]bool)
	for _, doc := range docs {
		for _, elem := range doc {
			if !seen[elem.Key] {
				seen[elem.Key] = true
				cols = append(cols, elem.Key)
			}
		}
	}
	return cols
}

// tabularStreamWriter handles bounded header-discovery sampling and row-by-row
// streaming for CSV, TSV, and Markdown stream writers.
type tabularStreamWriter struct {
	columns          []string
	preserveNewlines bool
	headerWritten    bool
	samplingDone     bool
	buf              []bson.D
	sampleSize       int
	rowIndex         map[string]any
	writeHeader      func([]string) error
	writeRow         func([]string) error
}

func newTabularStreamWriter(columns []string, preserveNewlines bool, writeHeader, writeRow func([]string) error) tabularStreamWriter {
	return tabularStreamWriter{
		columns:          append([]string(nil), columns...),
		preserveNewlines: preserveNewlines,
		sampleSize:       defaultHeaderSampleSize,
		writeHeader:      writeHeader,
		writeRow:         writeRow,
	}
}

func (ts *tabularStreamWriter) flush() error {
	if ts.samplingDone {
		return nil
	}
	if len(ts.columns) == 0 {
		ts.columns = discoverColumns(ts.buf)
	}
	ts.samplingDone = true
	if len(ts.columns) == 0 {
		ts.buf = nil
		return nil
	}
	if err := ts.writeHeader(ts.columns); err != nil {
		ts.buf = nil
		return err
	}
	ts.headerWritten = true
	for _, d := range ts.buf {
		ts.rowIndex = indexDocFields(ts.rowIndex, d)
		if err := ts.writeRow(extractRowCellsFromIndex(ts.rowIndex, ts.columns, ts.preserveNewlines)); err != nil {
			ts.buf = nil
			return err
		}
	}
	ts.buf = nil
	return nil
}

func (ts *tabularStreamWriter) write(doc bson.D) error {
	if !ts.samplingDone {
		if len(ts.columns) == 0 {
			ts.buf = append(ts.buf, doc)
			if len(ts.buf) >= ts.sampleSize {
				return ts.flush()
			}
			return nil
		}
		if err := ts.flush(); err != nil {
			return err
		}
	}
	if !ts.headerWritten {
		return nil
	}
	ts.rowIndex = indexDocFields(ts.rowIndex, doc)
	return ts.writeRow(extractRowCellsFromIndex(ts.rowIndex, ts.columns, ts.preserveNewlines))
}

func (ts *tabularStreamWriter) close() error {
	if !ts.samplingDone {
		return ts.flush()
	}
	return nil
}

// CSVStreamWriter streams BSON documents as RFC 4180 CSV with bounded memory.
type CSVStreamWriter struct {
	w    *csv.Writer
	base tabularStreamWriter
}

// NewCSVStreamWriter creates a streaming CSV writer. When columns is empty,
// the first 100 rows are sampled to discover column headers before streaming.
func NewCSVStreamWriter(w io.Writer, columns []string) *CSVStreamWriter {
	cw := &CSVStreamWriter{w: csv.NewWriter(w)}
	cw.base = newTabularStreamWriter(columns, true, cw.w.Write, cw.w.Write)
	return cw
}

// Write streams one BSON document as a CSV row.
func (cw *CSVStreamWriter) Write(doc bson.D) error { return cw.base.write(doc) }

// Close flushes any buffered rows and the underlying csv.Writer.
func (cw *CSVStreamWriter) Close() error {
	if err := cw.base.close(); err != nil {
		return err
	}
	cw.w.Flush()
	return cw.w.Error()
}

// TSVStreamWriter streams BSON documents as tab-separated values with bounded memory.
type TSVStreamWriter struct {
	base tabularStreamWriter
}

// NewTSVStreamWriter creates a streaming TSV writer.
func NewTSVStreamWriter(w io.Writer, columns []string) *TSVStreamWriter {
	writeLine := func(cells []string) error {
		_, err := io.WriteString(w, strings.Join(cells, "\t")+"\n")
		return err
	}
	return &TSVStreamWriter{
		base: newTabularStreamWriter(columns, false, writeLine, writeLine),
	}
}

// Write streams one BSON document as a TSV row.
func (tw *TSVStreamWriter) Write(doc bson.D) error { return tw.base.write(doc) }

// Close flushes any buffered rows.
func (tw *TSVStreamWriter) Close() error { return tw.base.close() }

// MarkdownStreamWriter streams BSON documents as a GFM Markdown table with bounded memory.
type MarkdownStreamWriter struct {
	w     io.Writer
	count int64
	base  tabularStreamWriter
}

// NewMarkdownStreamWriter creates a streaming Markdown table writer.
func NewMarkdownStreamWriter(w io.Writer, columns []string) *MarkdownStreamWriter {
	replacer := strings.NewReplacer(`\`, `\\`, `|`, `\|`)
	writeRow := func(cells []string) error {
		var buf strings.Builder
		buf.WriteString("| ")
		for i, c := range cells {
			if i > 0 {
				buf.WriteString(" | ")
			}
			buf.WriteString(replacer.Replace(c))
		}
		buf.WriteString(" |\n")
		_, err := io.WriteString(w, buf.String())
		return err
	}
	writeHeader := func(cols []string) error {
		if err := writeRow(cols); err != nil {
			return err
		}
		seps := make([]string, len(cols))
		for i := range seps {
			seps[i] = "---"
		}
		return writeRow(seps)
	}
	return &MarkdownStreamWriter{
		w:    w,
		base: newTabularStreamWriter(columns, false, writeHeader, writeRow),
	}
}

// Write streams one BSON document as a Markdown table row.
func (mw *MarkdownStreamWriter) Write(doc bson.D) error {
	mw.count++
	return mw.base.write(doc)
}

// Close flushes any buffered rows or writes "(0 rows)" when empty.
func (mw *MarkdownStreamWriter) Close() error {
	if mw.count == 0 {
		_, err := io.WriteString(mw.w, "(0 rows)\n")
		return err
	}
	if err := mw.base.close(); err != nil {
		return err
	}
	if !mw.base.headerWritten {
		_, err := io.WriteString(mw.w, "(0 rows)\n")
		return err
	}
	return nil
}

// VerticalStreamWriter streams BSON documents in MySQL \G vertical style with O(1) memory.
type VerticalStreamWriter struct {
	w        io.Writer
	columns  []string
	colWidth int
	count    int64
	rowIndex map[string]any
	buf      bytes.Buffer
}

// NewVerticalStreamWriter creates a streaming MySQL \G vertical writer.
func NewVerticalStreamWriter(w io.Writer, columns []string) *VerticalStreamWriter {
	cols := append([]string(nil), columns...)
	return &VerticalStreamWriter{
		w:        w,
		columns:  cols,
		colWidth: maxDisplayWidth(cols),
	}
}

// Write streams one BSON document in vertical format.
func (vw *VerticalStreamWriter) Write(doc bson.D) error {
	vw.count++
	vw.buf.Reset()
	if len(vw.columns) > 0 {
		vw.rowIndex = indexDocFields(vw.rowIndex, doc)
		writeVerticalRowWithCols(&vw.buf, vw.count, vw.rowIndex, vw.columns, vw.colWidth)
	} else {
		writeVerticalDoc(&vw.buf, vw.count, doc)
	}
	_, err := vw.w.Write(vw.buf.Bytes())
	return err
}

// Close emits the trailing row-count footer (or "(0 rows)" when empty).
func (vw *VerticalStreamWriter) Close() error {
	switch vw.count {
	case 0:
		_, err := io.WriteString(vw.w, "(0 rows)\n")
		return err
	case 1:
		_, err := io.WriteString(vw.w, "(1 row)\n")
		return err
	default:
		_, err := fmt.Fprintf(vw.w, "(%d rows)\n", vw.count)
		return err
	}
}

func formatRawCellValue(v any) string {
	if s, ok := v.(string); ok {
		return s
	}
	return formatCellValue(v)
}

// indexDocFields populates dst (reusing its backing storage when non-nil) with
// the first occurrence of each top-level key in doc for O(1) field lookups.
func indexDocFields(dst map[string]any, doc bson.D) map[string]any {
	if dst == nil {
		dst = make(map[string]any, len(doc))
	} else {
		clear(dst)
	}
	for _, elem := range doc {
		if _, exists := dst[elem.Key]; !exists {
			dst[elem.Key] = elem.Value
		}
	}
	return dst
}

// lookupIndexedField resolves either a direct top-level key or a dotted nested
// path using a pre-built top-level index of a BSON document.
func lookupIndexedField(top map[string]any, path string) (any, bool) {
	if val, ok := top[path]; ok {
		return val, true
	}
	head, rest, hasDot := strings.Cut(path, ".")
	if !hasDot {
		return nil, false
	}
	cur, ok := top[head]
	if !ok {
		return nil, false
	}
	for {
		d, ok := cur.(bson.D)
		if !ok {
			return nil, false
		}
		part, tail, more := strings.Cut(rest, ".")
		found := false
		for _, elem := range d {
			if elem.Key == part {
				cur = elem.Value
				found = true
				break
			}
		}
		if !found {
			return nil, false
		}
		if !more {
			return cur, true
		}
		rest = tail
	}
}

// lookupDocField resolves either a direct key or a dotted nested path inside doc.
func lookupDocField(doc bson.D, path string) (any, bool) {
	return lookupIndexedField(indexDocFields(nil, doc), path)
}

func formatCellValue(v any) string {
	switch val := v.(type) {
	case nil:
		return "null"
	case bson.Undefined:
		return "undefined"
	case bool:
		return strconv.FormatBool(val)
	case int:
		return strconv.Itoa(val)
	case int32:
		return strconv.FormatInt(int64(val), 10)
	case int64:
		return strconv.FormatInt(val, 10)
	case float64:
		if math.IsNaN(val) {
			return "NaN"
		}
		if math.IsInf(val, 1) {
			return "Infinity"
		}
		if math.IsInf(val, -1) {
			return "-Infinity"
		}
		return strconv.FormatFloat(val, 'f', -1, 64)
	case string:
		return strings.NewReplacer("\n", `\n`, "\r", `\r`, "\t", `\t`).Replace(val)
	case bson.ObjectID:
		return val.Hex()
	case bson.DateTime:
		return val.Time().UTC().Format("2006-01-02T15:04:05.000Z")
	case time.Time:
		return val.UTC().Format("2006-01-02T15:04:05.000Z")
	case bson.Decimal128:
		return val.String()
	case bson.Regex:
		return fmt.Sprintf("/%s/%s", val.Pattern, val.Options)
	case bson.Binary:
		if val.Subtype == 4 && len(val.Data) == 16 {
			h := hex.EncodeToString(val.Data)
			return fmt.Sprintf("%s-%s-%s-%s-%s", h[0:8], h[8:12], h[12:16], h[16:20], h[20:32])
		}
		return hex.EncodeToString(val.Data)
	case bson.Timestamp:
		return fmt.Sprintf("Timestamp(%d,%d)", val.T, val.I)
	case bson.D:
		if b, err := bson.MarshalExtJSON(val, false, false); err == nil {
			return normalizeRelaxedExtJSONDates(string(b))
		}
		return fmt.Sprintf("%v", val)
	case bson.A:
		parts := make([]string, len(val))
		for i, item := range val {
			parts[i] = formatCellValue(item)
		}
		return "[" + strings.Join(parts, ", ") + "]"
	default:
		return fmt.Sprintf("%v", val)
	}
}

// displayWidth computes approximate monospace terminal column width (counting CJK wide runes as 2).
func displayWidth(s string) int {
	w := 0
	for i := 0; i < len(s); {
		r, size := utf8.DecodeRuneInString(s[i:])
		i += size
		if isWideRune(r) {
			w += 2
		} else {
			w++
		}
	}
	return w
}

func isWideRune(r rune) bool {
	return (r >= 0x1100 && r <= 0x115F) ||
		(r >= 0x2E80 && r <= 0xA4CF) ||
		(r >= 0xAC00 && r <= 0xD7A3) ||
		(r >= 0xF900 && r <= 0xFAFF) ||
		(r >= 0xFE10 && r <= 0xFE6F) ||
		(r >= 0xFF00 && r <= 0xFF60) ||
		(r >= 0xFFE0 && r <= 0xFFE6) ||
		(r >= 0x20000 && r <= 0x2FFFD) ||
		(r >= 0x30000 && r <= 0x3FFFD)
}
