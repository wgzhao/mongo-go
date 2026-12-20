package sql

import (
	"fmt"
	"sort"
	"strings"
	"unicode/utf8"
)

// SQLSupportMatrixHint is appended to errors for syntax outside the supported
// SQL subset so users can find the exact feature matrix and rewrite guidance.
const SQLSupportMatrixHint = `see the SQL support matrix (docs/sql-support.md / help("sql")) (暂不支持，查看 SQL 支持矩阵)`

// SyntaxError represents a structured SQL lexing or parsing error with 1-based
// line/column coordinates, a nearby source snippet, and an actionable hint.
type SyntaxError struct {
	Line         int
	Column       int
	Reason       string
	Near         string
	Hint         string
	EOF          bool
	Unterminated bool
}

// Error formats the syntax error cleanly without a leading "Error: " prefix
// (CLI/REPL error writers add "Error: ").
func (e *SyntaxError) Error() string {
	var sb strings.Builder
	fmt.Fprintf(&sb, "SQL syntax error at line %d, column %d: %s", e.Line, e.Column, e.Reason)
	if e.Near != "" {
		sb.WriteString("\nnear: ")
		sb.WriteString(e.Near)
	}
	if e.Hint != "" {
		sb.WriteString("\nhint: ")
		sb.WriteString(e.Hint)
	}
	return sb.String()
}

// StatementSpan represents a single SQL/shell statement extracted from a script
// together with its 1-based starting line and column in the original source.
type StatementSpan struct {
	Text   string
	Line   int
	Column int
}

var (
	sqlStatementStarters = []string{
		"DELETE", "EXPLAIN", "INSERT", "SELECT", "UPDATE", "WITH",
	}
	sqlClauseSuggestions = []string{
		"AND", "AS", "ASC", "BETWEEN", "BY", "CASE", "CONFLICT", "CROSS",
		"DELETE", "DESC", "DISTINCT", "DO", "ELSE", "END", "EXPLAIN", "FALSE",
		"FROM", "GROUP", "HAVING", "ILIKE", "IN", "INNER", "INSERT", "INTO",
		"IS", "JOIN", "LEFT", "LIKE", "LIMIT", "NOT", "NOTHING", "NULL",
		"OFFSET", "ON", "OR", "ORDER", "OUTER", "RECURSIVE", "RIGHT",
		"SELECT", "SET", "THEN", "TRUE", "UNNEST", "UPDATE", "VALUES", "WHEN",
		"WHERE", "WITH",
	}
	// tableRefClauseSuggestions lists clause keywords that may follow a FROM/JOIN table reference.
	tableRefClauseSuggestions = []string{
		"AND", "CROSS", "GROUP", "HAVING", "INNER", "JOIN", "LEFT", "LIMIT",
		"OFFSET", "ON", "OR", "ORDER", "OUTER", "RIGHT", "WHERE",
	}
)

// LineColumnAt converts a byte offset within src into 1-based (line, column)
// coordinates, counting columns in Unicode runes.
func LineColumnAt(src string, offset int) (line, col int) {
	if offset < 0 {
		offset = 0
	}
	if offset > len(src) {
		offset = len(src)
	}
	line, col = 1, 1
	for i := 0; i < offset; {
		r, size := utf8.DecodeRuneInString(src[i:])
		if r == '\n' {
			line++
			col = 1
		} else if r != '\r' {
			col++
		}
		i += size
	}
	return line, col
}

// CombineLineCol combines a 1-based statement starting position (baseLine, baseCol)
// with a 1-based relative position (relLine, relCol) inside that statement.
func CombineLineCol(baseLine, baseCol, relLine, relCol int) (line, col int) {
	if baseLine < 1 {
		baseLine = 1
	}
	if baseCol < 1 {
		baseCol = 1
	}
	if relLine <= 1 {
		return baseLine, baseCol + relCol - 1
	}
	return baseLine + relLine - 1, relCol
}

