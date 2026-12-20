package main

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"unicode"

	"go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/mongo/readpref"

	"github.com/wgzhao/mongo-go/internal/client"
	"github.com/wgzhao/mongo-go/internal/config"
	"github.com/wgzhao/mongo-go/internal/engine"
	"github.com/wgzhao/mongo-go/internal/repl"
)

func assertClientDisconnected(t *testing.T, c *mongo.Client) {
	t.Helper()
	if c == nil {
		t.Fatal("expected a driver client to check")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
	defer cancel()
	err := c.Ping(ctx, readpref.Primary())
	if err == nil {
		t.Fatal("old connection client is still usable after switch")
	}
	if ctx.Err() != nil {
		t.Fatalf("old connection client Ping blocked instead of returning disconnected error: %v", err)
	}
}

func TestShellInitConnectContinuesIntoREPL(t *testing.T) {
	dir := t.TempDir()
	initPath := filepath.Join(dir, "init.js")
	script := `\connect mongodb://bob:SecretB@hostB:27017/dbB;
\connect mongodb://carol:SecretC@hostC:27017/dbC;
print("INIT_DB=" + db.getName());`
	if err := os.WriteFile(initPath, []byte(script), 0600); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}

	sess, eng, opts, out, errOut := newShellTestSession(t, "--shell", initPath)
	opts.Quiet = false

	// Start on connection A so the init script performs A -> B -> C.
	optsA, err := config.ParseConnectURI("mongodb://startup:StartSecret@startupHost:27017/startupDB", opts)
	if err != nil {
		t.Fatalf("ParseConnectURI A: %v", err)
	}
	sessA := fakeCLIConnectSession(t, optsA)
	oldAClient := sessA.Client()
	sess.Adopt(sessA)
	genBefore := sess.Generation()

	var swappedClients []*mongo.Client
	var connectorURIs []string
	eng.SetConnector(func(ctx context.Context, o *config.Options) (*client.Session, error) {
		connectorURIs = append(connectorURIs, o.URI)
		ns := fakeCLIConnectSession(t, o)
		swappedClients = append(swappedClients, ns.Client())
		return ns, nil
	})

	var banner bytes.Buffer
	replCalls := 0
	code := runSessionIO(sess, eng, opts, strings.NewReader(""), errOut, true, false,
		func() { writeBanner(&banner, "test", opts, sess) },
		func(s *client.Session, e *engine.Engine, _ bool) error {
			replCalls++
			if !s.Connected() {
				t.Fatal("REPL session is not connected after init \\connect")
			}
			if got := s.CurrentDB(); got != "dbC" {
				t.Fatalf("REPL CurrentDB = %q, want dbC", got)
			}
			if got := s.ConnectionInfo().Host; got != "hostC:27017" {
				t.Fatalf("REPL connection host = %q, want hostC:27017", got)
			}
			if got := s.Prompt(); !strings.Contains(got, "dbC>") {
				t.Fatalf("REPL prompt = %q, want dbC>", got)
			}
			if s.Generation() <= genBefore {
				t.Fatalf("generation did not advance: before=%d after=%d", genBefore, s.Generation())
			}
			if len(swappedClients) != 2 {
				t.Fatalf("connector calls = %d, want 2 (B and C)", len(swappedClients))
			}
			if s.Client() != swappedClients[1] {
				t.Fatal("REPL session is not using the final C connection")
			}
			assertClientDisconnected(t, oldAClient)
			assertClientDisconnected(t, swappedClients[0])
			return nil
		})
	if code != 0 || replCalls != 1 {
		t.Fatalf("code=%d replCalls=%d, want 0 and 1; stderr=%q", code, replCalls, errOut.String())
	}
	if len(connectorURIs) != 2 || connectorURIs[0] != "mongodb://bob:SecretB@hostB:27017/dbB" || connectorURIs[1] != "mongodb://carol:SecretC@hostC:27017/dbC" {
		t.Fatalf("connector URIs = %v", connectorURIs)
	}

	bannerText := banner.String()
	for _, want := range []string{"hostC", "dbC", "carol", "***"} {
		if !strings.Contains(bannerText, want) {
			t.Fatalf("final banner missing %q:\n%s", want, bannerText)
		}
	}
	if strings.Count(bannerText, "Connecting to:") != 1 {
		t.Fatalf("banner should print one final connection summary:\n%s", bannerText)
	}
	if strings.Contains(bannerText, "hostA") || strings.Contains(bannerText, "startupDB") || strings.Contains(bannerText, "hostB") {
		t.Fatalf("banner showed a non-final connection:\n%s", bannerText)
	}
	if !strings.Contains(out.String(), "INIT_DB=dbC") {
		t.Fatalf("init query did not run on final C database: %q", out.String())
	}
	combined := out.String() + errOut.String() + bannerText
	for _, secret := range []string{"StartSecret", "SecretB", "SecretC"} {
		if strings.Contains(combined, secret) {
			t.Fatalf("output/banner/errors leaked password %q: %s", secret, combined)
		}
	}
}

