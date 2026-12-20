package sql

import (
	"errors"
	"strings"
	"unicode"
	"unicode/utf8"
)

// IsSQLQuery reports whether input looks like a supported SQL statement
// (SELECT, INSERT, UPDATE, DELETE, or EXPLAIN followed by one of them).
func IsSQLQuery(input string) bool {
	s := stripLeadingSQLComments(input)
	if s == "" {
		return false
	}
	fields := strings.Fields(s)
	if len(fields) == 0 {
		return false
	}
	isVerb := func(w string) bool {
		switch strings.ToUpper(w) {
		case "SELECT", "INSERT", "UPDATE", "DELETE":
			return true
		}
		return false
	}
	isWithSQL := func(fs []string) bool {
		// Guard against JS `with (obj) { ... }` statements.
		if len(fs) < 3 || !strings.EqualFold(fs[0], "WITH") || strings.HasPrefix(fs[1], "(") || strings.ContainsAny(fs[1], "(=;") {
			return false
		}
		return strings.EqualFold(fs[2], "AS") || strings.EqualFold(fs[1], "RECURSIVE")
	}
	if isWithSQL(fields) {
		return true
	}
	if isUnsupportedSQLStatement(fields) {
		return true
	}
	if isVerb(fields[0]) {
		// Guard against JS assignments/calls like `select = 1`, `select()`, `update = 2`.
		if strings.ContainsAny(fields[0], "(=;") {
			return false
		}
		if len(fields) >= 2 && (strings.HasPrefix(fields[1], "=") || strings.HasPrefix(fields[1], "(")) {
			return false
		}
		// Guard against JS expressions like `delete obj.x` vs `DELETE FROM coll`.
		if strings.EqualFold(fields[0], "DELETE") {
			return len(fields) >= 2 && strings.EqualFold(fields[1], "FROM")
		}
		// Guard against JS identifiers like `update(...)` vs `UPDATE coll SET ...`.
		if strings.EqualFold(fields[0], "UPDATE") {
			return len(fields) >= 3
		}
		// Guard against `insert(...)` vs `INSERT INTO coll ...`.
		if strings.EqualFold(fields[0], "INSERT") {
			return len(fields) >= 2 && strings.EqualFold(fields[1], "INTO")
		}
		return true
	}
	if strings.EqualFold(fields[0], "EXPLAIN") && len(fields) >= 2 {
		rest := fields[1:]
		if strings.EqualFold(rest[0], "ANALYZE") {
			if len(rest) == 1 {
				return true
			}
			rest = rest[1:]
		}
		if len(rest) >= 1 && (isVerb(rest[0]) || isWithSQL(rest)) {
			return true
		}
	}
	return false
}

// isUnsupportedSQLStatement recognizes clearly SQL-shaped DDL, stored-procedure,
// and transaction statements so the SQL parser can report a positioned
// "not supported" error with the support-matrix hint instead of falling through
// to the JavaScript parser. JavaScript assignments/calls are not matched.
func isUnsupportedSQLStatement(fields []string) bool {
	if len(fields) == 0 {
		return false
	}
	firstToken := strings.TrimRight(fields[0], ";")
	first := strings.ToUpper(firstToken)
	if strings.ContainsAny(firstToken, "(=") {
		return false
	}
	if len(fields) >= 2 && (strings.HasPrefix(fields[1], "=") || strings.HasPrefix(fields[1], "(")) {
		return false
	}
	switch first {
	case "CALL", "EXEC", "EXECUTE":
		return len(fields) >= 2
	case "CREATE", "ALTER", "DROP":
		if len(fields) < 2 {
			return false
		}
		switch strings.ToUpper(fields[1]) {
		case "TABLE", "DATABASE", "INDEX", "VIEW", "USER", "ROLE", "PROCEDURE", "FUNCTION",
			"COLLECTION", "SCHEMA", "TRIGGER", "SEQUENCE", "TYPE", "OR", "UNIQUE":
			return true
		}
		return false
	case "TRUNCATE":
		return len(fields) >= 2
	case "GRANT", "REVOKE", "MERGE":
		return len(fields) >= 2
	case "BEGIN", "COMMIT", "ROLLBACK", "SAVEPOINT":
		if len(fields) == 1 {
			return true
		}
		second := strings.ToUpper(fields[1])
		switch second {
		case "TRANSACTION", "WORK", "IMMEDIATE", "DEFERRED", "EXCLUSIVE", "TO", "TRAN":
			return true
		}
		return false
	}
	return false
}

