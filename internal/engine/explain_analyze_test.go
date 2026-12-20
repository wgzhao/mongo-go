package engine

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"go.mongodb.org/mongo-driver/v2/bson"

	"github.com/wgzhao/mongo-go/internal/client"
	"github.com/wgzhao/mongo-go/internal/config"
	"github.com/wgzhao/mongo-go/internal/output"
	"github.com/wgzhao/mongo-go/internal/sql"
)

func findCollscanExplainRaw() bson.D {
	return bson.D{
		{Key: "explainVersion", Value: "1"},
		{Key: "queryPlanner", Value: bson.D{
			{Key: "winningPlan", Value: bson.D{{Key: "stage", Value: "COLLSCAN"}, {Key: "direction", Value: "forward"}}},
		}},
		{Key: "executionStats", Value: bson.D{
			{Key: "executionSuccess", Value: true},
			{Key: "nReturned", Value: int32(2)},
			{Key: "executionTimeMillis", Value: int32(7)},
			{Key: "totalKeysExamined", Value: int32(0)},
			{Key: "totalDocsExamined", Value: int32(120)},
			{Key: "executionStages", Value: bson.D{
				{Key: "stage", Value: "COLLSCAN"},
				{Key: "nReturned", Value: int32(2)},
			}},
		}},
	}
}

func findIXSCANExplainRaw() bson.D {
	ixscan := bson.D{
		{Key: "stage", Value: "IXSCAN"},
		{Key: "indexName", Value: "age_1"},
		{Key: "keyPattern", Value: bson.D{{Key: "age", Value: int32(1)}}},
	}
	winning := bson.D{{Key: "stage", Value: "FETCH"}, {Key: "inputStage", Value: ixscan}}
	return bson.D{
		{Key: "explainVersion", Value: "1"},
		{Key: "queryPlanner", Value: bson.D{{Key: "winningPlan", Value: winning}}},
		{Key: "executionStats", Value: bson.D{
			{Key: "executionSuccess", Value: true},
			{Key: "nReturned", Value: int32(2)},
			{Key: "executionTimeMillis", Value: int32(1)},
			{Key: "totalKeysExamined", Value: int32(2)},
			{Key: "totalDocsExamined", Value: int32(2)},
			{Key: "executionStages", Value: winning},
		}},
	}
}

func aggregateLookupGroupExplainRaw() bson.D {
	return bson.D{
		{Key: "stages", Value: bson.A{
			bson.D{{Key: "$cursor", Value: bson.D{
				{Key: "queryPlanner", Value: bson.D{{Key: "winningPlan", Value: bson.D{
					{Key: "stage", Value: "FETCH"},
					{Key: "inputStage", Value: bson.D{{Key: "stage", Value: "IXSCAN"}, {Key: "indexName", Value: "age_1"}}},
				}}}},
				{Key: "executionStats", Value: bson.D{
					{Key: "nReturned", Value: int32(5)},
					{Key: "executionTimeMillis", Value: int32(3)},
					{Key: "totalKeysExamined", Value: int32(5)},
					{Key: "totalDocsExamined", Value: int32(5)},
					{Key: "executionStages", Value: bson.D{{Key: "stage", Value: "FETCH"}, {Key: "inputStage", Value: bson.D{{Key: "stage", Value: "IXSCAN"}, {Key: "indexName", Value: "age_1"}}}}},
				}},
			}}},
			bson.D{
				{Key: "$lookup", Value: bson.D{
					{Key: "from", Value: "orders"},
					{Key: "localField", Value: "_id"},
					{Key: "foreignField", Value: "userId"},
					{Key: "as", Value: "o"},
				}},
				{Key: "nReturned", Value: int32(5)},
				{Key: "totalDocsExamined", Value: int32(12)},
				{Key: "totalKeysExamined", Value: int32(12)},
				{Key: "indexesUsed", Value: bson.A{"userId_1"}},
			},
			bson.D{
				{Key: "$group", Value: bson.D{
					{Key: "_id", Value: "$dept"},
					{Key: "cnt", Value: bson.D{{Key: "$sum", Value: int32(1)}}},
				}},
				{Key: "nReturned", Value: int32(3)},
				{Key: "executionTimeMillisEstimate", Value: int32(1)},
			},
		}},
	}
}

func sbeExplainRaw() bson.D {
	queryPlan := bson.D{
		{Key: "stage", Value: "FETCH"},
		{Key: "inputStage", Value: bson.D{{Key: "stage", Value: "IXSCAN"}, {Key: "indexName", Value: "name_1"}}},
	}
	return bson.D{
		{Key: "explainVersion", Value: "2"},
		{Key: "queryPlanner", Value: bson.D{{Key: "winningPlan", Value: bson.D{{Key: "queryPlan", Value: queryPlan}}}}},
		{Key: "executionStats", Value: bson.D{
			{Key: "nReturned", Value: int32(1)},
			{Key: "executionTimeMillis", Value: int32(0)},
			{Key: "totalKeysExamined", Value: int32(1)},
			{Key: "totalDocsExamined", Value: int32(1)},
			{Key: "executionStages", Value: bson.D{
				{Key: "stage", Value: "fetch"},
				{Key: "inputStage", Value: bson.D{{Key: "stage", Value: "ixscan"}, {Key: "indexName", Value: "name_1"}}},
			}},
		}},
	}
}

