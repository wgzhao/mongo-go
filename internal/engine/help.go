package engine

import (
	"fmt"
	"sort"
	"strings"
)

type helpTopic struct {
	summary  string
	examples []string
}

var helpTopics = map[string]helpTopic{
	"connect": {
		summary: strings.TrimSpace(`
Switch the live MongoDB connection at runtime (no arguments prints a summary).

Usage:
  \connect                   Show current connection summary (password masked)
  \connect <mongodb-uri>     Reconnect using a mongodb:// or mongodb+srv:// URI

Notes:
  - URI without a database selects "test".
  - Pings before swapping; failure or Ctrl-C keeps the old connection.
  - Clears the \watch query record; old cursors/handles become invalid.
  - Safety flags (--readonly, --dry-run, --yes) persist across reconnects.
  - Refused while \out is active. Credentials are redacted in history.

Docs: docs/guides/en/connect.md
`),
		examples: []string{
			`\connect`,
			`\connect mongodb://localhost:27017/mydb`,
			`\connect mongodb+srv://cluster0.example.net/shop`,
		},
	},
	"watch": {
		summary: strings.TrimSpace(`
Re-run the previous read-only query on an interval (default 2s).

Usage:
  \watch [interval] [count]
  \watch [--diff|--no-diff|--diff-only] [interval] [count]

Options:
  interval      Seconds between rounds (default 2; decimals like 0.5 allowed)
  count         Number of rounds (required in non-TTY / scripts / --eval)
  --diff        Show full result with Added/Changed/Removed highlights
  --diff-only   Show only added/changed rows and summary ("No changes." if none)
  --no-diff     Disable diff highlighting (default: auto on TTY table/vertical)

Notes:
  - Only replays read-only queries (SQL SELECT, find/aggregate/count, EXPLAIN);
    writes, DDL, and $out/$merge are rejected (\watch 只重放只读查询).
  - Refused while \out is active. Ctrl-C stops the loop and returns to prompt.
  - In a pager, q skips the current round; Ctrl-C exits the loop.

Docs: docs/guides/en/watch.md
`),
		examples: []string{
			`SELECT name FROM users WHERE active = true`,
			`\watch`,
			`\watch 0.5 5`,
			`\watch --diff 1 5`,
			`\watch --diff-only 2 5`,
		},
	},
	"sql": {
		summary: strings.TrimSpace(`
Run SQL-like queries compiled to MongoDB Find / Aggregation pipelines.

Supported:
  - SELECT (expressions, aliases, DISTINCT, CASE WHEN, scalar functions)
  - WHERE (=, !=, <>, <, <=, >, >=, AND/OR/NOT, IS [NOT] NULL, IN, BETWEEN,
    LIKE/ILIKE with ESCAPE)
  - GROUP BY, HAVING, COUNT/SUM/AVG/MIN/MAX, ORDER BY, LIMIT/OFFSET
  - INNER/LEFT JOIN (same DB, equality ON), UNNEST, WITH CTEs, subqueries
  - INSERT / ON CONFLICT, UPDATE, DELETE
  - EXPLAIN <SQL> (preview only; works with --nodb)
  - EXPLAIN ANALYZE SELECT ... (runs with executionStats & index advice)

Notes:
  - Missing fields and BSON null both behave as SQL NULL (3-valued logic).
  - 24-char hex strings on _id auto-convert to ObjectId.

Docs: docs/sql-support.md
`),
		examples: []string{
			`SELECT name, age FROM users WHERE age >= 18 ORDER BY age DESC LIMIT 10`,
			`SELECT dept, COUNT(*) AS n FROM users GROUP BY dept HAVING COUNT(*) > 5`,
			`EXPLAIN ANALYZE SELECT * FROM orders WHERE status = 'paid' LIMIT 20`,
		},
	},
	"find": {
		summary: strings.TrimSpace(`
Query documents with filters, projections, sort, skip, limit, and cursor chains.

Docs: docs/mongosh-compat.md
`),
		examples: []string{
			`db.users.find({ active: true }, { name: 1 }).sort({ name: 1 }).limit(10)`,
			`db.users.findOne({ email: "alice@example.com" })`,
		},
	},
	"format": {
		summary: strings.TrimSpace(`
Switch SQL result formatting: table, json, csv, tsv, markdown (md),
vertical (v).
`),
		examples: []string{
			`\format json`,
			`\format table`,
			`\format vertical`,
		},
	},
	"crud": {
		summary: strings.TrimSpace(`
Insert, update, replace, and delete documents using mongosh-style methods.

Docs: docs/mongosh-compat.md
`),
		examples: []string{
			`db.users.insertOne({ name: "Alice", age: 30 })`,
			`db.users.updateOne({ name: "Alice" }, { $inc: { age: 1 } })`,
			`db.users.deleteOne({ name: "Alice" })`,
		},
	},
	"index": {
		summary: strings.TrimSpace(`
Create, list, and drop collection indexes.

Docs: docs/mongosh-compat.md
`),
		examples: []string{
			`db.users.createIndex({ email: 1 }, { unique: true })`,
			`SHOW INDEXES FROM users`,
			`db.users.dropIndex("email_1")`,
		},
	},
	"describe": {
		summary: strings.TrimSpace(`
Profile collection field types, presence rates, and sample values.

Usage:
  DESCRIBE <coll> [LIMIT n]    Fast sampling via latest _id docs (default n=20)
  DESCRIBE <coll> SAMPLE [n]   Explicit MongoDB $sample random sampling
  (aliases: DESC, \d <coll> [n | LIMIT n | SAMPLE [n]])

Notes:
  - Default sample size n=20 (valid range 1-10000); bounded to 5s server timeout.
  - Expands up to 2 nested levels, max 200 fields, 80-char example truncation.
  - Nonexistent collection errors with exit code 1.
`),
		examples: []string{
			`DESCRIBE users`,
			`DESCRIBE orders LIMIT 50`,
			`DESCRIBE orders SAMPLE 100`,
			`\d users 50`,
		},
	},
	"cluster": {
		summary: strings.TrimSpace(`
Inspect server, database, and connection metadata.
`),
		examples: []string{
			`show dbs`,
			`db.stats()`,
			`db.serverStatus()`,
			`rs.status()`,
		},
	},
	"pset": {
		summary: strings.TrimSpace(`
Configure REPL pager behavior (TTY only; never pages scripts or \out exports).

Usage:
  \pset                      Show current pager status
  \pset pager                Show current pager status
  \pset pager on|off|always  Auto (long/wide), disable, or always page
  \pset pager default        Restore initial PAGER-derived state
  \pset pager <command>      Use a custom pager command (e.g. less -S)

Notes:
  - Default command is "less -SR"; override with the PAGER env variable.
  - Terminal size uses LINES/COLUMNS (fallback 24x80).

Docs: docs/guides/en/repl-efficiency.md
`),
		examples: []string{
			`\pset pager`,
			`\pset pager on`,
			`\pset pager off`,
			`\pset pager less -S`,
		},
	},
	"shell": {
		summary: strings.TrimSpace(`
Interactive REPL commands, history, editor, completion, and safety flags.

Meta-commands:
  \connect [uri]    Switch or inspect the live connection
  \watch [...]      Re-run the last read-only query on an interval
  \format [fmt]     table | json | csv | tsv | markdown | vertical
  \limit [N|off]    Row cap for SELECT without LIMIT (REPL default: 1000)
  \timing [on|off]  Toggle execution timing
  \out [file]       Redirect output to a file (\o alias; omit to restore)
  \history [n]      Show last n redacted entries (default 20) or "clear"
  \e                Edit the current input buffer in $VISUAL / $EDITOR
  \pset pager ...   Configure REPL pager (on/off/always/default/<cmd>)
  \hints            Show the first-run "Next steps" guide again
  \d <coll> [n]     Profile collection schema (alias for DESCRIBE)
  \? [topic]        Show help overview or focused topic help

Shortcuts & completion:
  Ctrl+R / Ctrl+S   Reverse / forward history search
  Tab               Complete meta-commands, SQL keywords, DBs, collections,
                    fields, and JS methods (disabled in non-TTY / --eval)

Safety & history:
  - --readonly blocks writes (exit 3); --dry-run previews writes (exit 4);
    --yes confirms destructive ops without prompting.
  - History persists in ~/.mongo-go_history (MONGO_GO_HISTORY; --no-history).
  - Credentials are masked as *** in history and output.

Docs: docs/guides/en/repl-efficiency.md, docs/guides/en/safety-and-auth.md
`),
		examples: []string{
			`\history 10`,
			`\e`,
			`\pset pager off`,
			`help("watch")`,
			`help("connect")`,
		},
	},
}