func TestShellEvalConnectFromNoDBAndBanner(t *testing.T) {
	sess, eng, opts, out, errOut := newShellTestSession(t, "--shell", "--eval",
		`\connect mongodb://alice:TopSecret@db.example.com:27017/app; print("DB=" + db.getName())`)
	opts.Quiet = false
	if sess.Connected() {
		t.Fatal("test must start in --nodb mode")
	}
	calls := 0
	eng.SetConnector(func(ctx context.Context, o *config.Options) (*client.Session, error) {
		calls++
		return fakeCLIConnectSession(t, o), nil
	})

	var banner bytes.Buffer
	replCalls := 0
	code := runSessionIO(sess, eng, opts, strings.NewReader(""), errOut, true, false,
		func() { writeBanner(&banner, "test", opts, sess) },
		func(s *client.Session, e *engine.Engine, _ bool) error {
			replCalls++
			if !s.Connected() || s.CurrentDB() != "app" {
				t.Fatalf("REPL after --nodb init connect: connected=%v db=%q", s.Connected(), s.CurrentDB())
			}
			if !strings.Contains(s.Prompt(), "app>") {
				t.Fatalf("prompt = %q, want app>", s.Prompt())
			}
			return nil
		})
	if code != 0 || replCalls != 1 || calls != 1 {
		t.Fatalf("code=%d replCalls=%v calls=%d, stderr=%q", code, replCalls, calls, errOut.String())
	}
	bannerText := banner.String()
	for _, want := range []string{"Connecting to:", "db.example.com:27017", "app", "alice", "***"} {
		if !strings.Contains(bannerText, want) {
			t.Fatalf("final banner missing %q:\n%s", want, bannerText)
		}
	}
	if strings.Contains(bannerText, "TopSecret") || strings.Contains(out.String(), "TopSecret") {
		t.Fatalf("banner/stdout leaked password: banner=%q stdout=%q", bannerText, out.String())
	}
	if !strings.Contains(out.String(), "DB=app") {
		t.Fatalf("init print did not see final database: %q", out.String())
	}
}