func shardedExplainRaw() bson.D {
	rs0Plan := bson.D{{Key: "stage", Value: "COLLSCAN"}}
	rs1Plan := bson.D{
		{Key: "stage", Value: "FETCH"},
		{Key: "inputStage", Value: bson.D{{Key: "stage", Value: "IXSCAN"}, {Key: "indexName", Value: "age_1"}}},
	}
	return bson.D{
		{Key: "queryPlanner", Value: bson.D{{Key: "winningPlan", Value: bson.D{{Key: "stage", Value: "SHARD_MERGE"}}}}},
		{Key: "shards", Value: bson.D{
			{Key: "rs0", Value: bson.D{
				{Key: "queryPlanner", Value: bson.D{{Key: "winningPlan", Value: rs0Plan}}},
				{Key: "executionStats", Value: bson.D{
					{Key: "nReturned", Value: int32(2)},
					{Key: "executionTimeMillis", Value: int32(5)},
					{Key: "totalKeysExamined", Value: int32(0)},
					{Key: "totalDocsExamined", Value: int32(10)},
				}},
			}},
			{Key: "rs1", Value: bson.D{
				{Key: "queryPlanner", Value: bson.D{{Key: "winningPlan", Value: rs1Plan}}},
				{Key: "executionStats", Value: bson.D{
					{Key: "nReturned", Value: int32(3)},
					{Key: "executionTimeMillis", Value: int32(3)},
					{Key: "totalKeysExamined", Value: int32(3)},
					{Key: "totalDocsExamined", Value: int32(3)},
				}},
			}},
		}},
	}
}

type explainSnapshot struct {
	NReturned         int64    `json:"nReturned"`
	TotalDocsExamined int64    `json:"totalDocsExamined"`
	TotalKeysExamined int64    `json:"totalKeysExamined"`
	IndexUsed         string   `json:"indexUsed"`
	PlanStages        []string `json:"planStages"`
	Advice            string   `json:"advice"`
}

func snapshotExplainAnalyze(r ExplainAnalyzeResult) string {
	b, err := json.MarshalIndent(explainSnapshot{
		NReturned:         r.NReturned,
		TotalDocsExamined: r.TotalDocsExamined,
		TotalKeysExamined: r.TotalKeysExamined,
		IndexUsed:         r.IndexUsed,
		PlanStages:        r.PlanStages,
		Advice:            r.Advice,
	}, "", "  ")
	if err != nil {
		panic(err)
	}
	return string(b)
}