func sortedHelpTopics() []string {
	topics := make([]string, 0, len(helpTopics))
	for k := range helpTopics {
		topics = append(topics, k)
	}
	sort.Strings(topics)
	return topics
}

// parseHelpCommand recognizes help, help(), help("topic"), help('topic'), and
// help topic. Non-help JS expressions (like help = 1 or helper()) return ok=false.
func parseHelpCommand(input string) (topic string, ok bool, err error) {
	trimmed := strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(input), ";"))
	if !strings.HasPrefix(strings.ToLower(trimmed), "help") {
		return "", false, nil
	}
	rest := trimmed[4:]
	if rest == "" {
		return "", true, nil
	}
	switch rest[0] {
	case ' ', '\t', '\n', '\r':
		inner := strings.TrimSpace(rest)
		if inner == "" {
			return "", true, nil
		}
		if inner[0] == '=' || inner[0] == '+' || inner[0] == '-' || inner[0] == '*' || inner[0] == '/' || inner[0] == '.' || inner[0] == '[' {
			return "", false, nil
		}
		if topic, ok := unquoteHelpTopic(inner); ok {
			return topic, true, nil
		}
		return inner, true, nil
	case '(':
		if !strings.HasSuffix(rest, ")") {
			return "", true, fmt.Errorf("invalid help call: expected help() or help(\"<topic>\")")
		}
		inner := strings.TrimSpace(rest[1 : len(rest)-1])
		if inner == "" {
			return "", true, nil
		}
		if topic, ok := unquoteHelpTopic(inner); ok {
			return topic, true, nil
		}
		if strings.ContainsAny(inner, ",()") {
			return "", true, fmt.Errorf("invalid help call: expected help() or help(\"<topic>\")")
		}
		return inner, true, nil
	default:
		return "", false, nil
	}
}

