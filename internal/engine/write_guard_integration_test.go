//go:build integration

package engine

import (
	"bytes"
	"strings"
	"testing"
)

func TestIntegrationWriteGuardReadOnlyAndDryRun(t *testing.T) {
	_, eng, buf, _ := setupIntegrationEngine(t)
	var errOut bytes.Buffer
	eng.SetErrOut(&errOut)

	mustEval(t, eng, buf, `db.guard_items.insertMany([{_id:1, n:"a"}, {_id:2, n:"b"}, {_id:3, n:"c"}])`)

	// --readonly blocks writes (including getSiblingDB and raw commands) while reads work.
	eng.SetSafetyPolicy(SafetyPolicy{ReadOnly: true})
	for _, expr := range []string{
		`db.guard_items.insertOne({_id:4, n:"d"})`,
		`db.guard_items.updateMany({_id:1}, {$set:{n:"z"}})`,
		`db.guard_items.deleteMany({})`,
		`db.guard_items.drop()`,
		`db.getSiblingDB("admin").runCommand({dropDatabase: 1})`,
		`db.runCommand({someUnknownCommand: 1})`,
		`DELETE FROM guard_items`,
	} {
		if _, err := eng.Eval(expr); err == nil || !IsSecurityError(err) || !strings.Contains(err.Error(), "write blocked by --readonly") {
			t.Fatalf("readonly %q: expected write blocked by --readonly, got %v", expr, err)
		}
	}
	out := mustEval(t, eng, buf, `db.guard_items.countDocuments({})`)
	if strings.TrimSpace(out) != "3" {
		t.Fatalf("readonly must not modify data, count output=%q", out)
	}
	// Reads work in readonly mode.
	out = mustEval(t, eng, buf, `db.guard_items.find({_id:1}).toArray()[0].n`)
	if !strings.Contains(out, "a") {
		t.Fatalf("readonly read failed: %q", out)
	}

	// --dry-run previews writes on stderr and leaves data untouched.
	eng.SetSafetyPolicy(SafetyPolicy{DryRun: true})
	errOut.Reset()
	buf.Reset()
	if _, err := eng.Eval(`db.guard_items.deleteMany({})`); err != nil {
		t.Fatalf("dry-run deleteMany: %v", err)
	}
	if !strings.Contains(errOut.String(), "[dry-run] NOT EXECUTED: db.") || !strings.Contains(errOut.String(), "DRY-RUN: nothing executed") {
		t.Fatalf("unexpected dry-run stderr: %q", errOut.String())
	}
	if buf.Len() != 0 {
		t.Fatalf("dry-run stdout must stay empty, got %q", buf.String())
	}
	out = mustEval(t, eng, buf, `db.guard_items.countDocuments({})`)
	if strings.TrimSpace(out) != "3" {
		t.Fatalf("dry-run must not modify data, count=%q", out)
	}

	// SQL DML dry-run includes compiled command and real matched estimate.
	errOut.Reset()
	buf.Reset()
	if _, err := eng.Eval(`UPDATE guard_items SET n = 'z' WHERE _id <= 2`); err != nil {
		t.Fatalf("dry-run SQL update: %v", err)
	}
	es := errOut.String()
	if !strings.Contains(es, "[dry-run] NOT EXECUTED: UPDATE ") || !strings.Contains(es, "db.guard_items.updateMany(") {
		t.Fatalf("missing compiled SQL command in dry-run: %q", es)
	}
	if !strings.Contains(es, "(matched: 2)") {
		t.Fatalf("expected matched estimate 2 in dry-run: %q", es)
	}
	if buf.Len() != 0 {
		t.Fatalf("dry-run SQL stdout must be empty, got %q", buf.String())
	}
	out = mustEval(t, eng, buf, `db.guard_items.find({n:"z"}).count()`)
	if strings.TrimSpace(out) != "0" {
		t.Fatalf("dry-run SQL update modified data, z count=%q", out)
	}
	// Dry-run SQL DELETE without WHERE is also previewed (not refused).
	errOut.Reset()
	if _, err := eng.Eval(`DELETE FROM guard_items`); err != nil {
		t.Fatalf("dry-run SQL delete without WHERE: %v", err)
	}
	if !strings.Contains(errOut.String(), "(matched: 3)") {
		t.Fatalf("expected matched 3: %q", errOut.String())
	}
	eng.SetSafetyPolicy(SafetyPolicy{})
}

