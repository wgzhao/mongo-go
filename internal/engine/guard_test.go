package engine

import (
	"bytes"
	"context"
	"strings"
	"testing"

	"go.mongodb.org/mongo-driver/v2/bson"

	"github.com/wgzhao/mongo-go/internal/client"
	"github.com/wgzhao/mongo-go/internal/config"
	"github.com/wgzhao/mongo-go/internal/output"
)

func newGuardNoDBEngine(t *testing.T, policy SafetyPolicy) (*Engine, *bytes.Buffer, *bytes.Buffer) {
	t.Helper()
	opts, _, err := config.Parse([]string{"--nodb"})
	if err != nil {
		t.Fatalf("config.Parse: %v", err)
	}
	sess, err := client.Connect(context.Background(), opts)
	if err != nil {
		t.Fatalf("client.Connect: %v", err)
	}
	var out, errOut bytes.Buffer
	eng := New(sess, output.New(&out, "", false))
	eng.SetErrOut(&errOut)
	eng.SetSafetyPolicy(policy)
	t.Cleanup(func() { _ = eng.Close() })
	return eng, &out, &errOut
}

func TestWriteGuardRawCommandClassification(t *testing.T) {
	g := NewWriteGuard()
	check := func(name string, cmd bson.D, want OpCategory) {
		t.Helper()
		res := g.Check(WriteOp{Kind: OpKindCommand, Command: cmd, DB: "test"}, SafetyPolicy{})
		if res.Category != want {
			t.Errorf("command %s: category = %s, want %s", name, res.Category, want)
		}
	}

	// Fail-closed server read whitelist.
	for _, cmd := range []string{
		"find", "count", "distinct", "listDatabases", "listCollections", "listIndexes",
		"dbStats", "collStats", "dataSize", "buildInfo", "hello", "isMaster", "ping",
		"serverStatus", "hostInfo", "replSetGetStatus", "replSetGetConfig", "currentOp",
		"connectionStatus", "getParameter", "getLog", "getCmdLineOpts", "usersInfo",
		"rolesInfo", "getMore", "killCursors",
	} {
		check(cmd, bson.D{{Key: cmd, Value: 1}}, OpRead)
	}

	// explain recursively classifies the wrapped command.
	check("explain find", bson.D{{Key: "explain", Value: bson.D{{Key: "find", Value: "u"}, {Key: "filter", Value: bson.D{}}}}}, OpRead)
	check("explain update", bson.D{{Key: "explain", Value: bson.D{{Key: "update", Value: "u"}}}}, OpWrite)
	check("explain drop", bson.D{{Key: "explain", Value: bson.D{{Key: "drop", Value: "u"}}}}, OpDestructive)
	check("explain unknown", bson.D{{Key: "explain", Value: bson.D{{Key: "mystery", Value: 1}}}}, OpUnknown)
	check("explain string", bson.D{{Key: "explain", Value: "find"}}, OpRead)

	// aggregate pipeline recursion including $unionWith.
	check("aggregate match", bson.D{{Key: "aggregate", Value: "u"}, {Key: "pipeline", Value: bson.A{bson.D{{Key: "$match", Value: bson.D{}}}}}}, OpRead)
	check("aggregate lookup", bson.D{{Key: "aggregate", Value: "u"}, {Key: "pipeline", Value: bson.A{bson.D{{Key: "$lookup", Value: bson.D{{Key: "from", Value: "x"}, {Key: "pipeline", Value: bson.A{bson.D{{Key: "$out", Value: "y"}}}}}}}}}}, OpRead)
	check("aggregate merge", bson.D{{Key: "aggregate", Value: "u"}, {Key: "pipeline", Value: bson.A{bson.D{{Key: "$merge", Value: "x"}}}}}, OpWrite)
	check("aggregate out", bson.D{{Key: "aggregate", Value: "u"}, {Key: "pipeline", Value: bson.A{bson.D{{Key: "$out", Value: "x"}}}}}, OpDestructive)
	check("aggregate unionWith out", bson.D{{Key: "aggregate", Value: "u"}, {Key: "pipeline", Value: bson.A{
		bson.D{{Key: "$unionWith", Value: bson.D{{Key: "coll", Value: "v"}, {Key: "pipeline", Value: bson.A{bson.D{{Key: "$out", Value: "z"}}}}}}},
	}}}, OpDestructive)
	check("aggregate unionWith merge", bson.D{{Key: "aggregate", Value: "u"}, {Key: "pipeline", Value: bson.A{
		bson.D{{Key: "$unionWith", Value: bson.D{{Key: "coll", Value: "v"}, {Key: "pipeline", Value: bson.A{bson.D{{Key: "$merge", Value: "z"}}}}}}},
	}}}, OpWrite)

	// mapReduce inline only is read; any other out is write.
	check("mapReduce inline", bson.D{{Key: "mapReduce", Value: "u"}, {Key: "out", Value: bson.D{{Key: "inline", Value: 1}}}}, OpRead)
	check("mapReduce replace", bson.D{{Key: "mapReduce", Value: "u"}, {Key: "out", Value: bson.D{{Key: "replace", Value: "x"}}}}, OpWrite)
	check("mapReduce collection", bson.D{{Key: "mapReduce", Value: "u"}, {Key: "out", Value: "x"}}, OpWrite)

	// profile -1 read, other levels write.
	check("profile get", bson.D{{Key: "profile", Value: int32(-1)}}, OpRead)
	check("profile set", bson.D{{Key: "profile", Value: int32(2)}}, OpWrite)

	// Known write commands.
	for _, cmd := range []string{
		"create", "insert", "update", "delete", "findAndModify", "renameCollection",
		"createIndexes", "dropIndex", "collMod", "createUser", "dropUser",
	} {
		check(cmd, bson.D{{Key: cmd, Value: "u"}}, OpWrite)
	}

	// Destructive commands.
	check("drop", bson.D{{Key: "drop", Value: "u"}}, OpDestructive)
	check("dropDatabase", bson.D{{Key: "dropDatabase", Value: 1}}, OpDestructive)
	check("dropIndexes all", bson.D{{Key: "dropIndexes", Value: "u"}}, OpDestructive)
	check("dropIndexes star", bson.D{{Key: "dropIndexes", Value: "u"}, {Key: "index", Value: "*"}}, OpDestructive)
	check("dropIndexes one", bson.D{{Key: "dropIndexes", Value: "u"}, {Key: "index", Value: "a_1"}}, OpWrite)

	// Unknown fail-closed.
	check("unknown", bson.D{{Key: "someNewCommand", Value: 1}}, OpUnknown)
	check("empty", bson.D{}, OpUnknown)
}