func TestExtractExplainAnalyzeSnapshots(t *testing.T) {
	cases := []struct {
		name         string
		raw          bson.D
		filterFields []string
		want         string
	}{
		{
			name:         "find_collscan_with_advice",
			raw:          findCollscanExplainRaw(),
			filterFields: []string{"age"},
			want: `{
  "nReturned": 2,
  "totalDocsExamined": 120,
  "totalKeysExamined": 0,
  "indexUsed": "COLLSCAN",
  "planStages": [
    "COLLSCAN"
  ],
  "advice": "hint: no index used; consider creating an index on: age"
}`,
		},
		{
			name:         "find_ixscan_no_advice",
			raw:          findIXSCANExplainRaw(),
			filterFields: []string{"age"},
			want: `{
  "nReturned": 2,
  "totalDocsExamined": 2,
  "totalKeysExamined": 2,
  "indexUsed": "age_1",
  "planStages": [
    "FETCH",
    "IXSCAN"
  ],
  "advice": ""
}`,
		},
		{
			name:         "aggregate_lookup_group",
			raw:          aggregateLookupGroupExplainRaw(),
			filterFields: []string{"age"},
			want: `{
  "nReturned": 3,
  "totalDocsExamined": 17,
  "totalKeysExamined": 17,
  "indexUsed": "age_1",
  "planStages": [
    "FETCH",
    "IXSCAN",
    "$lookup",
    "$group"
  ],
  "advice": ""
}`,
		},
		{
			name:         "sbe_query_plan_wrapper",
			raw:          sbeExplainRaw(),
			filterFields: []string{"name"},
			want: `{
  "nReturned": 1,
  "totalDocsExamined": 1,
  "totalKeysExamined": 1,
  "indexUsed": "name_1",
  "planStages": [
    "FETCH",
    "IXSCAN"
  ],
  "advice": ""
}`,
		},
		{
			name:         "sharded_stats_summed",
			raw:          shardedExplainRaw(),
			filterFields: nil,
			want: `{
  "nReturned": 5,
  "totalDocsExamined": 13,
  "totalKeysExamined": 3,
  "indexUsed": "age_1",
  "planStages": [
    "SHARD_MERGE",
    "COLLSCAN",
    "FETCH",
    "IXSCAN"
  ],
  "advice": ""
}`,
		},
		{
			name: "empty_result_collscan_without_filter_fields_has_no_advice",
			raw: bson.D{
				{Key: "queryPlanner", Value: bson.D{{Key: "winningPlan", Value: bson.D{{Key: "stage", Value: "COLLSCAN"}}}}},
				{Key: "executionStats", Value: bson.D{
					{Key: "nReturned", Value: int32(0)},
					{Key: "executionTimeMillis", Value: int32(0)},
					{Key: "totalKeysExamined", Value: int32(0)},
					{Key: "totalDocsExamined", Value: int32(0)},
				}},
			},
			filterFields: nil,
			want: `{
  "nReturned": 0,
  "totalDocsExamined": 0,
  "totalKeysExamined": 0,
  "indexUsed": "COLLSCAN",
  "planStages": [
    "COLLSCAN"
  ],
  "advice": ""
}`,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := extractExplainAnalyze(tc.raw, tc.filterFields)
			if got.ExecutionTimeMillis < 0 {
				t.Fatalf("executionTimeMillis must be non-negative, got %d", got.ExecutionTimeMillis)
			}
			if tc.name == "sharded_stats_summed" && got.ExecutionTimeMillis != 8 {
				t.Fatalf("sharded executionTimeMillis = %d, want sum 8", got.ExecutionTimeMillis)
			}
			if snap := snapshotExplainAnalyze(got); snap != tc.want {
				t.Fatalf("snapshot mismatch:\ngot:\n%s\nwant:\n%s", snap, tc.want)
			}
		})
	}
}

func newExplainAnalyzeNoDBEngine(t *testing.T, errOut *bytes.Buffer) (*Engine, *bytes.Buffer) {
	t.Helper()
	opts, _, err := config.Parse([]string{"--nodb"})
	if err != nil {
		t.Fatalf("config.Parse: %v", err)
	}
	sess, err := client.Connect(t.Context(), opts)
	if err != nil {
		t.Fatalf("client.Connect: %v", err)
	}
	var out bytes.Buffer
	eng := New(sess, output.New(&out, "", false))
	eng.SetErrOut(errOut)
	t.Cleanup(func() { _ = eng.Close() })
	return eng, &out
}

