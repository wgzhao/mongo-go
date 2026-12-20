package output

import (
	"bytes"
	"fmt"
	"strings"

	"go.mongodb.org/mongo-driver/v2/bson"
)

// RowHighlight describes how a diff renderer should mark a result row.
type RowHighlight int

const (
	// HighlightNone renders the row with the normal formatting.
	HighlightNone RowHighlight = iota
	// HighlightAdded renders the row in green (new in the current round).
	HighlightAdded
	// HighlightChanged renders the row in yellow (same identity, changed fields).
	HighlightChanged
)

// FormatValue renders a single BSON value using the same cell formatting used
// by table and vertical output. It is used by watch diff summaries.
func FormatValue(v any) string {
	return formatCellValue(v)
}

// FormatRowIdentifier returns a short stable identifier for a removed row:
// `_id=<value>` when the document has a top-level _id, otherwise all displayed
// cells (or all top-level fields when no columns are given) as key=value pairs.
func FormatRowIdentifier(doc bson.D, columns []string) string {
	if id, ok := lookupDocField(doc, "_id"); ok {
		return "_id=" + formatCellValue(id)
	}
	if len(columns) > 0 {
		cells := extractRowCellsFromIndex(indexDocFields(nil, doc), columns, false)
		parts := make([]string, 0, len(columns))
		for i, col := range columns {
			parts = append(parts, col+"="+cells[i])
		}
		return strings.Join(parts, ", ")
	}
	parts := make([]string, 0, len(doc))
	for _, elem := range doc {
		parts = append(parts, elem.Key+"="+formatCellValue(elem.Value))
	}
	return strings.Join(parts, ", ")
}

// ChangedDocFields reports which displayed columns/fields differ between prev
// and cur. Columns may contain dotted nested paths; an empty columns slice
// compares the union of top-level document keys.
func ChangedDocFields(prev, cur bson.D, columns []string) map[string]bool {
	changed := make(map[string]bool)
	if len(columns) > 0 {
		prevCells := extractRowCellsFromIndex(indexDocFields(nil, prev), columns, false)
		curCells := extractRowCellsFromIndex(indexDocFields(nil, cur), columns, false)
		for i, col := range columns {
			if i >= len(prevCells) || i >= len(curCells) || prevCells[i] != curCells[i] {
				changed[col] = true
			}
		}
		return changed
	}
	prevIndex := indexDocFields(nil, prev)
	curIndex := indexDocFields(nil, cur)
	keys := make([]string, 0, len(prev)+len(cur))
	seen := make(map[string]bool, len(prev)+len(cur))
	for _, elem := range cur {
		if !seen[elem.Key] {
			seen[elem.Key] = true
			keys = append(keys, elem.Key)
		}
	}
	for _, elem := range prev {
		if !seen[elem.Key] {
			seen[elem.Key] = true
			keys = append(keys, elem.Key)
		}
	}
	for _, key := range keys {
		pv, pok := lookupIndexedField(prevIndex, key)
		cv, cok := lookupIndexedField(curIndex, key)
		if pok != cok || formatCellValue(pv) != formatCellValue(cv) {
			changed[key] = true
		}
	}
	return changed
}

func colorizeLine(line string, highlight RowHighlight, color bool) string {
	if !color {
		return line
	}
	switch highlight {
	case HighlightAdded:
		return ANSIGreen + line + ANSIReset
	case HighlightChanged:
		return ANSIYellow + line + ANSIReset
	default:
		return line
	}
}

// FormatTableDiff renders rows as an aligned ASCII table while coloring added
// rows green and changed rows yellow. The raw cell widths ignore ANSI escapes,
// so alignment stays identical to FormatTable.
func FormatTableDiff(docs []bson.D, columns []string, highlights []RowHighlight, footer string, color bool) string {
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
	writeRow := func(cells []string, style RowHighlight) {
		var row bytes.Buffer
		row.WriteByte('|')
		for i, cell := range cells {
			row.WriteByte(' ')
			row.WriteString(cell)
			pad := widths[i] - displayWidth(cell)
			if pad > 0 {
				row.WriteString(strings.Repeat(" ", pad))
			}
			row.WriteString(" |")
		}
		buf.WriteString(colorizeLine(row.String(), style, color))
		buf.WriteByte('\n')
	}

	writeBorder()
	writeRow(cols, HighlightNone)
	writeBorder()
	for i, row := range rows {
		style := HighlightNone
		if i < len(highlights) {
			style = highlights[i]
		}
		writeRow(row, style)
	}
	writeBorder()
	if footer != "" {
		buf.WriteString(footer)
	}
	return buf.String()
}

// FormatVerticalDiff renders rows in MySQL \G vertical style while coloring
// added rows green and changed fields yellow. Unchanged fields keep their
// original key/value layout.
func FormatVerticalDiff(docs []bson.D, columns []string, highlights []RowHighlight, changedFields []map[string]bool, footer string, color bool) string {
	if len(docs) == 0 {
		return "(0 rows)"
	}
	colWidth := maxDisplayWidth(columns)
	var buf bytes.Buffer
	rowIndex := map[string]any(nil)

	highlightAt := func(i int) RowHighlight {
		if i < len(highlights) {
			return highlights[i]
		}
		return HighlightNone
	}
	changedAt := func(i int) map[string]bool {
		if i < len(changedFields) {
			return changedFields[i]
		}
		return nil
	}
	fieldStyle := func(rowStyle RowHighlight, changed map[string]bool, key string) RowHighlight {
		if rowStyle == HighlightAdded {
			return HighlightAdded
		}
		if rowStyle == HighlightChanged {
			if len(changed) == 0 || changed[key] {
				return HighlightChanged
			}
		}
		return HighlightNone
	}

	for i, doc := range docs {
		style := highlightAt(i)
		changed := changedAt(i)
		banner := fmt.Sprintf("%s %d. row %s", verticalRowBanner, i+1, verticalRowBanner)
		buf.WriteString(colorizeLine(banner, style, color))
		buf.WriteByte('\n')
		if len(columns) > 0 {
			rowIndex = indexDocFields(rowIndex, doc)
			for _, col := range columns {
				val, ok := lookupIndexedField(rowIndex, col)
				cell := ""
				if ok {
					cell = formatCellValue(val)
				}
				writeVerticalKVColored(&buf, col, cell, colWidth, fieldStyle(style, changed, col), color)
			}
			continue
		}
		maxW := 0
		for _, elem := range doc {
			if dw := displayWidth(elem.Key); dw > maxW {
				maxW = dw
			}
		}
		for _, elem := range doc {
			writeVerticalKVColored(&buf, elem.Key, formatCellValue(elem.Value), maxW, fieldStyle(style, changed, elem.Key), color)
		}
	}
	if footer != "" {
		buf.WriteString(footer)
		return buf.String()
	}
	return strings.TrimSuffix(buf.String(), "\n")
}

func writeVerticalKVColored(buf *bytes.Buffer, key, val string, maxKeyWidth int, style RowHighlight, color bool) {
	var line bytes.Buffer
	if pad := maxKeyWidth - displayWidth(key); pad > 0 {
		line.WriteString(strings.Repeat(" ", pad))
	}
	line.WriteString(key)
	line.WriteString(": ")
	line.WriteString(val)
	buf.WriteString(colorizeLine(line.String(), style, color))
	buf.WriteByte('\n')
}