func TestWriteGuardJSMethodClassification(t *testing.T) {
	g := NewWriteGuard()
	check := func(name string, op WriteOp, want OpCategory) {
		t.Helper()
		op.Kind = OpKindJS
		op.Name = name
		if op.DB == "" {
			op.DB = "test"
		}
		if op.Collection == "" && name != "dropDatabase" && name != "createCollection" && name != "runCommand" {
			op.Collection = "u"
		}
		res := g.Check(op, SafetyPolicy{})
		if res.Category != want {
			t.Errorf("js %s: category = %s, want %s", name, res.Category, want)
		}
	}

	for _, r := range []string{
		"getName", "getFullName", "find", "findOne", "countDocuments", "count",
		"estimatedDocumentCount", "distinct", "getIndexes", "stats", "dataSize",
		"storageSize", "totalIndexSize", "totalSize", "isCapped", "validate",
	} {
		check(r, WriteOp{}, OpRead)
	}
	for _, w := range []string{
		"insertOne", "insertMany", "insert", "save", "updateOne", "replaceOne",
		"deleteOne", "createIndex", "createIndexes", "dropIndex", "renameCollection",
		"createCollection", "createView", "createUser", "dropUser",
		"setProfilingLevel", "killOp",
	} {
		check(w, WriteOp{}, OpWrite)
	}

	check("aggregate", WriteOp{Pipeline: bson.A{bson.D{{Key: "$match", Value: bson.D{}}}}}, OpRead)
	check("aggregate", WriteOp{Pipeline: bson.A{bson.D{{Key: "$merge", Value: "x"}}}}, OpWrite)
	check("aggregate", WriteOp{Pipeline: bson.A{bson.D{{Key: "$out", Value: "x"}}}}, OpDestructive)
	check("aggregate", WriteOp{Pipeline: bson.A{bson.D{{Key: "$unionWith", Value: bson.D{{Key: "pipeline", Value: bson.A{bson.D{{Key: "$out", Value: "x"}}}}}}}}}, OpDestructive)

	// Multi-document wipe methods: empty/missing filter is destructive.
	for _, m := range []string{"deleteMany", "updateMany", "remove"} {
		check(m, WriteOp{FilterProvided: false}, OpDestructive)
		check(m, WriteOp{FilterProvided: true, Filter: bson.D{}}, OpDestructive)
		check(m, WriteOp{FilterProvided: true, Filter: bson.D{{Key: "a", Value: 1}}}, OpWrite)
	}
	// update: multi:true + empty filter destructive; single or filtered is write.
	check("update", WriteOp{FilterProvided: false}, OpWrite)
	check("update", WriteOp{FilterProvided: true, Filter: bson.D{}, Multi: true}, OpDestructive)
	check("update", WriteOp{FilterProvided: true, Filter: bson.D{{Key: "a", Value: 1}}, Multi: true}, OpWrite)
	for _, m := range []string{"findOneAndDelete", "findOneAndUpdate", "findOneAndReplace"} {
		check(m, WriteOp{FilterProvided: false}, OpDestructive)
		check(m, WriteOp{FilterProvided: true, Filter: bson.D{}}, OpDestructive)
		check(m, WriteOp{FilterProvided: true, Filter: bson.D{{Key: "_id", Value: 1}}}, OpWrite)
	}
	check("drop", WriteOp{}, OpDestructive)
	check("dropDatabase", WriteOp{}, OpDestructive)
	check("dropIndexes", WriteOp{DropAll: true}, OpDestructive)
	check("dropIndexes", WriteOp{DropAll: false}, OpWrite)

	empty := BulkAction{Name: "deleteMany", FilterProvided: false}
	emptyDoc := BulkAction{Name: "updateMany", FilterProvided: true, Filter: bson.D{}}
	filtered := BulkAction{Name: "deleteMany", FilterProvided: true, Filter: bson.D{{Key: "a", Value: 1}}}
	singleEmpty := BulkAction{Name: "deleteOne", FilterProvided: true, Filter: bson.D{}}
	singleUpdate := BulkAction{Name: "updateOne", FilterProvided: true, Filter: bson.D{}}
	check("bulkWrite", WriteOp{BulkActions: []BulkAction{singleEmpty, singleUpdate, filtered}}, OpWrite)
	check("bulkWrite", WriteOp{BulkActions: []BulkAction{singleEmpty, empty}}, OpDestructive)
	check("bulkWrite", WriteOp{BulkActions: []BulkAction{emptyDoc}}, OpDestructive)

	// Bulk execute path.
	res := g.Check(WriteOp{Kind: OpKindBulkExecute, BulkActions: []BulkAction{empty}}, SafetyPolicy{})
	if res.Category != OpDestructive {
		t.Errorf("bulk execute empty filter category = %s, want destructive", res.Category)
	}
	res = g.Check(WriteOp{Kind: OpKindBulkExecute, BulkActions: []BulkAction{filtered}}, SafetyPolicy{})
	if res.Category != OpWrite {
		t.Errorf("bulk execute filtered category = %s, want write", res.Category)
	}
}

func TestWriteGuardPolicyMatrix(t *testing.T) {
	g := NewWriteGuard()
	write := WriteOp{Kind: OpKindJS, Name: "insertOne", DB: "test", Collection: "u", Summary: "db.test.u.insertOne({})"}
	read := WriteOp{Kind: OpKindJS, Name: "find", DB: "test", Collection: "u", Summary: "db.test.u.find({})"}
	destructive := WriteOp{Kind: OpKindJS, Name: "deleteMany", DB: "test", Collection: "u", Summary: "db.test.u.deleteMany({})", FilterProvided: true, Filter: bson.D{}}
	unknown := WriteOp{Kind: OpKindCommand, Command: bson.D{{Key: "mystery", Value: 1}}, DB: "test", Summary: "db.test.runCommand({mystery:1})"}

	cases := []struct {
		name   string
		op     WriteOp
		policy SafetyPolicy
		want   GuardDecision
		reason string
	}{
		{"readonly read", read, SafetyPolicy{ReadOnly: true}, GuardAllow, ""},
		{"readonly write", write, SafetyPolicy{ReadOnly: true}, GuardBlockedReadOnly, "write blocked by --readonly"},
		{"readonly destructive", destructive, SafetyPolicy{ReadOnly: true}, GuardBlockedReadOnly, "write blocked by --readonly"},
		{"readonly unknown", unknown, SafetyPolicy{ReadOnly: true}, GuardBlockedReadOnly, "write blocked by --readonly"},
		{"readonly beats yes+dryrun", destructive, SafetyPolicy{ReadOnly: true, DryRun: true, Yes: true}, GuardBlockedReadOnly, "write blocked by --readonly"},
		{"dryrun read", read, SafetyPolicy{DryRun: true}, GuardAllow, ""},
		{"dryrun write", write, SafetyPolicy{DryRun: true}, GuardDryRunPreview, "db.test.u.insertOne({})"},
		{"dryrun destructive", destructive, SafetyPolicy{DryRun: true}, GuardDryRunPreview, "db.test.u.deleteMany({})"},
		{"dryrun beats yes", destructive, SafetyPolicy{DryRun: true, Yes: true}, GuardDryRunPreview, "db.test.u.deleteMany({})"},
		{"dryrun unknown", unknown, SafetyPolicy{DryRun: true}, GuardBlockedUnknown, "command not allowed under --dry-run"},
		{"normal write", write, SafetyPolicy{}, GuardAllow, ""},
		{"normal unknown allowed", unknown, SafetyPolicy{}, GuardAllow, ""},
		{"destructive non-repl no yes", destructive, SafetyPolicy{}, GuardNeedsYes, "--yes"},
		{"destructive non-repl yes", destructive, SafetyPolicy{Yes: true}, GuardAllow, ""},
		{"destructive repl no yes", destructive, SafetyPolicy{IsREPL: true}, GuardNeedsConfirm, ""},
		{"destructive repl yes", destructive, SafetyPolicy{IsREPL: true, Yes: true}, GuardAllow, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			res := g.Check(tc.op, tc.policy)
			if res.Decision != tc.want {
				t.Fatalf("decision = %v, want %v (reason=%q warning=%q)", res.Decision, tc.want, res.Reason, res.Warning)
			}
			if tc.reason != "" && !strings.Contains(res.Reason, tc.reason) {
				t.Fatalf("reason %q does not contain %q", res.Reason, tc.reason)
			}
			if tc.want == GuardNeedsConfirm && !strings.Contains(res.Warning, "DELETE ALL DOCUMENTS") {
				t.Fatalf("expected DELETE ALL DOCUMENTS warning, got %q", res.Warning)
			}
		})
	}
}

