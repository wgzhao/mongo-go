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

	"go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/mongo/options"

	"github.com/wgzhao/mongo-go/internal/client"
	"github.com/wgzhao/mongo-go/internal/config"
	"github.com/wgzhao/mongo-go/internal/output"
)

func newConnectTestEngine(t *testing.T, policy SafetyPolicy) (*Engine, *client.Session, *bytes.Buffer, *bytes.Buffer) {
	t.Helper()
	opts, _, err := config.Parse([]string{"--nodb"})
	if err != nil {
		t.Fatalf("config.Parse --nodb: %v", err)
	}
	sess, err := client.Connect(context.Background(), opts)
	if err != nil {
		t.Fatalf("client.Connect --nodb: %v", err)
	}
	var out, errOut bytes.Buffer
	eng := New(sess, output.New(&out, "", false))
	eng.SetErrOut(&errOut)
	eng.SetSafetyPolicy(policy)
	eng.SetConnectBase(opts)
	t.Cleanup(func() {
		_ = eng.Close()
		_ = sess.Close(context.Background())
	})
	return eng, sess, &out, &errOut
}

// fakeConnectedSession builds a real driver client (lazy, no network I/O) so
// tests can exercise successful \connect swaps without contacting a server.
func fakeConnectedSession(t *testing.T, opts *config.Options) *client.Session {
	t.Helper()
	mc, err := mongo.Connect(options.Client().ApplyURI("mongodb://127.0.0.1:27017/?directConnection=true"))
	if err != nil {
		t.Fatalf("mongo.Connect fake: %v", err)
	}
	return client.NewSession(mc, opts)
}

func evalMust(t *testing.T, eng *Engine, code string) string {
	t.Helper()
	_, err := eng.Eval(code)
	if err != nil {
		t.Fatalf("Eval(%q) failed: %v", code, err)
	}
	return ""
}

func TestConnectSummaryNoArgsAndRedaction(t *testing.T) {
	eng, _, out, _ := newConnectTestEngine(t, SafetyPolicy{})
	eng.SetConnector(func(context.Context, *config.Options) (*client.Session, error) {
		t.Fatal("\\connect with no arguments must not open a new connection")
		return nil, nil
	})

	if _, err := eng.Eval(`\connect`); err != nil {
		t.Fatalf("\\connect no args in --nodb: %v", err)
	}
	if !strings.Contains(out.String(), "not connected") || !strings.Contains(out.String(), "--nodb") {
		t.Fatalf("unexpected nodb summary: %q", out.String())
	}

	// Connected summary includes scheme/host:port/db/username and masks passwords.
	opts, err := config.ParseConnectURI("mongodb://alice:Secret123@db.example.com/shop?authSource=admin", nil)
	if err != nil {
		t.Fatalf("ParseConnectURI: %v", err)
	}
	sess := fakeConnectedSession(t, opts)
	eng2 := New(sess, output.New(out, "", false))
	t.Cleanup(func() { _ = sess.Close(context.Background()); _ = eng2.Close() })
	out.Reset()
	if _, err := eng2.Eval(`\connect`); err != nil {
		t.Fatalf("\\connect summary: %v", err)
	}
	got := out.String()
	for _, want := range []string{
		"scheme:   mongodb",
		"host:     db.example.com:27017",
		"database: shop",
		"username: alice",
		"password: ***",
		"uri:      mongodb://alice:***@db.example.com/shop?authSource=admin",
	} {
		if !strings.Contains(got, want) {
			t.Fatalf("summary missing %q:\n%s", want, got)
		}
	}
	if strings.Contains(got, "Secret123") {
		t.Fatalf("summary leaked password:\n%s", got)
	}
}

