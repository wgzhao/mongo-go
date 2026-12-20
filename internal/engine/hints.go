package engine

import (
	"fmt"
	"strings"
)

// HintsText renders the short "next steps" guide shown once on first
// interactive REPL startup and on demand with \hints. It only mentions
// capabilities that exist in this build; when connected is false (--nodb) it
// includes the \connect <uri> entry point. The text is plain ASCII/UTF-8 with
// no ANSI escapes, credentials, hosts, or session-specific details.
func HintsText(connected bool) string {
	var b strings.Builder
	b.WriteString("Next steps (下一步试试):\n")
	b.WriteString("  \\?                              Show all shell commands\n")
	if !connected {
		b.WriteString("  \\connect <uri>                  Connect to MongoDB (attach a connection in --nodb mode)\n")
	}
	b.WriteString("  SELECT * FROM users LIMIT 5;    Run SQL (replace users with a collection)\n")
	b.WriteString("  EXPLAIN ANALYZE SELECT * FROM users LIMIT 5;   Show execution stats and index advice\n")
	b.WriteString("  \\watch 2 5                      Re-run the last read-only query every 2s, 5 times\n")
	b.WriteString("  Tab completes; \\e edits input; \\history shows history; \\hints shows these hints again\n")
	return b.String()
}

// PrintHints writes the hints guide directly to the original console output,
// bypassing any active pager capture and \out redirection. It is also never
// written to REPL history.
func (e *Engine) PrintHints() error {
	w := e.rawOut
	if w == nil {
		w = e.baseOut
	}
	fmt.Fprint(w, HintsText(e.session != nil && e.session.Connected()))
	return nil
}
