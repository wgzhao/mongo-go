package repl

import (
	"strings"
	"sync/atomic"
	"unicode"

	"github.com/wgzhao/mongo-go/internal/engine"
	"github.com/wgzhao/mongo-go/internal/output"
	"github.com/wgzhao/mongo-go/internal/sql"
)

const (
	// maxHighlightRunes caps per-keystroke syntax highlighting so pasting large
	// JSON documents does not lag the terminal.
	maxHighlightRunes = 4096

	// maxRepaintRunes caps full-line Listener repaints on end-of-line appends so
	// large pastes over SSH do not emit O(N^2) terminal output.
	maxRepaintRunes = 1024
)

var (
	ansiResetRunes   = []rune(output.ANSIReset)
	ansiDimRunes     = []rune(output.ANSIDim)
	ansiGreenRunes   = []rune(output.ANSIGreen)
	ansiYellowRunes  = []rune(output.ANSIYellow)
	ansiMagentaRunes = []rune(output.ANSIMagenta)
	ansiCyanRunes    = []rune(output.ANSICyan)

	sqlKeywords = map[string]bool{
		"SELECT": true, "FROM": true, "WHERE": true, "AS": true,
		"AND": true, "OR": true, "NOT": true, "IN": true, "IS": true,
		"BETWEEN": true, "LIKE": true, "ILIKE": true, "EXISTS": true,
		"JOIN": true, "INNER": true, "LEFT": true, "RIGHT": true, "FULL": true,
		"OUTER": true, "CROSS": true, "ON": true, "USING": true,
		"GROUP": true, "BY": true, "HAVING": true, "ORDER": true,
		"ASC": true, "DESC": true, "NULLS": true, "FIRST": true, "LAST": true,
		"LIMIT": true, "OFFSET": true, "DISTINCT": true, "ALL": true,
		"UNION": true, "INTERSECT": true, "EXCEPT": true,
		"WITH": true, "RECURSIVE": true, "EXPLAIN": true, "ANALYZE": true,
		"INSERT": true, "INTO": true, "VALUES": true, "DEFAULT": true,
		"UPDATE": true, "SET": true, "DELETE": true,
		"CONFLICT": true, "DO": true, "NOTHING": true, "RETURNING": true,
		"CASE": true, "WHEN": true, "THEN": true, "ELSE": true, "END": true,
		"CAST": true, "UNNEST": true, "ORDINALITY": true,
		"OVER": true, "PARTITION": true, "FILTER": true,
		"COUNT": true, "SUM": true, "AVG": true, "MIN": true, "MAX": true,
		"COALESCE": true, "NULLIF": true, "IFNULL": true,
		"LOWER": true, "UPPER": true, "LENGTH": true, "SUBSTR": true, "SUBSTRING": true,
		"TRIM": true, "CONCAT": true, "ROUND": true, "ABS": true, "FLOOR": true, "CEIL": true,
		"ARRAY_AGG": true, "STRING_AGG": true, "ROW_NUMBER": true, "RANK": true, "DENSE_RANK": true,
	}

	jsKeywords = map[string]bool{
		"async": true, "await": true, "break": true, "case": true, "catch": true,
		"class": true, "const": true, "continue": true, "debugger": true, "default": true,
		"delete": true, "do": true, "else": true, "export": true, "extends": true,
		"finally": true, "for": true, "function": true, "if": true, "import": true,
		"in": true, "instanceof": true, "let": true, "new": true, "of": true,
		"return": true, "static": true, "super": true, "switch": true, "this": true,
		"throw": true, "try": true, "typeof": true, "var": true, "void": true,
		"while": true, "with": true, "yield": true,
	}

	mongoBuiltins = map[string]bool{
		"db": true, "rs": true, "sh": true, "EJSON": true,
		"ObjectId": true, "ISODate": true, "Date": true,
		"NumberLong": true, "NumberInt": true, "NumberDecimal": true, "Decimal128": true,
		"Long": true, "Int32": true, "Double": true,
		"UUID": true, "BinData": true, "Binary": true, "Timestamp": true,
		"RegExp": true, "MinKey": true, "MaxKey": true, "Code": true,
		"print": true, "printjson": true, "load": true, "sleep": true,
		"JSON": true, "Math": true, "Array": true, "Object": true,
		"String": true, "Number": true, "Boolean": true, "Map": true, "Set": true,
		"Promise": true, "Error": true, "console": true,
	}
)

// highlightState carries cross-line lexical context from earlier lines in a
// multi-line REPL buffer so continuation lines ("... ") highlight accurately.
type highlightState struct {
	inBlockComment bool
	inTemplate     bool
	inSQL          bool
}

