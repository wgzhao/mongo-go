//go:build integration

package engine

import (
	"bytes"
	"context"
	"fmt"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/wgzhao/mongo-go/internal/client"
	"github.com/wgzhao/mongo-go/internal/config"
	"github.com/wgzhao/mongo-go/internal/output"
)

func integrationURIForDB(t *testing.T, dbName string) string {
	t.Helper()
	raw := os.Getenv("MONGO_TEST_URI")
	if raw == "" {
		t.Skip("MONGO_TEST_URI not set; skipping integration test")
	}
	u, err := url.Parse(raw)
	if err != nil {
		t.Fatalf("parse MONGO_TEST_URI: %v", err)
	}
	u.Path = "/" + dbName
	u.RawPath = ""
	return u.String()
}

func TestIntegrationConnectSwitchesDatabaseAndIsIdempotent(t *testing.T) {
	sess, eng, buf, db1 := setupIntegrationEngine(t)
	db2 := fmt.Sprintf("%s_switched_%d", db1, time.Now().UnixNano())
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		_ = sess.SiblingDB(db2).Drop(ctx)
	})

	mustEval(t, eng, buf, `db.items.insertOne({_id: 1, where: "old"})`)

	uri2 := integrationURIForDB(t, db2)
	if _, err := eng.Eval(`\connect ` + uri2); err != nil {
		t.Fatalf("\\connect to new db failed: %v", err)
	}
	if got := sess.CurrentDB(); got != db2 {
		t.Fatalf("CurrentDB = %q, want %q", got, db2)
	}
	if !strings.Contains(sess.Prompt(), db2+">") {
		t.Fatalf("prompt not updated for new db: %q", sess.Prompt())
	}
	mustEval(t, eng, buf, `db.items.insertOne({_id: 2, where: "new"})`)
	out := mustEval(t, eng, buf, `db.items.findOne({_id: 2}).where`)
	if !strings.Contains(out, "new") {
		t.Fatalf("query after switch did not hit new db: %q", out)
	}
	// Old database still holds only its own document.
	oldCount, err := sess.SiblingDB(db1).Collection("items").CountDocuments(context.Background(), map[string]any{})
	if err != nil {
		t.Fatalf("count old db: %v", err)
	}
	if oldCount != 1 {
		t.Fatalf("old db count = %d, want 1", oldCount)
	}

	// Connecting to the exact same URI is allowed and idempotent.
	if _, err := eng.Eval(`\connect ` + uri2); err != nil {
		t.Fatalf("idempotent same-URI reconnect failed: %v", err)
	}
	if sess.CurrentDB() != db2 {
		t.Fatalf("CurrentDB after same-URI reconnect = %q, want %q", sess.CurrentDB(), db2)
	}
	out = mustEval(t, eng, buf, `db.items.countDocuments()`)
	if strings.TrimSpace(out) != "1" {
		t.Fatalf("count after same-URI reconnect = %q, want 1", out)
	}
}

func TestIntegrationConnectFailurePreservesOldSessionState(t *testing.T) {
	sess, eng, buf, db1 := setupIntegrationEngine(t)
	cp := *eng.connectBase
	cp.ConnTimeout = 300 * time.Millisecond
	eng.SetConnectBase(&cp)

	mustEval(t, eng, buf, `var keep = "old-value"`)
	mustEval(t, eng, buf, `\limit 7`)
	mustEval(t, eng, buf, `\timing on`)
	mustEval(t, eng, buf, `\format json`)
	mustEval(t, eng, buf, `\pset pager off`)
	mustEval(t, eng, buf, `db.items.insertOne({_id: 1, where: "old"})`)
	mustEval(t, eng, buf, `SELECT _id FROM items`)
	lastQuery := eng.lastQuery

	_, err := eng.Eval(`\connect mongodb://alice:Secret123@127.0.0.1:1/?directConnection=true`)
	if err == nil {
		t.Fatal("expected connect failure to unreachable host")
	}
	if !strings.Contains(err.Error(), "existing connection preserved") {
		t.Fatalf("unexpected failure error: %v", err)
	}
	if strings.Contains(err.Error(), "Secret123") {
		t.Fatalf("error leaked password: %v", err)
	}
	if sess.CurrentDB() != db1 || !sess.Connected() {
		t.Fatalf("old connection changed on failure: connected=%v db=%q", sess.Connected(), sess.CurrentDB())
	}
	if eng.lastQuery != lastQuery {
		t.Fatalf("last query changed on failure: %q -> %q", lastQuery, eng.lastQuery)
	}
	if eng.MaxRows() != 7 || !eng.timing || eng.sqlFormat != "json" || eng.Pager().Enabled() {
		t.Fatalf("settings changed on failure: rows=%d timing=%v format=%q pager=%v", eng.MaxRows(), eng.timing, eng.sqlFormat, eng.Pager().Enabled())
	}
	out := mustEval(t, eng, buf, `print("STATE=" + keep + "|" + db.items.countDocuments())`)
	if !strings.Contains(out, `STATE=old-value|1`) {
		t.Fatalf("old session unusable after failure: %q", out)
	}
}

