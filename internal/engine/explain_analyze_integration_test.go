//go:build integration

package engine

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
)

func decodeExplainJSON(t *testing.T, out string) map[string]any {
	t.Helper()
	var obj map[string]any
	if err := json.Unmarshal([]byte(strings.TrimSpace(out)), &obj); err != nil {
		t.Fatalf("explain ANALYZE JSON invalid: %v\n%s", err, out)
	}
	for _, key := range []string{"executionTimeMillis", "nReturned", "totalDocsExamined", "totalKeysExamined", "indexUsed", "planStages", "advice"} {
		if _, ok := obj[key]; !ok {
			t.Fatalf("missing key %q in %s", key, out)
		}
	}
	for _, key := range []string{"executionTimeMillis", "nReturned", "totalDocsExamined", "totalKeysExamined"} {
		n, ok := obj[key].(float64)
		if !ok || n < 0 {
			t.Fatalf("%s must be a non-negative number, got %T (%v)", key, obj[key], obj[key])
		}
	}
	return obj
}

func stageList(t *testing.T, obj map[string]any) []string {
	t.Helper()
	raw, ok := obj["planStages"].([]any)
	if !ok {
		t.Fatalf("planStages is not an array: %#v", obj["planStages"])
	}
	out := make([]string, 0, len(raw))
	for _, item := range raw {
		s, ok := item.(string)
		if !ok {
			t.Fatalf("planStages item is not a string: %#v", item)
		}
		out = append(out, s)
	}
	return out
}

func containsStage(stages []string, want string) bool {
	for _, s := range stages {
		if s == want {
			return true
		}
	}
	return false
}

func TestIntegrationExplainAnalyzeFindIndexAndAdvice(t *testing.T) {
	_, eng, buf, _ := setupIntegrationEngine(t)
	var errOut bytes.Buffer
	eng.SetErrOut(&errOut)

	mustEval(t, eng, buf, `db.explain_users.insertMany([
		{_id: 1, name: "Alice", age: 30, dept: "eng"},
		{_id: 2, name: "Bob", age: 30, dept: "ops"},
		{_id: 3, name: "Cara", age: 41, dept: "eng"}
	])`)

	// No index: COLLSCAN + one advice line with the actual filter field.
	errOut.Reset()
	out := mustEval(t, eng, buf, `EXPLAIN ANALYZE SELECT name FROM explain_users WHERE age = 30`)
	for _, want := range []string{"executionTimeMillis", "nReturned", "totalDocsExamined", "totalKeysExamined", "indexUsed", "planStages", "COLLSCAN"} {
		if !strings.Contains(out, want) {
			t.Fatalf("table output missing %q:\n%s", want, out)
		}
	}
	if !strings.Contains(errOut.String(), "hint: no index used; consider creating an index on: age") {
		t.Fatalf("expected COLLSCAN advice on stderr, got %q", errOut.String())
	}

	// JSON structured output.
	mustEval(t, eng, buf, `\format json`)
	errOut.Reset()
	out = mustEval(t, eng, buf, `EXPLAIN ANALYZE SELECT name FROM explain_users WHERE age = 30`)
	obj := decodeExplainJSON(t, out)
	if obj["indexUsed"] != "COLLSCAN" {
		t.Fatalf("indexUsed = %#v, want COLLSCAN", obj["indexUsed"])
	}
	stages := stageList(t, obj)
	if !containsStage(stages, "COLLSCAN") {
		t.Fatalf("planStages missing COLLSCAN: %v", stages)
	}
	if obj["nReturned"].(float64) != 2 {
		t.Fatalf("nReturned = %v, want 2", obj["nReturned"])
	}
	if !strings.Contains(obj["advice"].(string), "consider creating an index on: age") {
		t.Fatalf("advice = %#v", obj["advice"])
	}
	if !strings.Contains(errOut.String(), "hint: no index used") {
		t.Fatalf("expected advice on stderr in JSON mode, got %q", errOut.String())
	}

	// Create index: IXSCAN + index name, no advice.
	mustEval(t, eng, buf, `db.explain_users.createIndex({ age: 1 })`)
	errOut.Reset()
	out = mustEval(t, eng, buf, `EXPLAIN ANALYZE SELECT name FROM explain_users WHERE age = 30`)
	obj = decodeExplainJSON(t, out)
	if obj["indexUsed"] != "age_1" {
		t.Fatalf("indexUsed = %#v, want age_1", obj["indexUsed"])
	}
	stages = stageList(t, obj)
	if !containsStage(stages, "IXSCAN") {
		t.Fatalf("planStages missing IXSCAN: %v", stages)
	}
	if obj["advice"] != "" {
		t.Fatalf("advice should be empty when index used, got %#v", obj["advice"])
	}
	if strings.Contains(errOut.String(), "hint:") {
		t.Fatalf("no hint expected when index used, got %q", errOut.String())
	}

	// No matching documents: readable zero-row result.
	out = mustEval(t, eng, buf, `EXPLAIN ANALYZE SELECT name FROM explain_users WHERE age = 999`)
	obj = decodeExplainJSON(t, out)
	if obj["nReturned"].(float64) != 0 {
		t.Fatalf("nReturned = %v, want 0", obj["nReturned"])
	}
	if obj["indexUsed"] != "age_1" {
		t.Fatalf("empty-result indexUsed = %#v, want age_1", obj["indexUsed"])
	}

	// Empty collection: readable zero-row result without error.
	out = mustEval(t, eng, buf, `EXPLAIN ANALYZE SELECT name FROM explain_empty_coll WHERE age = 1`)
	obj = decodeExplainJSON(t, out)
	if obj["nReturned"].(float64) != 0 {
		t.Fatalf("empty collection nReturned = %v, want 0", obj["nReturned"])
	}
	if obj["indexUsed"] != "COLLSCAN" {
		t.Fatalf("empty collection indexUsed = %#v, want COLLSCAN", obj["indexUsed"])
	}

	mustEval(t, eng, buf, `\format table`)
}