var dryRunWriteExprs = []string{
	`db.users.insertOne({a:1})`,
	`db.users.insertMany([{a:1}])`,
	`db.users.insert({a:1})`,
	`db.users.save({a:1})`,
	`db.users.updateOne({a:1}, {$set:{a:2}})`,
	`db.users.updateMany({a:1}, {$set:{a:2}})`,
	`db.users.update({a:1}, {$set:{a:2}})`,
	`db.users.update({}, {$set:{a:2}}, {multi:true})`,
	`db.users.replaceOne({a:1}, {a:2})`,
	`db.users.deleteOne({a:1})`,
	`db.users.deleteMany({a:1})`,
	`db.users.deleteMany({})`,
	`db.users.remove({})`,
	`db.users.findOneAndDelete({a:1})`,
	`db.users.findOneAndDelete()`,
	`db.users.findOneAndUpdate({a:1}, {$set:{a:2}})`,
	`db.users.findOneAndReplace({a:1}, {a:2})`,
	`db.users.bulkWrite([{insertOne:{document:{a:1}}}])`,
	`db.users.initializeOrderedBulkOp().insert({a:1}).execute()`,
	`db.users.initializeUnorderedBulkOp().find({}).remove().execute()`,
	`db.users.aggregate([{$merge:"x"}])`,
	`db.users.aggregate([{$out:"x"}])`,
	`db.users.aggregate([{$unionWith:{coll:"v", pipeline:[{$out:"x"}]}}])`,
	`db.users.aggregate([{$unionWith:{coll:"v", pipeline:[{$merge:"x"}]}}])`,
	`db.users.mapReduce(function(){emit(this.a,1)}, function(k,v){return Array.sum(v)}, {out:"x"})`,
	`db.users.createIndex({a:1})`,
	`db.users.createIndexes([{a:1}])`,
	`db.users.dropIndex("a_1")`,
	`db.users.dropIndexes()`,
	`db.users.dropIndexes("*")`,
	`db.users.dropIndexes("a_1")`,
	`db.users.drop()`,
	`db.users.renameCollection("t2")`,
	`db.createCollection("c")`,
	`db.createView("v", "c", [])`,
	`db.createUser({user:"u", pwd:"p", roles:[]})`,
	`db.dropUser("u")`,
	`db.setProfilingLevel(2)`,
	`db.killOp(1)`,
	`db.dropDatabase()`,
	`db.runCommand({create:"x"})`,
	`db.runCommand({aggregate:"c", pipeline:[{$out:"y"}], cursor:{}})`,
	`db.getSiblingDB("other").users.insertOne({a:1})`,
	`db.users.update({}, {$set:{a:1}}, {multi:true})`,
}

func TestGuardEngineDryRunJSWritesPreviewWithoutConnection(t *testing.T) {
	for _, expr := range dryRunWriteExprs {
		t.Run(expr, func(t *testing.T) {
			eng, out, errOut := newGuardNoDBEngine(t, SafetyPolicy{DryRun: true})
			exit, err := eng.Eval(expr)
			if err != nil {
				t.Fatalf("Eval(%q) under --dry-run returned error: %v", expr, err)
			}
			if exit {
				t.Fatalf("unexpected exit request")
			}
			if out.Len() != 0 {
				t.Fatalf("stdout must remain empty in dry-run, got %q", out.String())
			}
			if !strings.Contains(errOut.String(), "[dry-run] NOT EXECUTED: ") {
				t.Fatalf("stderr missing preview line, got %q", errOut.String())
			}
			if !strings.Contains(errOut.String(), "DRY-RUN: nothing executed") {
				t.Fatalf("stderr missing DRY-RUN summary, got %q", errOut.String())
			}
			if !eng.DryRunPreviewed() {
				t.Fatalf("expected DryRunPreviewed=true")
			}
			if code := eng.FinalExitCode(); code != 4 {
				t.Fatalf("FinalExitCode = %d, want 4", code)
			}
		})
	}
}

func TestGuardEngineDryRunJSReturnValue(t *testing.T) {
	eng, out, errOut := newGuardNoDBEngine(t, SafetyPolicy{DryRun: true})
	if _, err := eng.Eval(`var r = db.users.insertOne({a:1}); print(r.acknowledged + "," + r.dryRun)`); err != nil {
		t.Fatalf("Eval: %v", err)
	}
	if strings.TrimSpace(out.String()) != "false,true" {
		t.Fatalf("expected JS return {acknowledged:false, dryRun:true}, stdout=%q", out.String())
	}
	if !strings.Contains(errOut.String(), "[dry-run] NOT EXECUTED: db.test.users.insertOne({") {
		t.Fatalf("unexpected stderr: %q", errOut.String())
	}
}

func TestGuardEngineReadOnlyBlocksAllWrites(t *testing.T) {
	for _, expr := range dryRunWriteExprs {
		t.Run(expr, func(t *testing.T) {
			eng, out, errOut := newGuardNoDBEngine(t, SafetyPolicy{ReadOnly: true, DryRun: true, Yes: true})
			_, err := eng.Eval(expr)
			if err == nil {
				t.Fatalf("Eval(%q) should be blocked under --readonly", expr)
			}
			if !IsSecurityError(err) {
				t.Fatalf("expected SecurityError, got %T: %v", err, err)
			}
			if !strings.Contains(err.Error(), "write blocked by --readonly") {
				t.Fatalf("error %q missing required message", err.Error())
			}
			if strings.Contains(err.Error(), "GoError") || strings.Contains(err.Error(), "github.com/") {
				t.Fatalf("security error should be clean, got %q", err.Error())
			}
			if strings.Contains(err.Error(), "not connected") {
				t.Fatalf("guard must run before connection check, got %v", err)
			}
			if out.Len() != 0 || errOut.Len() != 0 {
				t.Fatalf("guard must not write stdout/stderr previews under --readonly; out=%q err=%q", out.String(), errOut.String())
			}
			if eng.DryRunPreviewed() {
				t.Fatalf("--readonly must take priority over --dry-run; previewed=%v", eng.DryRunPreviewed())
			}
		})
	}
}

func TestGuardEngineReadOnlyUnknownAndPersistence(t *testing.T) {
	eng, out, _ := newGuardNoDBEngine(t, SafetyPolicy{ReadOnly: true})

	// Unknown raw command is refused under --readonly.
	if _, err := eng.Eval(`db.runCommand({someNewCommand: 1})`); err == nil || !IsSecurityError(err) || !strings.Contains(err.Error(), "write blocked by --readonly") {
		t.Fatalf("expected readonly refusal for unknown command, got %v", err)
	}
	// Reads still work.
	if _, err := eng.Eval(`print(db.getName())`); err != nil {
		t.Fatalf("read failed under --readonly: %v", err)
	}
	if !strings.Contains(out.String(), "test") {
		t.Fatalf("expected db name output, got %q", out.String())
	}

	// Policy persists across "use db" and db.getSiblingDB / engine connection switches.
	if _, err := eng.Eval(`use other`); err != nil {
		t.Fatalf("use failed: %v", err)
	}
	if _, err := eng.Eval(`db.users.insertOne({a:1})`); err == nil || !IsSecurityError(err) {
		t.Fatalf("expected readonly guard after use, got %v", err)
	}
	if _, err := eng.Eval(`db.getSiblingDB("third").users.insertOne({a:1})`); err == nil || !IsSecurityError(err) {
		t.Fatalf("expected readonly guard on getSiblingDB, got %v", err)
	}
	// Simulate a reconnect (new session attached to the same session-level engine policy).
	opts, _, err := config.Parse([]string{"--nodb"})
	if err != nil {
		t.Fatalf("config.Parse: %v", err)
	}
	newSess, err := client.Connect(context.Background(), opts)
	if err != nil {
		t.Fatalf("client.Connect: %v", err)
	}
	eng.session = newSess
	if _, err := eng.Eval(`db.users.insertOne({a:1})`); err == nil || !IsSecurityError(err) {
		t.Fatalf("expected readonly guard to survive session swap, got %v", err)
	}
}