func TestIntegrationConnectReadonlyStillBlocksWrites(t *testing.T) {
	sess, eng, buf, _ := setupIntegrationEngine(t)
	db2 := fmt.Sprintf("mongo_go_it_ro_%d", time.Now().UnixNano())
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		_ = sess.SiblingDB(db2).Drop(ctx)
	})
	eng.SetSafetyPolicy(SafetyPolicy{ReadOnly: true})
	if _, err := eng.Eval(`\connect ` + integrationURIForDB(t, db2)); err != nil {
		t.Fatalf("\\connect under --readonly failed: %v", err)
	}
	if sess.CurrentDB() != db2 || !sess.Connected() {
		t.Fatalf("connect did not switch under readonly: connected=%v db=%q", sess.Connected(), sess.CurrentDB())
	}
	_, err := eng.Eval(`db.items.insertOne({a: 1})`)
	if err == nil || !IsSecurityError(err) || !strings.Contains(err.Error(), "--readonly") {
		t.Fatalf("write after real switch must stay blocked by --readonly, got %v", err)
	}
	if eng.FinalExitCode() != 3 {
		t.Fatalf("FinalExitCode = %d, want 3", eng.FinalExitCode())
	}
	out := mustEval(t, eng, buf, `db.items.countDocuments()`)
	if strings.TrimSpace(out) != "0" {
		t.Fatalf("readonly write should not have created data, count=%q", out)
	}
}

func TestIntegrationConnectFromNoDB(t *testing.T) {
	uri := os.Getenv("MONGO_TEST_URI")
	if uri == "" {
		t.Skip("MONGO_TEST_URI not set; skipping integration test")
	}
	opts, _, err := config.Parse([]string{"--nodb"})
	if err != nil {
		t.Fatalf("config.Parse --nodb: %v", err)
	}
	sess, err := client.Connect(context.Background(), opts)
	if err != nil {
		t.Fatalf("client.Connect --nodb: %v", err)
	}
	if sess.Connected() {
		t.Fatal("expected --nodb session to start disconnected")
	}
	var buf, errBuf bytes.Buffer
	eng := New(sess, output.New(&buf, "", false))
	eng.SetErrOut(&errBuf)
	eng.SetConnectBase(opts)
	dbName := fmt.Sprintf("mongo_go_it_nodb_%d", time.Now().UnixNano())
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		_ = sess.SiblingDB(dbName).Drop(ctx)
		_ = eng.Close()
		_ = sess.Close(ctx)
	})

	uri = integrationURIForDB(t, dbName)
	if _, err := eng.Eval(`\connect ` + uri); err != nil {
		t.Fatalf("\\connect from --nodb failed: %v", err)
	}
	if !sess.Connected() || sess.CurrentDB() != dbName {
		t.Fatalf("--nodb connect state: connected=%v db=%q", sess.Connected(), sess.CurrentDB())
	}
	mustEval(t, eng, &buf, `db.items.insertOne({_id: 1, ok: true})`)
	out := mustEval(t, eng, &buf, `db.items.findOne({_id: 1}).ok`)
	if !strings.Contains(out, "true") {
		t.Fatalf("query after --nodb \\connect failed: %q", out)
	}
}

func TestIntegrationConnectClearsWatchAndInvalidatesOldHandles(t *testing.T) {
	sess, eng, buf, _ := setupIntegrationEngine(t)
	db2 := fmt.Sprintf("mongo_go_it_handles_%d", time.Now().UnixNano())
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		_ = sess.SiblingDB(db2).Drop(ctx)
	})
	mustEval(t, eng, buf, `db.items.insertOne({_id: 1})`)
	mustEval(t, eng, buf, `SELECT _id FROM items`)
	mustEval(t, eng, buf, `var c = db.items.find({}); var m = db.getMongo(); var keep = 77`)

	if _, err := eng.Eval(`\connect ` + integrationURIForDB(t, db2)); err != nil {
		t.Fatalf("\\connect: %v", err)
	}
	if _, err := eng.Eval(`\watch 0.01 1`); err == nil || !strings.Contains(err.Error(), "no previous executable read-only query") {
		t.Fatalf("\\watch after switch should not replay old query, got %v", err)
	}
	if _, err := eng.Eval(`c.toArray()`); err == nil || !strings.Contains(err.Error(), "连接已切换/已关闭") {
		t.Fatalf("old cursor should fail with connection-switched error, got %v", err)
	}
	if _, err := eng.Eval(`m.getDBNames()`); err == nil || !strings.Contains(err.Error(), "连接已切换/已关闭") {
		t.Fatalf("old getMongo handle should fail with connection-switched error, got %v", err)
	}
	out := mustEval(t, eng, buf, `print("KEEP=" + keep + " DB=" + db.getName())`)
	if !strings.Contains(out, "KEEP=77 DB="+db2) {
		t.Fatalf("variables/current db wrong after switch: %q", out)
	}
}
