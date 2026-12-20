//go:build integration

package main

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/wgzhao/mongo-go/internal/client"
	"github.com/wgzhao/mongo-go/internal/config"
	"github.com/wgzhao/mongo-go/internal/engine"
	"github.com/wgzhao/mongo-go/internal/output"
)

func TestIntegrationShellInitConnectQueriesFinalTarget(t *testing.T) {
	uri := os.Getenv("MONGO_TEST_URI")
	if uri == "" {
		t.Skip("MONGO_TEST_URI not set; skipping CLI integration test")
	}
	base := fmt.Sprintf("mongo_go_shell_connect_it_%d", time.Now().UnixNano())
	dbA, dbB := base+"_a", base+"_b"
	uriA := withDatabase(uri, dbA)
	uriB := withDatabase(uri, dbB)

	opts, _, err := config.Parse([]string{uriA, "--shell", "--quiet", "--eval",
		`db.items.insertOne({which: "A"}); \connect ` + uriB + `; db.items.insertOne({which: "B"}); print("INIT_WHICH=" + db.items.findOne({}).which)`})
	if err != nil {
		t.Fatalf("config.Parse: %v", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	sess, err := client.Connect(ctx, opts)
	if err != nil {
		t.Fatalf("client.Connect: %v", err)
	}
	var out, errOut bytes.Buffer
	eng := engine.New(sess, output.New(&out, "", false))
	t.Cleanup(func() {
		cleanupCtx, cleanupCancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cleanupCancel()
		_ = sess.SiblingDB(dbA).Drop(cleanupCtx)
		_ = sess.SiblingDB(dbB).Drop(cleanupCtx)
		_ = eng.Close()
		_ = sess.Close(cleanupCtx)
	})

	type replResult struct {
		called bool
		db     string
		which  string
	}
	var result replResult
	code := runSessionIO(sess, eng, opts, strings.NewReader(""), &errOut, true, false, noopBanner,
		func(s *client.Session, e *engine.Engine, _ bool) error {
			result.called = true
			result.db = s.CurrentDB()
			out.Reset()
			if _, err := e.Eval(`db.items.findOne({}).which`); err != nil {
				return err
			}
			result.which = strings.TrimSpace(out.String())
			return nil
		})
	if code != 0 || !result.called {
		t.Fatalf("code=%d called=%v stderr=%q", code, result.called, errOut.String())
	}
	if result.db != dbB || result.which != "B" {
		t.Fatalf("REPL query target = db %q, which %q; want db %q and B", result.db, result.which, dbB)
	}
	if !strings.Contains(out.String(), "INIT_WHICH=B") && !strings.Contains(out.String(), `which: 'B'`) && result.which != "B" {
		t.Fatalf("unexpected output: %q", out.String())
	}
	if strings.Contains(out.String()+errOut.String(), "INIT_WHICH=A") {
		t.Fatalf("init query published A after switch: stdout=%q stderr=%q", out.String(), errOut.String())
	}
	countA, err := sess.SiblingDB(dbA).Collection("items").CountDocuments(context.Background(), map[string]any{})
	if err != nil {
		t.Fatalf("count A: %v", err)
	}
	countB, err := sess.SiblingDB(dbB).Collection("items").CountDocuments(context.Background(), map[string]any{})
	if err != nil {
		t.Fatalf("count B: %v", err)
	}
	if countA != 1 || countB != 1 {
		t.Fatalf("db counts with real \\connect: A=%d B=%d, want 1 and 1", countA, countB)
	}
}