func TestExplainAnalyzeEngineOutputsWithInjectedResult(t *testing.T) {
	var errOut bytes.Buffer
	eng, out := newExplainAnalyzeNoDBEngine(t, &errOut)
	calls := 0
	eng.explainAnalyzeFn = func(ctx context.Context, cmd bson.D) (bson.D, error) {
		calls++
		// Verify the command uses executionStats and the compiled find filter.
		verbosity := ""
		for _, elem := range cmd {
			if elem.Key == "verbosity" {
				verbosity, _ = elem.Value.(string)
			}
			if elem.Key == "explain" {
				inner, _ := elem.Value.(bson.D)
				find := false
				for _, ie := range inner {
					if ie.Key == "find" {
						find = true
					}
				}
				if !find {
					t.Fatalf("expected find command in explain, got %#v", inner)
				}
			}
		}
		if verbosity != "executionStats" {
			t.Fatalf("verbosity = %q, want executionStats", verbosity)
		}
		return findCollscanExplainRaw(), nil
	}

	// Default table output: stable columns, row data on stdout, advice on stderr.
	code, err := eng.Eval(`EXPLAIN ANALYZE SELECT name FROM users WHERE age = 30`)
	if err != nil || code {
		t.Fatalf("Eval table: code=%v err=%v", code, err)
	}
	table := out.String()
	for _, want := range []string{
		"executionTimeMillis", "nReturned", "totalDocsExamined", "totalKeysExamined", "indexUsed", "planStages",
		"COLLSCAN", "| 120 ", "| 2 ",
	} {
		if !strings.Contains(table, want) {
			t.Fatalf("table output missing %q:\n%s", want, table)
		}
	}
	if strings.Contains(table, "hint:") {
		t.Fatalf("advice hint must not appear on stdout table:\n%s", table)
	}
	if !strings.Contains(errOut.String(), "hint: no index used; consider creating an index on: age") {
		t.Fatalf("expected advice on stderr, got %q", errOut.String())
	}

	// \format json outputs one stable object with the exact fixed fields.
	if _, err := eng.Eval(`\format json`); err != nil {
		t.Fatalf("\\format json: %v", err)
	}
	out.Reset()
	errOut.Reset()
	if _, err := eng.Eval(`EXPLAIN ANALYZE SELECT name FROM users WHERE age = 30`); err != nil {
		t.Fatalf("Eval json: %v", err)
	}
	jsonOut := strings.TrimSpace(out.String())
	var obj map[string]any
	if err := json.Unmarshal([]byte(jsonOut), &obj); err != nil {
		t.Fatalf("json output not a single object: %v\n%s", err, jsonOut)
	}
	wantKeys := []string{"executionTimeMillis", "nReturned", "totalDocsExamined", "totalKeysExamined", "indexUsed", "planStages", "advice"}
	if len(obj) != len(wantKeys) {
		t.Fatalf("json keys = %#v, want exactly %v", obj, wantKeys)
	}
	for _, k := range wantKeys {
		if _, ok := obj[k]; !ok {
			t.Fatalf("json output missing key %q: %s", k, jsonOut)
		}
	}
	for _, k := range []string{"executionTimeMillis", "nReturned", "totalDocsExamined", "totalKeysExamined"} {
		n, ok := obj[k].(float64)
		if !ok {
			t.Fatalf("%s must be a JSON number, got %T (%v)", k, obj[k], obj[k])
		}
		if n < 0 {
			t.Fatalf("%s must be non-negative, got %v", k, n)
		}
	}
	if obj["indexUsed"] != "COLLSCAN" {
		t.Fatalf("indexUsed = %#v", obj["indexUsed"])
	}
	stages, ok := obj["planStages"].([]any)
	if !ok || len(stages) == 0 || stages[0] != "COLLSCAN" {
		t.Fatalf("planStages = %#v", obj["planStages"])
	}
	if obj["advice"] != "hint: no index used; consider creating an index on: age" {
		t.Fatalf("advice = %#v", obj["advice"])
	}
	if !strings.Contains(errOut.String(), "hint: no index used") {
		t.Fatalf("advice hint should also be on stderr, got %q", errOut.String())
	}

	// --readonly allows the read-only analysis.
	eng.SetSafetyPolicy(SafetyPolicy{ReadOnly: true})
	out.Reset()
	errOut.Reset()
	if _, err := eng.Eval(`EXPLAIN ANALYZE SELECT name FROM users WHERE age = 30`); err != nil {
		t.Fatalf("readonly EXPLAIN ANALYZE rejected: %v", err)
	}

	// --dry-run executes the read-only analysis normally with exit code 0.
	eng.SetSafetyPolicy(SafetyPolicy{DryRun: true})
	out.Reset()
	errOut.Reset()
	if _, err := eng.Eval(`EXPLAIN ANALYZE SELECT name FROM users WHERE age = 30`); err != nil {
		t.Fatalf("dry-run EXPLAIN ANALYZE failed: %v", err)
	}
	if eng.DryRunPreviewed() || eng.FinalExitCode() != 0 {
		t.Fatalf("dry-run must not preview/exit non-zero: previewed=%v code=%d", eng.DryRunPreviewed(), eng.FinalExitCode())
	}
	if strings.Contains(errOut.String(), "[dry-run] NOT EXECUTED") || strings.Contains(errOut.String(), "DRY-RUN: nothing executed") {
		t.Fatalf("dry-run must not preview write: %q", errOut.String())
	}
	eng.SetSafetyPolicy(SafetyPolicy{})

	// \out exports pure data while the advice hint stays on stderr.
	exportPath := filepath.Join(t.TempDir(), "explain.json")
	out.Reset()
	errOut.Reset()
	if _, err := eng.Eval(`\out ` + exportPath); err != nil {
		t.Fatalf("\\out: %v", err)
	}
	if _, err := eng.Eval(`EXPLAIN ANALYZE SELECT name FROM users WHERE age = 30`); err != nil {
		t.Fatalf("Eval export: %v", err)
	}
	if _, err := eng.Eval(`\out`); err != nil {
		t.Fatalf("restore \\out: %v", err)
	}
	data, err := os.ReadFile(exportPath)
	if err != nil {
		t.Fatalf("ReadFile(%s): %v", exportPath, err)
	}
	var exported map[string]any
	dec := json.NewDecoder(bytes.NewReader(data))
	if err := dec.Decode(&exported); err != nil {
		t.Fatalf("export file is not pure JSON data: %v\n%s", err, data)
	}
	if dec.More() {
		t.Fatalf("export file contains extra trailing data:\n%s", data)
	}
	if exported["advice"] != "hint: no index used; consider creating an index on: age" {
		t.Fatalf("export advice field mismatch: %#v", exported["advice"])
	}
	if !strings.Contains(errOut.String(), "hint: no index used") {
		t.Fatalf("export advice should go to stderr, got %q", errOut.String())
	}
	if calls < 4 {
		t.Fatalf("expected injected explain runner to be called, calls=%d", calls)
	}
}