// atomicHighlightState stores highlightState lock-free so the REPL main loop
// can update it once per committed line while readline's Painter reads it safely.
type atomicHighlightState struct {
	p atomic.Pointer[highlightState]
}

func (a *atomicHighlightState) Store(s highlightState) {
	a.p.Store(&s)
}

func (a *atomicHighlightState) Load() highlightState {
	if s := a.p.Load(); s != nil {
		return *s
	}
	return highlightState{}
}

// scanHighlightState derives the cross-line highlightState at the end of prev
// using the unified JS/SQL scanner.
func scanHighlightState(prev string) highlightState {
	if prev == "" {
		return highlightState{}
	}
	res := sql.ScanMixed(prev)
	return highlightState{
		inBlockComment: res.InBlockComment,
		inTemplate:     res.InTemplate,
		inSQL:          res.InSQL,
	}
}

// repaintOnInsertListener forces ergochat/readline to repaint the full buffer
// via SetWithIdx when a printable rune is appended at end-of-line. Without this,
// readline's WriteRunes fast path passes only the newly typed rune to Painter.
func repaintOnInsertListener(line []rune, pos int, key rune) ([]rune, int, bool) {
	if key <= 0 || unicode.IsControl(key) || pos == 0 || pos != len(line) || len(line) > maxRepaintRunes {
		return nil, 0, false
	}
	if line[pos-1] != key {
		return nil, 0, false
	}
	return line, pos, true
}

type lineLexerState struct {
	inSQL           bool
	inDescribe      bool
	describeSawColl bool
	inShowIndexes   bool
	showIdxStage    int // 0: expecting INDEX(ES), 1: expecting FROM/ON or coll, 2: expecting coll/done
	atStmtStart     bool
	afterDot        bool
	prevAllowsRegex bool
}

func (s *lineLexerState) afterToken(allowsRegex bool) {
	s.atStmtStart = false
	s.afterDot = false
	s.prevAllowsRegex = allowsRegex
}