func TestShellInitConnectFailureSkipsREPLAndClosesUnused(t *testing.T) {
	initPath := filepath.Join(t.TempDir(), "bad-connect.js")
	script := "\\connect mongodb://alice:BadSecret@badhost:27017/newdb;\nprint(\"AFTER_SHOULD_NOT_RUN\");\n"
	if err := os.WriteFile(initPath, []byte(script), 0600); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	sess, eng, opts, out, errOut := newShellTestSession(t, "--shell", initPath)

	optsA, err := config.ParseConnectURI("mongodb://old:OldSecret@oldhost:27017/olddb", opts)
	if err != nil {
		t.Fatalf("ParseConnectURI old: %v", err)
	}
	sess.Adopt(fakeCLIConnectSession(t, optsA))
	genBefore := sess.Generation()
	oldClient := sess.Client()

	var unusedClients []*mongo.Client
	eng.SetConnector(func(ctx context.Context, o *config.Options) (*client.Session, error) {
		ns := fakeCLIConnectSession(t, o)
		unusedClients = append(unusedClients, ns.Client())
		return ns, fmt.Errorf("authentication failed for %s", o.URI)
	})

	replCalled := false
	bannerCalled := false
	code := runSessionIO(sess, eng, opts, strings.NewReader(""), errOut, true, false,
		func() { bannerCalled = true },
		func(*client.Session, *engine.Engine, bool) error {
			replCalled = true
			return nil
		})
	if code != 1 {
		t.Fatalf("code = %d, want 1; stderr=%q", code, errOut.String())
	}
	if replCalled || bannerCalled {
		t.Fatalf("failed init \\connect must not print banner or enter REPL (banner=%v repl=%v)", bannerCalled, replCalled)
	}
	if strings.Contains(out.String(), "AFTER_SHOULD_NOT_RUN") {
		t.Fatalf("statements after failed init \\connect executed: %q", out.String())
	}
	if !strings.Contains(errOut.String(), "Error:") || !strings.Contains(errOut.String(), "authentication failed") || !strings.Contains(errOut.String(), "***") {
		t.Fatalf("stderr missing redacted error: %q", errOut.String())
	}
	if strings.Contains(out.String()+errOut.String(), "BadSecret") || strings.Contains(out.String()+errOut.String(), "OldSecret") {
		t.Fatalf("failed init \\connect leaked password: stdout=%q stderr=%q", out.String(), errOut.String())
	}
	if !sess.Connected() || sess.CurrentDB() != "olddb" || sess.Generation() != genBefore {
		t.Fatalf("failed init \\connect changed session: connected=%v db=%q gen=%d/%d", sess.Connected(), sess.CurrentDB(), sess.Generation(), genBefore)
	}
	if sess.Client() != oldClient {
		t.Fatal("failed init \\connect replaced the live client")
	}
	if len(unusedClients) != 1 {
		t.Fatalf("connector-created sessions = %d, want 1", len(unusedClients))
	}
	assertClientDisconnected(t, unusedClients[0])
}

func TestShellInitConnectClearsPreviousQueryKeepsPreferences(t *testing.T) {
	eval := `\connect mongodb://host:27017/dbB; \format json; \timing on; \limit 7; \pset pager off; EXPLAIN SELECT name FROM users`
	sess, eng, opts, out, errOut := newShellTestSession(t, "--shell", "--eval", eval)
	eng.SetConnector(func(ctx context.Context, o *config.Options) (*client.Session, error) {
		return fakeCLIConnectSession(t, o), nil
	})

	replCalls := 0
	code := runSessionIO(sess, eng, opts, strings.NewReader(""), errOut, true, false, noopBanner,
		func(s *client.Session, e *engine.Engine, _ bool) error {
			replCalls++
			if s.CurrentDB() != "dbB" {
				t.Fatalf("CurrentDB = %q, want dbB", s.CurrentDB())
			}
			if _, err := e.Eval(`\watch 0.01 1`); err == nil || !strings.Contains(err.Error(), "no previous executable read-only query") {
				t.Fatalf("first REPL \\watch must refuse the init query, got %v", err)
			}
			if got := e.MaxRows(); got != 7 {
				t.Fatalf("MaxRows = %d, want 7", got)
			}
			if e.Pager().Enabled() {
				t.Fatal("init \\pset pager off did not persist into REPL")
			}
			out.Reset()
			if _, err := e.Eval(`\format`); err != nil {
				return err
			}
			if !strings.Contains(out.String(), "SQL output format: json") {
				t.Fatalf("init \\format json did not persist: %q", out.String())
			}
			out.Reset()
			if _, err := e.Eval(`EXPLAIN SELECT name FROM users`); err != nil {
				return err
			}
			if !strings.Contains(out.String(), "Time:") {
				t.Fatalf("init \\timing on did not persist: %q", out.String())
			}
			// A fresh read-only query makes \watch usable again.
			if _, err := e.Eval(`\watch 0.01 1`); err != nil {
				return fmt.Errorf("fresh query then \\watch: %w", err)
			}
			return nil
		})
	if code != 0 || replCalls != 1 {
		t.Fatalf("code=%d replCalls=%d, stderr=%q", code, replCalls, errOut.String())
	}
}