func TestGuardEngineDryRunUnknownCommand(t *testing.T) {
	eng, out, errOut := newGuardNoDBEngine(t, SafetyPolicy{DryRun: true})
	_, err := eng.Eval(`db.runCommand({someNewCommand: 1})`)
	if err == nil || !IsSecurityError(err) {
		t.Fatalf("expected SecurityError for unknown command under --dry-run, got %v", err)
	}
	if !strings.Contains(err.Error(), "command not allowed under --dry-run") {
		t.Fatalf("unexpected error: %v", err)
	}
	if out.Len() != 0 || errOut.Len() != 0 {
		t.Fatalf("unexpected output out=%q err=%q", out.String(), errOut.String())
	}
	// A known read command is allowed to proceed (fails only because --nodb has no connection).
	if _, err := eng.Eval(`db.runCommand({ping: 1})`); err == nil || IsSecurityError(err) || !strings.Contains(err.Error(), "not connected") {
		t.Fatalf("expected ping to pass guard and hit not-connected error, got %v", err)
	}
}

func TestGuardEngineReadOnlyDryRunCommandsAllowed(t *testing.T) {
	// Known read commands pass the guard under both --readonly and --dry-run.
	cmds := []string{
		`db.runCommand({ping: 1})`,
		`db.runCommand({explain: {find: "users"}})`,
		`db.runCommand({aggregate: "users", pipeline: [{$lookup: {from: "x", pipeline: [{$out: "y"}], as: "z"}}], cursor: {}})`,
		`db.adminCommand({currentOp: 1})`,
		`db.users.validate()`,
		`db.users.stats()`,
		`db.users.aggregate([{$lookup: {from: "x", localField: "a", foreignField: "a", as: "z"}}])`,
		`db.users.aggregate([{$lookup: {from: "x", pipeline: [{$out: "nested_out"}], as: "z"}}])`,
	}
	for _, policy := range []SafetyPolicy{{ReadOnly: true}, {DryRun: true}} {
		for _, expr := range cmds {
			eng, _, _ := newGuardNoDBEngine(t, policy)
			_, err := eng.Eval(expr)
			if IsSecurityError(err) {
				t.Errorf("policy %+v expr %q unexpectedly refused by guard: %v", policy, expr, err)
			}
		}
	}
	// Unknown commands (and unknown wrapped in explain) are refused in both modes.
	unknownCmds := []string{
		`db.runCommand({mystery: 1})`,
		`db.runCommand({explain: {mystery: 1}})`,
	}
	for _, policy := range []SafetyPolicy{{ReadOnly: true}, {DryRun: true}} {
		for _, expr := range unknownCmds {
			eng, _, _ := newGuardNoDBEngine(t, policy)
			_, err := eng.Eval(expr)
			if !IsSecurityError(err) {
				t.Errorf("policy %+v expr %q expected SecurityError, got %v", policy, expr, err)
			}
		}
	}
	// Writes/destructive commands (including explain of a write): refused under
	// --readonly; previewed (non-error) under --dry-run.
	writes := []string{
		`db.runCommand({insert: "users", documents: [{}]})`,
		`db.runCommand({drop: "users"})`,
		`db.runCommand({explain: {update: "users"}})`,
		`db.runCommand({aggregate: "users", pipeline: [{$out: "x"}], cursor: {}})`,
		`db.runCommand({mapReduce: "users", out: "x"})`,
		`db.runCommand({profile: 2})`,
		`db.runCommand({dropIndexes: "users", index: "*"})`,
	}
	for _, expr := range writes {
		eng, _, _ := newGuardNoDBEngine(t, SafetyPolicy{ReadOnly: true})
		if _, err := eng.Eval(expr); !IsSecurityError(err) {
			t.Errorf("readonly expr %q expected SecurityError, got %v", expr, err)
		}
		engd, outd, errd := newGuardNoDBEngine(t, SafetyPolicy{DryRun: true})
		if _, err := engd.Eval(expr); err != nil {
			t.Errorf("dry-run expr %q expected preview, got %v", expr, err)
		}
		if !strings.Contains(errd.String(), "[dry-run] NOT EXECUTED:") || outd.Len() != 0 {
			t.Errorf("dry-run expr %q expected stderr preview and empty stdout, err=%q out=%q", expr, errd.String(), outd.String())
		}
	}
}

func TestGuardEngineNonREPLDestructiveRequiresYes(t *testing.T) {
	destructiveExprs := []string{
		`db.users.deleteMany({})`,
		`db.users.deleteMany()`,
		`db.users.deleteMany(undefined)`,
		`db.users.updateMany({}, {$set:{a:1}})`,
		`db.users.remove({})`,
		`db.users.remove()`,
		`db.users.update({}, {$set:{a:1}}, {multi:true})`,
		`db.users.findOneAndDelete()`,
		`db.users.findOneAndDelete({})`,
		`db.users.findOneAndUpdate({}, {$set:{a:1}})`,
		`db.users.findOneAndReplace({}, {a:1})`,
		`db.users.findOneAndUpdate(undefined, {$set:{a:1}})`,
		`db.users.bulkWrite([{deleteMany:{filter:{}}}])`,
		`db.users.bulkWrite([{updateMany:{filter:{}, update:{$set:{a:1}}}}])`,
		`db.users.initializeOrderedBulkOp().find({}).remove().execute()`,
		`db.users.initializeOrderedBulkOp().find().update({$set:{a:1}}).execute()`,
		`db.users.drop()`,
		`db.users.dropIndexes()`,
		`db.users.dropIndexes("*")`,
		`db.users.aggregate([{$out:"x"}])`,
		`db.runCommand({drop:"users"})`,
		`db.runCommand({aggregate:"users", pipeline:[{$out:"x"}], cursor:{}})`,
		`db.dropDatabase()`,
		`DELETE FROM users`,
		`UPDATE users SET age = 1`,
		`DELETE FROM users WHERE 1 = 1`,
		`DELETE FROM users WHERE TRUE`,
		`DELETE FROM users WHERE 1`,
		`UPDATE users SET age = 1 WHERE (1 = 1) AND TRUE`,
	}
	for _, expr := range destructiveExprs {
		t.Run("no-yes:"+expr, func(t *testing.T) {
			eng, out, errOut := newGuardNoDBEngine(t, SafetyPolicy{})
			_, err := eng.Eval(expr)
			if err == nil || !IsSecurityError(err) {
				t.Fatalf("expected security refusal, got %v", err)
			}
			if !strings.Contains(err.Error(), "--yes") || !strings.Contains(err.Error(), "--dry-run") {
				t.Fatalf("refusal should mention --yes/--dry-run, got %q", err.Error())
			}
			if out.Len() != 0 || errOut.Len() != 0 {
				t.Fatalf("unexpected output out=%q err=%q", out.String(), errOut.String())
			}
		})
		t.Run("yes:"+expr, func(t *testing.T) {
			eng, _, _ := newGuardNoDBEngine(t, SafetyPolicy{Yes: true})
			_, err := eng.Eval(expr)
			if IsSecurityError(err) {
				t.Fatalf("--yes should allow destructive op through guard, got security error: %v", err)
			}
			// In --nodb the op then fails only at the connection check (or SQL compile/connection).
			if err == nil || !strings.Contains(err.Error(), "not connected") {
				t.Fatalf("expected not-connected after guard allow, got %v", err)
			}
		})
	}

	// Plain Write operations must NOT require --yes.
	for _, expr := range []string{
		`db.users.deleteOne({})`,
		`db.users.updateOne({}, {$set:{a:1}})`,
		`db.users.replaceOne({}, {a:1})`,
		`db.users.insertOne({})`,
		`db.users.save({})`,
		`db.users.deleteMany({a:1})`,
		`db.users.updateMany({a:1}, {$set:{a:1}})`,
		`db.users.findOneAndDelete({_id:1})`,
		`db.users.findOneAndUpdate({_id:1}, {$set:{a:1}})`,
		`db.users.bulkWrite([{deleteOne:{filter:{}}}])`,
		`db.users.createIndex({a:1})`,
		`db.users.dropIndex("a_1")`,
		`db.users.dropIndexes("a_1")`,
		`db.users.renameCollection("t2")`,
		`db.createCollection("c")`,
		`db.createView("v", "c", [])`,
		`db.users.aggregate([{$merge:"x"}])`,
		`db.users.mapReduce(function(){emit(this.a,1)}, function(k,v){return 1}, {out:"x"})`,
		`DELETE FROM users WHERE _id != null`,
		`DELETE FROM users WHERE a = a`,
		`DELETE FROM users WHERE 1 OR 0`,
		`UPDATE users SET age = 1 WHERE name = 'x'`,
	} {
		eng, _, _ := newGuardNoDBEngine(t, SafetyPolicy{})
		_, err := eng.Eval(expr)
		if IsSecurityError(err) {
			t.Errorf("expr %q should be plain Write (no --yes needed), got security error: %v", expr, err)
		}
		if err == nil || !strings.Contains(err.Error(), "not connected") {
			t.Errorf("expr %q expected not-connected after guard allow, got %v", expr, err)
		}
	}
}