func advanceLineCol(line, col int, text string) (int, int) {
	if line < 1 {
		line = 1
	}
	if col < 1 {
		col = 1
	}
	for _, r := range text {
		if r == '\n' {
			line++
			col = 1
		} else if r != '\r' {
			col++
		}
	}
	return line, col
}

func nearSnippet(src string, offset int) string {
	if strings.TrimSpace(src) == "" {
		return "<end of input>"
	}
	if offset < 0 {
		offset = 0
	}
	if offset > len(src) {
		offset = len(src)
	}
	// If offset is right at the end (or on trailing whitespace/newline), back up to
	// the last non-whitespace byte so we show the meaningful line.
	anchor := offset
	if anchor >= len(src) {
		anchor = len(src) - 1
	}
	for anchor > 0 && (src[anchor] == '\n' || src[anchor] == '\r' || src[anchor] == ' ' || src[anchor] == '\t') {
		anchor--
	}

	lineStart := strings.LastIndexByte(src[:anchor], '\n')
	if lineStart < 0 {
		lineStart = 0
	} else {
		lineStart++
	}
	lineEnd := strings.IndexByte(src[anchor:], '\n')
	if lineEnd < 0 {
		lineEnd = len(src)
	} else {
		lineEnd += anchor
	}

	rawLine := strings.TrimRight(src[lineStart:lineEnd], "\r")
	// Replace tabs with single spaces for stable single-line output.
	rawLine = strings.ReplaceAll(rawLine, "\t", " ")
	trimmed := strings.TrimSpace(rawLine)
	if trimmed == "" {
		return "<end of input>"
	}

	const maxRunes = 60
	runes := []rune(trimmed)
	if len(runes) <= maxRunes {
		return trimmed
	}

	leadTrimBytes := len(rawLine) - len(strings.TrimLeft(rawLine, " "))
	relByte := offset - lineStart - leadTrimBytes
	if relByte < 0 {
		relByte = 0
	}
	if relByte > len(trimmed) {
		relByte = len(trimmed)
	}
	relRune := utf8.RuneCountInString(trimmed[:relByte])

	half := maxRunes / 2
	start := relRune - half
	if start < 0 {
		start = 0
	}
	end := start + maxRunes
	if end > len(runes) {
		end = len(runes)
		start = max(0, end-maxRunes)
	}

	var sb strings.Builder
	if start > 0 {
		sb.WriteString("...")
	}
	sb.WriteString(string(runes[start:end]))
	if end < len(runes) {
		sb.WriteString("...")
	}
	return sb.String()
}

// NearSnippet returns a short single-line excerpt around offset in src for
// display in "near: ..." error diagnostics.
func NearSnippet(src string, offset int) string {
	return nearSnippet(src, offset)
}

// damerauLevenshtein computes the Optimal String Alignment (restricted
// Damerau-Levenshtein) distance between two strings, treating adjacent
// transpositions (e.g. FORM <-> FROM, GROPU <-> GROUP) as cost 1.
func damerauLevenshtein(a, b string) int {
	ra := []rune(strings.ToUpper(a))
	rb := []rune(strings.ToUpper(b))
	la, lb := len(ra), len(rb)
	if la == 0 {
		return lb
	}
	if lb == 0 {
		return la
	}

	d := make([][]int, la+1)
	for i := range d {
		d[i] = make([]int, lb+1)
		d[i][0] = i
	}
	for j := 0; j <= lb; j++ {
		d[0][j] = j
	}

	for i := 1; i <= la; i++ {
		for j := 1; j <= lb; j++ {
			cost := 0
			if ra[i-1] != rb[j-1] {
				cost = 1
			}
			m := min(d[i-1][j]+1, min(d[i][j-1]+1, d[i-1][j-1]+cost))
			if i > 1 && j > 1 && ra[i-1] == rb[j-2] && ra[i-2] == rb[j-1] {
				if t := d[i-2][j-2] + 1; t < m {
					m = t
				}
			}
			d[i][j] = m
		}
	}
	return d[la][lb]
}

