package repl

import (
	"strings"
	"unicode"
)

const (
	ansiReset   = "\033[0m"
	ansiDim     = "\033[2m"
	ansiGreen   = "\033[32m"
	ansiYellow  = "\033[33m"
	ansiMagenta = "\033[35m"
	ansiCyan    = "\033[36m"

	// maxHighlightRunes caps per-keystroke syntax highlighting so pasting large
	// JSON documents or scripts does not introduce terminal lag.
	maxHighlightRunes = 4096
)

var (
	ansiResetRunes   = []rune(ansiReset)
	ansiDimRunes     = []rune(ansiDim)
	ansiGreenRunes   = []rune(ansiGreen)
	ansiYellowRunes  = []rune(ansiYellow)
	ansiMagentaRunes = []rune(ansiMagenta)
	ansiCyanRunes    = []rune(ansiCyan)

	shellCommands = map[string]bool{
		"show": true, "use": true, "help": true, "it": true,
		"cls": true, "exit": true, "quit": true,
	}

	shellBackslashCommands = map[string]bool{
		"\\format": true, "\\limit": true, "\\timing": true,
		"\\out": true, "\\o": true, "\\sql": true,
	}

	sqlTopKeywords = map[string]bool{
		"SELECT": true, "WITH": true, "INSERT": true,
		"UPDATE": true, "DELETE": true, "EXPLAIN": true,
	}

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
		"WITH": true, "RECURSIVE": true, "EXPLAIN": true,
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

	jsRegexPrecedingKeywords = map[string]bool{
		"return": true, "case": true, "throw": true, "in": true, "of": true,
		"typeof": true, "instanceof": true, "delete": true, "void": true,
		"new": true, "yield": true, "await": true, "else": true, "do": true,
	}

	mongoBuiltins = map[string]bool{
		"db": true, "rs": true, "sh": true,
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

// scanHighlightState derives the cross-line highlightState at the end of prev.
func scanHighlightState(prev string) highlightState {
	if prev == "" {
		return highlightState{}
	}
	rs := []rune(prev)
	n := len(rs)
	var st highlightState
	inSingle := false
	inDouble := false
	inLineComment := false
	atStmtStart := true

	for i := 0; i < n; i++ {
		r := rs[i]
		if inLineComment {
			if r == '\n' {
				inLineComment = false
			}
			continue
		}
		if st.inBlockComment {
			if r == '*' && i+1 < n && rs[i+1] == '/' {
				st.inBlockComment = false
				i++
			}
			continue
		}
		if inSingle {
			if r == '\\' && i+1 < n {
				i++
			} else if r == '\'' || r == '\n' {
				inSingle = false
			}
			continue
		}
		if inDouble {
			if r == '\\' && i+1 < n {
				i++
			} else if r == '"' || r == '\n' {
				inDouble = false
			}
			continue
		}
		if st.inTemplate {
			if r == '\\' && i+1 < n {
				i++
			} else if r == '`' {
				st.inTemplate = false
			}
			continue
		}

		if unicode.IsSpace(r) {
			continue
		}
		if r == '/' && i+1 < n && rs[i+1] == '*' {
			st.inBlockComment = true
			i++
			continue
		}
		if r == '/' && i+1 < n && rs[i+1] == '/' {
			inLineComment = true
			i++
			continue
		}
		if (st.inSQL || atStmtStart) && r == '-' && i+1 < n && rs[i+1] == '-' {
			inLineComment = true
			i++
			continue
		}
		if r == ';' {
			atStmtStart = true
			st.inSQL = false
			continue
		}
		if r == '\'' {
			inSingle = true
			atStmtStart = false
			continue
		}
		if r == '"' {
			inDouble = true
			atStmtStart = false
			continue
		}
		if r == '`' {
			if !st.inSQL {
				st.inTemplate = true
			} else {
				// SQL backtick-quoted identifier on the same line.
				i++
				for i < n && rs[i] != '`' && rs[i] != '\n' {
					i++
				}
			}
			atStmtStart = false
			continue
		}

		if atStmtStart {
			if isIdentStartRune(r) {
				start := i
				for i+1 < n && isIdentPartRune(rs[i+1]) {
					i++
				}
				word := strings.ToUpper(string(rs[start : i+1]))
				if sqlTopKeywords[word] {
					st.inSQL = true
				}
			}
			atStmtStart = false
		}
	}
	return st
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
	inSQL := state.inSQL
	atStmtStart := !state.inSQL && !state.inBlockComment && !state.inTemplate
	afterDot := false
	prevAllowsRegex := true

	// Continue an unclosed block comment from a previous line.
	if state.inBlockComment {
		start := i
		for i < n {
			if line[i] == '*' && i+1 < n && line[i+1] == '/' {
				i += 2
				break
			}
			i++
		}
		out = appendColored(out, ansiDimRunes, line[start:i])
	} else if state.inTemplate {
		// Continue an unclosed template literal from a previous line.
		start := i
		for i < n {
			if line[i] == '\\' && i+1 < n {
				i += 2
				continue
			}
			if line[i] == '`' {
				i++
				break
			}
			i++
		}
		out = appendColored(out, ansiGreenRunes, line[start:i])
		prevAllowsRegex = false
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
			start := i
			i += 2
			for i < n {
				if line[i] == '*' && i+1 < n && line[i+1] == '/' {
					i += 2
					break
				}
				i++
			}
			out = appendColored(out, ansiDimRunes, line[start:i])
			continue
		}

		// JS line comment: // ...
		if !inSQL && r == '/' && i+1 < n && line[i+1] == '/' {
			out = appendColored(out, ansiDimRunes, line[i:])
			break
		}

		// SQL line comment: -- ...
		if (inSQL || atStmtStart) && r == '-' && i+1 < n && line[i+1] == '-' {
			out = appendColored(out, ansiDimRunes, line[i:])
			break
		}

		// Shell backslash commands at start of statement (\format, \limit, \timing, \out, \o, \sql).
		if atStmtStart && r == '\\' {
			start := i
			i++
			for i < n && (unicode.IsLetter(line[i]) || unicode.IsDigit(line[i]) || line[i] == '_') {
				i++
			}
			cmd := strings.ToLower(string(line[start:i]))
			if shellBackslashCommands[cmd] {
				out = appendColored(out, ansiCyanRunes, line[start:i])
			} else {
				out = append(out, line[start:i]...)
			}
			atStmtStart = false
			afterDot = false
			prevAllowsRegex = false
			continue
		}

		// String literals: '...', "...", and JS template literals `...`.
		if r == '\'' || r == '"' || r == '`' {
			start := i
			quote := r
			i++
			for i < n {
				if line[i] == '\\' && quote != '`' && i+1 < n {
					i += 2
					continue
				}
				if line[i] == '\\' && quote == '`' && !inSQL && i+1 < n {
					i += 2
					continue
				}
				if line[i] == quote {
					i++
					break
				}
				i++
			}
			// In SQL mode, double quotes and backticks denote quoted identifiers, not strings.
			if inSQL && (quote == '"' || quote == '`') {
				out = append(out, line[start:i]...)
			} else {
				out = appendColored(out, ansiGreenRunes, line[start:i])
			}
			atStmtStart = false
			afterDot = false
			prevAllowsRegex = false
			continue
		}

		// JS regex literal: /pattern/flags (only when syntactically plausible and closed on this line).
		if !inSQL && r == '/' && prevAllowsRegex {
			if end, ok := scanRegexLiteral(line, i); ok {
				out = appendColored(out, ansiGreenRunes, line[i:end])
				i = end
				atStmtStart = false
				afterDot = false
				prevAllowsRegex = false
				continue
			}
		}

		// Numeric literals (integers, floats, hex/octal/binary, scientific notation).
		if isASCIIDigit(r) || (r == '.' && !afterDot && i+1 < n && isASCIIDigit(line[i+1])) {
			start := i
			i = scanNumberLiteral(line, i)
			out = appendColored(out, ansiYellowRunes, line[start:i])
			atStmtStart = false
			afterDot = false
			prevAllowsRegex = false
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

			if atStmtStart {
				upper := strings.ToUpper(word)
				lower := strings.ToLower(word)
				switch {
				case sqlTopKeywords[upper]:
					inSQL = true
					color = ansiCyanRunes
				case shellCommands[lower] && (i >= n || line[i] != '.'):
					color = ansiCyanRunes
				default:
					color, nextAllowsRegex = classifyJSIdent(word, false)
				}
			} else if inSQL {
				if !afterDot {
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
				color, nextAllowsRegex = classifyJSIdent(word, afterDot)
			}

			if color != nil {
				out = appendColored(out, color, tok)
			} else {
				out = append(out, tok...)
			}
			atStmtStart = false
			afterDot = false
			prevAllowsRegex = nextAllowsRegex
			continue
		}

		// Punctuation and operators.
		out = append(out, r)
		if r == ';' {
			atStmtStart = true
			inSQL = false
			afterDot = false
			prevAllowsRegex = true
		} else {
			atStmtStart = false
			afterDot = (r == '.')
			prevAllowsRegex = runeAllowsRegexAfter(r)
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
		return ansiCyanRunes, jsRegexPrecedingKeywords[word]
	}
	if mongoBuiltins[word] {
		return ansiMagentaRunes, false
	}
	return nil, false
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

func scanNumberLiteral(line []rune, start int) int {
	n := len(line)
	i := start
	if line[i] == '0' && i+1 < n {
		switch line[i+1] {
		case 'x', 'X':
			i += 2
			for i < n && (isHexDigit(line[i]) || line[i] == '_') {
				i++
			}
			return i
		case 'b', 'B':
			i += 2
			for i < n && (line[i] == '0' || line[i] == '1' || line[i] == '_') {
				i++
			}
			return i
		case 'o', 'O':
			i += 2
			for i < n && ((line[i] >= '0' && line[i] <= '7') || line[i] == '_') {
				i++
			}
			return i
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
				i = next + 1
				for i < n && (isASCIIDigit(line[i]) || line[i] == '_') {
					i++
				}
				return i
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