// IsIncompleteSQL reports whether a SQL buffer needs more lines before execution.
func IsIncompleteSQL(input string) bool {
	if !IsSQLQuery(input) {
		return false
	}
	tokens, err := tokenize(input)
	if err != nil {
		return strings.Contains(err.Error(), "unterminated")
	}
	// Find last non-EOF token.
	lastIdx := len(tokens) - 2
	if lastIdx >= 0 && tokens[lastIdx].kind == tokSemicolon {
		return false
	}
	// Once a SQL statement spans multiple lines, wait for a terminating semicolon.
	if strings.Contains(input, "\n") {
		return true
	}
	if _, err := ParseStmt(input); err != nil {
		var se *SyntaxError
		return errors.As(err, &se) && se.EOF
	}
	return false
}

// IsContinuationLine reports whether a line begins with a SQL clause keyword
// that continues a preceding SQL statement (e.g. FROM, WHERE, ORDER BY).
func IsContinuationLine(line string) bool {
	s := stripLeadingSQLComments(line)
	if s == "" {
		return false
	}
	fields := strings.Fields(s)
	if len(fields) == 0 {
		return false
	}
	return reservedClauseKeywords[strings.ToUpper(fields[0])]
}

// IsSQLCommentOrBlank reports whether a line contains only whitespace and/or SQL comments.
func IsSQLCommentOrBlank(line string) bool {
	return stripLeadingSQLComments(line) == ""
}

