package engine

import (
	"context"
	"errors"
	"fmt"
	"math"
	"strings"

	"go.mongodb.org/mongo-driver/v2/bson"

	"github.com/wgzhao/mongo-go/internal/output"
	"github.com/wgzhao/mongo-go/internal/sql"
)

// ExplainAnalyzeResult is the stable summary emitted by SQL EXPLAIN ANALYZE.
// JSON/BSON field names match the documented contract.
type ExplainAnalyzeResult struct {
	ExecutionTimeMillis int64    `json:"executionTimeMillis"`
	NReturned           int64    `json:"nReturned"`
	TotalDocsExamined   int64    `json:"totalDocsExamined"`
	TotalKeysExamined   int64    `json:"totalKeysExamined"`
	IndexUsed           string   `json:"indexUsed"`
	PlanStages          []string `json:"planStages"`
	Advice              string   `json:"advice"`
}

type explainAnalyzeRunner func(ctx context.Context, cmd bson.D) (bson.D, error)

var explainAnalyzeColumns = []string{
	"executionTimeMillis",
	"nReturned",
	"totalDocsExamined",
	"totalKeysExamined",
	"indexUsed",
	"planStages",
}

func (r ExplainAnalyzeResult) bsonDoc() bson.D {
	stages := make(bson.A, 0, len(r.PlanStages))
	for _, s := range r.PlanStages {
		stages = append(stages, s)
	}
	return bson.D{
		{Key: "executionTimeMillis", Value: r.ExecutionTimeMillis},
		{Key: "nReturned", Value: r.NReturned},
		{Key: "totalDocsExamined", Value: r.TotalDocsExamined},
		{Key: "totalKeysExamined", Value: r.TotalKeysExamined},
		{Key: "indexUsed", Value: r.IndexUsed},
		{Key: "planStages", Value: stages},
		{Key: "advice", Value: r.Advice},
	}
}

func (r ExplainAnalyzeResult) tableRow() bson.D {
	return bson.D{
		{Key: "executionTimeMillis", Value: r.ExecutionTimeMillis},
		{Key: "nReturned", Value: r.NReturned},
		{Key: "totalDocsExamined", Value: r.TotalDocsExamined},
		{Key: "totalKeysExamined", Value: r.TotalKeysExamined},
		{Key: "indexUsed", Value: r.IndexUsed},
		{Key: "planStages", Value: strings.Join(r.PlanStages, " > ")},
	}
}

func validateExplainAnalyzePlan(stmt sql.Statement, plan *sql.Plan) error {
	if stmt != nil && stmt.IsExplainAnalyze() {
		switch plan.Kind {
		case sql.PlanFind, sql.PlanAggregate:
		default:
			return fmt.Errorf("EXPLAIN ANALYZE only supports SELECT queries; %s statements are not supported", strings.ToUpper(string(plan.Kind)))
		}
	}
	if plan.Kind == sql.PlanAggregate {
		out, merge := findExplainWriteStages(plan.Pipeline)
		if out || merge {
			stage := "$out/$merge"
			if out && !merge {
				stage = "$out"
			} else if merge && !out {
				stage = "$merge"
			}
			return fmt.Errorf("EXPLAIN ANALYZE does not support aggregation stage %s (writes are not allowed)", stage)
		}
	}
	return nil
}

// findExplainWriteStages recursively scans a pipeline (including nested
// $lookup/$unionWith sub-pipelines and $facet branches) for $out/$merge.
func findExplainWriteStages(v any) (hasOut, hasMerge bool) {
	var scan func(any)
	scan = func(x any) {
		if hasOut && hasMerge {
			return
		}
		switch node := x.(type) {
		case bson.D:
			for _, elem := range node {
				switch elem.Key {
				case "$out":
					hasOut = true
				case "$merge":
					hasMerge = true
				default:
					scan(elem.Value)
				}
			}
		case bson.M:
			for k, val := range node {
				switch k {
				case "$out":
					hasOut = true
				case "$merge":
					hasMerge = true
				default:
					scan(val)
				}
			}
		case map[string]any:
			for k, val := range node {
				switch k {
				case "$out":
					hasOut = true
				case "$merge":
					hasMerge = true
				default:
					scan(val)
				}
			}
		case bson.A:
			for _, item := range node {
				scan(item)
			}
		case []any:
			for _, item := range node {
				scan(item)
			}
		case []bson.D:
			for _, item := range node {
				scan(item)
			}
		}
	}
	scan(v)
	return hasOut, hasMerge
}

