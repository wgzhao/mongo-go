package engine

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/mongo/options"

	"github.com/wgzhao/mongo-go/internal/client"
	"github.com/wgzhao/mongo-go/internal/config"
	"github.com/wgzhao/mongo-go/internal/output"
	"github.com/wgzhao/mongo-go/internal/sql"
	"runtime"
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
		// SQL -- comments with apostrophes or unmatched punctuation
		{"-- user's query", false},
		{"SELECT name -- user's name\nFROM users;", false},
		{"-- user's query\nSELECT name FROM users;", false},
		// JS template literals (closed, unclosed, nested interpolation)
		{"const s = `hello 'world'`", false},
		{"const s = `unclosed template", true},
		{"const s = `outer ${ `inner ${1 + 2}` } end`", false},
		{"const s = `outer ${ {a: 1}.a`", true},
		// JS regex literals with apostrophes/brackets vs division
		{`db.users.find({ name: /o'brien/i })`, false},
		{`db.users.find({ path: /[a/b']/ })`, false},
		{`const x = 10 / 2; const y = 'ok'`, false},
		{`const x = (a + b) / (c + d)`, false},
		// JS decrement operator must not be mistaken for SQL -- comment
		{`for (let i = 5; i > 0; i--) {`, true},
		{`for (let i = 5; i > 0; i--) { print(i); }`, false},
		{`--i + (`, true},
	}
	for _, tc := range cases {
		if got := IsIncomplete(tc.code); got != tc.want {
			t.Errorf("IsIncomplete(%q) = %v, want %v", tc.code, got, tc.want)
		}
	}
}

func TestSplitTopLevelStatementsJSSQL(t *testing.T) {
	cases := []struct {
		name string
		code string
		want []string
	}{
		{
			name: "sql_line_comment_with_semicolon_and_quote",
			code: "SELECT name -- user's; comment\nFROM users; SELECT 1 FROM orders",
			want: []string{
				"SELECT name -- user's; comment\nFROM users",
				"SELECT 1 FROM orders",
			},
		},
		{
			name: "trailing_sql_comment_with_semicolon",
			code: "EXPLAIN SELECT name FROM users WHERE _id = 1; -- user's; trailing note",
			want: []string{
				"EXPLAIN SELECT name FROM users WHERE _id = 1",
				"-- user's; trailing note",
			},
		},
		{
			name: "js_regex_with_semicolon_and_quote",
			code: `use app; db.users.find({ name: /o'brien;jr/i })`,
			want: []string{
				"use app",
				`db.users.find({ name: /o'brien;jr/i })`,
			},
		},
		{
			name: "js_template_literal_with_semicolon",
			code: "use app; const s = `a; b ${1 + 2}`; print(s)",
			want: []string{
				"use app",
				"const s = `a; b ${1 + 2}`",
				"print(s)",
			},
		},
		{
			name: "js_decrement_not_comment",
			code: "let i = 2; i--; print(i)",
			want: []string{
				"let i = 2",
				"i--",
				"print(i)",
			},
		},
		{
			name: "js_keyword_property_followed_by_division",
			code: "const o = { return: 4 }; o.return / 2; use app",
			want: []string{
				"const o = { return: 4 }",
				"o.return / 2",
				"use app",
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := splitTopLevelStatements(tc.code)
			if len(got) != len(tc.want) {
				t.Fatalf("splitTopLevelStatements(%q) = %#v, want %#v", tc.code, got, tc.want)
			}
			for i := range tc.want {
				if got[i] != tc.want[i] {
					t.Fatalf("stmt[%d] = %q, want %q", i, got[i], tc.want[i])
				}
			}
		})
	}
}