func TestExplainAnalyzeRejectsWriteStatementsAndWriteStages(t *testing.T) {
	var errOut bytes.Buffer
	eng, out := newExplainAnalyzeNoDBEngine(t, &errOut)
	calls := 0
	eng.explainAnalyzeFn = func(ctx context.Context, cmd bson.D) (bson.D, error) {
		calls++
		return findCollscanExplainRaw(), nil
	}

	for _, q := range []string{
		`EXPLAIN ANALYZE UPDATE users SET age = 1 WHERE _id = 1`,
		`EXPLAIN ANALYZE DELETE FROM users WHERE _id = 1`,
		`EXPLAIN ANALYZE INSERT INTO users (name) VALUES ('x')`,
	} {
		out.Reset()
		if _, err := eng.Eval(q); err == nil {
			t.Fatalf("%q: expected unsupported error, got nil", q)
		} else if !strings.Contains(err.Error(), "only supports SELECT") || !strings.Contains(err.Error(), "not supported") {
			t.Fatalf("%q: unexpected error: %v", q, err)
		}
	}
	if calls != 0 {
		t.Fatalf("write statements must not invoke explain execution, calls=%d", calls)
	}

	// Syntax errors keep line:col coordinates.
	_, err := eng.Eval("EXPLAIN ANALYZE\nSELECT * FORM users")
	if err == nil || !strings.Contains(err.Error(), "line 2, column") {
		t.Fatalf("expected line:col syntax error, got %v", err)
	}

	stmt, perr := sql.ParseStmt(`EXPLAIN ANALYZE SELECT dept, COUNT(*) AS c FROM users GROUP BY dept`)
	if perr != nil {
		t.Fatalf("ParseStmt: %v", perr)
	}
	for _, stage := range []bson.D{
		{{Key: "$out", Value: "dest"}},
		{{Key: "$merge", Value: bson.D{{Key: "into", Value: "dest"}}}},
		{{Key: "$lookup", Value: bson.D{{Key: "from", Value: "x"}, {Key: "pipeline", Value: bson.A{bson.D{{Key: "$out", Value: "nested"}}}}, {Key: "as", Value: "x"}}}},
		{{Key: "$facet", Value: bson.D{{Key: "a", Value: bson.A{bson.D{{Key: "$merge", Value: "nested"}}}}}}},
	} {
		plan := &sql.Plan{Kind: sql.PlanAggregate, Collection: "users", Pipeline: []bson.D{stage}}
		if err := validateExplainAnalyzePlan(stmt, plan); err == nil {
			t.Fatalf("expected rejection for write stage %#v", stage)
		} else if !strings.Contains(err.Error(), "does not support") || (!strings.Contains(err.Error(), "$out") && !strings.Contains(err.Error(), "$merge")) {
			t.Fatalf("unexpected write stage error for %#v: %v", stage, err)
		}
	}
	if calls != 0 {
		t.Fatalf("write-stage pipelines must not invoke explain execution, calls=%d", calls)
	}

	// Without a connected server and with no test hook, --nodb reports the standard error.
	var nodbErr bytes.Buffer
	nodbEng, _ := newExplainAnalyzeNoDBEngine(t, &nodbErr)
	if _, err := nodbEng.Eval(`EXPLAIN ANALYZE SELECT * FROM users WHERE age = 1`); err == nil || !strings.Contains(err.Error(), "not connected") {
		t.Fatalf("expected not-connected error in --nodb, got %v", err)
	}
}