func TestShellInitOutFlushedAndClosedBeforeREPL(t *testing.T) {
	outPath := filepath.Join(t.TempDir(), "export.txt")
	eval := `\out ` + outPath + `; EXPLAIN SELECT name FROM users`
	sess, eng, opts, out, errOut := newShellTestSession(t, "--shell", "--eval", eval)

	replCalls := 0
	code := runSessionIO(sess, eng, opts, strings.NewReader(""), errOut, true, false, noopBanner,
		func(_ *client.Session, e *engine.Engine, _ bool) error {
			replCalls++
			_, err := e.Eval(`print("REPL_ONLY")`)
			return err
		})
	if code != 0 || replCalls != 1 {
		t.Fatalf("code=%d replCalls=%d, stderr=%q", code, replCalls, errOut.String())
	}
	data, err := os.ReadFile(outPath)
	if err != nil {
		t.Fatalf("read export file: %v", err)
	}
	if !strings.Contains(string(data), "db.users.find(") {
		t.Fatalf("init \\out file did not preserve query output: %q", string(data))
	}
	if strings.Contains(string(data), "REPL_ONLY") {
		t.Fatalf("REPL output leaked into closed init \\out file: %q", string(data))
	}
	if !strings.Contains(out.String(), "REPL_ONLY") {
		t.Fatalf("REPL output did not return to stdout: %q", out.String())
	}
	if !strings.Contains(errOut.String(), `\out`) || !strings.Contains(errOut.String(), "closed") || !strings.Contains(errOut.String(), "REPL") {
		t.Fatalf("stderr missing short \\out close notice: %q", errOut.String())
	}
	if strings.Contains(out.String(), "closed \\out") {
		t.Fatalf("\\out close notice polluted stdout: %q", out.String())
	}
}

func TestShellInitConnectSafetyPoliciesPersist(t *testing.T) {
	t.Run("readonly_init_write_exits3_without_repl", func(t *testing.T) {
		eval := `\connect mongodb://host:27017/newdb; db.users.insertOne({a:1})`
		sess, eng, opts, out, errOut := newShellTestSession(t, "--shell", "--readonly", "--eval", eval)
		eng.SetConnector(func(ctx context.Context, o *config.Options) (*client.Session, error) {
			return fakeCLIConnectSession(t, o), nil
		})
		replCalled := false
		code := runSessionIO(sess, eng, opts, strings.NewReader(""), errOut, true, false, noopBanner,
			func(*client.Session, *engine.Engine, bool) error {
				replCalled = true
				return nil
			})
		if code != 3 || replCalled {
			t.Fatalf("code=%d replCalled=%v, want 3 and no REPL; stdout=%q stderr=%q", code, replCalled, out.String(), errOut.String())
		}
		if !strings.Contains(errOut.String(), "write blocked by --readonly") {
			t.Fatalf("stderr = %q", errOut.String())
		}
		if !sess.Connected() || sess.CurrentDB() != "newdb" {
			t.Fatalf("init \\connect did not happen before readonly refusal: connected=%v db=%q", sess.Connected(), sess.CurrentDB())
		}
	})

	t.Run("readonly_persists_into_repl_after_connect", func(t *testing.T) {
		eval := `\connect mongodb://host:27017/newdb; print("SWITCHED")`
		sess, eng, opts, out, errOut := newShellTestSession(t, "--shell", "--readonly", "--eval", eval)
		eng.SetConnector(func(ctx context.Context, o *config.Options) (*client.Session, error) {
			return fakeCLIConnectSession(t, o), nil
		})
		var writeErr error
		code := runSessionIO(sess, eng, opts, strings.NewReader(""), errOut, true, false, noopBanner,
			func(s *client.Session, e *engine.Engine, _ bool) error {
				if s.CurrentDB() != "newdb" {
					t.Fatalf("CurrentDB = %q, want newdb", s.CurrentDB())
				}
				_, writeErr = e.Eval(`db.users.insertOne({a:1})`)
				return nil
			})
		if code != 0 {
			t.Fatalf("code=%d stderr=%q", code, errOut.String())
		}
		if writeErr == nil || !engine.IsSecurityError(writeErr) || !strings.Contains(writeErr.Error(), "--readonly") {
			t.Fatalf("REPL write after init \\connect must stay blocked by --readonly, got %v", writeErr)
		}
		if !strings.Contains(out.String(), "SWITCHED") {
			t.Fatalf("init output missing: %q", out.String())
		}
	})

	t.Run("dryrun_init_write_previews_exit4_without_repl", func(t *testing.T) {
		eval := `\connect mongodb://host:27017/newdb; db.users.insertOne({a:1})`
		sess, eng, opts, out, errOut := newShellTestSession(t, "--shell", "--dry-run", "--eval", eval)
		eng.SetConnector(func(ctx context.Context, o *config.Options) (*client.Session, error) {
			return fakeCLIConnectSession(t, o), nil
		})
		replCalled := false
		code := runSessionIO(sess, eng, opts, strings.NewReader(""), errOut, true, false, noopBanner,
			func(*client.Session, *engine.Engine, bool) error {
				replCalled = true
				return nil
			})
		if code != 4 || replCalled {
			t.Fatalf("code=%d replCalled=%v, want 4 and no REPL; stdout=%q stderr=%q", code, replCalled, out.String(), errOut.String())
		}
		if !strings.Contains(errOut.String(), "[dry-run] NOT EXECUTED") || !strings.Contains(errOut.String(), "DRY-RUN: nothing executed") {
			t.Fatalf("stderr missing dry-run preview: %q", errOut.String())
		}
		if !sess.Connected() || sess.CurrentDB() != "newdb" {
			t.Fatalf("dry-run init \\connect did not switch: connected=%v db=%q", sess.Connected(), sess.CurrentDB())
		}
	})

	t.Run("dryrun_readonly_init_enters_repl_and_stays_dryrun", func(t *testing.T) {
		eval := `\connect mongodb://host:27017/newdb; print("READY")`
		sess, eng, opts, _, errOut := newShellTestSession(t, "--shell", "--dry-run", "--eval", eval)
		eng.SetConnector(func(ctx context.Context, o *config.Options) (*client.Session, error) {
			return fakeCLIConnectSession(t, o), nil
		})
		var writeErr error
		replCalled := false
		code := runSessionIO(sess, eng, opts, strings.NewReader(""), errOut, true, false, noopBanner,
			func(_ *client.Session, e *engine.Engine, _ bool) error {
				replCalled = true
				_, writeErr = e.Eval(`db.users.insertOne({a:1})`)
				return nil
			})
		if code != 4 || !replCalled {
			t.Fatalf("code=%d replCalled=%v, want 4 and REPL; stderr=%q", code, replCalled, errOut.String())
		}
		if writeErr != nil {
			t.Fatalf("dry-run write after init \\connect returned error: %v", writeErr)
		}
		if !eng.DryRunPreviewed() || !strings.Contains(errOut.String(), "[dry-run] NOT EXECUTED") {
			t.Fatalf("dry-run did not persist across init \\connect: previewed=%v stderr=%q", eng.DryRunPreviewed(), errOut.String())
		}
	})
}

