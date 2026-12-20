package engine

import (
	"strings"

	"github.com/wgzhao/mongo-go/internal/sql"
)

// IsIncomplete checks whether brackets, parens, quotes, template literals, or block comments remain unclosed.
func IsIncomplete(code string) bool {
	if sql.ScanMixed(code).Incomplete {
		return true
	}
	return sql.IsIncompleteSQL(code)
}

// NeedsSQLLookahead reports whether buf is a complete-looking SQL statement without
// a terminating semicolon that might be continued on a following line.
func NeedsSQLLookahead(buf string) bool {
	trimmed := strings.TrimSpace(buf)
	return sql.IsSQLQuery(trimmed) && !strings.HasSuffix(trimmed, ";")
}

// IsSQLContinuation reports whether nextLine continues an unterminated SQL statement in buf.
func IsSQLContinuation(buf, nextLine string) bool {
	if !NeedsSQLLookahead(buf) {
		return false
	}
	return sql.IsContinuationLine(nextLine)
}

// IsSQLCommentOrBlank reports whether a line contains only whitespace and/or SQL comments.
func IsSQLCommentOrBlank(line string) bool {
	return sql.IsSQLCommentOrBlank(line)
}

// IsShellWordCommand reports whether word (case-insensitive) is a built-in shell word command.
func IsShellWordCommand(word string) bool {
	switch strings.ToLower(word) {
	case "show", "use", "it", "cls", "help", "exit", "quit":
		return true
	}
	return false
}

// IsShellBackslashCommand reports whether cmd (case-insensitive) is a built-in backslash meta-command.
func IsShellBackslashCommand(cmd string) bool {
	switch strings.ToLower(cmd) {
	case "\\format", "\\sql", "\\timing", "\\limit", "\\out", "\\o", "\\pset", "\\d", "\\watch", "\\connect", "\\history", "\\hints", "\\e", "\\?":
		return true
	}
	return false
}

func isShellCommand(stmt string) bool {
	if sql.IsSQLQuery(stmt) {
		return true
	}
	if IsDescribeCommand(stmt) {
		// Bare `desc`/`describe` statements are treated as DESCRIBE usage errors
		// when executed as their own statement, but must not force splitting of
		// mixed JS lines such as `var desc = 1; desc` (which should stay JS).
		return !isBareDescribeMissingArg(stmt)
	}
	if IsShowIndexesCommand(stmt) {
		return true
	}
	if _, matched, _ := parseHelpCommand(stmt); matched {
		return true
	}
	if sql.LooksLikeMisspelledSQL(stmt) {
		return true
	}
	clean := strings.TrimRight(strings.TrimSpace(stmt), "; ")
	fields := strings.Fields(clean)
	if len(fields) == 0 {
		return false
	}
	return IsShellWordCommand(fields[0]) || IsShellBackslashCommand(fields[0])
}

func isTimingSkippedCommand(stmt string) bool {
	clean := strings.TrimRight(strings.TrimSpace(stmt), "; ")
	fields := strings.Fields(clean)
	if len(fields) == 0 {
		return true
	}
	if _, matched, _ := parseHelpCommand(stmt); matched {
		return true
	}
	switch strings.ToLower(fields[0]) {
	case "\\timing", "\\format", "\\sql", "\\limit", "\\out", "\\o", "\\pset", "\\watch", "\\connect", "\\history", "\\hints", "\\e", "\\?", "help", "cls", "exit", "quit":
		return true
	}
	return false
}

func containsShellCommand(stmts []string) bool {
	for _, s := range stmts {
		if isShellCommand(s) {
			return true
		}
	}
	return false
}

func splitTopLevelStatements(code string) []string {
	return sql.ScanMixed(code).Statements
}