func TestConnectSuccessDefaultsStateResetAndIdempotence(t *testing.T) {
	eng, sess, out, _ := newConnectTestEngine(t, SafetyPolicy{})
	calls := 0
	var seen []*config.Options
	eng.SetConnector(func(ctx context.Context, opts *config.Options) (*client.Session, error) {
		calls++
		seen = append(seen, opts)
		return fakeConnectedSession(t, opts), nil
	})

	evalMust(t, eng, `var keep = 42`)
	evalMust(t, eng, `\limit 7`)
	evalMust(t, eng, `\timing on`)
	evalMust(t, eng, `\format json`)
	evalMust(t, eng, `\pset pager off`)
	evalMust(t, eng, `EXPLAIN SELECT name FROM users`)

	out.Reset()
	uri1 := "mongodb://alice:Secret123@host1:27017/newdb?authSource=admin"
	if _, err := eng.Eval(`\connect ` + uri1); err != nil {
		t.Fatalf("\\connect success: %v", err)
	}
	if calls != 1 || len(seen) != 1 {
		t.Fatalf("connector calls = %d, want 1", calls)
	}
	if seen[0].Database != "newdb" {
		t.Fatalf("parsed database = %q, want newdb", seen[0].Database)
	}
	if !strings.Contains(out.String(), "Connected to mongodb://alice:***@host1:27017/newdb?authSource=admin (database: newdb)") {
		t.Fatalf("success output missing redacted connection line: %q", out.String())
	}
	if strings.Contains(out.String(), "Secret123") {
		t.Fatalf("success output leaked password: %q", out.String())
	}
	if !sess.Connected() || sess.CurrentDB() != "newdb" {
		t.Fatalf("session not switched: connected=%v db=%q", sess.Connected(), sess.CurrentDB())
	}
	if prompt := sess.Prompt(); !strings.Contains(prompt, "newdb>") {
		t.Fatalf("prompt not updated after switch: %q", prompt)
	}
	if eng.MaxRows() != 7 || !eng.MaxRowsExplicit() {
		t.Fatalf("\\limit not preserved: rows=%d explicit=%v", eng.MaxRows(), eng.MaxRowsExplicit())
	}
	if !eng.timing || eng.sqlFormat != "json" || eng.Pager().Enabled() {
		t.Fatalf("preferences not preserved: timing=%v format=%q pagerEnabled=%v", eng.timing, eng.sqlFormat, eng.Pager().Enabled())
	}
	if eng.lastQuery != "" || eng.lastQueryState != watchRecordNone {
		t.Fatalf("previous query not cleared on switch: query=%q state=%v", eng.lastQuery, eng.lastQueryState)
	}
	if _, err := eng.Eval(`\watch 0.01 1`); err == nil || !strings.Contains(err.Error(), "no previous executable read-only query") {
		t.Fatalf("\\watch after switch should refuse stale query, got %v", err)
	}

	out.Reset()
	evalMust(t, eng, `print("KEEP=" + keep + " DB=" + db.getName())`)
	if !strings.Contains(out.String(), "KEEP=42 DB=newdb") {
		t.Fatalf("JS variables or current DB lost: %q", out.String())
	}

	// Same URI reconnect is allowed, idempotent, and resets connection state again.
	evalMust(t, eng, `EXPLAIN SELECT name FROM users`)
	if _, err := eng.Eval(`\connect ` + uri1); err != nil {
		t.Fatalf("same-URI reconnect failed: %v", err)
	}
	if calls != 2 {
		t.Fatalf("connector calls = %d, want 2", calls)
	}
	if eng.lastQuery != "" || eng.lastQueryState != watchRecordNone {
		t.Fatalf("previous query not cleared on idempotent reconnect")
	}

	// URI without a database selects test and does not inherit the old database.
	genBefore := sess.Generation()
	if _, err := eng.Eval(`\connect mongodb://host2:27017`); err != nil {
		t.Fatalf("reconnect without db failed: %v", err)
	}
	if sess.CurrentDB() != "test" {
		t.Fatalf("database after URI without db = %q, want test", sess.CurrentDB())
	}
	if seen[2].Database != "test" {
		t.Fatalf("parsed default database = %q, want test", seen[2].Database)
	}
	if sess.Generation() <= genBefore {
		t.Fatalf("generation did not advance: before=%d after=%d", genBefore, sess.Generation())
	}
}

