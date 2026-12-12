package engine

import (
	"bytes"
	"context"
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