func TestIntegrationExplainAnalyzeAggregateLookupGroup(t *testing.T) {
	_, eng, buf, _ := setupIntegrationEngine(t)
	var errOut bytes.Buffer
	eng.SetErrOut(&errOut)

	mustEval(t, eng, buf, `db.agg_users.insertMany([
		{_id: 1, name: "Alice", age: 30, dept: "eng"},
		{_id: 2, name: "Bob", age: 25, dept: "eng"},
		{_id: 3, name: "Cara", age: 41, dept: "ops"}
	])`)
	mustEval(t, eng, buf, `db.agg_orders.insertMany([
		{_id: 101, userId: 1, amount: 50},
		{_id: 102, userId: 1, amount: 25},
		{_id: 103, userId: 2, amount: 10}
	])`)
	mustEval(t, eng, buf, `db.agg_users.createIndex({ age: 1 })`)

	mustEval(t, eng, buf, `\format json`)
	out := mustEval(t, eng, buf, `
		EXPLAIN ANALYZE
		SELECT u.dept, COUNT(*) AS cnt
		FROM agg_users u
		INNER JOIN agg_orders o ON u._id = o.userId
		WHERE u.age >= 20
		GROUP BY u.dept
	`)
	obj := decodeExplainJSON(t, out)
	stages := stageList(t, obj)
	if !containsStage(stages, "$lookup") {
		t.Fatalf("aggregate planStages missing $lookup: %v", stages)
	}
	if !containsStage(stages, "$group") {
		t.Fatalf("aggregate planStages missing $group: %v", stages)
	}
	if !containsStage(stages, "IXSCAN") {
		t.Fatalf("aggregate base planStages missing IXSCAN: %v", stages)
	}
	if obj["indexUsed"] != "age_1" {
		t.Fatalf("indexUsed = %#v, want age_1", obj["indexUsed"])
	}
	if obj["nReturned"].(float64) < 1 {
		t.Fatalf("nReturned = %v, want >= 1", obj["nReturned"])
	}
	mustEval(t, eng, buf, `\format table`)
}
