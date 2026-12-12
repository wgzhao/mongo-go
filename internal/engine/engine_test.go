package engine

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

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
}