// SuggestMatch returns the closest candidate to got using case-insensitive
// Damerau-Levenshtein distance within maxDist, or "" when nothing is close.
// Ties are resolved deterministically by lexicographic candidate order.
func SuggestMatch(got string, candidates []string, maxDist int) string {
	g := strings.TrimSpace(got)
	if g == "" || maxDist < 1 {
		return ""
	}
	best := ""
	bestDist := maxDist + 1
	sorted := append([]string(nil), candidates...)
	sort.Strings(sorted)
	for _, cand := range sorted {
		if strings.EqualFold(cand, g) {
			continue
		}
		dist := damerauLevenshtein(g, cand)
		if dist <= maxDist && dist < bestDist {
			bestDist = dist
			best = cand
		}
	}
	return best
}

// suggestKeyword finds the closest SQL keyword from candidates for got using
// Damerau-Levenshtein edit distance.
func suggestKeyword(got string, candidates []string) string {
	g := strings.ToUpper(strings.TrimSpace(got))
	if g == "" {
		return ""
	}
	gl := len([]rune(g))
	if gl < 2 {
		return ""
	}
	maxDist := 2
	if gl <= 3 {
		maxDist = 1
	}

	best := ""
	bestDist := maxDist + 1
	sorted := append([]string(nil), candidates...)
	sort.Strings(sorted)

	for _, cand := range sorted {
		cu := strings.ToUpper(cand)
		if cu == g {
			continue
		}
		candMax := maxDist
		if len([]rune(cu)) <= 2 && candMax > 1 {
			candMax = 1
		}
		if gl == 2 && len([]rune(cu)) > 3 {
			continue
		}
		dist := damerauLevenshtein(g, cu)
		if dist <= candMax && (dist < bestDist || (dist == bestDist && betterSuggestion(g, cu, best))) {
			bestDist = dist
			best = cu
		}
	}
	return best
}

// betterSuggestion breaks equal-distance ties deterministically: prefer a
// candidate that extends the typed prefix (WHER -> WHERE over WHEN), then the
// longer keyword, then lexicographic order.
func betterSuggestion(typed, cand, current string) bool {
	if current == "" {
		return true
	}
	cp := strings.HasPrefix(cand, typed)
	op := strings.HasPrefix(current, typed)
	if cp != op {
		return cp
	}
	if len(cand) != len(current) {
		return len(cand) > len(current)
	}
	return cand < current
}

func formatTokenForErr(tok token) string {
	if tok.kind == tokEOF {
		return "end of input"
	}
	return fmt.Sprintf("%q", tok.lit)
}

func newSyntaxError(src string, pos, baseLine, baseCol int, reason, hint string, isEOF, unterminated bool) *SyntaxError {
	relLine, relCol := LineColumnAt(src, pos)
	line, col := CombineLineCol(baseLine, baseCol, relLine, relCol)
	if hint == "" {
		hint = "check the SQL syntax near this position"
	}
	return &SyntaxError{
		Line:         line,
		Column:       col,
		Reason:       reason,
		Near:         nearSnippet(src, pos),
		Hint:         hint,
		EOF:          isEOF,
		Unterminated: unterminated,
	}
}