func TestShellNonTTYInitConnectDoesNotReadStdin(t *testing.T) {
	t.Run("success_no_stdin", func(t *testing.T) {
		sess, eng, opts, out, errOut := newShellTestSession(t, "--shell", "--eval", `\connect mongodb://host:27017/app`)
		eng.SetConnector(func(ctx context.Context, o *config.Options) (*client.Session, error) {
			return fakeCLIConnectSession(t, o), nil
		})
		pr, pw := io.Pipe()
		defer pw.Close()
		replCalled := false
		done := make(chan int, 1)
		go func() {
			done <- runSessionIO(sess, eng, opts, pr, errOut, false, false, noopBanner,
				func(*client.Session, *engine.Engine, bool) error {
					replCalled = true
					return nil
				})
		}()
		select {
		case code := <-done:
			if code != 0 {
				t.Fatalf("code = %d, stderr=%q", code, errOut.String())
			}
		case <-time.After(2 * time.Second):
			t.Fatal("non-TTY --shell with init \\connect hung waiting for input")
		}
		if replCalled {
			t.Fatal("non-TTY --shell must not enter the REPL")
		}
		if !sess.Connected() || sess.CurrentDB() != "app" {
			t.Fatalf("init \\connect did not apply: connected=%v db=%q", sess.Connected(), sess.CurrentDB())
		}
		if strings.Contains(out.String(), "STDIN") {
			t.Fatalf("unexpected stdin output: %q", out.String())
		}
	})

	t.Run("failure_exit1_like_script", func(t *testing.T) {
		sess, eng, opts, _, errOut := newShellTestSession(t, "--shell", "--eval", `\connect http://bad`)
		replCalled := false
		code := runSessionIO(sess, eng, opts, strings.NewReader("print(\"STDIN_SHOULD_NOT_RUN\")\n"), errOut, false, false, noopBanner,
			func(*client.Session, *engine.Engine, bool) error {
				replCalled = true
				return nil
			})
		if code != 1 || replCalled {
			t.Fatalf("code=%d replCalled=%v, want 1 and no REPL; stderr=%q", code, replCalled, errOut.String())
		}
	})
}

