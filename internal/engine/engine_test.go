package engine

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/wgzhao/mongo-go/internal/client"
	"github.com/wgzhao/mongo-go/internal/config"
	"github.com/wgzhao/mongo-go/internal/output"
)

func TestIsIncomplete(t *testing.T) {
	cases := []struct {
		code string
		want bool
	}{
		{`db.users.find({ age: 1 })`, false},
		{`db.users.find({`, true},
		{`db.users.find({ name: "unclosed`, true},
		{`// comment with { open brace`, false},
		{`/* block comment with ( */ db.stats()`, false},
		{`/* unclosed block comment`, true},
		{"SELECT name, age", true},
		{"SELECT name, age\nFROM users", true},
		{"SELECT name, age\nFROM users;", false},
		{"SELECT name, age FROM users", false},
	}
	for _, tc := range cases {
		if got := IsIncomplete(tc.code); got != tc.want {
			t.Errorf("IsIncomplete(%q) = %v, want %v", tc.code, got, tc.want)
		}
	}
}

func TestNoDBEvalAndUseCommand(t *testing.T) {
	opts, _, err := config.Parse([]string{"--nodb"})
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	sess, err := client.Connect(context.Background(), opts)
	if err != nil {
		t.Fatalf("Connect: %v", err)
	}
	var buf bytes.Buffer
	eng := New(sess, output.New(&buf, "", false))

	if _, err := eng.Eval("use analytics"); err != nil {
		t.Fatalf("use failed: %v", err)
	}
	if !strings.Contains(buf.String(), "switched to db analytics") {
		t.Fatalf("unexpected output: %s", buf.String())
	}

	buf.Reset()
	if _, err := eng.Eval("db"); err != nil {
		t.Fatalf("eval db failed: %v", err)
	}
	if strings.TrimSpace(buf.String()) != "analytics" {
		t.Fatalf("expected 'analytics', got %q", buf.String())
	}

	exit, err := eng.Eval("exit")
	if err != nil || !exit {
		t.Fatalf("expected exit=true, err=nil; got exit=%v, err=%v", exit, err)
	}
}

func TestQuitExitCodeAndMultiCommandLine(t *testing.T) {
	opts, _, err := config.Parse([]string{"--nodb"})
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	sess, err := client.Connect(context.Background(), opts)
	if err != nil {
		t.Fatalf("Connect: %v", err)
	}
	var buf bytes.Buffer
	eng := New(sess, output.New(&buf, "", false))

	if _, err := eng.Eval(`use analytics; print("db=" + db.getName())`); err != nil {
		t.Fatalf("multi-command eval failed: %v", err)
	}
	if !strings.Contains(buf.String(), "switched to db analytics") || !strings.Contains(buf.String(), "db=analytics") {
		t.Fatalf("unexpected multi-command output:\n%s", buf.String())
	}

	exit, err := eng.Eval("quit(3)")
	if err != nil || !exit || eng.ExitCode() != 3 {
		t.Fatalf("expected exit=true, code=3, err=nil; got exit=%v, code=%d, err=%v", exit, eng.ExitCode(), err)
	}
}

