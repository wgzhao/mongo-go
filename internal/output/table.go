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
		seen := make(map[string]bool)
		for _, doc := range docs {
			for _, elem := range doc {
				if !seen[elem.Key] {
					seen[elem.Key] = true
					cols = append(cols, elem.Key)
				}
			}
		}
	}
	if len(cols) == 0 {
		return nil, nil
	}

	rows := make([][]string, len(docs))
	for rIdx, doc := range docs {
		row := make([]string, len(cols))
		for cIdx, col := range cols {
			val, ok := lookupDocField(doc, col)
			if !ok {
				row[cIdx] = ""
			} else if preserveNewlines {
				row[cIdx] = formatRawCellValue(val)
			} else {
				row[cIdx] = formatCellValue(val)
			}
		}
		rows[rIdx] = row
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

const defaultHeaderSampleSize = 100

func extractRowCells(doc bson.D, cols []string, preserveNewlines bool) []string {
	row := make([]string, len(cols))
	for i, col := range cols {
		val, ok := lookupDocField(doc, col)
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

// CSVStreamWriter streams BSON documents as RFC 4180 CSV with bounded memory.
type CSVStreamWriter struct {
	w             *csv.Writer
	columns       []string
	headerWritten bool
	buf           []bson.D
	sampleSize    int
}

// NewCSVStreamWriter creates a streaming CSV writer. When columns is empty,
// the first 100 rows are sampled to discover column headers before streaming.
func NewCSVStreamWriter(w io.Writer, columns []string) *CSVStreamWriter {
	return &CSVStreamWriter{
		w:          csv.NewWriter(w),
		columns:    append([]string(nil), columns...),
		sampleSize: defaultHeaderSampleSize,
	}
}

func (cw *CSVStreamWriter) flushHeader() error {
	if cw.headerWritten {
		return nil
	}
	if len(cw.columns) == 0 {
		cw.columns = discoverColumns(cw.buf)
	}
	if len(cw.columns) == 0 {
		return nil
	}
	if err := cw.w.Write(cw.columns); err != nil {
		return err
	}
	cw.headerWritten = true
	for _, d := range cw.buf {
		if err := cw.w.Write(extractRowCells(d, cw.columns, true)); err != nil {
			return err
		}
	}
	cw.buf = nil
	return nil
}

// Write streams one BSON document as a CSV row.
func (cw *CSVStreamWriter) Write(doc bson.D) error {
	if len(cw.columns) == 0 && !cw.headerWritten {
		cw.buf = append(cw.buf, doc)
		if len(cw.buf) >= cw.sampleSize {
			return cw.flushHeader()
		}
		return nil
	}
	if !cw.headerWritten {
		if err := cw.flushHeader(); err != nil {
			return err
		}
	}
	return cw.w.Write(extractRowCells(doc, cw.columns, true))
}

// Close flushes any buffered rows and the underlying csv.Writer.
func (cw *CSVStreamWriter) Close() error {
	if !cw.headerWritten {
		if err := cw.flushHeader(); err != nil {
			return err
		}
	}
	cw.w.Flush()
	return cw.w.Error()
}

// TSVStreamWriter streams BSON documents as tab-separated values with bounded memory.
type TSVStreamWriter struct {
	w             io.Writer
	columns       []string
	headerWritten bool
	buf           []bson.D
	sampleSize    int
}

// NewTSVStreamWriter creates a streaming TSV writer.
func NewTSVStreamWriter(w io.Writer, columns []string) *TSVStreamWriter {
	return &TSVStreamWriter{
		w:          w,
		columns:    append([]string(nil), columns...),
		sampleSize: defaultHeaderSampleSize,
	}
}

func (tw *TSVStreamWriter) flushHeader() error {
	if tw.headerWritten {
		return nil
	}
	if len(tw.columns) == 0 {
		tw.columns = discoverColumns(tw.buf)
	}
	if len(tw.columns) == 0 {
		return nil
	}
	if _, err := io.WriteString(tw.w, strings.Join(tw.columns, "\t")+"\n"); err != nil {
		return err
	}
	tw.headerWritten = true
	for _, d := range tw.buf {
		if _, err := io.WriteString(tw.w, strings.Join(extractRowCells(d, tw.columns, false), "\t")+"\n"); err != nil {
			return err
		}
	}
	tw.buf = nil
	return nil
}

// Write streams one BSON document as a TSV row.
func (tw *TSVStreamWriter) Write(doc bson.D) error {
	if len(tw.columns) == 0 && !tw.headerWritten {
		tw.buf = append(tw.buf, doc)
		if len(tw.buf) >= tw.sampleSize {
			return tw.flushHeader()
		}
		return nil
	}
	if !tw.headerWritten {
		if err := tw.flushHeader(); err != nil {
			return err
		}
	}
	_, err := io.WriteString(tw.w, strings.Join(extractRowCells(doc, tw.columns, false), "\t")+"\n")
	return err
}

// Close flushes any buffered rows.
func (tw *TSVStreamWriter) Close() error {
	if !tw.headerWritten {
		return tw.flushHeader()
	}
	return nil
}

// MarkdownStreamWriter streams BSON documents as a GFM Markdown table with bounded memory.
type MarkdownStreamWriter struct {
	w             io.Writer
	columns       []string
	headerWritten bool
	count         int64
	buf           []bson.D
	sampleSize    int
	replacer      *strings.Replacer
}

// NewMarkdownStreamWriter creates a streaming Markdown table writer.
func NewMarkdownStreamWriter(w io.Writer, columns []string) *MarkdownStreamWriter {
	return &MarkdownStreamWriter{
		w:          w,
		columns:    append([]string(nil), columns...),
		sampleSize: defaultHeaderSampleSize,
		replacer:   strings.NewReplacer(`\`, `\\`, `|`, `\|`),
	}
}

func (mw *MarkdownStreamWriter) writeRow(cells []string) error {
	var buf strings.Builder
	buf.WriteString("| ")
	for i, c := range cells {
		if i > 0 {
			buf.WriteString(" | ")
		}
		buf.WriteString(mw.replacer.Replace(c))
	}
	buf.WriteString(" |\n")
	_, err := io.WriteString(mw.w, buf.String())
	return err
}

func (mw *MarkdownStreamWriter) flushHeader() error {
	if mw.headerWritten {
		return nil
	}
	if len(mw.columns) == 0 {
		mw.columns = discoverColumns(mw.buf)
	}
	if len(mw.columns) == 0 {
		return nil
	}
	if err := mw.writeRow(mw.columns); err != nil {
		return err
	}
	seps := make([]string, len(mw.columns))
	for i := range seps {
		seps[i] = "---"
	}
	if err := mw.writeRow(seps); err != nil {
		return err
	}
	mw.headerWritten = true
	for _, d := range mw.buf {
		if err := mw.writeRow(extractRowCells(d, mw.columns, false)); err != nil {
			return err
		}
	}
	mw.buf = nil
	return nil
}

// Write streams one BSON document as a Markdown table row.
func (mw *MarkdownStreamWriter) Write(doc bson.D) error {
	mw.count++
	if len(mw.columns) == 0 && !mw.headerWritten {
		mw.buf = append(mw.buf, doc)
		if len(mw.buf) >= mw.sampleSize {
			return mw.flushHeader()
		}
		return nil
	}
	if !mw.headerWritten {
		if err := mw.flushHeader(); err != nil {
			return err
		}
	}
	return mw.writeRow(extractRowCells(doc, mw.columns, false))
}

// Close flushes any buffered rows or writes "(0 rows)" when empty.
func (mw *MarkdownStreamWriter) Close() error {
	if mw.count == 0 {
		_, err := io.WriteString(mw.w, "(0 rows)\n")
		return err
	}
	if !mw.headerWritten {
		if err := mw.flushHeader(); err != nil {
			return err
		}
		if !mw.headerWritten {
			_, err := io.WriteString(mw.w, "(0 rows)\n")
			return err
		}
	}
	return nil
}

func formatRawCellValue(v any) string {
	if s, ok := v.(string); ok {
		return s
	}
	return formatCellValue(v)
}

// lookupDocField resolves either a direct key or a dotted nested path inside doc.
func lookupDocField(doc bson.D, path string) (any, bool) {
	for _, elem := range doc {
		if elem.Key == path {
			return elem.Value, true
		}
	}
	if !strings.Contains(path, ".") {
		return nil, false
	}
	parts := strings.Split(path, ".")
	var cur any = doc
	for _, part := range parts {
		d, ok := cur.(bson.D)
		if !ok {
			return nil, false
		}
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
	}
	return cur, true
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
