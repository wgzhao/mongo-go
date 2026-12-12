package output

import (
	"bytes"
	"encoding/csv"
	"encoding/hex"
	"fmt"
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

	if len(docs) == 1 {
		buf.WriteString("(1 row)")
	} else {
		buf.WriteString(fmt.Sprintf("(%d rows)", len(docs)))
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