func TestSQLExplainAndFormatInNoDB(t *testing.T) {
	opts, _, err := config.Parse([]string{"--nodb"})
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	sess, err := client.Connect(context.Background(), opts)
	if err != nil {
		t.Fatalf("Connect: %v", err)
	}
	var buf bytes.Buffer
	eng := New(sess, output.New(&buf, "", false))

	if _, err := eng.Eval(`EXPLAIN SELECT dept, COUNT(*) AS cnt FROM emp WHERE active = true GROUP BY dept HAVING cnt > 1 ORDER BY cnt DESC LIMIT 5`); err != nil {
		t.Fatalf("EXPLAIN SELECT failed: %v", err)
	}
	out := buf.String()
	if !strings.Contains(out, "db.emp.aggregate([") || !strings.Contains(out, `"$group"`) {
		t.Fatalf("unexpected EXPLAIN output:\n%s", out)
	}

	buf.Reset()
	if _, err := eng.Eval(`\format json`); err != nil {
		t.Fatalf("\\format json failed: %v", err)
	}
	if !strings.Contains(buf.String(), "SQL output format set to json") {
		t.Fatalf("unexpected \\format output:\n%s", buf.String())
	}

	buf.Reset()
	if _, err := eng.Eval(`\format table`); err != nil {
		t.Fatalf("\\format table failed: %v", err)
	}
	if !strings.Contains(buf.String(), "SQL output format set to table") {
		t.Fatalf("unexpected \\format table output:\n%s", buf.String())
	}

	buf.Reset()
	if _, err := eng.Eval(`EXPLAIN UPDATE users SET age = age + 1 WHERE name = 'Alice'`); err != nil {
		t.Fatalf("EXPLAIN UPDATE failed: %v", err)
	}
	if !strings.Contains(buf.String(), `db.users.updateMany({"name":"Alice"}, {"$inc":{"age":1}})`) {
		t.Fatalf("unexpected EXPLAIN UPDATE output:\n%s", buf.String())
	}

	if _, err := eng.Eval(`DELETE FROM users`); err == nil || !strings.Contains(err.Error(), "WHERE 1 = 1") {
		t.Fatalf("expected DELETE without WHERE to be rejected, got err=%v", err)
	}

	// EvalFile executes multi-line .sql scripts through the SQL engine.
	sqlFile := filepath.Join(t.TempDir(), "query.sql")
	if err := os.WriteFile(sqlFile, []byte("-- comment\nEXPLAIN SELECT name\nFROM users\nWHERE age > 25;\n"), 0600); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	buf.Reset()
	if err := eng.EvalFile(sqlFile); err != nil {
		t.Fatalf("EvalFile(.sql) failed: %v", err)
	}
	if !strings.Contains(buf.String(), `db.users.find({"age":{"$gt":25}}`) {
		t.Fatalf("unexpected EvalFile(.sql) output:\n%s", buf.String())
	}

	// EvalFile on .js starting with bare `select = 1;` must execute as JS.
	jsFile := filepath.Join(t.TempDir(), "leading-select.js")
	if err := os.WriteFile(jsFile, []byte("select = 1;\nprint(\"JS_OK=\" + select);\n"), 0600); err != nil {
		t.Fatalf("WriteFile(.js): %v", err)
	}
	buf.Reset()
	if err := eng.EvalFile(jsFile); err != nil {
		t.Fatalf("EvalFile(.js) failed: %v", err)
	}
	if !strings.Contains(buf.String(), "JS_OK=1") {
		t.Fatalf("expected JS_OK=1, got:\n%s", buf.String())
	}

	// EvalFile on .sql with trailing comment and comment-only .sql must succeed cleanly.
	trailingSQL := filepath.Join(t.TempDir(), "trailing.sql")
	if err := os.WriteFile(trailingSQL, []byte("EXPLAIN SELECT name FROM users WHERE _id = 1; -- trailing note\n"), 0600); err != nil {
		t.Fatalf("WriteFile(trailing.sql): %v", err)
	}
	buf.Reset()
	if err := eng.EvalFile(trailingSQL); err != nil {
		t.Fatalf("EvalFile(trailing.sql) failed: %v", err)
	}
	commentOnlySQL := filepath.Join(t.TempDir(), "comments.sql")
	if err := os.WriteFile(commentOnlySQL, []byte("-- just a comment\n"), 0600); err != nil {
		t.Fatalf("WriteFile(comments.sql): %v", err)
	}
	if err := eng.EvalFile(commentOnlySQL); err != nil {
		t.Fatalf("EvalFile(comments.sql) failed: %v", err)
	}
}

