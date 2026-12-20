package main

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/mongo/options"

	"github.com/wgzhao/mongo-go/internal/client"
	"github.com/wgzhao/mongo-go/internal/config"
	"github.com/wgzhao/mongo-go/internal/engine"
)

func fakeCLIConnectSession(t *testing.T, opts *config.Options) *client.Session {
	t.Helper()
	mc, err := mongo.Connect(options.Client().ApplyURI("mongodb://127.0.0.1:27017/?directConnection=true"))
	if err != nil {
		t.Fatalf("mongo.Connect fake: %v", err)
	}
	return client.NewSession(mc, opts)
}

func TestConnectCLINodbAndReadonlyPersistence(t *testing.T) {
	t.Run("nodb_connect", func(t *testing.T) {
		sess, eng, opts, out, errOut := newShellTestSession(t,
			"--eval", `\connect mongodb://host:27017/app; print("DB=" + db.getName())`)
		eng.SetConnector(func(ctx context.Context, o *config.Options) (*client.Session, error) {
			return fakeCLIConnectSession(t, o), nil
		})
		code := runSessionIO(sess, eng, opts, strings.NewReader(""), errOut, true, false, noopBanner,
			func(*client.Session, *engine.Engine, bool) error { return nil })
		if code != 0 {
			t.Fatalf("code = %d, stderr=%q", code, errOut.String())
		}
		if !strings.Contains(out.String(), "DB=app") || !strings.Contains(out.String(), "database: app") {
			t.Fatalf("unexpected output:\n%s", out.String())
		}
		if sess.CurrentDB() != "app" || !sess.Connected() {
			t.Fatalf("nodb \\connect did not attach session: connected=%v db=%q", sess.Connected(), sess.CurrentDB())
		}
	})

	t.Run("readonly_survives_connect", func(t *testing.T) {
		sess, eng, opts, _, errOut := newShellTestSession(t,
			"--readonly", "--eval", `\connect mongodb://host:27017/newdb; db.users.insertOne({a:1})`)
		eng.SetConnector(func(ctx context.Context, o *config.Options) (*client.Session, error) {
			return fakeCLIConnectSession(t, o), nil
		})
		code := runSessionIO(sess, eng, opts, strings.NewReader(""), errOut, true, false, noopBanner,
			func(*client.Session, *engine.Engine, bool) error { return nil })
		if code != 3 {
			t.Fatalf("code = %d, want 3; stderr=%q", code, errOut.String())
		}
		if !strings.Contains(errOut.String(), "--readonly") {
			t.Fatalf("expected readonly refusal, stderr=%q", errOut.String())
		}
	})
}

func TestConnectCLIScriptErrorsStopSubsequentStatements(t *testing.T) {
	t.Run("eval", func(t *testing.T) {
		sess, eng, opts, out, errOut := newShellTestSession(t,
			"--eval", `\connect not-a-uri; print("AFTER_SHOULD_NOT_RUN")`)
		code := runSessionIO(sess, eng, opts, strings.NewReader(""), errOut, true, false, noopBanner,
			func(*client.Session, *engine.Engine, bool) error { return nil })
		if code == 0 {
			t.Fatalf("code = 0, want non-zero; stderr=%q", errOut.String())
		}
		if !strings.Contains(errOut.String(), "Error:") {
			t.Fatalf("stderr missing error: %q", errOut.String())
		}
		if strings.Contains(out.String(), "AFTER_SHOULD_NOT_RUN") {
			t.Fatalf("statements after failed \\connect executed: %q", out.String())
		}
	})

	t.Run("shell_init_skips_repl", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "init.js")
		if err := os.WriteFile(path, []byte("\\connect http://bad;\nprint(\"AFTER_SHOULD_NOT_RUN\");\n"), 0600); err != nil {
			t.Fatalf("WriteFile: %v", err)
		}
		sess, eng, opts, out, errOut := newShellTestSession(t, "--shell", path)
		replCalled := false
		code := runSessionIO(sess, eng, opts, strings.NewReader(""), errOut, true, false, noopBanner,
			func(*client.Session, *engine.Engine, bool) error {
				replCalled = true
				return nil
			})
		if code == 0 || replCalled {
			t.Fatalf("code=%d replCalled=%v; stderr=%q", code, replCalled, errOut.String())
		}
		if strings.Contains(out.String(), "AFTER_SHOULD_NOT_RUN") {
			t.Fatalf("statements after failed init \\connect executed: %q", out.String())
		}
	})
}