func explainAnalyzeVerbosity(plan *sql.Plan) string {
	if plan.Limit != nil && *plan.Limit == 0 {
		return "queryPlanner"
	}
	return "executionStats"
}

func buildExplainAnalyzeCommand(plan *sql.Plan, verbosity string) bson.D {
	var inner bson.D
	switch plan.Kind {
	case sql.PlanAggregate:
		inner = bson.D{
			{Key: "aggregate", Value: plan.Collection},
			{Key: "pipeline", Value: plan.Pipeline},
			{Key: "cursor", Value: bson.D{}},
		}
	default:
		inner = bson.D{{Key: "find", Value: plan.Collection}}
		if len(plan.Filter) > 0 {
			inner = append(inner, bson.E{Key: "filter", Value: plan.Filter})
		}
		if len(plan.Projection) > 0 {
			inner = append(inner, bson.E{Key: "projection", Value: plan.Projection})
		}
		if len(plan.Sort) > 0 {
			inner = append(inner, bson.E{Key: "sort", Value: plan.Sort})
		}
		if plan.Skip != nil {
			inner = append(inner, bson.E{Key: "skip", Value: *plan.Skip})
		}
		// Find limit:0 means "unlimited" to MongoDB, so do not send it; LIMIT 0
		// uses queryPlanner verbosity and must not execute document scans.
		if plan.Limit != nil && *plan.Limit > 0 {
			inner = append(inner, bson.E{Key: "limit", Value: *plan.Limit})
		}
	}
	return bson.D{
		{Key: "explain", Value: inner},
		{Key: "verbosity", Value: verbosity},
	}
}

func (e *Engine) handleSQLExplainAnalyze(stmt sql.Statement, plan *sql.Plan) error {
	if err := validateExplainAnalyzePlan(stmt, plan); err != nil {
		return err
	}
	if e.explainAnalyzeFn == nil && !e.session.Connected() {
		return fmt.Errorf("not connected to a MongoDB server (--nodb mode)")
	}

	verbosity := explainAnalyzeVerbosity(plan)
	ctx, cancel := e.session.OpContext()
	defer cancel()
	cmd := buildExplainAnalyzeCommand(plan, verbosity)
	raw, err := e.runExplainAnalyzeCommand(ctx, cmd)
	if err != nil {
		if errors.Is(err, context.DeadlineExceeded) {
			return fmt.Errorf("EXPLAIN ANALYZE timed out after %s: %w", e.session.Timeout(), err)
		}
		return fmt.Errorf("EXPLAIN ANALYZE failed: %w", err)
	}
	result := extractExplainAnalyze(raw, plan.FilterFields)
	if verbosity == "queryPlanner" {
		// LIMIT 0 short-circuits SQL execution; queryPlanner explains the plan
		// and index choice without scanning documents, so execution stats are 0.
		result.ExecutionTimeMillis = 0
		result.NReturned = 0
		result.TotalDocsExamined = 0
		result.TotalKeysExamined = 0
	}

	for _, warning := range plan.Warnings {
		fmt.Fprintln(e.errWriter(), warning)
	}
	return e.renderExplainAnalyzeResult(result)
}

func (e *Engine) runExplainAnalyzeCommand(ctx context.Context, cmd bson.D) (bson.D, error) {
	if e.explainAnalyzeFn != nil {
		return e.explainAnalyzeFn(ctx, cmd)
	}
	var res bson.D
	if err := e.session.Database().RunCommand(ctx, cmd).Decode(&res); err != nil {
		return nil, err
	}
	return res, nil
}

func (e *Engine) renderExplainAnalyzeResult(r ExplainAnalyzeResult) error {
	if r.Advice != "" {
		fmt.Fprintln(e.errWriter(), r.Advice)
	}
	if e.watchCollector != nil {
		// During an active diff-mode \watch round, capture the same table row
		// that normal rendering would display so EXPLAIN ANALYZE participates
		// in baseline/diff/diff-only semantics like every other read-only query.
		e.watchCollector.beginDocs(explainAnalyzeColumns, true)
		e.watchCollector.AddDoc(r.tableRow())
		return nil
	}
	if e.isSQLJSONMode() {
		mode := "relaxed"
		if e.formatter != nil && e.formatter.Mode == output.ModeCanonical {
			mode = "canonical"
		}
		output.New(e.out, mode, false).Print(r.bsonDoc())
		return nil
	}
	return e.renderStaticTable([]bson.D{r.tableRow()}, explainAnalyzeColumns, "", nil)
}