func TestIntegrationWriteGuardDestructiveAndREPLConfirm(t *testing.T) {
	_, eng, buf, _ := setupIntegrationEngine(t)
	var errOut bytes.Buffer
	eng.SetErrOut(&errOut)
	mustEval(t, eng, buf, `db.confirm_items.insertMany([{_id:1}, {_id:2}, {_id:3}])`)

	// Non-REPL destructive without --yes is refused with zero changes.
	if _, err := eng.Eval(`db.confirm_items.deleteMany({})`); err == nil || !IsSecurityError(err) {
		t.Fatalf("expected refusal, got %v", err)
	}
	if _, err := eng.Eval(`DELETE FROM confirm_items`); err == nil || !IsSecurityError(err) {
		t.Fatalf("expected SQL refusal, got %v", err)
	}
	out := mustEval(t, eng, buf, `db.confirm_items.countDocuments({})`)
	if strings.TrimSpace(out) != "3" {
		t.Fatalf("refused ops must not modify data, count=%q", out)
	}

	// REPL confirmation: decline cancels with zero changes.
	eng.SetSafetyPolicy(SafetyPolicy{IsREPL: true})
	eng.SetConfirmInput(strings.NewReader("n\n"))
	errOut.Reset()
	if _, err := eng.Eval(`db.confirm_items.deleteMany({})`); err != nil {
		t.Fatalf("REPL decline returned error: %v", err)
	}
	if !strings.Contains(errOut.String(), `WARNING: this will DELETE ALL DOCUMENTS in "`) || !strings.Contains(errOut.String(), "Cancelled: no changes were made.") {
		t.Fatalf("unexpected REPL decline stderr: %q", errOut.String())
	}
	out = mustEval(t, eng, buf, `db.confirm_items.countDocuments({})`)
	if strings.TrimSpace(out) != "3" {
		t.Fatalf("REPL decline modified data, count=%q", out)
	}

	// REPL confirmation: yes executes the destructive operation.
	eng.SetConfirmInput(strings.NewReader("yes\n"))
	out = mustEval(t, eng, buf, `db.confirm_items.deleteMany({})`)
	if !strings.Contains(out, "deletedCount: 3") {
		t.Fatalf("expected deletedCount: 3 after confirm, got %q", out)
	}

	// --yes executes destructive SQL without WHERE and tautological WHERE.
	eng.SetSafetyPolicy(SafetyPolicy{Yes: true})
	mustEval(t, eng, buf, `db.confirm_items.insertMany([{_id:1}, {_id:2}, {_id:3}, {_id:4}])`)
	out = mustEval(t, eng, buf, `UPDATE confirm_items SET age = 1`)
	if !strings.Contains(out, "matchedCount: 4") {
		t.Fatalf("expected UPDATE without WHERE with --yes, got %q", out)
	}
	out = mustEval(t, eng, buf, `DELETE FROM confirm_items WHERE (1 = 1) AND TRUE`)
	if !strings.Contains(out, "deletedCount: 4") {
		t.Fatalf("expected DELETE tautology with --yes, got %q", out)
	}

	// Plain write with WHERE is allowed without --yes.
	eng.SetSafetyPolicy(SafetyPolicy{})
	mustEval(t, eng, buf, `db.confirm_items.insertMany([{_id:1, a:1}, {_id:2, a:2}])`)
	out = mustEval(t, eng, buf, `DELETE FROM confirm_items WHERE a = a`)
	if !strings.Contains(out, "deletedCount: 2") {
		t.Fatalf("WHERE a = a should be plain write, got %q", out)
	}
	eng.SetSafetyPolicy(SafetyPolicy{})
}

