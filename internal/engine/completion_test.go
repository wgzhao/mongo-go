package engine

import (
	"bytes"
	"context"
	"testing"

	"github.com/wgzhao/mongo-go/internal/client"
	"github.com/wgzhao/mongo-go/internal/config"
	"github.com/wgzhao/mongo-go/internal/output"
)

func newNoDBCompletionEngine(t *testing.T) *Engine {
	t.Helper()
	opts, _, err := config.Parse([]string{"--nodb"})
	if err != nil {
		t.Fatalf("config.Parse: %v", err)
	}
	sess, err := client.Connect(context.Background(), opts)
	if err != nil {
		t.Fatalf("client.Connect: %v", err)
	}
	t.Cleanup(func() { _ = sess.Close(context.Background()) })
	var buf bytes.Buffer
	return New(sess, output.New(&buf, "", false))
}

func TestCompletionJSVariablesTracksDeclarations(t *testing.T) {
	eng := newNoDBCompletionEngine(t)
	if _, err := eng.Eval(`var alpha = 1; let beta = 2; const gamma = 3; delta = 4; function zeta() {}`); err != nil {
		t.Fatalf("Eval: %v", err)
	}
	got := eng.CompletionJSVariables()
	want := map[string]bool{"alpha": true, "beta": true, "gamma": true, "delta": true, "zeta": true}
	for _, name := range got {
		if want[name] {
			delete(want, name)
		}
	}
	if len(want) != 0 {
		t.Fatalf("CompletionJSVariables() = %v missing %v", got, want)
	}
	for _, builtin := range []string{"db", "print", "JSON", "Object", "globalThis"} {
		for _, name := range got {
			if name == builtin {
				t.Fatalf("CompletionJSVariables() included builtin %q in %v", builtin, got)
			}
		}
	}
}

func TestCompletionCatalogDisconnectedDegrades(t *testing.T) {
	eng := newNoDBCompletionEngine(t)
	if dbs, err := eng.CompletionDatabaseNames(context.Background()); err == nil || len(dbs) != 0 {
		t.Fatalf("CompletionDatabaseNames in --nodb = %v, %v; want error", dbs, err)
	}
	if colls, err := eng.CompletionCollectionNames(context.Background(), "app"); err == nil || len(colls) != 0 {
		t.Fatalf("CompletionCollectionNames in --nodb = %v, %v; want error", colls, err)
	}
	if fields, err := eng.CompletionFields(context.Background(), "app", "users"); err == nil || len(fields) != 0 {
		t.Fatalf("CompletionFields in --nodb = %v, %v; want error", fields, err)
	}
}

func TestCompletionRevisionTracksSessionChanges(t *testing.T) {
	opts, _, err := config.Parse([]string{"--nodb"})
	if err != nil {
		t.Fatalf("config.Parse: %v", err)
	}
	sess, err := client.Connect(context.Background(), opts)
	if err != nil {
		t.Fatalf("Connect: %v", err)
	}
	start := sess.CatalogRevision()
	sess.UseDB("next")
	afterUse := sess.CatalogRevision()
	if afterUse == start {
		t.Fatalf("UseDB did not change CatalogRevision (%d)", start)
	}
	// Failed connects never call Adopt, so revision stays unchanged.
	if sess.CatalogRevision() != afterUse {
		t.Fatalf("unexpected revision change without connect")
	}
	next, err := client.Connect(context.Background(), opts)
	if err != nil {
		t.Fatalf("Connect next: %v", err)
	}
	sess.Adopt(next)
	if sess.CatalogRevision() == afterUse {
		t.Fatalf("Adopt did not change CatalogRevision (%d)", afterUse)
	}
}