// ---- MongoDB 7/8 executionStats explain result extraction ----

type explainAnalyzeAccumulator struct {
	stages    []string
	stageSeen map[string]bool

	indexNames []string
	indexSeen  map[string]bool

	collscan bool
	idhack   bool

	timeMS   int64
	returned int64
	docs     int64
	keys     int64

	finalRetSet   bool
	finalReturned int64
}

func extractExplainAnalyze(raw bson.D, filterFields []string) ExplainAnalyzeResult {
	acc := &explainAnalyzeAccumulator{
		stages:    make([]string, 0, 4),
		stageSeen: make(map[string]bool),
		indexSeen: make(map[string]bool),
	}
	if doc, ok := toExplainDoc(raw); ok {
		acc.consumeExplainDoc(doc, true, false)
	}
	indexUsed := "COLLSCAN"
	if len(acc.indexNames) > 0 {
		indexUsed = strings.Join(acc.indexNames, ", ")
	} else if acc.idhack {
		indexUsed = "IDHACK"
	}
	returned := acc.returned
	if acc.finalRetSet {
		returned = acc.finalReturned
	}
	advice := ""
	if acc.collscan && len(filterFields) > 0 {
		advice = "hint: no index used; consider creating an index on: " + strings.Join(filterFields, ", ")
	}
	return ExplainAnalyzeResult{
		ExecutionTimeMillis: acc.timeMS,
		NReturned:           returned,
		TotalDocsExamined:   acc.docs,
		TotalKeysExamined:   acc.keys,
		IndexUsed:           indexUsed,
		PlanStages:          acc.stages,
		Advice:              advice,
	}
}

func (a *explainAnalyzeAccumulator) addStage(stage string) {
	stage = normalizeExplainStage(stage)
	if stage == "" || a.stageSeen[stage] {
		return
	}
	a.stageSeen[stage] = true
	a.stages = append(a.stages, stage)
	if stage == "COLLSCAN" {
		a.collscan = true
	}
	if stage == "IDHACK" {
		a.idhack = true
	}
}

func normalizeExplainStage(stage string) string {
	if stage == "" || strings.HasPrefix(stage, "$") {
		return stage
	}
	return strings.ToUpper(stage)
}

func (a *explainAnalyzeAccumulator) addIndex(name string) {
	if name == "" || a.indexSeen[name] {
		return
	}
	a.indexSeen[name] = true
	a.indexNames = append(a.indexNames, name)
}

// consumeExplainDoc parses one explain document. allowStats controls whether its
// executionStats are counted; sumStats adds the stats to the accumulator instead
// of replacing it (used when summing per-shard docs without top-level totals).
func (a *explainAnalyzeAccumulator) consumeExplainDoc(doc bson.D, allowStats, sumStats bool) {
	if qp, ok := explainFieldDoc(doc, "queryPlanner"); ok {
		if wp, ok := explainFieldDoc(qp, "winningPlan"); ok {
			a.walkPlan(wp)
		}
	}
	hasDirectStats := false
	if es, ok := explainFieldDoc(doc, "executionStats"); ok {
		hasDirectStats = true
		if allowStats {
			a.applyExecutionStats(es, sumStats)
		}
		if execStages, ok := explainFieldDoc(es, "executionStages"); ok {
			a.walkPlan(execStages)
		}
	}
	if stages, ok := explainFieldArray(doc, "stages"); ok {
		a.consumeStages(stages)
	}
	if shards, ok := explainFieldDoc(doc, "shards"); ok {
		for _, kv := range shards {
			if sd, ok := toExplainDoc(kv.Value); ok {
				if hasDirectStats {
					// Parent totals already aggregate shards; merge plans/indexes
					// from shard details without double-counting their stats.
					a.consumeExplainDoc(sd, false, false)
				} else {
					a.consumeExplainDoc(sd, allowStats, true)
				}
			}
		}
	}
}

func (a *explainAnalyzeAccumulator) consumeStages(stages []any) {
	for _, rawStage := range stages {
		stageDoc, ok := toExplainDoc(rawStage)
		if !ok {
			continue
		}
		for _, elem := range stageDoc {
			if strings.HasPrefix(elem.Key, "$") {
				if elem.Key == "$cursor" {
					if cursorDoc, ok := toExplainDoc(elem.Value); ok {
						a.consumeExplainDoc(cursorDoc, true, false)
					}
					continue
				}
				if elem.Key == "$lookup" {
					a.addStage("$lookup")
					continue
				}
				a.addStage(elem.Key)
			}
		}
		if n, ok := explainFieldInt(stageDoc, "nReturned"); ok {
			a.finalRetSet = true
			a.finalReturned = n
		}
		if docs, ok := explainFieldInt(stageDoc, "totalDocsExamined"); ok && docs > 0 {
			a.docs += docs
		}
		if keys, ok := explainFieldInt(stageDoc, "totalKeysExamined"); ok && keys > 0 {
			a.keys += keys
		}
		if a.timeMS == 0 {
			if ms, ok := explainFieldInt(stageDoc, "executionTimeMillisEstimate"); ok && ms > 0 {
				a.timeMS += ms
			}
		}
	}
}