func newExpectKeywordError(src string, tok token, expected string, baseLine, baseCol int) *SyntaxError {
	reason := fmt.Sprintf("expected %s, got %s", expected, formatTokenForErr(tok))
	var hint string
	if tok.kind == tokEOF {
		switch strings.ToUpper(expected) {
		case "FROM":
			hint = "add FROM <collection> to complete the query"
		case "BY":
			hint = "add BY <expr> after GROUP/ORDER"
		case "SET":
			hint = "add SET <field> = <value> to UPDATE"
		case "VALUES":
			hint = "add VALUES (...) to INSERT"
		case "INTO":
			hint = "use INSERT INTO <collection> (...) VALUES (...)"
		case "SELECT":
			hint = "add SELECT <columns> FROM <collection>"
		case "JOIN":
			hint = "add JOIN <collection> ON <left_field> = <right_field>"
		case "AS":
			hint = "add AS <alias>"
		case "ON":
			hint = "add ON <left_field> = <right_field>"
		case "THEN":
			hint = "add THEN <result> to the WHEN branch"
		case "END":
			hint = "add END to close the CASE expression"
		case "NULL":
			hint = "use IS NULL or IS NOT NULL"
		default:
			hint = fmt.Sprintf("expected %s before end of input", expected)
		}
	} else if tok.kind == tokIdent && suggestKeyword(tok.lit, []string{expected}) != "" {
		hint = fmt.Sprintf("%s → %s", tok.lit, expected)
	} else if tok.kind == tokIdent {
		if kw := suggestKeyword(tok.lit, sqlClauseSuggestions); kw != "" {
			hint = fmt.Sprintf("%s → %s", tok.lit, kw)
		} else {
			hint = fmt.Sprintf("expected %s before %q", expected, tok.lit)
		}
	} else if expected == "')'" || expected == ")" {
		hint = "add a closing ')' or check the preceding expression"
	} else {
		hint = fmt.Sprintf("expected %s here", expected)
	}
	return newSyntaxError(src, tok.pos, baseLine, baseCol, reason, hint, tok.kind == tokEOF, false)
}

func newUnexpectedTokenError(src string, tok token, baseLine, baseCol int, candidates []string, fallbackHint string) *SyntaxError {
	reason := fmt.Sprintf("unexpected token %s", formatTokenForErr(tok))
	hint := fallbackHint
	if tok.kind == tokIdent {
		if sug := suggestKeyword(tok.lit, candidates); sug != "" {
			hint = fmt.Sprintf("%s → %s", tok.lit, sug)
		}
	}
	return newSyntaxError(src, tok.pos, baseLine, baseCol, reason, hint, tok.kind == tokEOF, false)
}

// LooksLikeMisspelledSQL reports whether input starts with an SQL statement
// keyword typo (e.g. SELCT, UPDAT, INSRET) that should still be routed to the
// SQL parser so the user gets a did-you-mean hint instead of a JS error.
func LooksLikeMisspelledSQL(input string) bool {
	s := stripLeadingSQLComments(input)
	if s == "" {
		return false
	}
	fields := strings.Fields(s)
	if len(fields) == 0 {
		return false
	}
	first := fields[0]
	// Do not route JS assignments/calls such as `select = 1` or `update(x)`.
	if strings.ContainsAny(first, "(=;)") {
		return false
	}
	if len(fields) >= 2 && strings.HasPrefix(fields[1], "=") {
		return false
	}
	if strings.ContainsAny(first, ".[") {
		return false
	}
	upper := strings.ToUpper(first)
	for _, starter := range sqlStatementStarters {
		if upper == starter {
			// Exact starter that IsSQLQuery rejected: keep JS forms such as
			// `delete obj.x` as JS, but route clear second-keyword typos
			// (`DELETE FORM ...`, `INSERT INTOO ...`) to the SQL parser so they
			// get did-you-mean hints.
			switch upper {
			case "DELETE":
				return len(fields) >= 2 && suggestKeyword(fields[1], []string{"FROM"}) != ""
			case "INSERT":
				return len(fields) >= 2 && suggestKeyword(fields[1], []string{"INTO"}) != ""
			}
			return false
		}
	}
	// Compound forms like `SELECT...` already handled by IsSQLQuery.
	for _, starter := range sqlStatementStarters {
		maxDist := 2
		if len(starter) <= 4 {
			maxDist = 1
		}
		if damerauLevenshtein(upper, starter) <= maxDist {
			return true
		}
	}
	return false
}

// DamerauLevenshtein exposes the case-insensitive edit distance helper for
// suggestion logic in other packages (e.g. JS method did-you-mean).
func DamerauLevenshtein(a, b string) int {
	return damerauLevenshtein(a, b)
}