func TestExplainAnalyzeAggregateInjectedOutput(t *testing.T) {
	var errOut bytes.Buffer
	eng, out := newExplainAnalyzeNoDBEngine(t, &errOut)
	eng.explainAnalyzeFn = func(ctx context.Context, cmd bson.D) (bson.D, error) {
		inner, _ := cmd[0].Value.(bson.D)
		if len(inner) == 0 || inner[0].Key != "aggregate" {
			t.Fatalf("expected aggregate command, got %#v", inner)
		}
		return aggregateLookupGroupExplainRaw(), nil
	}
	if _, err := eng.Eval(`\format json`); err != nil {
		t.Fatalf("\\format json: %v", err)
	}
	out.Reset()
	errOut.Reset()
	if _, err := eng.Eval(`EXPLAIN ANALYZE SELECT u.dept, COUNT(*) AS c FROM users u INNER JOIN orders o ON u._id = o.userId WHERE u.age >= 20 GROUP BY u.dept`); err != nil {
		t.Fatalf("Eval aggregate: %v", err)
	}
	var obj map[string]any
	if err := json.Unmarshal([]byte(strings.TrimSpace(out.String())), &obj); err != nil {
		t.Fatalf("json: %v\n%s", err, out.String())
	}
	stages, _ := obj["planStages"].([]any)
	joined := make([]string, 0, len(stages))
	for _, s := range stages {
		joined = append(joined, fmt.Sprint(s))
	}
	joinedStr := strings.Join(joined, ",")
	if !strings.Contains(joinedStr, "$lookup") || !strings.Contains(joinedStr, "$group") {
		t.Fatalf("planStages should include $lookup and $group, got %v", joined)
	}
	if obj["indexUsed"] != "age_1" {
		t.Fatalf("indexUsed = %#v", obj["indexUsed"])
	}
	if obj["advice"] != "" {
		t.Fatalf("advice should be empty when index is used, got %#v", obj["advice"])
	}
	// Empty-result aggregate/find output has zero counts and no advice when no filter field is known.
	eng.explainAnalyzeFn = func(ctx context.Context, cmd bson.D) (bson.D, error) {
		return bson.D{
			{Key: "queryPlanner", Value: bson.D{{Key: "winningPlan", Value: bson.D{{Key: "stage", Value: "COLLSCAN"}}}}},
			{Key: "executionStats", Value: bson.D{
				{Key: "nReturned", Value: int32(0)},
				{Key: "executionTimeMillis", Value: int32(0)},
				{Key: "totalKeysExamined", Value: int32(0)},
				{Key: "totalDocsExamined", Value: int32(0)},
			}},
		}, nil
	}
	out.Reset()
	errOut.Reset()
	if _, err := eng.Eval(`EXPLAIN ANALYZE SELECT * FROM users`); err != nil {
		t.Fatalf("Eval empty: %v", err)
	}
	if err := json.Unmarshal([]byte(strings.TrimSpace(out.String())), &obj); err != nil {
		t.Fatalf("empty json: %v\n%s", err, out.String())
	}
	if obj["nReturned"].(float64) != 0 || obj["advice"] != "" {
		t.Fatalf("unexpected empty result: %#v", obj)
	}
	if strings.Contains(errOut.String(), "hint:") {
		t.Fatalf("empty advice must not print a hint line: %q", errOut.String())
	}
}

func TestGuardClassifiesExplainExecutionStatsAsReadOnlyAndRejectsWritePipelines(t *testing.T) {
	cmd := func(inner bson.D) bson.D {
		return bson.D{
			{Key: "explain", Value: inner},
			{Key: "verbosity", Value: "executionStats"},
		}
	}
	if got := classifyCommand(cmd(bson.D{
		{Key: "find", Value: "users"},
		{Key: "filter", Value: bson.D{{Key: "age", Value: 30}}},
	})); got != OpRead {
		t.Fatalf("explain find executionStats category = %v, want OpRead", got)
	}
	if got := classifyCommand(cmd(bson.D{
		{Key: "aggregate", Value: "users"},
		{Key: "pipeline", Value: bson.A{bson.D{{Key: "$match", Value: bson.D{}}}}},
		{Key: "cursor", Value: bson.D{}},
	})); got != OpRead {
		t.Fatalf("explain aggregate executionStats category = %v, want OpRead", got)
	}
	if got := classifyCommand(cmd(bson.D{
		{Key: "update", Value: "users"},
		{Key: "updates", Value: bson.A{}},
	})); got != OpWrite {
		t.Fatalf("explain update executionStats category = %v, want OpWrite", got)
	}
	if got := classifyCommand(cmd(bson.D{
		{Key: "aggregate", Value: "users"},
		{Key: "pipeline", Value: bson.A{bson.D{{Key: "$out", Value: "dest"}}}},
		{Key: "cursor", Value: bson.D{}},
	})); got != OpDestructive {
		t.Fatalf("explain aggregate $out executionStats category = %v, want OpDestructive", got)
	}
	if got := classifyCommand(cmd(bson.D{
		{Key: "aggregate", Value: "users"},
		{Key: "pipeline", Value: bson.A{bson.D{{Key: "$merge", Value: "dest"}}}},
		{Key: "cursor", Value: bson.D{}},
	})); got != OpWrite {
		t.Fatalf("explain aggregate $merge executionStats category = %v, want OpWrite", got)
	}
}

func findIXSCANQueryPlannerRaw() bson.D {
	winning := bson.D{
		{Key: "stage", Value: "FETCH"},
		{Key: "inputStage", Value: bson.D{{Key: "stage", Value: "IXSCAN"}, {Key: "indexName", Value: "age_1"}}},
	}
	return bson.D{
		{Key: "queryPlanner", Value: bson.D{{Key: "winningPlan", Value: winning}}},
	}
}

func aggregateLookupGroupQueryPlannerRaw() bson.D {
	return bson.D{
		{Key: "stages", Value: bson.A{
			bson.D{{Key: "$cursor", Value: bson.D{
				{Key: "queryPlanner", Value: bson.D{{Key: "winningPlan", Value: bson.D{
					{Key: "stage", Value: "FETCH"},
					{Key: "inputStage", Value: bson.D{{Key: "stage", Value: "IXSCAN"}, {Key: "indexName", Value: "age_1"}}},
				}}}},
			}}},
			bson.D{{Key: "$group", Value: bson.D{{Key: "_id", Value: "$dept"}, {Key: "c", Value: bson.D{{Key: "$sum", Value: int32(1)}}}}}},
		}},
	}
}

