package engine

import (
	"bytes"
	"context"
	"fmt"
	"os"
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
	eng := New(sess, output.New(&buf, "", false))
	eng.SetInteractive(true)
	return eng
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

func TestCompletionVariablesFromEvalFileAndLoad(t *testing.T) {
	eng := newNoDBCompletionEngine(t)
	dir := t.TempDir()
	initFile := dir + "/init.js"
	if err := os.WriteFile(initFile, []byte("let alpha=1; const beta=2; var gamma=3; function delta(){}"), 0600); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	if err := eng.EvalFile(initFile); err != nil {
		t.Fatalf("EvalFile: %v", err)
	}
	got := eng.CompletionJSVariables()
	for _, want := range []string{"alpha", "beta", "gamma", "delta"} {
		found := false
		for _, name := range got {
			if name == want {
				found = true
				break
			}
		}
		if !found {
			t.Fatalf("EvalFile CompletionJSVariables() = %v missing %q", got, want)
		}
	}

	loadFile := dir + "/loaded.js"
	if err := os.WriteFile(loadFile, []byte("let loadedOne = 1; const loadedTwo = 2; var loadedThree = 3; function loadedFour(){}"), 0600); err != nil {
		t.Fatalf("WriteFile loaded: %v", err)
	}
	if _, err := eng.Eval(fmt.Sprintf("load(%q)", loadFile)); err != nil {
		t.Fatalf("load: %v", err)
	}
	got = eng.CompletionJSVariables()
	for _, want := range []string{"loadedOne", "loadedTwo", "loadedThree", "loadedFour"} {
		found := false
		for _, name := range got {
			if name == want {
				found = true
				break
			}
		}
		if !found {
			t.Fatalf("load CompletionJSVariables() = %v missing %q", got, want)
		}
	}
}

func TestCompletionFieldsSamplingBounds(t *testing.T) {
	if completionSampleLimit != 20 {
		t.Fatalf("completionSampleLimit = %d, want 20", completionSampleLimit)
	}
	if completionSampleMaxTimeMS <= 0 || completionSampleMaxTimeMS > 200 {
		t.Fatalf("completionSampleMaxTimeMS = %d, want within 200ms budget", completionSampleMaxTimeMS)
	}
}

func TestUseAcceptsFullRestDatabaseName(t *testing.T) {
	eng := newNoDBCompletionEngine(t)
	if _, err := eng.Eval(`use "my db"`); err != nil {
		t.Fatalf("use quoted: %v", err)
	}
	if eng.CompletionCurrentDB() != "my db" {
		t.Fatalf("quoted use db = %q", eng.CompletionCurrentDB())
	}
	if _, err := eng.Eval(`use my db`); err != nil {
		t.Fatalf("use unquoted spaces: %v", err)
	}
	if eng.CompletionCurrentDB() != "my db" {
		t.Fatalf("unquoted use db = %q", eng.CompletionCurrentDB())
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

func TestRecordJSVariablesSkippedWhenNonInteractive(t *testing.T) {
	opts, _, err := config.Parse([]string{"--nodb"})
	if err != nil {
		t.Fatalf("config.Parse: %v", err)
	}
	sess, err := client.Connect(context.Background(), opts)
	if err != nil {
		t.Fatalf("client.Connect: %v", err)
	}
	defer sess.Close(context.Background())

	var buf bytes.Buffer
	eng := New(sess, output.New(&buf, "", false))
	defer eng.Close()

	// Default non-interactive engine should skip recordJSVariables AST parsing.
	if _, err := eng.Eval(`let skippedLet = 1; const skippedConst = 2;`); err != nil {
		t.Fatalf("Eval non-interactive: %v", err)
	}
	eng.varsMu.RLock()
	n := len(eng.declaredVars)
	eng.varsMu.RUnlock()
	if n != 0 {
		t.Fatalf("declaredVars populated in non-interactive mode: %d entries", n)
	}

	// Enabling TrackJSVars (used by --shell init scripts) records declarations.
	eng.SetTrackJSVars(true)
	if _, err := eng.Eval(`let trackedLet = 3; const trackedConst = 4;`); err != nil {
		t.Fatalf("Eval tracked: %v", err)
	}
	got := eng.CompletionJSVariables()
	for _, want := range []string{"trackedLet", "trackedConst"} {
		found := false
		for _, name := range got {
			if name == want {
				found = true
				break
			}
		}
		if !found {
			t.Fatalf("CompletionJSVariables() = %v missing %q", got, want)
		}
	}
}