func TestConnectFailureAndCancellationPreserveOldConnection(t *testing.T) {
	eng, sess, out, errOut := newConnectTestEngine(t, SafetyPolicy{})
	oldOpts, _ := config.ParseConnectURI("mongodb://olduser:OldPass@oldhost:27017/olddb", nil)
	initial := fakeConnectedSession(t, oldOpts)
	sess.Adopt(initial)

	eng.SetConnector(func(ctx context.Context, opts *config.Options) (*client.Session, error) {
		return nil, errors.New("authentication failed for mongodb://alice:Secret123@badhost/db")
	})
	evalMust(t, eng, `var marker = 7; use olddb; \limit 5; \timing on; \format csv; \pset pager off; EXPLAIN SELECT name FROM users`)
	genBefore := sess.Generation()
	lastQueryBefore := eng.lastQuery
	out.Reset()
	_, err := eng.Eval(`\connect mongodb://badhost:27017/newdb`)
	if err == nil {
		t.Fatal("expected failed \\connect error")
	}
	msg := err.Error()
	if !strings.Contains(msg, "existing connection preserved") || !strings.Contains(msg, "authentication failed") {
		t.Fatalf("unexpected failure error: %q", msg)
	}
	if strings.Contains(msg, "Secret123") || !strings.Contains(msg, "***") {
		t.Fatalf("error did not redact credentials: %q", msg)
	}
	if strings.Contains(out.String(), "Connected to") {
		t.Fatalf("failed connect must not print success: %q", out.String())
	}
	if sess.CurrentDB() != "olddb" || sess.Generation() != genBefore || !sess.Connected() {
		t.Fatalf("old session changed on failure: db=%q gen=%d/%d connected=%v", sess.CurrentDB(), sess.Generation(), genBefore, sess.Connected())
	}
	if eng.lastQuery != lastQueryBefore {
		t.Fatalf("last query changed on failed connect: %q -> %q", lastQueryBefore, eng.lastQuery)
	}
	evalMust(t, eng, `print("STATE=" + marker + "|" + db.getName())`)
	if !strings.Contains(out.String(), "STATE=7|olddb") {
		t.Fatalf("variables/current db lost on failure: %q", out.String())
	}
	if eng.MaxRows() != 5 || !eng.timing || eng.sqlFormat != "csv" || eng.Pager().Enabled() {
		t.Fatalf("settings changed on failure: rows=%d timing=%v format=%q pager=%v", eng.MaxRows(), eng.timing, eng.sqlFormat, eng.Pager().Enabled())
	}

	// Invalid URI fails before invoking the connector and preserves everything.
	called := false
	eng.SetConnector(func(context.Context, *config.Options) (*client.Session, error) {
		called = true
		return nil, nil
	})
	for _, raw := range []string{"not-a-uri", "http://host/db", "mongodb://host:27017/db extra"} {
		if _, err := eng.Eval(`\connect ` + raw); err == nil {
			t.Fatalf("\\connect %q expected error", raw)
		}
	}
	if called {
		t.Fatal("invalid URI must not call connector")
	}
	if sess.CurrentDB() != "olddb" || sess.Generation() != genBefore {
		t.Fatalf("session changed after invalid URI")
	}

	// Timeout via injectable connector preserves the old connection.
	baseCopy := *eng.connectBase
	baseCopy.ConnTimeout = 20 * time.Millisecond
	eng.SetConnectBase(&baseCopy)
	eng.SetConnector(func(ctx context.Context, _ *config.Options) (*client.Session, error) {
		<-ctx.Done()
		return nil, ctx.Err()
	})
	_, err = eng.Eval(`\connect mongodb://slowhost:27017/newdb`)
	if err == nil || !strings.Contains(err.Error(), "existing connection preserved") {
		t.Fatalf("timeout error = %v", err)
	}
	if sess.CurrentDB() != "olddb" || sess.Generation() != genBefore {
		t.Fatalf("session changed after timeout")
	}

	// Ctrl-C cancels the in-flight connect (via the active-op cancellation
	// handler) and keeps the old connection usable.
	baseCopy.ConnTimeout = 5 * time.Second
	eng.SetConnectBase(&baseCopy)
	entered := make(chan struct{})
	eng.SetConnector(func(ctx context.Context, _ *config.Options) (*client.Session, error) {
		close(entered)
		<-ctx.Done()
		return nil, ctx.Err()
	})
	done := make(chan error, 1)
	go func() {
		_, e := eng.Eval(`\connect mongodb://blockedhost:27017/newdb`)
		done <- e
	}()
	select {
	case <-entered:
	case <-time.After(time.Second):
		t.Fatal("connector was not invoked")
	}
	if !sess.CancelActiveOp() {
		t.Fatal("expected active connect operation to be cancellable")
	}
	select {
	case err = <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("cancelled connect did not return")
	}
	if err == nil || !strings.Contains(err.Error(), "cancelled") || !strings.Contains(err.Error(), "existing connection preserved") {
		t.Fatalf("cancelled connect error = %v", err)
	}
	if sess.CurrentDB() != "olddb" || sess.Generation() != genBefore || !sess.Connected() {
		t.Fatalf("session changed after Ctrl-C cancellation")
	}
	out.Reset()
	evalMust(t, eng, `print("STILL=" + db.getName())`)
	if !strings.Contains(out.String(), "STILL=olddb") {
		t.Fatalf("old connection unusable after cancellation: %q", out.String())
	}
	if errOut.Len() != 0 {
		t.Fatalf("unexpected stderr: %q", errOut.String())
	}
}