func TestGuardEngineDryRunSQL(t *testing.T) {
	eng, out, errOut := newGuardNoDBEngine(t, SafetyPolicy{DryRun: true, Yes: true})
	if _, err := eng.Eval(`INSERT INTO users (name) VALUES ('a')`); err != nil {
		t.Fatalf("dry-run INSERT failed: %v", err)
	}
	es := errOut.String()
	if !strings.Contains(es, "[dry-run] NOT EXECUTED: INSERT test.users: db.users.insertOne(") {
		t.Fatalf("missing INSERT dry-run summary, got %q", es)
	}
	if !strings.Contains(es, "DRY-RUN: nothing executed") {
		t.Fatalf("missing DRY-RUN summary, got %q", es)
	}
	if out.Len() != 0 {
		t.Fatalf("stdout must stay empty, got %q", out.String())
	}

	errOut.Reset()
	if _, err := eng.Eval(`UPDATE users SET age = 1 WHERE _id = 1`); err != nil {
		t.Fatalf("dry-run UPDATE failed: %v", err)
	}
	es = errOut.String()
	if !strings.Contains(es, "[dry-run] NOT EXECUTED: UPDATE test.users: db.users.updateMany({") {
		t.Fatalf("missing UPDATE command in dry-run summary, got %q", es)
	}
	if !strings.Contains(es, "(matched: unavailable (timeout))") {
		t.Fatalf("expected matched unavailable in --nodb dry-run, got %q", es)
	}

	errOut.Reset()
	if _, err := eng.Eval(`DELETE FROM users`); err != nil {
		t.Fatalf("dry-run DELETE failed: %v", err)
	}
	es = errOut.String()
	if !strings.Contains(es, "[dry-run] NOT EXECUTED: DELETE test.users: db.users.deleteMany({})") || !strings.Contains(es, "(matched: unavailable (timeout))") {
		t.Fatalf("unexpected DELETE dry-run output: %q", es)
	}

	// SQL DELETE with tautological WHERE is also previewed under dry-run.
	errOut.Reset()
	if _, err := eng.Eval(`DELETE FROM users WHERE 1 = 1`); err != nil {
		t.Fatalf("dry-run DELETE WHERE 1=1 failed: %v", err)
	}
	if !strings.Contains(errOut.String(), "[dry-run] NOT EXECUTED: DELETE test.users: db.users.deleteMany({})") {
		t.Fatalf("unexpected DELETE WHERE 1=1 dry-run output: %q", errOut.String())
	}
	if out.Len() != 0 {
		t.Fatalf("stdout must stay empty, got %q", out.String())
	}
	if !eng.DryRunPreviewed() || eng.FinalExitCode() != 4 {
		t.Fatalf("expected previewed exit code 4, got previewed=%v code=%d", eng.DryRunPreviewed(), eng.FinalExitCode())
	}
}

func TestGuardEngineDryRunReadOnlyQueriesExitZero(t *testing.T) {
	eng, out, errOut := newGuardNoDBEngine(t, SafetyPolicy{DryRun: true})
	if _, err := eng.Eval(`EXPLAIN SELECT * FROM users`); err != nil {
		t.Fatalf("EXPLAIN failed under dry-run: %v", err)
	}
	if !strings.Contains(out.String(), "db.users.find(") {
		t.Fatalf("expected EXPLAIN output on stdout, got %q", out.String())
	}
	if errOut.Len() != 0 {
		t.Fatalf("expected no stderr for read-only dry-run, got %q", errOut.String())
	}
	if eng.DryRunPreviewed() || eng.FinalExitCode() != 0 {
		t.Fatalf("read-only dry-run must exit 0, got previewed=%v code=%d", eng.DryRunPreviewed(), eng.FinalExitCode())
	}
}