func TestWriteBannerFinalConnectionSummaryDeduplicated(t *testing.T) {
	opts, _, err := config.Parse([]string{"--nodb"})
	if err != nil {
		t.Fatalf("config.Parse: %v", err)
	}
	connOpts, err := config.ParseConnectURI("mongodb://alice:BannerSecret@host.example:27018/finaldb", opts)
	if err != nil {
		t.Fatalf("ParseConnectURI: %v", err)
	}
	sess := fakeCLIConnectSession(t, connOpts)
	defer sess.Close(context.Background())

	var buf bytes.Buffer
	writeBanner(&buf, "1.2.3", opts, sess)
	text := buf.String()
	for _, want := range []string{
		"mongo-go 1.2.3", "Connecting to:", "host.example:27018", "finaldb", "alice", "***",
	} {
		if !strings.Contains(text, want) {
			t.Fatalf("banner missing %q:\n%s", want, text)
		}
	}
	if strings.Count(text, "Connecting to:") != 1 || strings.Count(text, "Database:") != 1 {
		t.Fatalf("banner repeated connection summary:\n%s", text)
	}
	if strings.Contains(text, "BannerSecret") {
		t.Fatalf("banner leaked password:\n%s", text)
	}

	opts.Quiet = true
	buf.Reset()
	writeBanner(&buf, "1.2.3", opts, sess)
	if buf.Len() != 0 {
		t.Fatalf("--quiet banner should be empty, got %q", buf.String())
	}
}

func TestShellInitConnectHistoryIsolationAndRedaction(t *testing.T) {
	histPath := filepath.Join(t.TempDir(), "history")
	t.Setenv("MONGO_GO_HISTORY", histPath)
	home := t.TempDir()
	t.Setenv("HOME", home)

	initPath := filepath.Join(t.TempDir(), "init.js")
	script := `\connect mongodb://alice:InitSecret@hostA:27017/dbA;
print("INIT_HISTORY_MARKER");`
	if err := os.WriteFile(initPath, []byte(script), 0600); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	sess, eng, opts, out, errOut := newShellTestSession(t, "--shell", initPath)
	eng.SetConnector(func(ctx context.Context, o *config.Options) (*client.Session, error) {
		return fakeCLIConnectSession(t, o), nil
	})
	interactive := strings.Join([]string{
		`\connect mongodb://bob:ReplSecret@hostB:27017/dbB`,
		`print("IN_REPL_HISTORY")`,
		`quit`,
	}, "\n") + "\n"
	replCalled := false
	code := runSessionIO(sess, eng, opts, strings.NewReader(""), errOut, true, false, noopBanner,
		func(s *client.Session, e *engine.Engine, useColor bool) error {
			replCalled = true
			return repl.RunWithOptions(s, e, repl.RunOptions{
				UseColor:   useColor,
				NoHistory:  opts.NoHistory,
				Stdin:      strings.NewReader(interactive),
				Stdout:     out,
				Stderr:     errOut,
				IsTerminal: func() bool { return false },
				MakeRaw:    func() error { return nil },
				ExitRaw:    func() error { return nil },
			})
		})
	if code != 0 || !replCalled {
		t.Fatalf("code=%d replCalled=%v, stderr=%q", code, replCalled, errOut.String())
	}
	data, err := os.ReadFile(histPath)
	if err != nil {
		t.Fatalf("read history: %v", err)
	}
	history := string(data)
	if strings.Contains(history, "InitSecret") || strings.Contains(history, "hostA") || strings.Contains(history, "INIT_HISTORY_MARKER") {
		t.Fatalf("init script leaked into history: %q", history)
	}
	if !strings.Contains(history, `\connect mongodb://bob:***@hostB:27017/dbB`) {
		t.Fatalf("interactive \\connect missing or not redacted in history: %q", history)
	}
	if strings.Contains(history, "ReplSecret") {
		t.Fatalf("interactive password leaked into history: %q", history)
	}
	if !strings.Contains(history, `print("IN_REPL_HISTORY")`) {
		t.Fatalf("interactive input missing from history: %q", history)
	}
	combined := out.String() + errOut.String() + history
	for _, secret := range []string{"InitSecret", "ReplSecret"} {
		if strings.Contains(combined, secret) {
			t.Fatalf("secret %q leaked: %s", secret, combined)
		}
	}
}