func TestConnectRejectedWhileOutActive(t *testing.T) {
	eng, sess, out, _ := newConnectTestEngine(t, SafetyPolicy{})
	called := false
	eng.SetConnector(func(context.Context, *config.Options) (*client.Session, error) {
		called = true
		return nil, nil
	})
	path := filepath.Join(t.TempDir(), "export.txt")
	evalMust(t, eng, `\out `+path)
	gen := sess.Generation()
	if _, err := eng.Eval(`\connect mongodb://host:27017/db`); err == nil || !strings.Contains(err.Error(), "\\out") || !strings.Contains(err.Error(), "请先关闭") {
		t.Fatalf("\\connect while \\out active error = %v", err)
	}
	if called || sess.Generation() != gen {
		t.Fatalf("\\connect should be refused before connecting: called=%v gen=%d/%d", called, sess.Generation(), gen)
	}
	evalMust(t, eng, `\out`)
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("export file missing: %v", err)
	}
	out.Reset()
	if _, err := eng.Eval(`\connect`); err != nil {
		t.Fatalf("\\connect summary after closing \\out: %v", err)
	}
}

func TestConnectInvalidatesOldHandlesAndCursors(t *testing.T) {
	eng, sess, out, _ := newConnectTestEngine(t, SafetyPolicy{})
	eng.SetConnector(func(ctx context.Context, opts *config.Options) (*client.Session, error) {
		return fakeConnectedSession(t, opts), nil
	})
	evalMust(t, eng, `var m = db.getMongo(); var oldDB = db.getSiblingDB("old"); var oldColl = db.users; var oldCur = db.users.find({}); var keep = 9`)
	if _, err := eng.Eval(`\connect mongodb://host:27017/newdb`); err != nil {
		t.Fatalf("\\connect: %v", err)
	}
	if !sess.Connected() {
		t.Fatal("session should be connected after switch")
	}
	for _, expr := range []string{
		`m.getDBNames()`,
		`m.getDB("x")`,
		`oldDB.getCollectionNames()`,
		`oldColl.findOne()`,
		`oldCur.toArray()`,
		`oldCur.hasNext()`,
		`oldCur.next()`,
		`oldCur.count()`,
	} {
		_, err := eng.Eval(expr)
		if err == nil || !strings.Contains(err.Error(), "连接已切换/已关闭") {
			t.Fatalf("old handle %q expected connection-switched error, got %v", expr, err)
		}
	}
	out.Reset()
	evalMust(t, eng, `print("VAR=" + keep + " NEW=" + db.getMongo().getDB("fresh").getName() + " DIFF=" + (db.getMongo() !== m))`)
	if !strings.Contains(out.String(), "VAR=9 NEW=fresh DIFF=true") {
		t.Fatalf("new handles or preserved variables wrong: %q", out.String())
	}
}