func commandVerbosity(t *testing.T, cmd bson.D) string {
	t.Helper()
	for _, elem := range cmd {
		if elem.Key == "verbosity" {
			v, _ := elem.Value.(string)
			return v
		}
	}
	t.Fatalf("explain command missing verbosity: %#v", cmd)
	return ""
}

func TestExplainAnalyzeLimitZeroUsesQueryPlannerAndZeroStats(t *testing.T) {
	var errOut bytes.Buffer
	eng, out := newExplainAnalyzeNoDBEngine(t, &errOut)
	calls := 0
	var seenVerbosity []string
	eng.explainAnalyzeFn = func(ctx context.Context, cmd bson.D) (bson.D, error) {
		calls++
		verbosity := commandVerbosity(t, cmd)
		seenVerbosity = append(seenVerbosity, verbosity)
		inner, _ := cmd[0].Value.(bson.D)
		switch calls {
		case 1:
			if verbosity != "queryPlanner" {
				t.Fatalf("find LIMIT 0 verbosity = %q, want queryPlanner", verbosity)
			}
			for _, elem := range inner {
				if elem.Key == "limit" {
					t.Fatalf("find LIMIT 0 must not send MongoDB limit:0 (means unlimited), got %#v", inner)
				}
			}
			return findIXSCANQueryPlannerRaw(), nil
		default:
			if verbosity != "queryPlanner" {
				t.Fatalf("aggregate LIMIT 0 verbosity = %q, want queryPlanner", verbosity)
			}
			if len(inner) == 0 || inner[0].Key != "aggregate" {
				t.Fatalf("expected aggregate explain command, got %#v", inner)
			}
			return aggregateLookupGroupQueryPlannerRaw(), nil
		}
	}
	if _, err := eng.Eval(`\format json`); err != nil {
		t.Fatalf("\\format json: %v", err)
	}
	out.Reset()
	if _, err := eng.Eval(`EXPLAIN ANALYZE SELECT name FROM users WHERE age = 30 LIMIT 0`); err != nil {
		t.Fatalf("find LIMIT 0: %v", err)
	}
	if calls != 1 {
		t.Fatalf("expected one explain call, calls=%d", calls)
	}
	var obj map[string]any
	if err := json.Unmarshal([]byte(strings.TrimSpace(out.String())), &obj); err != nil {
		t.Fatalf("find LIMIT 0 json: %v\n%s", err, out.String())
	}
	for _, key := range []string{"executionTimeMillis", "nReturned", "totalDocsExamined", "totalKeysExamined"} {
		if obj[key].(float64) != 0 {
			t.Fatalf("find LIMIT 0 %s = %v, want 0 execution stat", key, obj[key])
		}
	}
	if obj["indexUsed"] != "age_1" {
		t.Fatalf("LIMIT 0 indexUsed = %#v, want real plan index age_1 (not COLLSCAN)", obj["indexUsed"])
	}
	stages := stageListForTest(t, obj)
	if !containsStageForTest(stages, "IXSCAN") || containsStageForTest(stages, "COLLSCAN") {
		t.Fatalf("LIMIT 0 planStages = %v, want IXSCAN without COLLSCAN", stages)
	}

	out.Reset()
	if _, err := eng.Eval(`EXPLAIN ANALYZE SELECT dept, COUNT(*) AS c FROM users WHERE age >= 20 GROUP BY dept LIMIT 0`); err != nil {
		t.Fatalf("aggregate LIMIT 0: %v", err)
	}
	if calls != 2 {
		t.Fatalf("aggregate LIMIT 0 should run queryPlanner explain, calls=%d", calls)
	}
	if err := json.Unmarshal([]byte(strings.TrimSpace(out.String())), &obj); err != nil {
		t.Fatalf("aggregate LIMIT 0 json: %v\n%s", err, out.String())
	}
	for _, key := range []string{"executionTimeMillis", "nReturned", "totalDocsExamined", "totalKeysExamined"} {
		if obj[key].(float64) != 0 {
			t.Fatalf("aggregate LIMIT 0 %s = %v, want 0 execution stat", key, obj[key])
		}
	}
	if obj["indexUsed"] != "age_1" {
		t.Fatalf("aggregate LIMIT 0 indexUsed = %#v, want age_1", obj["indexUsed"])
	}
	stages = stageListForTest(t, obj)
	if !containsStageForTest(stages, "$group") || !containsStageForTest(stages, "IXSCAN") {
		t.Fatalf("aggregate LIMIT 0 planStages = %v, want $group and IXSCAN from queryPlanner", stages)
	}
	if len(seenVerbosity) != 2 || seenVerbosity[0] != "queryPlanner" || seenVerbosity[1] != "queryPlanner" {
		t.Fatalf("verbosity sequence = %v, want [queryPlanner queryPlanner]", seenVerbosity)
	}
}