func unquoteHelpTopic(s string) (string, bool) {
	if len(s) >= 2 && ((s[0] == '"' && s[len(s)-1] == '"') || (s[0] == '\'' && s[len(s)-1] == '\'')) {
		return s[1 : len(s)-1], true
	}
	return "", false
}

const helpWrapWidth = 80

func (e *Engine) printHelpTopic(topic string) error {
	t := strings.ToLower(strings.TrimSpace(topic))
	if t == "" {
		e.printHelp()
		return nil
	}
	entry, ok := helpTopics[t]
	if !ok {
		return fmt.Errorf("unknown help topic %q\nAvailable topics: %s", topic, strings.Join(sortedHelpTopics(), ", "))
	}
	fmt.Fprintf(e.baseOut, "Help: %s\n%s\n\nExamples:\n", t, wrapHelpText(entry.summary, helpWrapWidth))
	for _, ex := range entry.examples {
		fmt.Fprintf(e.baseOut, "  %s\n", ex)
	}
	return nil
}

// wrapHelpText wraps prose lines to at most width terminal columns while
// preserving explicit newlines, blank lines, and leading indentation.
// Aligned two-column command lines wrap continuation lines under the
// description column when it fits cleanly.
func wrapHelpText(s string, width int) string {
	if width <= 0 {
		return s
	}
	lines := strings.Split(s, "\n")
	out := make([]string, 0, len(lines))
	for _, line := range lines {
		if strings.TrimSpace(line) == "" || helpDisplayWidth(line) <= width {
			out = append(out, line)
			continue
		}
		out = append(out, wrapHelpLine(line, width)...)
	}
	return strings.Join(out, "\n")
}

func wrapHelpLine(line string, width int) []string {
	trimmed := strings.TrimLeft(line, " ")
	leading := len(line) - len(trimmed)
	prefix := strings.Repeat(" ", leading)
	contPrefix := prefix

	if idx := findColumnGap(trimmed); idx > 0 {
		descStart := leading + idx
		if descStart <= 32 && width-descStart >= 36 {
			contPrefix = strings.Repeat(" ", descStart)
			head := prefix + strings.TrimRight(trimmed[:idx], " ")
			gap := strings.Repeat(" ", descStart-helpDisplayWidth(head))
			body := trimmed[idx:]
			return wrapWords(head+gap, contPrefix, body, width)
		}
	}

	return wrapWords(prefix, contPrefix, trimmed, width)
}

func findColumnGap(s string) int {
	run := 0
	for i := 0; i < len(s); i++ {
		if s[i] == ' ' {
			run++
		} else {
			if run >= 2 && i > run {
				return i
			}
			run = 0
		}
	}
	return -1
}

func wrapWords(firstPrefix, contPrefix, text string, width int) []string {
	words := strings.Fields(text)
	if len(words) == 0 {
		return []string{strings.TrimRight(firstPrefix, " ")}
	}
	var lines []string
	cur := firstPrefix
	curW := helpDisplayWidth(cur)
	hasWord := false

	for _, w := range words {
		ww := helpDisplayWidth(w)
		if !hasWord {
			cur += w
			curW += ww
			hasWord = true
			continue
		}
		if curW+1+ww <= width {
			cur += " " + w
			curW += 1 + ww
			continue
		}
		lines = append(lines, cur)
		cur = contPrefix + w
		curW = helpDisplayWidth(cur)
	}
	lines = append(lines, cur)
	return lines
}

func helpDisplayWidth(s string) int {
	w := 0
	for _, r := range s {
		if isHelpWideRune(r) {
			w += 2
		} else {
			w++
		}
	}
	return w
}

func isHelpWideRune(r rune) bool {
	return (r >= 0x1100 && r <= 0x115F) ||
		(r >= 0x2E80 && r <= 0xA4CF) ||
		(r >= 0xAC00 && r <= 0xD7A3) ||
		(r >= 0xF900 && r <= 0xFAFF) ||
		(r >= 0xFE10 && r <= 0xFE19) ||
		(r >= 0xFE30 && r <= 0xFE6F) ||
		(r >= 0xFF00 && r <= 0xFF60) ||
		(r >= 0xFFE0 && r <= 0xFFE6) ||
		(r >= 0x20000 && r <= 0x3FFFD)
}