func TestShellInitConnectNoHistoryGlobalOption(t *testing.T) {
	histPath := filepath.Join(t.TempDir(), "history")
	t.Setenv("MONGO_GO_HISTORY", histPath)
	initPath := filepath.Join(t.TempDir(), "init.js")
	if err := os.WriteFile(initPath, []byte("print('INIT');\n"), 0600); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	sess, eng, opts, out, errOut := newShellTestSession(t, "--no-history", "--shell", initPath)
	replCalled := false
	code := runSessionIO(sess, eng, opts, strings.NewReader(""), errOut, true, false, noopBanner,
		func(s *client.Session, e *engine.Engine, useColor bool) error {
			replCalled = true
			return repl.RunWithOptions(s, e, repl.RunOptions{
				UseColor:   useColor,
				NoHistory:  opts.NoHistory,
				Stdin:      strings.NewReader("print(\"NOHIST\")\nquit\n"),
				Stdout:     out,
				Stderr:     errOut,
				IsTerminal: func() bool { return false },
				MakeRaw:    func() error { return nil },
				ExitRaw:    func() error { return nil },
			})
		})
	if code != 0 || !replCalled {
		t.Fatalf("code=%d replCalled=%v stderr=%q", code, replCalled, errOut.String())
	}
	if _, err := os.Stat(histPath); !os.IsNotExist(err) {
		t.Fatalf("--no-history still created %s (stat err=%v)", histPath, err)
	}
	if !strings.Contains(out.String(), "NOHIST") {
		t.Fatalf("REPL did not run with --no-history: %q", out.String())
	}
}

func TestShellConnectHelpAndDocumentation(t *testing.T) {
	_, eng, _, out, _ := newShellTestSession(t)
	for _, expr := range []string{`\?`, `\? connect`, `help("connect")`, `help("shell")`} {
		out.Reset()
		if _, err := eng.Eval(expr); err != nil {
			t.Fatalf("Eval(%q): %v", expr, err)
		}
		got := out.String()
		wants := []string{`\connect`}
		if expr == `\? connect` || expr == `help("connect")` {
			wants = append(wants, "mongodb+srv://", `\watch`, `\out`, "--readonly", "docs/guides/en/connect.md")
		}
		for _, want := range wants {
			if !strings.Contains(got, want) {
				t.Fatalf("%s output missing %q", expr, want)
			}
		}
		for i, r := range got {
			if r == '\n' || r == '\r' || r == '\t' {
				continue
			}
			if unicode.IsControl(r) {
				t.Fatalf("%s output contains control character %U at byte %d", expr, r, i)
			}
		}
	}

	root := filepath.Join("..", "..")
	docs := map[string][]string{
		"README.md": {
			"--shell", `\connect`, "docs/guides/en/init-automation.md",
		},
		"README_zh.md": {
			"--shell", `\connect`, "docs/guides/zh/init-automation.md",
		},
		"docs/guides/en/init-automation.md": {
			`\connect`, "last successful", "previous-query", "Leftover `\\out`",
			"--readonly", "--dry-run", "MONGO_GO_HISTORY",
		},
		"docs/guides/zh/init-automation.md": {
			`\connect`, "最后一次成功", "上一条查询", `遗留`,
			"--readonly", "--dry-run", "MONGO_GO_HISTORY",
		},
		"CHANGELOG.md": {
			"Combined Experience", "init", "banner", "previous-query",
			`\out`, "--readonly", "--dry-run", "history",
		},
		"docs/mongosh-compat.md": {`\connect`, `--shell`},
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
		for i, r := range text {
			if r == '\n' || r == '\r' || r == '\t' {
				continue
			}
			if unicode.IsControl(r) {
				t.Fatalf("%s contains control character %U at byte %d", name, r, i)
			}
		}
	}
}