// highlightLine returns line decorated with standard ANSI color sequences.
// It is a tolerant single-pass lexer that never fails and always preserves
// every original rune unchanged.
func highlightLine(line []rune, state highlightState) []rune {
	n := len(line)
	if n == 0 || n > maxHighlightRunes {
		return line
	}

	out := make([]rune, 0, n+64)
	i := 0
	st := lineLexerState{
		inSQL:           state.inSQL,
		atStmtStart:     !state.inSQL && !state.inBlockComment && !state.inTemplate,
		prevAllowsRegex: true,
	}

	// Continue an unclosed block comment or JS template literal from a prior line.
	if state.inBlockComment {
		end := scanBlockComment(line, 0)
		out = appendColored(out, ansiDimRunes, line[:end])
		i = end
	} else if state.inTemplate {
		end := scanStringLiteral(line, 0, '`', false)
		out = appendColored(out, ansiGreenRunes, line[:end])
		i = end
		st.prevAllowsRegex = false
	}

	for i < n {
		r := line[i]

		// Whitespace: preserve as-is without resetting afterDot/prevAllowsRegex.
		if unicode.IsSpace(r) {
			out = append(out, r)
			i++
			continue
		}

		// Block comment: /* ... */ (or unterminated to EOL).
		if r == '/' && i+1 < n && line[i+1] == '*' {
			end := scanBlockComment(line, i+2)
			out = appendColored(out, ansiDimRunes, line[i:end])
			i = end
			continue
		}

		// JS line comment: // ... (but not the "://" scheme separator in a URI).
		if !st.inSQL && r == '/' && i+1 < n && line[i+1] == '/' && (i == 0 || line[i-1] != ':') {
			out = appendColored(out, ansiDimRunes, line[i:])
			break
		}

		// SQL line comment: -- ...
		if (st.inSQL || st.atStmtStart) && r == '-' && i+1 < n && line[i+1] == '-' {
			out = appendColored(out, ansiDimRunes, line[i:])
			break
		}

		// JS ++ and -- operators preserve whether regex may follow (postfix vs prefix).
		if !st.inSQL && i+1 < n && ((r == '+' && line[i+1] == '+') || (r == '-' && line[i+1] == '-')) {
			out = append(out, r, line[i+1])
			st.atStmtStart = false
			st.afterDot = false
			i += 2
			continue
		}

		// Shell backslash commands at start of statement (\format, \limit, \timing, \out, \o, \pset, \sql, \d).
		if st.atStmtStart && r == '\\' {
			start := i
			i++
			for i < n && (unicode.IsLetter(line[i]) || unicode.IsDigit(line[i]) || line[i] == '_') {
				i++
			}
			cmdTok := string(line[start:i])
			if engine.IsShellBackslashCommand(cmdTok) {
				out = appendColored(out, ansiCyanRunes, line[start:i])
				if strings.EqualFold(cmdTok, "\\d") {
					st.inDescribe = true
				}
			} else {
				out = append(out, line[start:i]...)
			}
			st.afterToken(false)
			continue
		}

		// String literals: '...', "...", and JS template literals `...`.
		if r == '\'' || r == '"' || r == '`' {
			end := scanStringLiteral(line, i+1, r, st.inSQL || st.inDescribe || st.inShowIndexes)
			// In SQL / DESCRIBE / SHOW INDEXES mode, double quotes and backticks denote quoted identifiers, not strings.
			if (st.inSQL || st.inDescribe || st.inShowIndexes) && (r == '"' || r == '`') {
				out = append(out, line[i:end]...)
				if st.inDescribe {
					st.describeSawColl = true
				}
				if st.inShowIndexes {
					st.showIdxStage = 2
				}
			} else {
				out = appendColored(out, ansiGreenRunes, line[i:end])
			}
			i = end
			st.afterToken(false)
			continue
		}

		// JS regex literal: /pattern/flags (only when syntactically plausible and closed on this line).
		if !st.inSQL && r == '/' && st.prevAllowsRegex {
			if end, ok := scanRegexLiteral(line, i); ok {
				out = appendColored(out, ansiGreenRunes, line[i:end])
				i = end
				st.afterToken(false)
				continue
			}
		}

		// Numeric literals (integers, floats, hex/octal/binary, scientific notation).
		if isASCIIDigit(r) || (r == '.' && !st.afterDot && i+1 < n && isASCIIDigit(line[i+1])) {
			end := scanNumberLiteral(line, i)
			out = appendColored(out, ansiYellowRunes, line[i:end])
			i = end
			st.afterToken(false)
			continue
		}

		// Identifiers, keywords, MongoDB $ operators, BSON constructors.
		if isIdentStartRune(r) {
			start := i
			i++
			for i < n && isIdentPartRune(line[i]) {
				i++
			}
			tok := line[start:i]
			word := string(tok)

			var color []rune
			nextAllowsRegex := false

			if st.atStmtStart {
				switch {
				case sql.IsSQLQuery(string(line[start:])):
					st.inSQL = true
					color = ansiCyanRunes
				case engine.IsDescribeCommandStart(string(line[start:])):
					st.inDescribe = true
					color = ansiCyanRunes
				case engine.IsShellWordCommand(word) && (i >= n || line[i] != '.'):
					color = ansiCyanRunes
					if strings.EqualFold(word, "show") {
						st.inShowIndexes = true
						st.showIdxStage = 0
					}
				default:
					color, nextAllowsRegex = classifyJSIdent(word, false)
				}
			} else if st.inDescribe {
				if !st.describeSawColl {
					st.describeSawColl = true
				} else if !st.afterDot {
					upper := strings.ToUpper(word)
					if upper == "LIMIT" || upper == "SAMPLE" {
						color = ansiCyanRunes
					}
				}
			} else if st.inShowIndexes {
				upper := strings.ToUpper(word)
				switch st.showIdxStage {
				case 0:
					if upper == "INDEXES" || upper == "INDEX" {
						color = ansiCyanRunes
						st.showIdxStage = 1
					} else {
						st.inShowIndexes = false
					}
				case 1:
					if upper == "FROM" || upper == "ON" {
						color = ansiCyanRunes
					}
					st.showIdxStage = 2
				}
			} else if st.inSQL {
				if !st.afterDot {
					upper := strings.ToUpper(word)
					switch {
					case upper == "NULL":
						color = ansiDimRunes
					case upper == "TRUE" || upper == "FALSE":
						color = ansiYellowRunes
					case sqlKeywords[upper]:
						color = ansiCyanRunes
					}
				}
			} else {
				color, nextAllowsRegex = classifyJSIdent(word, st.afterDot)
			}

			if color != nil {
				out = appendColored(out, color, tok)
			} else {
				out = append(out, tok...)
			}
			st.afterToken(nextAllowsRegex)
			continue
		}

		// Punctuation and operators.
		out = append(out, r)
		if r == ';' {
			st = lineLexerState{atStmtStart: true, prevAllowsRegex: true}
		} else {
			st.atStmtStart = false
			st.afterDot = (r == '.')
			st.prevAllowsRegex = runeAllowsRegexAfter(r)
		}
		i++
	}

	return out
}