func TestTimingFormatsAndOutRedirect(t *testing.T) {
	opts, _, err := config.Parse([]string{"--nodb"})
	if err != nil {
		t.Fatalf("config.Parse: %v", err)
	}
	session, err := client.Connect(context.Background(), opts)
	if err != nil {
		t.Fatalf("client.Connect: %v", err)
	}
	var buf bytes.Buffer
	eng := New(session, output.New(&buf, "", false))
	defer eng.Close()

	// Format switching (csv, tsv, markdown, md alias, invalid)
	for _, tc := range []struct {
		cmd  string
		want string
	}{
		{`\format csv`, "SQL output format set to csv"},
		{`\format tsv`, "SQL output format set to tsv"},
		{`\format md`, "SQL output format set to markdown"},
		{`\format table`, "SQL output format set to table"},
	} {
		buf.Reset()
		if _, err := eng.Eval(tc.cmd); err != nil {
			t.Fatalf("Eval(%q) failed: %v", tc.cmd, err)
		}
		if !strings.Contains(buf.String(), tc.want) {
			t.Fatalf("Eval(%q) = %q, want %q", tc.cmd, buf.String(), tc.want)
		}
	}
	if _, err := eng.Eval(`\format xml`); err == nil {
		t.Fatal("expected error for unsupported format xml")
	}

	// Timing toggle & output
	buf.Reset()
	if _, err := eng.Eval(`\timing`); err != nil {
		t.Fatalf("Eval(\\timing) failed: %v", err)
	}
	if !strings.Contains(buf.String(), "Timing is on.") {
		t.Fatalf("expected Timing is on., got %q", buf.String())
	}
	buf.Reset()
	if _, err := eng.Eval(`print("hello")`); err != nil {
		t.Fatalf("Eval(print) failed: %v", err)
	}
	if !strings.Contains(buf.String(), "hello") || !strings.Contains(buf.String(), "Time: ") {
		t.Fatalf("expected hello + Time:, got %q", buf.String())
	}

	// \out file redirection: query output goes to file, while status & timing stay on console
	outPath := filepath.Join(t.TempDir(), "export.txt")
	buf.Reset()
	if _, err := eng.Eval(`\out ` + outPath + `; print("exported_line"); \out`); err != nil {
		t.Fatalf("Eval(\\out pipeline) failed: %v", err)
	}
	consoleOut := buf.String()
	if !strings.Contains(consoleOut, "Output redirected to") || !strings.Contains(consoleOut, "Time: ") || !strings.Contains(consoleOut, "Output restored to stdout") {
		t.Fatalf("expected status + timing on console, got:\n%s", consoleOut)
	}
	data, err := os.ReadFile(outPath)
	if err != nil {
		t.Fatalf("ReadFile(%s): %v", outPath, err)
	}
	if strings.TrimSpace(string(data)) != "exported_line" {
		t.Fatalf("expected clean exported_line in file without status/timing, got %q", string(data))
	}

	buf.Reset()
	if _, err := eng.Eval(`\timing off`); err != nil {
		t.Fatalf("Eval(\\timing off) failed: %v", err)
	}
	if !strings.Contains(buf.String(), "Timing is off.") {
		t.Fatalf("expected Timing is off., got %q", buf.String())
	}

	// Interactive color=true: \out must disable ANSI escapes in the file,
	// route help/cls/use to console, and restore color after \out closes.
	var colorConsole bytes.Buffer
	colorEng := New(session, output.New(&colorConsole, "", true))
	defer colorEng.Close()

	colorOutPath := filepath.Join(t.TempDir(), "no_ansi.txt")
	if _, err := colorEng.Eval(`\out ` + colorOutPath); err != nil {
		t.Fatalf("Eval(\\out) failed: %v", err)
	}
	if _, err := colorEng.Eval(`({a: 1, s: "hi"})`); err != nil {
		t.Fatalf("Eval(object) failed: %v", err)
	}
	colorConsole.Reset()
	for _, cmd := range []string{"help", "cls", "use otherdb"} {
		if _, err := colorEng.Eval(cmd); err != nil {
			t.Fatalf("Eval(%q) failed: %v", cmd, err)
		}
	}
	if !strings.Contains(colorConsole.String(), "Shell Help:") || !strings.Contains(colorConsole.String(), "switched to db otherdb") {
		t.Fatalf("expected help/use on console while \\out active, got:\n%s", colorConsole.String())
	}
	if _, err := colorEng.Eval(`\out`); err != nil {
		t.Fatalf("Eval(\\out restore) failed: %v", err)
	}

	exportedBytes, err := os.ReadFile(colorOutPath)
	if err != nil {
		t.Fatalf("ReadFile(%s): %v", colorOutPath, err)
	}
	exportedStr := string(exportedBytes)
	if strings.Contains(exportedStr, "\x1b[") {
		t.Fatalf("expected no ANSI escape codes in \\out file, got:\n%q", exportedStr)
	}
	if strings.Contains(exportedStr, "Shell Help:") || strings.Contains(exportedStr, "switched to db") {
		t.Fatalf("expected help/use not to leak into \\out file, got:\n%s", exportedStr)
	}
	if !strings.Contains(exportedStr, "a: 1") || !strings.Contains(exportedStr, "s: 'hi'") {
		t.Fatalf("expected plain object output in \\out file, got:\n%s", exportedStr)
	}

	// Verify color is restored on console after \out closes.
	colorConsole.Reset()
	if _, err := colorEng.Eval(`({a: 1})`); err != nil {
		t.Fatalf("Eval(object after restore) failed: %v", err)
	}
	if !strings.Contains(colorConsole.String(), "\x1b[") {
		t.Fatalf("expected ANSI color to be restored on console after \\out closes, got:\n%q", colorConsole.String())
	}

	// Slow query threshold warning (with \timing off and on).
	eng.SetSlowThreshold(1 * time.Nanosecond)
	buf.Reset()
	if _, err := eng.Eval(`print("slow-check")`); err != nil {
		t.Fatalf("Eval(slow-check): %v", err)
	}
	if !strings.Contains(buf.String(), "Warning: slow query (") {
		t.Fatalf("expected slow query warning, got:\n%s", buf.String())
	}

	buf.Reset()
	if _, err := eng.Eval(`\timing on; print("slow-timed"); \timing off`); err != nil {
		t.Fatalf("Eval(slow-timed): %v", err)
	}
	if !strings.Contains(buf.String(), "(SLOW)") {
		t.Fatalf("expected (SLOW) marker with \\timing on, got:\n%s", buf.String())
	}

	// \limit meta-command
	buf.Reset()
	if _, err := eng.Eval(`\limit`); err != nil {
		t.Fatalf("Eval(\\limit): %v", err)
	}
	if !strings.Contains(buf.String(), "unlimited (0)") {
		t.Fatalf("expected unlimited default, got:\n%s", buf.String())
	}

	buf.Reset()
	if _, err := eng.Eval(`\limit 250`); err != nil {
		t.Fatalf("Eval(\\limit 250): %v", err)
	}
	if eng.MaxRows() != 250 || !strings.Contains(buf.String(), "set to 250") {
		t.Fatalf("expected MaxRows=250, got %d, out=%q", eng.MaxRows(), buf.String())
	}

	buf.Reset()
	if _, err := eng.Eval(`\limit off`); err != nil {
		t.Fatalf("Eval(\\limit off): %v", err)
	}
	if eng.MaxRows() != 0 || !strings.Contains(buf.String(), "unlimited (0)") {
		t.Fatalf("expected MaxRows=0 after \\limit off, got %d, out=%q", eng.MaxRows(), buf.String())
	}

	if _, err := eng.Eval(`\limit -10`); err == nil {
		t.Fatal("expected error for negative \\limit")
	}
	if _, err := eng.Eval(`\limit abc`); err == nil {
		t.Fatal("expected error for non-numeric \\limit")
	}
}