func TestGuardEngineREPLConfirmation(t *testing.T) {
	t.Run("decline cancels with no changes", func(t *testing.T) {
		for _, answer := range []string{"n\n", "\n", "no\n", "maybe\n", ""} {
			eng, out, errOut := newGuardNoDBEngine(t, SafetyPolicy{IsREPL: true})
			eng.SetConfirmInput(strings.NewReader(answer))
			_, err := eng.Eval(`db.users.deleteMany({})`)
			if err != nil {
				t.Fatalf("answer %q: expected cancel without error, got %v", answer, err)
			}
			es := errOut.String()
			wantPrompt := `WARNING: this will DELETE ALL DOCUMENTS in "test.users". Continue? [y/N]: `
			if !strings.Contains(es, wantPrompt) {
				t.Fatalf("answer %q: missing exact prompt %q in %q", answer, wantPrompt, es)
			}
			if !strings.Contains(es, "Cancelled: no changes were made.") {
				t.Fatalf("answer %q: missing cancel message, got %q", answer, es)
			}
			if out.Len() != 0 {
				t.Fatalf("answer %q: cancelled op must not print to stdout, got %q", answer, out.String())
			}
			if eng.FinalExitCode() != 0 {
				t.Fatalf("answer %q: cancel must not change exit code, got %d", answer, eng.FinalExitCode())
			}
		}
	})

	t.Run("accept proceeds to execute", func(t *testing.T) {
		for _, answer := range []string{"y\n", "Y\n", "yes\n", "YES\n"} {
			eng, _, errOut := newGuardNoDBEngine(t, SafetyPolicy{IsREPL: true})
			eng.SetConfirmInput(strings.NewReader(answer))
			_, err := eng.Eval(`db.users.deleteMany({})`)
			if err == nil || IsSecurityError(err) || !strings.Contains(err.Error(), "not connected") {
				t.Fatalf("answer %q: expected execution attempt after confirm, got %v", answer, err)
			}
			if !strings.Contains(errOut.String(), "Continue? [y/N]: ") {
				t.Fatalf("answer %q: missing prompt, got %q", answer, errOut.String())
			}
			if strings.Contains(errOut.String(), "Cancelled:") {
				t.Fatalf("answer %q: unexpected cancel message", answer)
			}
		}
	})

	t.Run("yes skips prompt", func(t *testing.T) {
		eng, _, errOut := newGuardNoDBEngine(t, SafetyPolicy{IsREPL: true, Yes: true})
		eng.SetConfirmInput(strings.NewReader(""))
		_, err := eng.Eval(`db.users.drop()`)
		if err == nil || IsSecurityError(err) || !strings.Contains(err.Error(), "not connected") {
			t.Fatalf("expected direct execution with --yes, got %v", err)
		}
		if strings.Contains(errOut.String(), "WARNING:") {
			t.Fatalf("--yes in REPL must not prompt, got %q", errOut.String())
		}
	})

	t.Run("dry-run in REPL never prompts", func(t *testing.T) {
		eng, out, errOut := newGuardNoDBEngine(t, SafetyPolicy{IsREPL: true, DryRun: true})
		eng.SetConfirmInput(strings.NewReader(""))
		if _, err := eng.Eval(`db.users.drop()`); err != nil {
			t.Fatalf("dry-run drop in REPL failed: %v", err)
		}
		es := errOut.String()
		if strings.Contains(es, "WARNING:") || strings.Contains(es, "Continue?") {
			t.Fatalf("dry-run must not prompt, got %q", es)
		}
		if !strings.Contains(es, "[dry-run] NOT EXECUTED: db.test.users.drop()") || !strings.Contains(es, "DRY-RUN: nothing executed") {
			t.Fatalf("unexpected dry-run output: %q", es)
		}
		if out.Len() != 0 {
			t.Fatalf("stdout must be empty, got %q", out.String())
		}
	})

	t.Run("multiple prompts use persistent input", func(t *testing.T) {
		eng, _, errOut := newGuardNoDBEngine(t, SafetyPolicy{IsREPL: true})
		eng.SetConfirmInput(strings.NewReader("n\ny\n"))
		if _, err := eng.Eval(`db.users.deleteMany({})`); err != nil {
			t.Fatalf("first prompt (decline) returned error: %v", err)
		}
		if !strings.Contains(errOut.String(), "Cancelled: no changes were made.") {
			t.Fatalf("first prompt should cancel, got %q", errOut.String())
		}
		_, err := eng.Eval(`db.users.deleteMany({})`)
		if err == nil || !strings.Contains(err.Error(), "not connected") {
			t.Fatalf("second prompt should proceed after reading y, got %v", err)
		}
	})

	t.Run("SQL destructive confirmation", func(t *testing.T) {
		eng, _, errOut := newGuardNoDBEngine(t, SafetyPolicy{IsREPL: true})
		eng.SetConfirmInput(strings.NewReader("n\n"))
		if _, err := eng.Eval(`DELETE FROM users`); err != nil {
			t.Fatalf("REPL SQL delete cancel returned error: %v", err)
		}
		es := errOut.String()
		if !strings.Contains(es, `WARNING: this will DELETE ALL DOCUMENTS in "test.users". Continue? [y/N]: `) {
			t.Fatalf("unexpected SQL prompt: %q", es)
		}
		if !strings.Contains(es, "Cancelled: no changes were made.") {
			t.Fatalf("missing cancel message: %q", es)
		}
		if _, err := eng.Eval(`EXPLAIN SELECT * FROM users`); err != nil {
			t.Fatalf("REPL should continue after cancel: %v", err)
		}

		eng2, _, errOut2 := newGuardNoDBEngine(t, SafetyPolicy{IsREPL: true})
		eng2.SetConfirmInput(strings.NewReader("y\n"))
		_, err := eng2.Eval(`DELETE FROM users`)
		if err == nil || !strings.Contains(err.Error(), "not connected") {
			t.Fatalf("REPL SQL delete confirm should proceed to execute, got %v", err)
		}
		if !strings.Contains(errOut2.String(), `Continue? [y/N]: `) {
			t.Fatalf("missing SQL confirm prompt: %q", errOut2.String())
		}
	})
}

func TestGuardEngineNormalUnknownCommandAllowed(t *testing.T) {
	eng, _, _ := newGuardNoDBEngine(t, SafetyPolicy{})
	_, err := eng.Eval(`db.runCommand({someNewCommand: 1})`)
	if IsSecurityError(err) {
		t.Fatalf("unknown command must be allowed in normal mode, got %v", err)
	}
	if err == nil || !strings.Contains(err.Error(), "not connected") {
		t.Fatalf("expected not-connected in --nodb, got %v", err)
	}
}

func TestGuardDryRunRedactsPasswordsInSummary(t *testing.T) {
	eng, _, errOut := newGuardNoDBEngine(t, SafetyPolicy{DryRun: true})
	if _, err := eng.Eval(`db.createUser({user:"u", pwd:"supersecret", roles:[]})`); err != nil {
		t.Fatalf("dry-run createUser: %v", err)
	}
	if strings.Contains(errOut.String(), "supersecret") {
		t.Fatalf("dry-run preview leaked password: %q", errOut.String())
	}
	errOut.Reset()
	if _, err := eng.Eval(`db.runCommand({createUser:"u2", pwd:"anothersecret", roles:[]})`); err != nil {
		t.Fatalf("dry-run runCommand createUser: %v", err)
	}
	if strings.Contains(errOut.String(), "anothersecret") {
		t.Fatalf("dry-run runCommand preview leaked password: %q", errOut.String())
	}
}

func TestWriteGuardMapReduceOutClassificationStrict(t *testing.T) {
	g := NewWriteGuard()
	check := func(name string, out any, want OpCategory) {
		t.Helper()
		cmd := bson.D{
			{Key: "mapReduce", Value: "c"},
			{Key: "map", Value: ""},
			{Key: "reduce", Value: ""},
			{Key: "out", Value: out},
		}
		res := g.Check(WriteOp{Kind: OpKindCommand, Command: cmd, DB: "test"}, SafetyPolicy{})
		if res.Category != want {
			t.Errorf("%s: category = %s, want %s", name, res.Category, want)
		}
	}

	// String out is always a target collection name, including "inline".
	check("string inline", "inline", OpWrite)
	check("string collection", "results", OpWrite)

	// Only document out: {inline: <truthy>} with no other keys is read.
	check("doc inline 1", bson.D{{Key: "inline", Value: 1}}, OpRead)
	check("doc inline int32", bson.D{{Key: "inline", Value: int32(1)}}, OpRead)
	check("doc inline float", bson.D{{Key: "inline", Value: float64(1)}}, OpRead)
	check("doc inline true", bson.D{{Key: "inline", Value: true}}, OpRead)
	check("bson.M inline", bson.M{"inline": int32(1)}, OpRead)
	check("map inline", map[string]any{"inline": float64(1)}, OpRead)

	// Falsy/empty/unknown forms fail closed as writes.
	check("doc inline 0", bson.D{{Key: "inline", Value: 0}}, OpWrite)
	check("doc inline false", bson.D{{Key: "inline", Value: false}}, OpWrite)
	check("doc inline 0.0", bson.D{{Key: "inline", Value: float64(0)}}, OpWrite)
	check("doc inline string", bson.D{{Key: "inline", Value: "1"}}, OpWrite)
	check("bson.M inline 0", bson.M{"inline": 0}, OpWrite)
	check("map inline false", map[string]any{"inline": false}, OpWrite)
	check("empty doc", bson.D{}, OpWrite)
	check("nil", nil, OpWrite)
	check("array", bson.A{"inline"}, OpWrite)

	// Any write-target or unknown key alongside inline fails closed.
	check("inline + replace", bson.D{{Key: "inline", Value: 1}, {Key: "replace", Value: "x"}}, OpWrite)
	check("inline + merge", bson.D{{Key: "inline", Value: 1}, {Key: "merge", Value: "x"}}, OpWrite)
	check("inline + reduce", bson.D{{Key: "inline", Value: 1}, {Key: "reduce", Value: "x"}}, OpWrite)
	check("inline + sharded", bson.D{{Key: "inline", Value: 1}, {Key: "sharded", Value: true}}, OpWrite)
	check("inline + db", bson.D{{Key: "inline", Value: 1}, {Key: "db", Value: "x"}}, OpWrite)
	check("inline + unknown key", bson.D{{Key: "inline", Value: 1}, {Key: "other", Value: 1}}, OpWrite)
}