func TestConnectHelpDocumentsBehavior(t *testing.T) {
	var out bytes.Buffer
	eng := newTestNoDBEngine(t, &out)
	defer eng.Close()
	for _, expr := range []string{`\?`, `\? connect`, `help("shell")`} {
		out.Reset()
		if _, err := eng.Eval(expr); err != nil {
			t.Fatalf("Eval(%q): %v", expr, err)
		}
		got := out.String()
		wants := []string{`\connect`}
		if expr == `\? connect` {
			wants = append(wants, "mongodb+srv://", "--readonly", `\out`)
		}
		for _, want := range wants {
			if !strings.Contains(got, want) {
				t.Fatalf("%s output missing %q:\n%s", expr, want, got)
			}
		}
	}
}

func TestConnectCLIInvalidURIErrorDoesNotLeakPassword(t *testing.T) {
	sess, eng, opts, out, errOut := newShellTestSession(t,
		"--eval", `\connect mongodb://alice:SuperSecret@[::1`)
	code := runSessionIO(sess, eng, opts, strings.NewReader(""), errOut, true, false, noopBanner,
		func(*client.Session, *engine.Engine, bool) error { return nil })
	if code == 0 {
		t.Fatalf("expected non-zero exit for invalid URI, stderr=%q", errOut.String())
	}
	if strings.Contains(out.String(), "SuperSecret") || strings.Contains(errOut.String(), "SuperSecret") {
		t.Fatalf("invalid URI output leaked password: stdout=%q stderr=%q", out.String(), errOut.String())
	}
	redacted := config.RedactCommand(`\connect mongodb://alice:SuperSecret@db1:27017/shop`)
	if strings.Contains(redacted, "SuperSecret") {
		t.Fatalf("history command leaked password: %q", redacted)
	}
	if redacted != `\connect mongodb://alice:***@db1:27017/shop` {
		t.Fatalf("history redaction = %q", redacted)
	}
}

func TestConnectDocumentationCoversAcceptance(t *testing.T) {
	root := filepath.Join("..", "..")
	docs := map[string][]string{
		"README.md": {
			`\connect`, "docs/guides/en/connect.md",
		},
		"README_zh.md": {
			`\connect`, "docs/guides/zh/connect.md",
		},
		"docs/guides/en/connect.md": {
			`\connect`, "mongodb+srv://", "scheme", "host:", "username", "password", "***",
			"test", "idempotent", "stderr", "Ctrl-C", `\out`, "\\watch", "连接已切换/已关闭",
			"`\\limit`", "`\\timing`", "`\\format`", "`\\pset`", "--readonly", "--dry-run", "--nodb",
			"user:***@host", "history",
		},
		"docs/guides/zh/connect.md": {
			`\connect`, "mongodb+srv://", "scheme", "host:", "username", "脱敏", "***",
			"`test`", "幂等", "stderr", "Ctrl-C", `\out`, `\watch`, "连接已切换/已关闭",
			"`\\limit`", "`\\timing`", "`\\format`", "`\\pset`", "--readonly", "--dry-run", "--nodb",
			"user:***@host", "历史",
		},
		"CHANGELOG.md": {
			`\connect`, "mongodb+srv://", "test", "stderr", "Ctrl-C", `\out`, `\watch`,
			"连接已切换/已关闭", "--readonly", "--dry-run", "--nodb", "user:***@host",
		},
		"docs/mongosh-compat.md": {
			`\connect`, "mongodb+srv://", "连接已切换/已关闭", "--readonly", "--dry-run", "--nodb", "user:***@host",
		},
	}
	for name, wants := range docs {
		b, err := os.ReadFile(filepath.Join(root, name))
		if err != nil {
			t.Fatalf("read %s: %v", name, err)
		}
		text := string(b)
		for _, want := range wants {
			if !strings.Contains(text, want) {
				t.Fatalf("%s missing %q", name, want)
			}
		}
	}
}