func (a *explainAnalyzeAccumulator) applyExecutionStats(es bson.D, sum bool) {
	ms, _ := explainFieldInt(es, "executionTimeMillis")
	n, _ := explainFieldInt(es, "nReturned")
	docs, _ := explainFieldInt(es, "totalDocsExamined")
	keys, _ := explainFieldInt(es, "totalKeysExamined")
	if sum {
		a.timeMS += ms
		a.returned += n
		a.docs += docs
		a.keys += keys
		return
	}
	a.timeMS = ms
	a.returned = n
	a.docs = docs
	a.keys = keys
}

func (a *explainAnalyzeAccumulator) walkPlan(doc bson.D) {
	for _, elem := range doc {
		switch elem.Key {
		case "stage":
			if s, ok := elem.Value.(string); ok {
				a.addStage(s)
			}
		case "indexName":
			if s, ok := elem.Value.(string); ok {
				a.addIndex(s)
			}
		case "indexesUsed":
			for _, name := range explainStrings(elem.Value) {
				a.addIndex(name)
			}
		case "inputStage", "queryPlan":
			if child, ok := toExplainDoc(elem.Value); ok {
				a.walkPlan(child)
			}
		case "inputStages", "shards":
			for _, child := range explainArray(elem.Value) {
				if cd, ok := toExplainDoc(child); ok {
					a.walkPlan(cd)
				}
			}
		}
	}
}

func toExplainDoc(v any) (bson.D, bool) {
	switch d := v.(type) {
	case bson.D:
		return d, true
	case *bson.D:
		if d == nil {
			return nil, false
		}
		return *d, true
	case bson.M:
		out := make(bson.D, 0, len(d))
		for k, val := range d {
			out = append(out, bson.E{Key: k, Value: val})
		}
		return out, true
	case map[string]any:
		out := make(bson.D, 0, len(d))
		for k, val := range d {
			out = append(out, bson.E{Key: k, Value: val})
		}
		return out, true
	default:
		return nil, false
	}
}

func explainArray(v any) []any {
	switch arr := v.(type) {
	case bson.A:
		return []any(arr)
	case []any:
		return arr
	default:
		return nil
	}
}

func explainFieldDoc(doc bson.D, key string) (bson.D, bool) {
	for _, elem := range doc {
		if elem.Key == key {
			return toExplainDoc(elem.Value)
		}
	}
	return nil, false
}

func explainFieldArray(doc bson.D, key string) ([]any, bool) {
	for _, elem := range doc {
		if elem.Key == key {
			arr := explainArray(elem.Value)
			if arr == nil {
				return nil, false
			}
			return arr, true
		}
	}
	return nil, false
}

func explainFieldInt(doc bson.D, key string) (int64, bool) {
	for _, elem := range doc {
		if elem.Key == key {
			return explainToInt64(elem.Value)
		}
	}
	return 0, false
}

func explainToInt64(v any) (int64, bool) {
	switch n := v.(type) {
	case int:
		return int64(n), true
	case int8:
		return int64(n), true
	case int16:
		return int64(n), true
	case int32:
		return int64(n), true
	case int64:
		return n, true
	case uint:
		return int64(n), true
	case uint8:
		return int64(n), true
	case uint16:
		return int64(n), true
	case uint32:
		return int64(n), true
	case uint64:
		if n > math.MaxInt64 {
			return math.MaxInt64, true
		}
		return int64(n), true
	case float32:
		return int64(n), true
	case float64:
		if math.IsNaN(n) || math.IsInf(n, 0) {
			return 0, false
		}
		return int64(n), true
	default:
		return 0, false
	}
}

func explainStrings(v any) []string {
	arr := explainArray(v)
	if arr == nil {
		return nil
	}
	out := make([]string, 0, len(arr))
	for _, item := range arr {
		if s, ok := item.(string); ok && s != "" {
			out = append(out, s)
		}
	}
	return out
}