func TestGuardEngineMapReduceOutForms(t *testing.T) {
	readExprs := []string{
		`db.runCommand({mapReduce:"c", map:"", reduce:"", out:{inline:1}})`,
		`db.c.mapReduce("function(){emit(1,1)}", "function(k,v){return 1}", {out:{inline:1}})`,
	}
	for _, expr := range readExprs {
		for _, policy := range []SafetyPolicy{{ReadOnly: true}, {DryRun: true}} {
			eng, _, _ := newGuardNoDBEngine(t, policy)
			_, err := eng.Eval(expr)
			if IsSecurityError(err) {
				t.Errorf("policy %+v expr %q should pass guard as Read, got %v", policy, expr, err)
			}
			if err == nil || !strings.Contains(err.Error(), "not connected") {
				t.Errorf("policy %+v expr %q expected not-connected after Read allow, got %v", policy, expr, err)
			}
			if eng.SecurityBlocked() {
				t.Errorf("policy %+v expr %q unexpectedly set securityBlocked", policy, expr)
			}
		}
	}

	writeExprs := []string{
		`db.runCommand({mapReduce:"c", map:"", reduce:"", out:"inline"})`,
		`db.c.mapReduce("function(){emit(1,1)}", "function(k,v){return 1}", {out:"inline"})`,
		`db.runCommand({mapReduce:"c", map:"", reduce:"", out:"results"})`,
		`db.runCommand({mapReduce:"c", map:"", reduce:"", out:{inline:0}})`,
		`db.c.mapReduce("function(){emit(1,1)}", "function(k,v){return 1}", {out:{inline:0}})`,
		`db.runCommand({mapReduce:"c", map:"", reduce:"", out:{inline:false}})`,
		`db.runCommand({mapReduce:"c", map:"", reduce:"", out:{inline:1, replace:"x"}})`,
		`db.runCommand({mapReduce:"c", map:"", reduce:"", out:{inline:1, db:"other"}})`,
	}
	for _, expr := range writeExprs {
		t.Run("readonly:"+expr, func(t *testing.T) {
			eng, out, errOut := newGuardNoDBEngine(t, SafetyPolicy{ReadOnly: true})
			_, err := eng.Eval(expr)
			if err == nil || !IsSecurityError(err) || !strings.Contains(err.Error(), "write blocked by --readonly") {
				t.Fatalf("readonly %q: expected security refusal, got %v", expr, err)
			}
			if out.Len() != 0 || errOut.Len() != 0 {
				t.Fatalf("readonly %q unexpected output out=%q err=%q", expr, out.String(), errOut.String())
			}
			if !eng.SecurityBlocked() || eng.FinalExitCode() != 3 {
				t.Fatalf("readonly %q expected exit 3, blocked=%v code=%d", expr, eng.SecurityBlocked(), eng.FinalExitCode())
			}
		})
		t.Run("dryrun:"+expr, func(t *testing.T) {
			eng, out, errOut := newGuardNoDBEngine(t, SafetyPolicy{DryRun: true})
			if _, err := eng.Eval(expr); err != nil {
				t.Fatalf("dry-run %q should preview without error, got %v", expr, err)
			}
			if !strings.Contains(errOut.String(), "[dry-run] NOT EXECUTED: db.test.runCommand(") &&
				!strings.Contains(errOut.String(), "[dry-run] NOT EXECUTED: db.test.c.mapReduce(") {
				t.Fatalf("dry-run %q missing preview: %q", expr, errOut.String())
			}
			if out.Len() != 0 {
				t.Fatalf("dry-run %q stdout must be empty, got %q", expr, out.String())
			}
			if eng.SecurityBlocked() || !eng.DryRunPreviewed() || eng.FinalExitCode() != 4 {
				t.Fatalf("dry-run %q expected exit 4, blocked=%v previewed=%v code=%d", expr, eng.SecurityBlocked(), eng.DryRunPreviewed(), eng.FinalExitCode())
			}
		})
	}
}

func TestGuardEngineSecurityBlockedSurvivesTryCatch(t *testing.T) {
	t.Run("readonly caught", func(t *testing.T) {
		eng, out, _ := newGuardNoDBEngine(t, SafetyPolicy{ReadOnly: true})
		if _, err := eng.Eval(`try{db.users.drop()}catch(e){print("caught")}`); err != nil {
			t.Fatalf("caught throw should not return error, got %v", err)
		}
		if !strings.Contains(out.String(), "caught") {
			t.Fatalf("expected catch output, got %q", out.String())
		}
		if !eng.SecurityBlocked() {
			t.Fatal("expected securityBlocked=true after caught readonly refusal")
		}
		if code := eng.FinalExitCode(); code != 3 {
			t.Fatalf("FinalExitCode = %d, want 3", code)
		}
	})

	t.Run("non-repl destructive caught", func(t *testing.T) {
		eng, out, _ := newGuardNoDBEngine(t, SafetyPolicy{})
		if _, err := eng.Eval(`try{db.users.deleteMany({})}catch(e){print("caught")}`); err != nil {
			t.Fatalf("caught throw should not return error, got %v", err)
		}
		if !strings.Contains(out.String(), "caught") {
			t.Fatalf("expected catch output, got %q", out.String())
		}
		if !eng.SecurityBlocked() || eng.FinalExitCode() != 3 {
			t.Fatalf("expected exit 3, blocked=%v code=%d", eng.SecurityBlocked(), eng.FinalExitCode())
		}
	})

	t.Run("dryrun preview caught remains 4", func(t *testing.T) {
		eng, _, errOut := newGuardNoDBEngine(t, SafetyPolicy{DryRun: true})
		if _, err := eng.Eval(`try{db.users.drop()}catch(e){}`); err != nil {
			t.Fatalf("Eval: %v", err)
		}
		if eng.SecurityBlocked() {
			t.Fatal("dry-run preview must not set securityBlocked")
		}
		if !eng.DryRunPreviewed() || eng.FinalExitCode() != 4 {
			t.Fatalf("expected exit 4, previewed=%v blocked=%v code=%d", eng.DryRunPreviewed(), eng.SecurityBlocked(), eng.FinalExitCode())
		}
		if !strings.Contains(errOut.String(), "[dry-run] NOT EXECUTED:") {
			t.Fatalf("missing preview: %q", errOut.String())
		}
	})

	t.Run("dryrun unknown caught returns 3", func(t *testing.T) {
		eng, _, _ := newGuardNoDBEngine(t, SafetyPolicy{DryRun: true})
		if _, err := eng.Eval(`try{db.runCommand({customUnknown:1})}catch(e){}`); err != nil {
			t.Fatalf("Eval: %v", err)
		}
		if !eng.SecurityBlocked() {
			t.Fatal("expected securityBlocked=true for caught unknown command under dry-run")
		}
		if code := eng.FinalExitCode(); code != 3 {
			t.Fatalf("FinalExitCode = %d, want 3", code)
		}
	})

	t.Run("explicit quit wins and reset works", func(t *testing.T) {
		eng, _, _ := newGuardNoDBEngine(t, SafetyPolicy{ReadOnly: true})
		if _, err := eng.Eval(`try{db.users.drop()}catch(e){}`); err != nil {
			t.Fatalf("Eval: %v", err)
		}
		if code := eng.FinalExitCode(); code != 3 {
			t.Fatalf("FinalExitCode = %d, want 3", code)
		}
		eng.ResetSecurityBlocked()
		if eng.SecurityBlocked() || eng.FinalExitCode() != 0 {
			t.Fatalf("reset failed: blocked=%v code=%d", eng.SecurityBlocked(), eng.FinalExitCode())
		}
		if _, err := eng.Eval(`try{db.users.drop()}catch(e){}`); err != nil {
			t.Fatalf("Eval: %v", err)
		}
		if _, err := eng.Eval(`quit(5)`); err != nil {
			t.Fatalf("quit: %v", err)
		}
		if code := eng.FinalExitCode(); code != 5 {
			t.Fatalf("explicit quit(5) must win, got %d", code)
		}
	})

	t.Run("repl exit code unchanged", func(t *testing.T) {
		eng, _, _ := newGuardNoDBEngine(t, SafetyPolicy{ReadOnly: true, IsREPL: true})
		if _, err := eng.Eval(`try{db.users.drop()}catch(e){}`); err != nil {
			t.Fatalf("Eval: %v", err)
		}
		if !eng.SecurityBlocked() {
			t.Fatal("expected securityBlocked state to be recorded")
		}
		if code := eng.FinalExitCode(); code != 0 {
			t.Fatalf("REPL refusal must not change process exit code, got %d", code)
		}
	})
}

