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

func isShellCommand(stmt string) bool {
	if sql.IsSQLQuery(stmt) {
		return true
	}
	clean := strings.TrimRight(strings.TrimSpace(stmt), "; ")
	fields := strings.Fields(clean)
	if len(fields) == 0 {
		return false
	}
	switch strings.ToLower(fields[0]) {
	case "show", "use", "it", "cls", "help", "exit", "quit", "\\format", "\\sql", "\\timing", "\\limit", "\\out", "\\o":
		return true
	}
	return false
}

func isTimingSkippedCommand(stmt string) bool {
	clean := strings.TrimRight(strings.TrimSpace(stmt), "; ")
	fields := strings.Fields(clean)
	if len(fields) == 0 {
		return true
	}
	switch strings.ToLower(fields[0]) {
	case "\\timing", "\\format", "\\sql", "\\limit", "\\out", "\\o", "help", "cls", "exit", "quit":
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