func classifyJSIdent(word string, afterDot bool) (color []rune, allowsRegexAfter bool) {
	if afterDot {
		return nil, false
	}
	if len(word) > 1 && word[0] == '$' {
		return ansiMagentaRunes, false
	}
	switch word {
	case "null", "undefined":
		return ansiDimRunes, false
	case "true", "false", "NaN", "Infinity":
		return ansiYellowRunes, false
	}
	if jsKeywords[word] {
		return ansiCyanRunes, sql.IsJSRegexPrefixKeyword(word)
	}
	if mongoBuiltins[word] {
		return ansiMagentaRunes, false
	}
	return nil, false
}

func scanBlockComment(line []rune, start int) int {
	n := len(line)
	for i := start; i < n; i++ {
		if line[i] == '*' && i+1 < n && line[i+1] == '/' {
			return i + 2
		}
	}
	return n
}

func scanStringLiteral(line []rune, start int, quote rune, inSQL bool) int {
	n := len(line)
	i := start
	if inSQL && quote == '\'' {
		for i < n {
			if line[i] == '\'' {
				if i+1 < n && line[i+1] == '\'' {
					i += 2
					continue
				}
				return i + 1
			}
			i++
		}
		return n
	}

	allowBackslash := !inSQL
	for i < n {
		if allowBackslash && line[i] == '\\' && i+1 < n {
			i += 2
			continue
		}
		if line[i] == quote {
			return i + 1
		}
		i++
	}
	return n
}

func scanRegexLiteral(line []rune, start int) (int, bool) {
	n := len(line)
	if start >= n || line[start] != '/' {
		return 0, false
	}
	inClass := false
	i := start + 1
	if i >= n || line[i] == '/' || line[i] == '*' {
		return 0, false
	}
	for i < n {
		r := line[i]
		if r == '\\' && i+1 < n {
			i += 2
			continue
		}
		if r == '[' {
			inClass = true
		} else if r == ']' {
			inClass = false
		} else if r == '/' && !inClass {
			i++
			for i < n && isRegexFlag(line[i]) {
				i++
			}
			return i, true
		}
		i++
	}
	return 0, false
}

func isRegexFlag(r rune) bool {
	switch r {
	case 'g', 'i', 'm', 's', 'u', 'v', 'y', 'd':
		return true
	}
	return false
}

func scanPrefixedDigits(line []rune, start int, pred func(rune) bool) int {
	i := start
	for i < len(line) && (pred(line[i]) || line[i] == '_') {
		i++
	}
	return i
}

func scanNumberLiteral(line []rune, start int) int {
	n := len(line)
	i := start
	if line[i] == '0' && i+1 < n {
		switch line[i+1] {
		case 'x', 'X':
			return scanPrefixedDigits(line, i+2, isHexDigit)
		case 'b', 'B':
			return scanPrefixedDigits(line, i+2, func(r rune) bool { return r == '0' || r == '1' })
		case 'o', 'O':
			return scanPrefixedDigits(line, i+2, func(r rune) bool { return r >= '0' && r <= '7' })
		}
	}

	hasDot := false
	if line[i] == '.' {
		hasDot = true
		i++
	}
	for i < n {
		r := line[i]
		if isASCIIDigit(r) || r == '_' {
			i++
			continue
		}
		if r == '.' && !hasDot && i+1 < n && isASCIIDigit(line[i+1]) {
			hasDot = true
			i++
			continue
		}
		if (r == 'e' || r == 'E') && i+1 < n {
			next := i + 1
			if line[next] == '+' || line[next] == '-' {
				next++
			}
			if next < n && isASCIIDigit(line[next]) {
				return scanPrefixedDigits(line, next+1, isASCIIDigit)
			}
		}
		break
	}
	if i < n && line[i] == 'n' { // BigInt suffix
		i++
	}
	return i
}

func appendColored(dst, color, tok []rune) []rune {
	dst = append(dst, color...)
	dst = append(dst, tok...)
	dst = append(dst, ansiResetRunes...)
	return dst
}

func isASCIIDigit(r rune) bool {
	return r >= '0' && r <= '9'
}

func isHexDigit(r rune) bool {
	return isASCIIDigit(r) || (r >= 'a' && r <= 'f') || (r >= 'A' && r <= 'F')
}

func isIdentStartRune(r rune) bool {
	return r == '_' || r == '$' || unicode.IsLetter(r)
}

func isIdentPartRune(r rune) bool {
	return isIdentStartRune(r) || unicode.IsDigit(r)
}

func runeAllowsRegexAfter(r rune) bool {
	switch r {
	case '(', '{', '[', ',', ':', '=', '!', '?', '&', '|', ';', '+', '-', '*', '%', '^', '~', '<', '>':
		return true
	}
	return false
}