func TestExplainAnalyzePositiveLimitKeepsExecutionStats(t *testing.T) {
	var errOut bytes.Buffer
	eng, out := newExplainAnalyzeNoDBEngine(t, &errOut)
	calls := 0
	eng.explainAnalyzeFn = func(ctx context.Context, cmd bson.D) (bson.D, error) {
		calls++
		if v := commandVerbosity(t, cmd); v != "executionStats" {
			t.Fatalf("LIMIT > 0 verbosity = %q, want executionStats", v)
		}
		inner, _ := cmd[0].Value.(bson.D)
		switch calls {
		case 1:
			sawLimit := int64(-1)
			for _, elem := range inner {
				if elem.Key == "limit" {
					sawLimit, _ = elem.Value.(int64)
				}
			}
			if sawLimit != 1 {
				t.Fatalf("find LIMIT 1 command limit = %d, want 1 (inner=%#v)", sawLimit, inner)
			}
			return findIXSCANExplainRaw(), nil
		default:
			sawLimit := int64(-1)
			for _, elem := range inner {
				if elem.Key == "pipeline" {
					if stages, ok := elem.Value.([]bson.D); ok {
						for _, stage := range stages {
							for _, kv := range stage {
								if kv.Key == "$limit" {
									sawLimit, _ = kv.Value.(int64)
								}
							}
						}
					}
				}
			}
			if sawLimit != 5 {
				t.Fatalf("aggregate LIMIT 5 pipeline limit = %d, want 5 (inner=%#v)", sawLimit, inner)
			}
			return aggregateLookupGroupExplainRaw(), nil
		}
	}
	if _, err := eng.Eval(`\format json`); err != nil {
		t.Fatalf("\\format json: %v", err)
	}
	out.Reset()
	if _, err := eng.Eval(`EXPLAIN ANALYZE SELECT name FROM users WHERE age = 30 LIMIT 1`); err != nil {
		t.Fatalf("find LIMIT 1: %v", err)
	}
	var obj map[string]any
	if err := json.Unmarshal([]byte(strings.TrimSpace(out.String())), &obj); err != nil {
		t.Fatalf("find LIMIT 1 json: %v\n%s", err, out.String())
	}
	if obj["nReturned"].(float64) != 2 || obj["indexUsed"] != "age_1" {
		t.Fatalf("find LIMIT 1 unexpected result: %#v", obj)
	}
	out.Reset()
	if _, err := eng.Eval(`EXPLAIN ANALYZE SELECT dept, COUNT(*) AS c FROM users WHERE age >= 20 GROUP BY dept LIMIT 5`); err != nil {
		t.Fatalf("aggregate LIMIT 5: %v", err)
	}
	if err := json.Unmarshal([]byte(strings.TrimSpace(out.String())), &obj); err != nil {
		t.Fatalf("aggregate LIMIT 5 json: %v\n%s", err, out.String())
	}
	if obj["nReturned"].(float64) != 3 || obj["indexUsed"] != "age_1" {
		t.Fatalf("aggregate LIMIT 5 unexpected result: %#v", obj)
	}
}

func stageListForTest(t *testing.T, obj map[string]any) []string {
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

func containsStageForTest(stages []string, want string) bool {
	for _, s := range stages {
		if s == want {
			return true
		}
	}
	return false
}

func TestExplainAnalyzeOrFilterProducesNoAdvice(t *testing.T) {
	var errOut bytes.Buffer
	eng, out := newExplainAnalyzeNoDBEngine(t, &errOut)
	eng.explainAnalyzeFn = func(ctx context.Context, cmd bson.D) (bson.D, error) {
		return findCollscanExplainRaw(), nil
	}
	if _, err := eng.Eval(`\format json`); err != nil {
		t.Fatalf("\\format json: %v", err)
	}
	out.Reset()
	errOut.Reset()
	if _, err := eng.Eval(`EXPLAIN ANALYZE SELECT name FROM users WHERE age = 30 OR name = 'x'`); err != nil {
		t.Fatalf("Eval OR: %v", err)
	}
	var obj map[string]any
	if err := json.Unmarshal([]byte(strings.TrimSpace(out.String())), &obj); err != nil {
		t.Fatalf("json: %v\n%s", err, out.String())
	}
	if obj["advice"] != "" {
		t.Fatalf("OR filter should not produce a combined compound-index suggestion, got %#v", obj["advice"])
	}
	if strings.Contains(errOut.String(), "hint:") {
		t.Fatalf("OR filter should not print hint to stderr: %q", errOut.String())
	}
}