func stripLeadingSQLComments(input string) string {
	s := strings.TrimSpace(input)
	for {
		if strings.HasPrefix(s, "--") {
			if idx := strings.IndexByte(s, '\n'); idx >= 0 {
				s = strings.TrimSpace(s[idx+1:])
				continue
			}
			return ""
		}
		if strings.HasPrefix(s, "/*") {
			if idx := strings.Index(s, "*/"); idx >= 0 {
				s = strings.TrimSpace(s[idx+2:])
				continue
			}
			return ""
		}
		break
	}
	return s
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

// IsJSRegexPrefixKeyword reports whether a JS keyword can be immediately followed by a regex literal.
func IsJSRegexPrefixKeyword(word string) bool {
	return jsRegexPrefixKeywords[word]
}

func isJSIdentStart(r rune) bool {
	return r == '_' || r == '$' || unicode.IsLetter(r)
}

func isJSIdentPart(r rune) bool {
	return isJSIdentStart(r) || unicode.IsDigit(r)
}

func isSQLSegment(seg string, prevWasSQL bool) bool {
	if IsSQLQuery(seg) {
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

// ScanResult holds the top-level semicolon-delimited statements and delimiter
// balance status produced by scanning JS/SQL shell input or pure SQL scripts.
type ScanResult struct {
	Statements     []string
	Incomplete     bool
	InBlockComment bool
	InTemplate     bool
	InSQL          bool
}

// ScanMixed scans mixed JavaScript and SQL input with unified comment, quoting,
// template literal, and JS regex literal rules.
func ScanMixed(code string) ScanResult {
	return scanStatements(code, false)
}

// SplitStatements splits a SQL script into individual semicolon-delimited statements,
// ignoring semicolons inside quotes, comments, or parentheses, and omitting
// comment-only segments.
func SplitStatements(src string) []string {
	return scanStatements(src, true).Statements
}

// SplitStatementsWithSpans splits a SQL script like SplitStatements while also
// recording the absolute 1-based line and column where each statement starts.
func SplitStatementsWithSpans(src string) []StatementSpan {
	_, spans := scanStatementsFull(src, true)
	return spans
}

// SplitMixedWithSpans splits mixed JavaScript/SQL/shell input like ScanMixed
// while recording each statement's absolute 1-based line and column.
func SplitMixedWithSpans(src string) []StatementSpan {
	_, spans := scanStatementsFull(src, false)
	return spans
}

func scanStatements(code string, sqlOnly bool) ScanResult {
	res, _ := scanStatementsFull(code, sqlOnly)
	return res
}

func isShellConnectPrefix(prefix []rune) bool {
	seg := strings.TrimSpace(string(prefix))
	if len(seg) < len(`\connect`) || !strings.EqualFold(seg[:len(`\connect`)], `\connect`) {
		return false
	}
	if len(seg) == len(`\connect`) {
		return true
	}
	return unicode.IsSpace(rune(seg[len(`\connect`)]))
}

func scanStatementsFull(code string, sqlOnly bool) (ScanResult, []StatementSpan) {
	var (
		stmts                 []string
		spans                 []StatementSpan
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
	byteOffsets := make([]int, len(runes)+1)
	off := 0
	for i, r := range runes {
		byteOffsets[i] = off
		off += utf8.RuneLen(r)
	}
	byteOffsets[len(runes)] = off
	isSQLStmt := sqlOnly || isSQLSegment(code, false)
	canStartRegex := true
	afterDot := false

	appendStmt := func(startIdx, endIdx int) {
		raw := string(runes[startIdx:endIdx])
		part := strings.TrimSpace(raw)
		if part == "" {
			return
		}
		if sqlOnly && stripLeadingSQLComments(part) == "" {
			return
		}
		leadSpaceRunes := len([]rune(raw)) - len([]rune(strings.TrimLeftFunc(raw, unicode.IsSpace)))
		startRune := startIdx + leadSpaceRunes
		if startRune > len(runes) {
			startRune = len(runes)
		}
		line, col := LineColumnAt(code, byteOffsets[startRune])
		spans = append(spans, StatementSpan{Text: part, Line: line, Column: col})
		stmts = append(stmts, part)
		if !sqlOnly {
			prevWasSQL = IsSQLQuery(part) || (prevWasSQL && IsSQLCommentOrBlank(part))
		}
	}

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

		if !sqlOnly && r == '/' && next == '/' {
			// Do not treat the "://" scheme separator or "//" inside a \connect
			// URI as a JS line comment.
			if i > 0 && runes[i-1] == ':' || isShellConnectPrefix(runes[start:i]) {
				canStartRegex = false
				afterDot = false
				i++
				continue
			}
			inLineComment = true
			i++
			continue
		}
		if r == '/' && next == '*' {
			if !sqlOnly && isShellConnectPrefix(runes[start:i]) {
				canStartRegex = false
				afterDot = false
				i++
				continue
			}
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

		if !sqlOnly {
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
			if !sqlOnly {
				curly++
				canStartRegex = true
			}
		case '}':
			afterDot = false
			if !sqlOnly {
				if len(templateExprDepths) > 0 && curly-1 == templateExprDepths[len(templateExprDepths)-1] {
					curly--
					templateExprDepths = templateExprDepths[:len(templateExprDepths)-1]
					inBacktick = true
				} else {
					if curly > 0 {
						curly--
					}
					canStartRegex = true
				}
			}
		case '(':
			afterDot = false
			paren++
			canStartRegex = true
		case ')':
			afterDot = false
			if paren > 0 {
				paren--
			}
			canStartRegex = false
		case '[':
			afterDot = false
			if !sqlOnly {
				bracket++
				canStartRegex = true
			}
		case ']':
			afterDot = false
			if !sqlOnly {
				if bracket > 0 {
					bracket--
				}
				canStartRegex = false
			}
		case '.':
			afterDot = true
			canStartRegex = false
		case ';':
			afterDot = false
			canStartRegex = true
			if paren == 0 && (sqlOnly || (curly == 0 && bracket == 0)) {
				appendStmt(start, i)
				start = i + 1
				if !sqlOnly {
					isSQLStmt = isSQLSegment(string(runes[start:]), prevWasSQL)
				}
			}
		default:
			afterDot = false
			canStartRegex = true
		}
	}

	appendStmt(start, len(runes))

	incomplete := curly > 0 || paren > 0 || bracket > 0 ||
		inSingle || inDouble || inBacktick || inBlockComment ||
		len(templateExprDepths) > 0
	return ScanResult{
		Statements:     stmts,
		Incomplete:     incomplete,
		InBlockComment: inBlockComment,
		InTemplate:     inBacktick && !isSQLStmt,
		InSQL:          isSQLStmt,
	}, spans
}