func TestConnectSafetyPolicyAndNoDB(t *testing.T) {
	t.Run("readonly_persists", func(t *testing.T) {
		eng, sess, _, _ := newConnectTestEngine(t, SafetyPolicy{ReadOnly: true})
		eng.SetConnector(func(ctx context.Context, opts *config.Options) (*client.Session, error) {
			return fakeConnectedSession(t, opts), nil
		})
		if _, err := eng.Eval(`\connect mongodb://host:27017/newdb`); err != nil {
			t.Fatalf("\\connect under --readonly: %v", err)
		}
		if !sess.Connected() || sess.CurrentDB() != "newdb" {
			t.Fatalf("connect failed under readonly: connected=%v db=%q", sess.Connected(), sess.CurrentDB())
		}
		_, err := eng.Eval(`db.users.insertOne({a:1})`)
		if err == nil || !IsSecurityError(err) || !strings.Contains(err.Error(), "--readonly") {
			t.Fatalf("write after connect must stay blocked by --readonly, got %v", err)
		}
		if eng.FinalExitCode() != 3 {
			t.Fatalf("exit code = %d, want 3", eng.FinalExitCode())
		}
	})

	t.Run("dryrun_persists", func(t *testing.T) {
		eng, _, out, errOut := newConnectTestEngine(t, SafetyPolicy{DryRun: true})
		eng.SetConnector(func(ctx context.Context, opts *config.Options) (*client.Session, error) {
			return fakeConnectedSession(t, opts), nil
		})
		if _, err := eng.Eval(`\connect mongodb://host:27017/newdb`); err != nil {
			t.Fatalf("\\connect under --dry-run: %v", err)
		}
		out.Reset()
		if _, err := eng.Eval(`db.users.insertOne({a:1})`); err != nil {
			t.Fatalf("dry-run write after connect returned error: %v", err)
		}
		if !eng.DryRunPreviewed() || eng.FinalExitCode() != 4 {
			t.Fatalf("dry-run not active after connect: previewed=%v code=%d", eng.DryRunPreviewed(), eng.FinalExitCode())
		}
		if !strings.Contains(errOut.String(), "[dry-run] NOT EXECUTED") {
			t.Fatalf("dry-run preview missing after connect: %q", errOut.String())
		}
	})

	t.Run("nodb_attaches_real_session", func(t *testing.T) {
		eng, sess, _, _ := newConnectTestEngine(t, SafetyPolicy{})
		if sess.Connected() {
			t.Fatal("expected --nodb initial session disconnected")
		}
		eng.SetConnector(func(ctx context.Context, opts *config.Options) (*client.Session, error) {
			return fakeConnectedSession(t, opts), nil
		})
		if _, err := eng.Eval(`\connect mongodb://host:27017/app`); err != nil {
			t.Fatalf("\\connect after --nodb: %v", err)
		}
		if !sess.Connected() || sess.CurrentDB() != "app" {
			t.Fatalf("--nodb session not attached: connected=%v db=%q", sess.Connected(), sess.CurrentDB())
		}
		if prompt := sess.Prompt(); !strings.Contains(prompt, "app>") {
			t.Fatalf("prompt after --nodb connect = %q", prompt)
		}
	})
}

func TestConnectErrorLeakRedactionInConnector(t *testing.T) {
	eng, _, _, _ := newConnectTestEngine(t, SafetyPolicy{})
	eng.SetConnector(func(context.Context, *config.Options) (*client.Session, error) {
		return nil, fmt.Errorf("dns lookup failed for mongodb+%s", "srv://alice:Secret456@missing.example.net/db")
	})
	_, err := eng.Eval(`\connect mongodb://alice:Secret789@host:27017/db`)
	if err == nil {
		t.Fatal("expected error")
	}
	for _, secret := range []string{"Secret456", "Secret789"} {
		if strings.Contains(err.Error(), secret) {
			t.Fatalf("error leaked %q: %q", secret, err.Error())
		}
	}
}
