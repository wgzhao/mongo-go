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

func TestReadOnlyBlocksServerSideJSOperators(t *testing.T) {
	cases := []struct {
		name string
		expr string
		op   string
	}{
		{
			name: "find with $where",
			expr: `db.users.find({ $where: "this.age > 18" })`,
			op:   "$where",
		},
		{
			name: "find nested $where",
			expr: `db.users.find({ $and: [{ active: true }, { $where: "1 == 1" }] })`,
			op:   "$where",
		},
		{
			name: "findOne with $where",
			expr: `db.users.findOne({ $where: "this.x == 1" })`,
			op:   "$where",
		},
		{
			name: "countDocuments with $where",
			expr: `db.users.countDocuments({ $where: "this.x == 1" })`,
			op:   "$where",
		},
		{
			name: "distinct with $where",
			expr: `db.users.distinct("name", { $where: "this.x == 1" })`,
			op:   "$where",
		},
		{
			name: "aggregate with $function",
			expr: `db.users.aggregate([{ $addFields: { y: { $function: { body: "function(x){return x}", args: ["$x"], lang: "js" } } } }])`,
			op:   "$function",
		},
		{
			name: "aggregate with $accumulator",
			expr: `db.users.aggregate([{ $group: { _id: null, total: { $accumulator: { init: "function(){return 0}", accumulate: "function(s,v){return s+v}", accumulateArgs: ["$v"], merge: "function(a,b){return a+b}", lang: "js" } } } }])`,
			op:   "$accumulator",
		},
		{
			name: "runCommand find with $where",
			expr: `db.runCommand({ find: "users", filter: { $where: "true" } })`,
			op:   "$where",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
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
			eng.SetSafetyPolicy(SafetyPolicy{ReadOnly: true})

			_, evalErr := eng.Eval(tc.expr)
			if evalErr == nil {
				t.Fatalf("expected --readonly to block %s, got nil error", tc.expr)
			}
			if !IsSecurityError(evalErr) {
				t.Fatalf("expected SecurityError, got %T: %v", evalErr, evalErr)
			}
			if !strings.Contains(evalErr.Error(), tc.op) {
				t.Fatalf("expected error to mention %s, got %q", tc.op, evalErr.Error())
			}
			if !eng.SecurityBlocked() {
				t.Fatal("expected SecurityBlocked() to be true")
			}
		})
	}
}