func TestIntegrationNewWriteMethodsAndGuard(t *testing.T) {
	_, eng, buf, _ := setupIntegrationEngine(t)
	var errOut bytes.Buffer
	eng.SetErrOut(&errOut)

	// save(): insert without _id, then update existing with _id.
	out := mustEval(t, eng, buf, `db.legacy_items.save({name:"a", v:1})`)
	if !strings.Contains(out, "acknowledged: true") {
		t.Fatalf("save insert failed: %q", out)
	}
	out = mustEval(t, eng, buf, `var d = db.legacy_items.findOne({name:"a"}); d.v = 2; db.legacy_items.save(d)`)
	if !strings.Contains(out, "matchedCount: 1") {
		t.Fatalf("save update failed: %q", out)
	}
	out = mustEval(t, eng, buf, `db.legacy_items.findOne({name:"a"}).v`)
	if strings.TrimSpace(out) != "2" {
		t.Fatalf("save did not update doc: %q", out)
	}

	// initializeOrderedBulkOp / initializeUnorderedBulkOp.
	out = mustEval(t, eng, buf, `db.bulk_items.initializeOrderedBulkOp()
		.insert({_id:1, a:1})
		.insert({_id:2, a:1})
		.execute()`)
	if !strings.Contains(out, "insertedCount: 2") {
		t.Fatalf("bulk insert failed: %q", out)
	}
	out = mustEval(t, eng, buf, `db.bulk_items.initializeOrderedBulkOp()
		.find({a:1}).update({$set:{b:true}})
		.execute()`)
	if !strings.Contains(out, "modifiedCount: 2") {
		t.Fatalf("bulk multi update failed: %q", out)
	}
	out = mustEval(t, eng, buf, `db.bulk_items.initializeUnorderedBulkOp()
		.find({_id:1}).updateOne({$set:{c:1}})
		.find({_id:2}).removeOne()
		.execute()`)
	if !strings.Contains(out, "modifiedCount: 1") || !strings.Contains(out, "deletedCount: 1") {
		t.Fatalf("bulk unordered mixed failed: %q", out)
	}

	// Bulk execute with empty multi-doc filter is destructive.
	if _, err := eng.Eval(`db.bulk_items.initializeOrderedBulkOp().find({}).remove().execute()`); err == nil || !IsSecurityError(err) {
		t.Fatalf("expected destructive bulk refusal, got %v", err)
	}

	// createView.
	mustEval(t, eng, buf, `db.view_src.insertMany([{_id:1, x:10}, {_id:2, x:20}])`)
	out = mustEval(t, eng, buf, `db.createView("view_big", "view_src", [{$match:{x:{$gte:20}}}])`)
	if !strings.Contains(out, "ok: 1") {
		t.Fatalf("createView failed: %q", out)
	}
	out = mustEval(t, eng, buf, `db.view_big.countDocuments({})`)
	if strings.TrimSpace(out) != "1" {
		t.Fatalf("view read failed: %q", out)
	}

	// mapReduce inline (read) and out collection (write).
	out = mustEval(t, eng, buf, `db.view_src.mapReduce(
		function(){ emit("total", this.x); },
		function(k, vals){ return Array.sum(vals); },
		{out: {inline: 1}}
	)`)
	if !strings.Contains(out, "total") || !strings.Contains(out, "30") {
		t.Fatalf("inline mapReduce failed: %q", out)
	}
	out = mustEval(t, eng, buf, `db.view_src.mapReduce(
		function(){ emit("total", this.x); },
		function(k, vals){ return Array.sum(vals); },
		{out: "mr_out"}
	)`)
	out = mustEval(t, eng, buf, `db.mr_out.findOne({_id:"total"}).value`)
	if strings.TrimSpace(out) != "30" {
		t.Fatalf("mapReduce out collection failed: %q", out)
	}

	// dropIndex(name) is a plain write; dropIndexes() / dropIndexes("*") is destructive.
	mustEval(t, eng, buf, `db.idx_items.insertMany([{a:1, b:2}])`)
	mustEval(t, eng, buf, `db.idx_items.createIndex({a:1}, {name:"a_idx"})`)
	mustEval(t, eng, buf, `db.idx_items.createIndex({b:1}, {name:"b_idx"})`)
	mustEval(t, eng, buf, `db.idx_items.dropIndex("a_idx")`)
	out = mustEval(t, eng, buf, `db.idx_items.getIndexes().length`)
	if strings.TrimSpace(out) != "2" {
		t.Fatalf("expected 2 indexes after dropIndex, got %q", out)
	}
	if _, err := eng.Eval(`db.idx_items.dropIndexes()`); err == nil || !IsSecurityError(err) {
		t.Fatalf("expected dropIndexes() destructive refusal, got %v", err)
	}
	eng.SetSafetyPolicy(SafetyPolicy{Yes: true})
	mustEval(t, eng, buf, `db.idx_items.dropIndexes("*")`)
	out = mustEval(t, eng, buf, `db.idx_items.getIndexes().length`)
	if strings.TrimSpace(out) != "1" {
		t.Fatalf("expected only _id index after dropIndexes(*), got %q", out)
	}
	eng.SetSafetyPolicy(SafetyPolicy{})

	// findOneAndDelete with empty filter is destructive; with filter plain write.
	if _, err := eng.Eval(`db.view_src.findOneAndDelete()`); err == nil || !IsSecurityError(err) {
		t.Fatalf("expected findOneAndDelete() destructive refusal, got %v", err)
	}
	out = mustEval(t, eng, buf, `db.view_src.findOneAndDelete({_id:1})._id`)
	if strings.TrimSpace(out) != "1" {
		t.Fatalf("findOneAndDelete({_id:1}) failed: %q", out)
	}
}