func TestGuardEngineDryRunAggregateCursorCompat(t *testing.T) {
	t.Run("top level toArray suppressed stdout", func(t *testing.T) {
		eng, out, errOut := newGuardNoDBEngine(t, SafetyPolicy{DryRun: true})
		if _, err := eng.Eval(`db.users.aggregate([{$out:"bak"}]).toArray()`); err != nil {
			t.Fatalf("aggregate $out toArray under dry-run threw: %v", err)
		}
		if out.Len() != 0 {
			t.Fatalf("stdout must not print fake data, got %q", out.String())
		}
		if !strings.Contains(errOut.String(), "[dry-run] NOT EXECUTED:") {
			t.Fatalf("stderr missing preview: %q", errOut.String())
		}
		if !eng.DryRunPreviewed() || eng.FinalExitCode() != 4 {
			t.Fatalf("expected exit 4, previewed=%v code=%d", eng.DryRunPreviewed(), eng.FinalExitCode())
		}
	})

	t.Run("attributes and cursor methods for out and merge", func(t *testing.T) {
		for _, stage := range []string{`{$out:"bak"}`, `{$merge:"bak"}`} {
			eng, out, errOut := newGuardNoDBEngine(t, SafetyPolicy{DryRun: true})
			script := `var r = db.users.aggregate([` + stage + `]);
print(r.acknowledged === false && r.dryRun === true);
print(r.toArray().length);
print(r.hasNext());
print(r.next() === null);
var called = false; r.forEach(function(){ called = true; }); print(called);
print(r.count());
print(r.isClosed());
var arr = r.sort({a:1}).limit(5).toArray(); print(arr.length);`
			if _, err := eng.Eval(script); err != nil {
				t.Fatalf("%s script threw: %v", stage, err)
			}
			want := "true\n0\nfalse\ntrue\nfalse\n0\ntrue\n0\n"
			if out.String() != want {
				t.Fatalf("%s stdout = %q, want %q", stage, out.String(), want)
			}
			if !strings.Contains(errOut.String(), "[dry-run] NOT EXECUTED:") {
				t.Fatalf("%s missing preview: %q", stage, errOut.String())
			}
			if !eng.DryRunPreviewed() || eng.FinalExitCode() != 4 {
				t.Fatalf("%s expected exit 4, previewed=%v code=%d", stage, eng.DryRunPreviewed(), eng.FinalExitCode())
			}
		}
	})
}

func TestWriteGuardAdminAndFacetClassification(t *testing.T) {
	g := NewWriteGuard()
	nonREPL := SafetyPolicy{}

	cases := []struct {
		name     string
		cmd      bson.D
		wantCat  OpCategory
		wantWarn string
	}{
		{
			name: "raw delete empty filter limit 0 is destructive",
			cmd: bson.D{
				{Key: "delete", Value: "users"},
				{Key: "deletes", Value: bson.A{
					bson.D{{Key: "q", Value: bson.D{}}, {Key: "limit", Value: 0}},
				}},
			},
			wantCat:  OpDestructive,
			wantWarn: "DELETE ALL DOCUMENTS",
		},
		{
			name: "raw delete empty filter limit 1 is plain write",
			cmd: bson.D{
				{Key: "delete", Value: "users"},
				{Key: "deletes", Value: bson.A{
					bson.D{{Key: "q", Value: bson.D{}}, {Key: "limit", Value: 1}},
				}},
			},
			wantCat: OpWrite,
		},
		{
			name: "raw delete non-empty filter limit 0 is plain write",
			cmd: bson.D{
				{Key: "delete", Value: "users"},
				{Key: "deletes", Value: bson.A{
					bson.D{{Key: "q", Value: bson.D{{Key: "active", Value: false}}}, {Key: "limit", Value: 0}},
				}},
			},
			wantCat: OpWrite,
		},
		{
			name: "raw update empty filter multi true is destructive",
			cmd: bson.D{
				{Key: "update", Value: "users"},
				{Key: "updates", Value: bson.A{
					bson.D{
						{Key: "q", Value: bson.D{}},
						{Key: "u", Value: bson.D{{Key: "$set", Value: bson.D{{Key: "x", Value: 1}}}}},
						{Key: "multi", Value: true},
					},
				}},
			},
			wantCat:  OpDestructive,
			wantWarn: "UPDATE ALL DOCUMENTS",
		},
		{
			name: "raw update empty filter multi false is plain write",
			cmd: bson.D{
				{Key: "update", Value: "users"},
				{Key: "updates", Value: bson.A{
					bson.D{
						{Key: "q", Value: bson.D{}},
						{Key: "u", Value: bson.D{{Key: "$set", Value: bson.D{{Key: "x", Value: 1}}}}},
						{Key: "multi", Value: false},
					},
				}},
			},
			wantCat: OpWrite,
		},
		{
			name:     "shutdown is destructive",
			cmd:      bson.D{{Key: "shutdown", Value: 1}},
			wantCat:  OpDestructive,
			wantWarn: "SHUT DOWN",
		},
		{
			name:     "replSetStepDown is destructive",
			cmd:      bson.D{{Key: "replSetStepDown", Value: 60}},
			wantCat:  OpDestructive,
			wantWarn: "STEP DOWN",
		},
		{
			name:     "replSetReconfig is destructive",
			cmd:      bson.D{{Key: "replSetReconfig", Value: bson.D{{Key: "_id", Value: "rs0"}}}},
			wantCat:  OpDestructive,
			wantWarn: "RECONFIGURE",
		},
		{
			name:     "fsync with lock true is destructive",
			cmd:      bson.D{{Key: "fsync", Value: 1}, {Key: "lock", Value: true}},
			wantCat:  OpDestructive,
			wantWarn: "LOCK",
		},
		{
			name:    "fsync without lock is plain write",
			cmd:     bson.D{{Key: "fsync", Value: 1}},
			wantCat: OpWrite,
		},
		{
			name:    "killOp remains plain write",
			cmd:     bson.D{{Key: "killOp", Value: 1}, {Key: "op", Value: 42}},
			wantCat: OpWrite,
		},
		{
			name: "aggregate $facet branch with $out is destructive",
			cmd: bson.D{
				{Key: "aggregate", Value: "orders"},
				{Key: "pipeline", Value: bson.A{
					bson.D{{Key: "$facet", Value: bson.D{
						{Key: "branchA", Value: bson.A{bson.D{{Key: "$out", Value: "leaked"}}}},
					}}},
				}},
			},
			wantCat:  OpDestructive,
			wantWarn: "$out",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			res := g.Check(WriteOp{
				Kind:    OpKindCommand,
				DB:      "shop",
				Command: tc.cmd,
			}, nonREPL)
			if res.Category != tc.wantCat {
				t.Fatalf("got category %v, want %v", res.Category, tc.wantCat)
			}
			if tc.wantWarn != "" && !strings.Contains(res.Warning, tc.wantWarn) {
				t.Fatalf("expected warning containing %q, got %q", tc.wantWarn, res.Warning)
			}
		})
	}

	// Also verify pipelineHasMerge detects $merge inside $facet.
	facetMerge := bson.A{
		bson.D{{Key: "$facet", Value: bson.D{
			{Key: "b", Value: bson.A{bson.D{{Key: "$merge", Value: "out"}}}},
		}}},
	}
	if !pipelineHasMerge(facetMerge) || classifyPipeline(facetMerge) != OpWrite {
		t.Fatalf("expected $facet $merge to be detected as OpWrite")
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