func TestNoDBExplainAndMaxTimeMSCancel(t *testing.T) {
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
	defer eng.Close()

	// Must return a clean error instead of panicking with nil pointer in --nodb mode.
	for _, expr := range []string{
		`db.users.find().explain()`,
		`db.users.find({ a: 1 }).explain("executionStats")`,
		`db.users.aggregate([]).explain()`,
	} {
		if _, err := eng.Eval(expr); err == nil || !strings.Contains(err.Error(), "not connected") {
			t.Fatalf("Eval(%q): expected not-connected error, got %v", expr, err)
		}
	}

	// ShellCursor with maxTimeMS must remain cancellable via session.CancelActiveOp().
	ms := int64(5000)
	cur := newFindCursor(eng, "test", "users", bson.D{}, nil)
	cur.maxTimeMS = &ms
	ctx, cancel := cur.opContext()
	defer cancel()
	if !sess.CancelActiveOp() {
		t.Fatal("expected maxTimeMS cursor opContext to be registered with session")
	}
	if ctx.Err() == nil {
		t.Fatal("expected maxTimeMS cursor context to be cancelled by CancelActiveOp")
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

	// No-WHERE DML is now a WriteGuard destructive operation (needs --yes in non-REPL).
	if _, err := eng.Eval(`DELETE FROM users`); err == nil || !strings.Contains(err.Error(), "--yes") {
		t.Fatalf("expected DELETE without WHERE to require --yes, got err=%v", err)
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

	// Format switching (csv, tsv, markdown, md alias, vertical, v alias, invalid)
	for _, tc := range []struct {
		cmd  string
		want string
	}{
		{`\format csv`, "SQL output format set to csv"},
		{`\format tsv`, "SQL output format set to tsv"},
		{`\format md`, "SQL output format set to markdown"},
		{`\format vertical`, "SQL output format set to vertical"},
		{`\format v`, "SQL output format set to vertical"},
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

type sliceDocIterator struct {
	docs   []bson.D
	idx    int
	closed bool
	err    error
}

func (s *sliceDocIterator) Next(context.Context) bool {
	if s.closed || s.idx >= len(s.docs) {
		return false
	}
	s.idx++
	return true
}

func (s *sliceDocIterator) Decode(val any) error {
	p, ok := val.(*bson.D)
	if !ok {
		return fmt.Errorf("unexpected decode target %T", val)
	}
	*p = s.docs[s.idx-1]
	return nil
}

func (s *sliceDocIterator) Err() error {
	return s.err
}

func (s *sliceDocIterator) Close(context.Context) error {
	s.closed = true
	return nil
}

func makeTestDocs(n int) []bson.D {
	docs := make([]bson.D, 0, n)
	for i := 1; i <= n; i++ {
		docs = append(docs, bson.D{
			{Key: "_id", Value: int32(i)},
			{Key: "label", Value: fmt.Sprintf("item-%d", i)},
		})
	}
	return docs
}

func TestSQLCursorPaginationTruncationAndStreaming(t *testing.T) {
	opts, _, err := config.Parse([]string{"--nodb"})
	if err != nil {
		t.Fatalf("config.Parse: %v", err)
	}
	sess, err := client.Connect(context.Background(), opts)
	if err != nil {
		t.Fatalf("client.Connect: %v", err)
	}

	// 1. Interactive table, markdown, and vertical multi-page pagination via "it"
	for _, format := range []string{"table", "markdown", "vertical"} {
		t.Run("interactive_"+format, func(t *testing.T) {
			var buf bytes.Buffer
			eng := New(sess, output.New(&buf, "", false))
			defer eng.Close()
			eng.SetInteractive(true)
			eng.SetSQLPageSize(5)
			eng.sqlFormat = format

			iter := &sliceDocIterator{docs: makeTestDocs(12)}
			sc := newSQLCursor(eng, iter, []string{"_id", "label"}, format, 5, 0, nil, nil)
			if err := eng.streamSQLCursor(sc); err != nil {
				t.Fatalf("streamSQLCursor(%s) page 1: %v", format, err)
			}
			out := buf.String()
			if !strings.Contains(out, "item-1") || !strings.Contains(out, "item-5") || strings.Contains(out, "item-6") {
				t.Fatalf("%s page 1 rows mismatch:\n%s", format, out)
			}
			if !strings.Contains(out, "(rows 1-5)") || !strings.Contains(out, `Type "it" for more`) {
				t.Fatalf("%s page 1 missing footer or it prompt:\n%s", format, out)
			}
			if eng.lastSQLCursor == nil || iter.closed {
				t.Fatalf("%s page 1 should keep cursor open", format)
			}

			buf.Reset()
			if _, err := eng.Eval("it"); err != nil {
				t.Fatalf("%s page 2 it: %v", format, err)
			}
			out = buf.String()
			if !strings.Contains(out, "item-6") || !strings.Contains(out, "item-10") || !strings.Contains(out, "(rows 6-10)") || !strings.Contains(out, `Type "it" for more`) {
				t.Fatalf("%s page 2 mismatch:\n%s", format, out)
			}
			if format == "vertical" && !strings.Contains(out, "6. row") {
				t.Fatalf("vertical page 2 expected 6. row header:\n%s", out)
			}

			buf.Reset()
			if _, err := eng.Eval("it"); err != nil {
				t.Fatalf("%s page 3 it: %v", format, err)
			}
			out = buf.String()
			if !strings.Contains(out, "item-11") || !strings.Contains(out, "item-12") || !strings.Contains(out, "(rows 11-12, 12 total)") || strings.Contains(out, `Type "it" for more`) {
				t.Fatalf("%s final page mismatch:\n%s", format, out)
			}
			if !iter.closed || eng.lastSQLCursor != nil {
				t.Fatalf("%s final page must close iterator and clear lastSQLCursor (closed=%v, cur=%v)", format, iter.closed, eng.lastSQLCursor)
			}
		})
	}

	// 2. maxRows truncation probe: 6 docs with maxRows=5 warns; exact 5 docs does not warn
	t.Run("truncation_probe", func(t *testing.T) {
		var buf bytes.Buffer
		eng := New(sess, output.New(&buf, "", false))
		defer eng.Close()

		iterTrunc := &sliceDocIterator{docs: makeTestDocs(6)}
		scTrunc := newSQLCursor(eng, iterTrunc, []string{"_id", "label"}, "table", 50, 5, nil, nil)
		if err := eng.streamSQLCursor(scTrunc); err != nil {
			t.Fatalf("streamSQLCursor truncated: %v", err)
		}
		out := buf.String()
		if !strings.Contains(out, "(5 rows)") || strings.Contains(out, "item-6") || !strings.Contains(out, "Warning: result truncated at 5 rows") {
			t.Fatalf("expected truncation at 5 rows with warning:\n%s", out)
		}
		if !iterTrunc.closed {
			t.Fatal("expected truncated iterator to be closed")
		}

		buf.Reset()
		iterExact := &sliceDocIterator{docs: makeTestDocs(5)}
		scExact := newSQLCursor(eng, iterExact, []string{"_id", "label"}, "table", 50, 5, nil, nil)
		if err := eng.streamSQLCursor(scExact); err != nil {
			t.Fatalf("streamSQLCursor exact: %v", err)
		}
		out = buf.String()
		if !strings.Contains(out, "(5 rows)") || strings.Contains(out, "Warning: result truncated") {
			t.Fatalf("expected exact 5 rows with no truncation warning:\n%s", out)
		}
		if !iterExact.closed {
			t.Fatal("expected exact iterator to be closed")
		}
	})

	// 3. EmptyAggregateRow synthesized when iterator yields 0 docs
	t.Run("empty_aggregate_row", func(t *testing.T) {
		var buf bytes.Buffer
		eng := New(sess, output.New(&buf, "", false))
		defer eng.Close()

		iter := &sliceDocIterator{docs: nil}
		emptyRow := bson.D{{Key: "cnt", Value: int64(0)}}
		sc := newSQLCursor(eng, iter, []string{"cnt"}, "table", 50, 0, emptyRow, nil)
		if err := eng.streamSQLCursor(sc); err != nil {
			t.Fatalf("streamSQLCursor empty aggregate: %v", err)
		}
		out := buf.String()
		if !strings.Contains(out, "| 0") || !strings.Contains(out, "(1 row)") {
			t.Fatalf("expected synthesized empty aggregate row:\n%s", out)
		}
	})

	// 4. Streaming formats (json, csv, tsv, non-interactive markdown)
	for _, tc := range []struct {
		format string
		check  func(string) bool
	}{
		{"json", func(s string) bool {
			return strings.HasPrefix(strings.TrimSpace(s), "[") && strings.Contains(s, `"item-3"`) && strings.HasSuffix(strings.TrimSpace(s), "]")
		}},
		{"csv", func(s string) bool {
			return strings.HasPrefix(s, "_id,label\n1,item-1\n") && strings.Contains(s, "3,item-3")
		}},
		{"tsv", func(s string) bool {
			return strings.HasPrefix(s, "_id\tlabel\n1\titem-1\n") && strings.Contains(s, "3\titem-3")
		}},
		{"markdown", func(s string) bool {
			return strings.Contains(s, "| _id | label |") && strings.Contains(s, "| 3 | item-3 |")
		}},
		{"vertical", func(s string) bool {
			return strings.Contains(s, "1. row") && strings.Contains(s, "3. row") && strings.Contains(s, "label: item-3") && strings.Contains(s, "(3 rows)")
		}},
	} {
		t.Run("stream_"+tc.format, func(t *testing.T) {
			var buf bytes.Buffer
			eng := New(sess, output.New(&buf, "", false))
			defer eng.Close()
			eng.sqlFormat = tc.format

			iter := &sliceDocIterator{docs: makeTestDocs(3)}
			sc := newSQLCursor(eng, iter, []string{"_id", "label"}, tc.format, 50, 0, nil, nil)
			if err := eng.streamSQLCursor(sc); err != nil {
				t.Fatalf("streamSQLCursor(%s): %v", tc.format, err)
			}
			if !tc.check(buf.String()) {
				t.Fatalf("unexpected %s stream output:\n%s", tc.format, buf.String())
			}
			if !iter.closed {
				t.Fatalf("expected %s iterator to be closed", tc.format)
			}
		})
	}

	// 5. Single-page interactive markdown emits row-count footer (1 row, N rows, 0 rows)
	t.Run("interactive_markdown_single_page", func(t *testing.T) {
		for _, tc := range []struct {
			n      int
			footer string
		}{
			{0, "(0 rows)"},
			{1, "(1 row)"},
			{3, "(3 rows)"},
		} {
			var buf bytes.Buffer
			eng := New(sess, output.New(&buf, "", false))
			eng.SetInteractive(true)
			eng.SetSQLPageSize(50)
			eng.sqlFormat = "markdown"

			iter := &sliceDocIterator{docs: makeTestDocs(tc.n)}
			sc := newSQLCursor(eng, iter, []string{"_id", "label"}, "markdown", 50, 0, nil, nil)
			if err := eng.streamSQLCursor(sc); err != nil {
				t.Fatalf("streamSQLCursor(markdown, n=%d): %v", tc.n, err)
			}
			out := buf.String()
			if !strings.Contains(out, tc.footer) || strings.Contains(out, `Type "it" for more`) {
				t.Fatalf("markdown n=%d expected footer %q without it prompt:\n%s", tc.n, tc.footer, out)
			}
			if !iter.closed || eng.lastSQLCursor != nil {
				t.Fatalf("markdown n=%d must close iterator and clear lastSQLCursor", tc.n)
			}
			_ = eng.Close()
		}
	})

	// 6. Compiler warnings for multi-page interactive SQL are emitted once on page 1
	t.Run("interactive_multipage_warnings_on_first_page", func(t *testing.T) {
		var buf bytes.Buffer
		eng := New(sess, output.New(&buf, "", false))
		defer eng.Close()
		eng.SetInteractive(true)
		eng.SetSQLPageSize(5)

		warn := "Warning: auto-converted 24-char hex string"
		iter := &sliceDocIterator{docs: makeTestDocs(8)}
		sc := newSQLCursor(eng, iter, []string{"_id", "label"}, "table", 5, 0, nil, []string{warn})
		if err := eng.streamSQLCursor(sc); err != nil {
			t.Fatalf("streamSQLCursor page 1: %v", err)
		}
		out := buf.String()
		if !strings.Contains(out, warn) || !strings.Contains(out, `Type "it" for more`) {
			t.Fatalf("expected warning on page 1 alongside it prompt:\n%s", out)
		}
		if strings.Index(out, "(rows 1-5)") > strings.Index(out, warn) {
			t.Fatalf("expected warning after page 1 footer:\n%s", out)
		}

		buf.Reset()
		if _, err := eng.Eval("it"); err != nil {
			t.Fatalf("page 2 it: %v", err)
		}
		if strings.Contains(buf.String(), warn) {
			t.Fatalf("warning must not repeat on page 2:\n%s", buf.String())
		}
	})

	// 7. hasTerminalWriteStage detects $out and $merge
	t.Run("has_terminal_write_stage", func(t *testing.T) {
		if !hasTerminalWriteStage(bson.A{bson.D{{Key: "$match", Value: bson.D{}}}, bson.D{{Key: "$out", Value: "dest"}}}) {
			t.Fatal("expected $out bson.D to be detected")
		}
		if !hasTerminalWriteStage(bson.A{bson.M{"$merge": bson.M{"into": "dest"}}}) {
			t.Fatal("expected $merge bson.M to be detected")
		}
		if hasTerminalWriteStage(bson.A{bson.D{{Key: "$match", Value: bson.D{}}}}) {
			t.Fatal("did not expect $match to be detected as terminal write stage")
		}
		if hasTerminalWriteStage(nil) {
			t.Fatal("did not expect empty pipeline to be detected as terminal write stage")
		}
	})
}

// ctxTrackingIterator records every distinct context.Context passed to Next(ctx)
// and optionally triggers a callback or respects context cancellation/deadlines.
type ctxTrackingIterator struct {
	docs       []bson.D
	idx        int
	closed     bool
	err        error
	seenCtxs   []context.Context
	onNext     func(callNum int, ctx context.Context)
	deadlineAt int // if > 0, return context.DeadlineExceeded on this 1-based Next call
}

func (it *ctxTrackingIterator) Next(ctx context.Context) bool {
	if it.closed {
		return false
	}
	it.seenCtxs = append(it.seenCtxs, ctx)
	callNum := len(it.seenCtxs)
	if it.onNext != nil {
		it.onNext(callNum, ctx)
	}
	if it.deadlineAt > 0 && callNum == it.deadlineAt {
		it.err = context.DeadlineExceeded
		return false
	}
	if err := ctx.Err(); err != nil {
		it.err = err
		return false
	}
	if it.idx >= len(it.docs) {
		return false
	}
	it.idx++
	return true
}

func (it *ctxTrackingIterator) Decode(val any) error {
	p, ok := val.(*bson.D)
	if !ok {
		return fmt.Errorf("unexpected decode target %T", val)
	}
	*p = it.docs[it.idx-1]
	return nil
}

func (it *ctxTrackingIterator) Err() error { return it.err }

func (it *ctxTrackingIterator) Close(context.Context) error {
	it.closed = true
	return nil
}

func countDistinctContexts(ctxs []context.Context) int {
	seen := make(map[context.Context]bool)
	for _, c := range ctxs {
		seen[c] = true
	}
	return len(seen)
}

func TestScopedCursorContexts(t *testing.T) {
	opts, _, err := config.Parse([]string{"--nodb"})
	if err != nil {
		t.Fatalf("config.Parse: %v", err)
	}
	sess, err := client.Connect(context.Background(), opts)
	if err != nil {
		t.Fatalf("client.Connect: %v", err)
	}

	// 1. ShellCursor.NextBatch uses a single scoped context across the whole batch + lookahead.
	t.Run("shell_cursor_next_batch_single_ctx", func(t *testing.T) {
		var buf bytes.Buffer
		eng := New(sess, output.New(&buf, "", false))
		defer eng.Close()

		iter := &ctxTrackingIterator{docs: makeTestDocs(25)}
		cur := newFindCursor(eng, "test", "users", bson.D{}, nil)
		cur.opened = true
		cur.live.iter = iter

		batch1, more, err := cur.NextBatch()
		if err != nil || len(batch1) != 20 || !more {
			t.Fatalf("NextBatch #1: len=%d more=%v err=%v", len(batch1), more, err)
		}
		if got := countDistinctContexts(iter.seenCtxs); got != 1 {
			t.Fatalf("expected 1 scoped context across 20-doc batch + lookahead (%d Next calls), got %d distinct contexts", len(iter.seenCtxs), got)
		}

		batch2, more2, err := cur.NextBatch()
		if err != nil || len(batch2) != 5 || more2 {
			t.Fatalf("NextBatch #2: len=%d more=%v err=%v", len(batch2), more2, err)
		}
		if got := countDistinctContexts(iter.seenCtxs); got != 2 {
			t.Fatalf("expected exactly 2 distinct contexts across 2 batches, got %d", got)
		}
	})

	// 2. ShellCursor JS toArray(), forEach(), map() each use a single context across all docs.
	t.Run("shell_cursor_js_loops_single_ctx", func(t *testing.T) {
		var buf bytes.Buffer
		eng := New(sess, output.New(&buf, "", false))
		defer eng.Close()

		for _, tc := range []struct {
			name string
			code string
		}{
			{"toArray", `cur.toArray().length`},
			{"forEach", `let n = 0; cur.forEach(d => { n++; }); n`},
			{"map", `cur.map(d => d._id).length`},
		} {
			t.Run(tc.name, func(t *testing.T) {
				iter := &ctxTrackingIterator{docs: makeTestDocs(50)}
				cur := newFindCursor(eng, "test", "users", bson.D{}, nil)
				cur.opened = true
				cur.live.iter = iter
				_ = eng.vm.Set("cur", cur.toJSObject(eng.vm))

				buf.Reset()
				if _, err := eng.Eval(tc.code); err != nil {
					t.Fatalf("Eval(%s): %v", tc.code, err)
				}
				if strings.TrimSpace(buf.String()) != "50" {
					t.Fatalf("expected 50, got %q", buf.String())
				}
				if got := countDistinctContexts(iter.seenCtxs); got != 1 {
					t.Fatalf("%s expected 1 scoped context across 50 docs, got %d", tc.name, got)
				}
			})
		}
	})

	// 3. ShellCursor preserves maxTimeMS timeout wrapping and CancelActiveOp mid-batch.
	t.Run("shell_cursor_maxTimeMS_and_cancel", func(t *testing.T) {
		var buf bytes.Buffer
		eng := New(sess, output.New(&buf, "", false))
		defer eng.Close()

		ms := int64(250)
		iterTimeout := &ctxTrackingIterator{docs: makeTestDocs(10), deadlineAt: 4}
		curTimeout := newFindCursor(eng, "test", "users", bson.D{}, nil)
		curTimeout.maxTimeMS = &ms
		curTimeout.opened = true
		curTimeout.live.iter = iterTimeout
		if _, _, err := curTimeout.NextBatch(); err == nil || !strings.Contains(err.Error(), "operation exceeded time limit (250ms)") {
			t.Fatalf("expected wrapped maxTimeMS timeout error, got %v", err)
		}

		iterCancel := &ctxTrackingIterator{
			docs: makeTestDocs(10),
			onNext: func(callNum int, _ context.Context) {
				if callNum == 3 {
					sess.CancelActiveOp()
				}
			},
		}
		curCancel := newFindCursor(eng, "test", "users", bson.D{}, nil)
		curCancel.maxTimeMS = &ms
		curCancel.opened = true
		curCancel.live.iter = iterCancel
		if _, _, err := curCancel.NextBatch(); err == nil || !strings.Contains(err.Error(), context.Canceled.Error()) {
			t.Fatalf("expected context.Canceled from CancelActiveOp, got %v", err)
		}
	})

	// 4. SQLCursor.NextPage uses 1 context per page; writeSQLStream uses 1 context per export and respects CancelActiveOp.
	t.Run("sql_cursor_page_and_stream_single_ctx", func(t *testing.T) {
		var buf bytes.Buffer
		eng := New(sess, output.New(&buf, "", false))
		defer eng.Close()

		pageIter := &ctxTrackingIterator{docs: makeTestDocs(60)}
		scPage := newSQLCursor(eng, pageIter, []string{"_id", "label"}, "table", 25, 0, nil, nil)
		docs, _, _, more, _, err := scPage.NextPage()
		if err != nil || len(docs) != 25 || !more {
			t.Fatalf("NextPage: len=%d more=%v err=%v", len(docs), more, err)
		}
		if got := countDistinctContexts(pageIter.seenCtxs); got != 1 {
			t.Fatalf("NextPage expected 1 context across 25 rows + lookahead, got %d", got)
		}
		scPage.Close()

		streamIter := &ctxTrackingIterator{docs: makeTestDocs(200)}
		eng.sqlFormat = "csv"
		scStream := newSQLCursor(eng, streamIter, []string{"_id", "label"}, "csv", 50, 0, nil, nil)
		if err := eng.streamSQLCursor(scStream); err != nil {
			t.Fatalf("streamSQLCursor(csv): %v", err)
		}
		if got := countDistinctContexts(streamIter.seenCtxs); got != 1 {
			t.Fatalf("writeSQLStream(csv) expected 1 context across 200 rows, got %d", got)
		}

		// Non-interactive table chunking uses 1 context per chunk.
		buf.Reset()
		eng.sqlFormat = "table"
		tblIter := &ctxTrackingIterator{docs: makeTestDocs(150)}
		scTbl := newSQLCursor(eng, tblIter, []string{"_id", "label"}, "table", 50, 0, nil, nil)
		if err := eng.streamSQLCursor(scTbl); err != nil {
			t.Fatalf("streamSQLCursor(table): %v", err)
		}
		if got := countDistinctContexts(tblIter.seenCtxs); got != 1 {
			t.Fatalf("non-interactive table stream expected 1 context for 150-row chunk, got %d", got)
		}

		// CancelActiveOp cancels writeSQLStream mid-stream.
		cancelIter := &ctxTrackingIterator{
			docs: makeTestDocs(100),
			onNext: func(callNum int, _ context.Context) {
				if callNum == 10 {
					sess.CancelActiveOp()
				}
			},
		}
		eng.sqlFormat = "json"
		scCancel := newSQLCursor(eng, cancelIter, []string{"_id", "label"}, "json", 50, 0, nil, nil)
		if err := eng.streamSQLCursor(scCancel); err == nil || !strings.Contains(err.Error(), context.Canceled.Error()) {
			t.Fatalf("expected context.Canceled from writeSQLStream, got %v", err)
		}
	})
}

func TestDBDynamicCollectionCacheAndBuiltins(t *testing.T) {
	opts, _, err := config.Parse([]string{"--nodb"})
	if err != nil {
		t.Fatalf("config.Parse: %v", err)
	}
	sess, err := client.Connect(context.Background(), opts)
	if err != nil {
		t.Fatalf("client.Connect: %v", err)
	}
	var buf bytes.Buffer
	eng := New(sess, output.New(&buf, "", false))
	defer eng.Close()

	// 1. Repeated property access & getCollection return the exact same cached JS object.
	if _, err := eng.Eval(`
		const u1 = db.users;
		const u2 = db.users;
		const u3 = db.getCollection("users");
		if (u1 !== u2 || u1 !== u3) { throw new Error("collection object not cached"); }
		if (u1.getName() !== "users" || u1.getFullName() !== "test.users") { throw new Error("unexpected collection name"); }
	`); err != nil {
		t.Fatalf("collection cache identity check failed: %v", err)
	}

	// 2. Cache is scoped by (dbName, collName) across `use` and `getSiblingDB`.
	if _, err := eng.Eval(`use otherdb`); err != nil {
		t.Fatalf("use otherdb: %v", err)
	}
	if _, err := eng.Eval(`
		const otherUsers = db.users;
		const sibUsers = db.getSiblingDB("otherdb").users;
		const origUsers = db.getSiblingDB("test").users;
		if (otherUsers !== sibUsers) { throw new Error("siblingDB did not share cache"); }
		if (otherUsers === origUsers) { throw new Error("different databases collided in cache"); }
		if (otherUsers.getFullName() !== "otherdb.users") { throw new Error("wrong dbName: " + otherUsers.getFullName()); }
		if (origUsers.getFullName() !== "test.users") { throw new Error("wrong orig dbName: " + origUsers.getFullName()); }
	`); err != nil {
		t.Fatalf("multi-db cache scoping check failed: %v", err)
	}

	// 3. JS built-in / prototype properties must not synthesize collection objects or pollute collCache.
	cacheBefore := len(eng.collCache)
	if _, err := eng.Eval(`
		if (typeof db.toJSON !== "undefined") { throw new Error("db.toJSON should be undefined"); }
		if (typeof db.then !== "undefined") { throw new Error("db.then should be undefined"); }
		if (db.valueOf() !== db) { throw new Error("db.valueOf() should return db"); }
		if (db.constructor !== Object) { throw new Error("db.constructor should be Object"); }
		if (!db.hasOwnProperty("getName")) { throw new Error("db.hasOwnProperty('getName') should be true"); }
		if (db.toString() !== "otherdb") { throw new Error("db.toString() mismatch"); }
	`); err != nil {
		t.Fatalf("JS built-in/prototype property check failed: %v", err)
	}
	if len(eng.collCache) != cacheBefore {
		t.Fatalf("JS built-in property lookups polluted collCache: before=%d after=%d", cacheBefore, len(eng.collCache))
	}

	// 4. Explicit getCollection("toJSON") still works as an escape hatch, and collectionWrapper methods work.
	if _, err := eng.Eval(`
		const c = db.getCollection("toJSON");
		if (c.getName() !== "toJSON" || c.getFullName() !== "otherdb.toJSON") { throw new Error("getCollection escape hatch failed"); }
	`); err != nil {
		t.Fatalf("getCollection escape hatch failed: %v", err)
	}
	if _, err := eng.Eval(`db.users.insertOne()`); err == nil || !strings.Contains(err.Error(), "insertOne requires a document") {
		t.Fatalf("expected TypeError from collectionWrapper.insertOne(), got %v", err)
	}
	if _, err := eng.Eval(`db.users.findOne()`); err == nil || !strings.Contains(err.Error(), "not connected") {
		t.Fatalf("expected not-connected error from collectionWrapper.findOne(), got %v", err)
	}
}

func TestEngineOutputAndErrOutDecoupling(t *testing.T) {
	opts, _, err := config.Parse([]string{"--nodb"})
	if err != nil {
		t.Fatalf("config.Parse: %v", err)
	}
	sess, err := client.Connect(context.Background(), opts)
	if err != nil {
		t.Fatalf("client.Connect: %v", err)
	}

	// 1. \out redirection must NOT mutate caller's formatter.Out or formatter.Color.
	var consoleBuf bytes.Buffer
	var errBuf bytes.Buffer
	formatter := output.New(&consoleBuf, "", true)
	eng := New(sess, formatter)
	defer eng.Close()
	eng.SetErrOut(&errBuf)

	outPath := filepath.Join(t.TempDir(), "decoupled.txt")
	if _, err := eng.Eval(`\out ` + outPath); err != nil {
		t.Fatalf("Eval(\\out): %v", err)
	}
	if formatter.Out != &consoleBuf || !formatter.Color {
		t.Fatalf("caller's formatter was mutated during \\out: OutMatch=%v Color=%v", formatter.Out == &consoleBuf, formatter.Color)
	}
	if _, err := eng.Eval(`({k: "v"})`); err != nil {
		t.Fatalf("Eval(object during \\out): %v", err)
	}
	if _, err := eng.Eval(`\out`); err != nil {
		t.Fatalf("Eval(\\out restore): %v", err)
	}
	exported, err := os.ReadFile(outPath)
	if err != nil {
		t.Fatalf("ReadFile: %v", err)
	}
	if strings.Contains(string(exported), "\x1b[") || !strings.Contains(string(exported), "k: 'v'") {
		t.Fatalf("unexpected file output during \\out: %q", string(exported))
	}

	// 2. Structured SQL modes route plan warnings, truncation warnings, and slow-query warnings to errOut.
	consoleBuf.Reset()
	errBuf.Reset()
	if _, err := eng.Eval(`\format json`); err != nil {
		t.Fatalf("Eval(\\format json): %v", err)
	}
	consoleBuf.Reset()
	errBuf.Reset()
	if _, err := eng.Eval(`EXPLAIN SELECT * FROM orders WHERE _id = '6b0e8c12dfabe30baed00c78'`); err != nil {
		t.Fatalf("EXPLAIN with ObjectId warning: %v", err)
	}
	if strings.Contains(consoleBuf.String(), "Warning:") {
		t.Fatalf("plan warning leaked to stdout in json mode:\n%s", consoleBuf.String())
	}
	if !strings.Contains(errBuf.String(), "Warning: auto-converted 24-char hex string") {
		t.Fatalf("expected plan warning on injected errOut, got:\n%s", errBuf.String())
	}

	// Truncation warning routed to errOut in csv mode.
	consoleBuf.Reset()
	errBuf.Reset()
	eng.sqlFormat = "csv"
	iter := &sliceDocIterator{docs: makeTestDocs(4)}
	sc := newSQLCursor(eng, iter, []string{"_id", "label"}, "csv", 50, 2, nil, nil)
	if err := eng.streamSQLCursor(sc); err != nil {
		t.Fatalf("streamSQLCursor(csv truncated): %v", err)
	}
	if strings.Contains(consoleBuf.String(), "Warning:") {
		t.Fatalf("truncation warning leaked to CSV stdout:\n%s", consoleBuf.String())
	}
	if !strings.Contains(errBuf.String(), "Warning: result truncated at 2 rows") {
		t.Fatalf("expected truncation warning on injected errOut, got:\n%s", errBuf.String())
	}

	// Slow query warning routed to errOut in structured SQL mode.
	consoleBuf.Reset()
	errBuf.Reset()
	eng.SetSlowThreshold(1 * time.Nanosecond)
	if _, err := eng.Eval(`print("ok")`); err != nil {
		t.Fatalf("Eval(print slow): %v", err)
	}
	if strings.Contains(consoleBuf.String(), "Warning: slow query") {
		t.Fatalf("slow query warning leaked to stdout in structured mode:\n%s", consoleBuf.String())
	}
	if !strings.Contains(errBuf.String(), "Warning: slow query (") {
		t.Fatalf("expected slow query warning on injected errOut, got:\n%s", errBuf.String())
	}
}

func TestCursorTrackingCloseAndEngineClose(t *testing.T) {
	opts, _, err := config.Parse([]string{"--nodb"})
	if err != nil {
		t.Fatalf("config.Parse: %v", err)
	}
	sess, err := client.Connect(context.Background(), opts)
	if err != nil {
		t.Fatalf("client.Connect: %v", err)
	}
	var buf bytes.Buffer
	eng := New(sess, output.New(&buf, "", false))

	// 1. JS cursor.close() and cursor.isClosed() release underlying iterator and untrack cursor.
	iter1 := &sliceDocIterator{docs: makeTestDocs(5)}
	cur1 := newFindCursor(eng, "test", "users", bson.D{}, nil)
	cur1.opened = true
	cur1.live.iter = iter1
	_ = eng.vm.Set("c1", cur1.toJSObject(eng.vm))

	if _, err := eng.Eval(`
		if (c1.isClosed()) { throw new Error("c1 should start open"); }
		c1.next();
		c1.close();
		if (!c1.isClosed()) { throw new Error("c1 should be closed after close()"); }
		if (c1.hasNext()) { throw new Error("closed cursor should not have next"); }
	`); err != nil {
		t.Fatalf("cursor.close()/isClosed() check failed: %v", err)
	}
	if !iter1.closed {
		t.Fatal("expected underlying iterator to be closed by JS close()")
	}
	if _, tracked := eng.openCursors[cur1]; tracked {
		t.Fatal("expected closed cursor to be untracked from eng.openCursors")
	}

	// 2. Drained cursor automatically untracks itself on exhaustion.
	iter2 := &sliceDocIterator{docs: makeTestDocs(2)}
	cur2 := newFindCursor(eng, "test", "users", bson.D{}, nil)
	cur2.opened = true
	cur2.live.iter = iter2
	_ = eng.vm.Set("c2", cur2.toJSObject(eng.vm))
	if _, err := eng.Eval(`c2.toArray(); if (!c2.isClosed()) { throw new Error("drained cursor should report closed"); }`); err != nil {
		t.Fatalf("drained cursor check failed: %v", err)
	}
	if _, tracked := eng.openCursors[cur2]; tracked {
		t.Fatal("expected exhausted cursor to be untracked from eng.openCursors")
	}

	// 3. Undrained JS cursor is closed by Engine.Close(), and collCache is cleared.
	if _, err := eng.Eval(`db.users.getName()`); err != nil {
		t.Fatalf("populate collCache: %v", err)
	}
	if len(eng.collCache) == 0 {
		t.Fatal("expected collCache to be populated")
	}
	iter3 := &sliceDocIterator{docs: makeTestDocs(10)}
	cur3 := newFindCursor(eng, "test", "users", bson.D{}, nil)
	cur3.opened = true
	cur3.live.iter = iter3
	_ = eng.vm.Set("c3", cur3.toJSObject(eng.vm))
	if _, err := eng.Eval(`c3.next()`); err != nil {
		t.Fatalf("c3.next(): %v", err)
	}
	if iter3.closed {
		t.Fatal("expected c3 to remain open before Engine.Close()")
	}

	if err := eng.Close(); err != nil {
		t.Fatalf("Engine.Close(): %v", err)
	}
	if !iter3.closed || !cur3.IsClosed() {
		t.Fatal("expected Engine.Close() to close tracked undrained JS cursor")
	}
	if len(eng.openCursors) != 0 {
		t.Fatalf("expected openCursors empty after Close(), got %d", len(eng.openCursors))
	}
	if len(eng.collCache) != 0 {
		t.Fatalf("expected collCache cleared after Close(), got %d", len(eng.collCache))
	}
}

func TestCircularJSObjectSafeInEngine(t *testing.T) {
	opts, _, err := config.Parse([]string{"--nodb"})
	if err != nil {
		t.Fatalf("config.Parse: %v", err)
	}
	sess, err := client.Connect(context.Background(), opts)
	if err != nil {
		t.Fatalf("client.Connect: %v", err)
	}
	var buf bytes.Buffer
	eng := New(sess, output.New(&buf, "", false))
	defer eng.Close()

	// Returning a circular JS object to REPL printer must return an error, not panic.
	if _, err := eng.Eval(`var cyc = { a: 1 }; cyc.self = cyc; cyc`); err == nil || !strings.Contains(err.Error(), "circular reference") {
		t.Fatalf("expected circular reference error from Eval, got %v", err)
	}

	// printjson and collection methods throw catchable JS TypeErrors on circular input.
	if _, err := eng.Eval(`
		var caught = 0;
		try { printjson(cyc); } catch (e) { if (String(e).indexOf("circular") >= 0) caught++; }
		try { db.users.find(cyc); } catch (e) { if (String(e).indexOf("circular") >= 0) caught++; }
		try { db.users.aggregate([cyc]); } catch (e) { if (String(e).indexOf("circular") >= 0) caught++; }
		if (caught !== 3) { throw new Error("expected 3 caught circular errors, got " + caught); }
	`); err != nil {
		t.Fatalf("JS circular error catch test failed: %v", err)
	}
}

func TestCollStatsFlattenAndIndexHelpers(t *testing.T) {
	// 1. flattenCollStats flattens nested storageStats from $collStats while keeping ns/ok.
	raw := bson.D{
		{Key: "ns", Value: "app.orders"},
		{Key: "host", Value: "localhost:27017"},
		{Key: "storageStats", Value: bson.D{
			{Key: "size", Value: int64(512)},
			{Key: "storageSize", Value: int64(4096)},
			{Key: "totalIndexSize", Value: int64(8192)},
			{Key: "totalSize", Value: int64(12288)},
			{Key: "capped", Value: false},
		}},
	}
	flat := flattenCollStats(raw)
	if docField(flat, "ns") != "app.orders" ||
		docField(flat, "size") != int64(512) ||
		docField(flat, "storageSize") != int64(4096) ||
		docField(flat, "totalIndexSize") != int64(8192) ||
		docField(flat, "totalSize") != int64(12288) ||
		docField(flat, "capped") != false ||
		docField(flat, "ok") != int32(1) {
		t.Fatalf("unexpected flattened collStats: %#v", flat)
	}

	// 2. applyIndexOpts accepts int32, int64, and float64 expireAfterSeconds (and ignores out-of-range values).
	for _, tc := range []struct {
		val  any
		want int32
	}{
		{int32(60), 60},
		{int64(3600), 3600},
		{float64(7200), 7200},
	} {
		ib := options.Index()
		applyIndexOpts(ib, bson.D{{Key: "expireAfterSeconds", Value: tc.val}})
		var resolved options.IndexOptions
		for _, fn := range ib.List() {
			if err := fn(&resolved); err != nil {
				t.Fatalf("apply index opt (%T): %v", tc.val, err)
			}
		}
		if resolved.ExpireAfterSeconds == nil || *resolved.ExpireAfterSeconds != tc.want {
			t.Fatalf("expireAfterSeconds(%T=%v) = %v, want %d", tc.val, tc.val, resolved.ExpireAfterSeconds, tc.want)
		}
	}
	ibOverflow := options.Index()
	applyIndexOpts(ibOverflow, bson.D{{Key: "expireAfterSeconds", Value: int64(1 << 40)}})
	var resolvedOverflow options.IndexOptions
	for _, fn := range ibOverflow.List() {
		_ = fn(&resolvedOverflow)
	}
	if resolvedOverflow.ExpireAfterSeconds != nil {
		t.Fatalf("expected out-of-range expireAfterSeconds to be ignored, got %d", *resolvedOverflow.ExpireAfterSeconds)
	}

	// 3. parseDropIndexArg accepts string index names and key-spec documents.
	opts, _, _ := config.Parse([]string{"--nodb"})
	sess, _ := client.Connect(context.Background(), opts)
	eng := New(sess, output.New(&bytes.Buffer{}, "", false))
	defer eng.Close()

	strArg, _ := eng.vm.RunString(`"idx_email"`)
	name, spec, err := parseDropIndexArg(eng.vm, strArg)
	if err != nil || name != "idx_email" || len(spec) != 0 {
		t.Fatalf("parseDropIndexArg(string) = (%q, %#v, %v)", name, spec, err)
	}

	docArg, _ := eng.vm.RunString(`({ email: 1, createdAt: -1 })`)
	name, spec, err = parseDropIndexArg(eng.vm, docArg)
	if err != nil || name != "" || len(spec) != 2 || spec[0].Key != "email" || spec[1].Key != "createdAt" {
		t.Fatalf("parseDropIndexArg(doc) = (%q, %#v, %v)", name, spec, err)
	}

	emptyDocArg, _ := eng.vm.RunString(`({})`)
	if _, _, err := parseDropIndexArg(eng.vm, emptyDocArg); err == nil {
		t.Fatal("expected error for empty dropIndex key spec")
	}

	// 4. flattenCollStats fills consistent zero defaults when storageStats is absent/partial,
	// and defaultCollStats builds a canonical zero-value stats doc for nonexistent namespaces.
	partial := flattenCollStats(bson.D{
		{Key: "ns", Value: "app.empty"},
		{Key: "storageStats", Value: bson.D{
			{Key: "storageSize", Value: int64(4096)},
			{Key: "totalIndexSize", Value: int64(2048)},
		}},
	})
	if docField(partial, "size") != int64(0) ||
		docField(partial, "count") != int64(0) ||
		docField(partial, "storageSize") != int64(4096) ||
		docField(partial, "totalIndexSize") != int64(2048) ||
		docField(partial, "totalSize") != int64(6144) ||
		docField(partial, "capped") != false ||
		docField(partial, "nindexes") != int64(0) ||
		docField(partial, "ok") != int32(1) {
		t.Fatalf("unexpected partial flattened collStats: %#v", partial)
	}
	if idxSizes, ok := docField(partial, "indexSizes").(bson.D); !ok || len(idxSizes) != 0 {
		t.Fatalf("expected empty bson.D indexSizes default, got %#v", docField(partial, "indexSizes"))
	}

	missing := defaultCollStats("app.nonexistent")
	if docField(missing, "ns") != "app.nonexistent" ||
		docField(missing, "size") != int64(0) ||
		docField(missing, "count") != int64(0) ||
		docField(missing, "storageSize") != int64(0) ||
		docField(missing, "totalIndexSize") != int64(0) ||
		docField(missing, "totalSize") != int64(0) ||
		docField(missing, "capped") != false ||
		docField(missing, "nindexes") != int64(0) ||
		docField(missing, "ok") != int32(1) {
		t.Fatalf("unexpected defaultCollStats: %#v", missing)
	}

	// 5. isNamespaceNotFound detects MongoDB NamespaceNotFound errors (code 26 / name) including wrapped ones.
	if !isNamespaceNotFound(mongo.CommandError{Code: 26, Message: "ns not found"}) {
		t.Fatal("expected code 26 CommandError to be detected as NamespaceNotFound")
	}
	if !isNamespaceNotFound(mongo.CommandError{Name: "NamespaceNotFound"}) {
		t.Fatal("expected Name=NamespaceNotFound CommandError to be detected")
	}
	if !isNamespaceNotFound(fmt.Errorf("aggregate failed: %w", mongo.CommandError{Code: 26})) {
		t.Fatal("expected wrapped code 26 CommandError to be detected")
	}
	if isNamespaceNotFound(mongo.CommandError{Code: 13, Name: "Unauthorized"}) {
		t.Fatal("Unauthorized must not be treated as NamespaceNotFound")
	}
	if isNamespaceNotFound(errors.New("network timeout")) || isNamespaceNotFound(nil) {
		t.Fatal("non-NamespaceNotFound error must return false")
	}
}

type fakeUpsertColl struct {
	updateCalls int
	insertCalls int
	updateFn    func(call int, filter any, update any, opts ...options.Lister[options.UpdateOneOptions]) (*mongo.UpdateResult, error)
	insertFn    func(call int, doc any) (*mongo.InsertOneResult, error)
}

func (f *fakeUpsertColl) UpdateOne(_ context.Context, filter any, update any, opts ...options.Lister[options.UpdateOneOptions]) (*mongo.UpdateResult, error) {
	f.updateCalls++
	return f.updateFn(f.updateCalls, filter, update, opts...)
}

func (f *fakeUpsertColl) InsertOne(_ context.Context, doc any, _ ...options.Lister[options.InsertOneOptions]) (*mongo.InsertOneResult, error) {
	f.insertCalls++
	return f.insertFn(f.insertCalls, doc)
}

func TestExecuteSingleUpsertDuplicateKeyHandling(t *testing.T) {
	dupEmailErr := mongo.WriteException{
		WriteErrors: mongo.WriteErrors{{Code: 11000, Message: "E11000 duplicate key error index: db.users.$email_1 dup key: { email: \"a@b.com\" }"}},
	}
	dupIDErr := mongo.WriteException{
		WriteErrors: mongo.WriteErrors{{Code: 11000, Message: "E11000 duplicate key error index: db.users.$_id_ dup key: { _id: 1 }"}},
	}
	op := sql.UpsertOp{
		Filter:    bson.D{{Key: "_id", Value: int64(2)}},
		Update:    bson.D{{Key: "$set", Value: bson.D{{Key: "email", Value: "a@b.com"}}}},
		InsertDoc: bson.D{{Key: "_id", Value: int64(2)}, {Key: "email", Value: "a@b.com"}},
	}

	t.Run("other unique index conflict returns original duplicate key error", func(t *testing.T) {
		coll := &fakeUpsertColl{
			updateFn: func(call int, _ any, _ any, _ ...options.Lister[options.UpdateOneOptions]) (*mongo.UpdateResult, error) {
				// Both initial update and retry update match 0 docs because _id=2 doesn't exist;
				// the duplicate key came from unique index on email.
				return &mongo.UpdateResult{Acknowledged: true, MatchedCount: 0}, nil
			},
			insertFn: func(_ int, _ any) (*mongo.InsertOneResult, error) {
				return nil, dupEmailErr
			},
		}
		res, err := executeSingleUpsert(context.Background(), coll, op)
		if res != nil || err == nil || !mongo.IsDuplicateKeyError(err) || err.Error() != dupEmailErr.Error() {
			t.Fatalf("expected original dupEmailErr, got res=%#v err=%v", res, err)
		}
		if coll.updateCalls != 2 || coll.insertCalls != 1 {
			t.Fatalf("unexpected call counts: updates=%d inserts=%d", coll.updateCalls, coll.insertCalls)
		}
	})

	t.Run("composite conflict target (_id, slug) duplicate _id returns original error", func(t *testing.T) {
		compOp := sql.UpsertOp{
			Filter:    bson.D{{Key: "_id", Value: int64(1)}, {Key: "slug", Value: "new-slug"}},
			Update:    bson.D{{Key: "$set", Value: bson.D{{Key: "name", Value: "updated"}}}},
			InsertDoc: bson.D{{Key: "_id", Value: int64(1)}, {Key: "slug", Value: "new-slug"}, {Key: "name", Value: "updated"}},
		}
		coll := &fakeUpsertColl{
			updateFn: func(_ int, _ any, _ any, _ ...options.Lister[options.UpdateOneOptions]) (*mongo.UpdateResult, error) {
				return &mongo.UpdateResult{Acknowledged: true, MatchedCount: 0}, nil
			},
			insertFn: func(_ int, _ any) (*mongo.InsertOneResult, error) {
				return nil, dupIDErr
			},
		}
		res, err := executeSingleUpsert(context.Background(), coll, compOp)
		if res != nil || err == nil || !mongo.IsDuplicateKeyError(err) || err.Error() != dupIDErr.Error() {
			t.Fatalf("expected original dupIDErr for composite conflict target mismatch, got res=%#v err=%v", res, err)
		}
	})

	t.Run("concurrent race on target _id converges when retry matches", func(t *testing.T) {
		coll := &fakeUpsertColl{
			updateFn: func(call int, _ any, _ any, _ ...options.Lister[options.UpdateOneOptions]) (*mongo.UpdateResult, error) {
				if call == 1 {
					return &mongo.UpdateResult{Acknowledged: true, MatchedCount: 0}, nil
				}
				return &mongo.UpdateResult{Acknowledged: true, MatchedCount: 1, ModifiedCount: 1}, nil
			},
			insertFn: func(_ int, _ any) (*mongo.InsertOneResult, error) {
				return nil, dupIDErr
			},
		}
		res, err := executeSingleUpsert(context.Background(), coll, op)
		if err != nil || res == nil || res.MatchedCount != 1 || res.ModifiedCount != 1 {
			t.Fatalf("expected converged retry result, got res=%#v err=%v", res, err)
		}
	})

	t.Run("retry update error is propagated", func(t *testing.T) {
		retryBoom := errors.New("write concern failed")
		coll := &fakeUpsertColl{
			updateFn: func(call int, _ any, _ any, _ ...options.Lister[options.UpdateOneOptions]) (*mongo.UpdateResult, error) {
				if call == 1 {
					return &mongo.UpdateResult{Acknowledged: true, MatchedCount: 0}, nil
				}
				return nil, retryBoom
			},
			insertFn: func(_ int, _ any) (*mongo.InsertOneResult, error) {
				return nil, dupIDErr
			},
		}
		res, err := executeSingleUpsert(context.Background(), coll, op)
		if res != nil || !errors.Is(err, retryBoom) {
			t.Fatalf("expected retryBoom, got res=%#v err=%v", res, err)
		}
	})

	t.Run("fresh insert synthesizes upserted result", func(t *testing.T) {
		coll := &fakeUpsertColl{
			updateFn: func(_ int, _ any, _ any, _ ...options.Lister[options.UpdateOneOptions]) (*mongo.UpdateResult, error) {
				return &mongo.UpdateResult{Acknowledged: true, MatchedCount: 0}, nil
			},
			insertFn: func(_ int, _ any) (*mongo.InsertOneResult, error) {
				return &mongo.InsertOneResult{Acknowledged: true, InsertedID: int64(2)}, nil
			},
		}
		res, err := executeSingleUpsert(context.Background(), coll, op)
		if err != nil || res == nil || res.UpsertedCount != 1 || res.UpsertedID != int64(2) {
			t.Fatalf("expected upserted result, got res=%#v err=%v", res, err)
		}
	})
}

func newNoDBHardeningEngine(t *testing.T) (*Engine, *bytes.Buffer) {
	t.Helper()
	opts, _, err := config.Parse([]string{"--nodb"})
	if err != nil {
		t.Fatalf("config.Parse: %v", err)
	}
	sess, err := client.Connect(context.Background(), opts)
	if err != nil {
		t.Fatalf("client.Connect: %v", err)
	}
	var buf bytes.Buffer
	return New(sess, output.New(&buf, "", false)), &buf
}

func TestInterruptJSWhileLoop(t *testing.T) {
	eng, buf := newNoDBHardeningEngine(t)

	done := make(chan error, 1)
	go func() {
		_, err := eng.Eval("while (true) {}")
		done <- err
	}()

	deadline := time.Now().Add(2 * time.Second)
	for !eng.InterruptJS() {
		if time.Now().After(deadline) {
			t.Fatal("timed out waiting for JS execution to become interruptible")
		}
		time.Sleep(5 * time.Millisecond)
	}

	select {
	case err := <-done:
		if err == nil {
			t.Fatal("expected error when interrupting infinite loop, got nil")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("infinite JS loop did not terminate after InterruptJS")
	}

	// Engine must recover cleanly for subsequent evaluations.
	buf.Reset()
	if _, err := eng.Eval("1 + 2"); err != nil {
		t.Fatalf("subsequent Eval failed after interrupt: %v", err)
	}
	if !strings.Contains(buf.String(), "3") {
		t.Fatalf("expected 3 in output, got %q", buf.String())
	}
}

func TestInterruptJSSleep(t *testing.T) {
	eng, buf := newNoDBHardeningEngine(t)

	start := time.Now()
	done := make(chan error, 1)
	go func() {
		_, err := eng.Eval("sleep(60000)")
		done <- err
	}()

	deadline := time.Now().Add(2 * time.Second)
	for !eng.InterruptJS() {
		if time.Now().After(deadline) {
			t.Fatal("timed out waiting for sleep() to become interruptible")
		}
		time.Sleep(5 * time.Millisecond)
	}

	select {
	case err := <-done:
		if err == nil {
			t.Fatal("expected error when interrupting sleep(), got nil")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("sleep() did not terminate after InterruptJS")
	}

	if elapsed := time.Since(start); elapsed > 2*time.Second {
		t.Fatalf("sleep() took too long to interrupt: %v", elapsed)
	}

	buf.Reset()
	if _, err := eng.Eval("40 + 2"); err != nil {
		t.Fatalf("subsequent Eval failed after sleep interrupt: %v", err)
	}
	if !strings.Contains(buf.String(), "42") {
		t.Fatalf("expected 42 in output, got %q", buf.String())
	}
}

func TestJSCallStackLimit(t *testing.T) {
	eng, _ := newNoDBHardeningEngine(t)
	_, err := eng.Eval("(function f() { return f(); })()")
	if err == nil {
		t.Fatal("expected stack overflow error, got nil")
	}
}

func TestReadBoundedFileLimits(t *testing.T) {
	dir := t.TempDir()
	small := filepath.Join(dir, "small.txt")
	if err := os.WriteFile(small, []byte("hello"), 0o600); err != nil {
		t.Fatal(err)
	}
	data, err := readBoundedFile(small, 10)
	if err != nil {
		t.Fatalf("unexpected error reading small file: %v", err)
	}
	if string(data) != "hello" {
		t.Fatalf("expected 'hello', got %q", string(data))
	}

	if _, err := readBoundedFile(small, 3); err == nil || !strings.Contains(err.Error(), "exceeds maximum allowed size") {
		t.Fatalf("expected size limit error, got %v", err)
	}

	// Directory is not a regular file.
	if _, err := readBoundedFile(dir, 1024); err == nil || !strings.Contains(err.Error(), "not a regular file") {
		t.Fatalf("expected non-regular file error for directory, got %v", err)
	}

	if runtime.GOOS != "windows" {
		if _, err := readBoundedFile("/dev/zero", 1024); err == nil || !strings.Contains(err.Error(), "not a regular file") {
			t.Fatalf("expected non-regular file error for /dev/zero, got %v", err)
		}
	}
}

func TestLoadRecursionDepthLimit(t *testing.T) {
	eng, _ := newNoDBHardeningEngine(t)
	dir := t.TempDir()
	self := filepath.Join(dir, "self.js")
	script := "load(" + `"` + filepath.ToSlash(self) + `"` + ");\n"
	if err := os.WriteFile(self, []byte(script), 0o600); err != nil {
		t.Fatal(err)
	}
	err := eng.EvalFile(self)
	if err == nil || !strings.Contains(err.Error(), "maximum nesting depth") {
		t.Fatalf("expected maximum nesting depth error, got %v", err)
	}
}
