package engine

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"strings"

	"github.com/dop251/goja"
	"go.mongodb.org/mongo-driver/v2/bson"

	"github.com/wgzhao/mongo-go/internal/bsonconv"
)

// OpCategory classifies a database operation for the WriteGuard safety layer.
type OpCategory int

const (
	OpRead OpCategory = iota
	OpWrite
	OpDestructive
	OpUnknown
)

func (c OpCategory) String() string {
	switch c {
	case OpRead:
		return "read"
	case OpWrite:
		return "write"
	case OpDestructive:
		return "destructive"
	case OpUnknown:
		return "unknown"
	default:
		return "unknown"
	}
}

// OpKind identifies which execution path produced a WriteOp.
type OpKind int

const (
	OpKindJS OpKind = iota
	OpKindCommand
	OpKindSQL
	OpKindBulkExecute
)

// SafetyPolicy is the session-level write-safety configuration. It is stored on
// the Engine (not on a single database connection) so it survives getSiblingDB,
// use, and future reconnects.
type SafetyPolicy struct {
	ReadOnly bool
	DryRun   bool
	Yes      bool
	IsREPL   bool
}

// BulkAction describes one operation queued in a bulk operation sequence.
type BulkAction struct {
	Name           string // insertOne, updateOne, updateMany, replaceOne, deleteOne, deleteMany
	Filter         bson.D
	FilterProvided bool
}

// WriteOp carries the full operation context passed to WriteGuard.Check:
// the operation/command name, its arguments (filter/pipeline/command doc), and
// the session-level SafetyPolicy.
type WriteOp struct {
	Kind       OpKind
	Name       string // JS method name or command name
	DB         string
	Collection string
	Summary    string // deterministic one-line operation summary
	Warning    string // confirmation warning text (without trailing period)

	Filter         bson.D
	FilterProvided bool
	Multi          bool // multi-document update / remove
	DropAll        bool // dropIndexes() with no argument or "*"
	Pipeline       any  // aggregation pipeline (bson.A / []bson.D)
	Command        bson.D

	BulkActions []BulkAction

	// SQL classification (computed by the SQL compiler).
	SQLDestructive bool

	// DryRunMatched is evaluated only when a dry-run preview is printed (for
	// example to append SQL "(matched: N)").
	DryRunMatched func() string
}

// GuardDecision is the outcome of WriteGuard.Check for a given policy.
type GuardDecision int

const (
	GuardAllow GuardDecision = iota
	GuardBlockedReadOnly
	GuardBlockedUnknown
	GuardDryRunPreview
	GuardNeedsYes
	GuardNeedsConfirm
	GuardCancelled
)

// CheckResult is the classification and policy decision for one WriteOp.
type CheckResult struct {
	Category OpCategory
	Decision GuardDecision
	Reason   string // error message or dry-run summary
	Summary  string
	Warning  string
}

// WriteGuard is the single classification/decision point for all write
// protection behavior.
type WriteGuard struct{}

// NewWriteGuard creates the shared write guard.
func NewWriteGuard() *WriteGuard { return &WriteGuard{} }

// SecurityError is returned when the WriteGuard refuses an operation
// (--readonly, --dry-run unknown command, or non-REPL destructive without --yes).
// The CLI maps it to exit code 3.
type SecurityError struct {
	Msg string
}

func (e *SecurityError) Error() string { return e.Msg }

// IsSecurityError reports whether err is (or wraps) a WriteGuard refusal.
func IsSecurityError(err error) bool {
	var se *SecurityError
	return errors.As(err, &se)
}

// readOnlyCommands is the fail-closed server command whitelist.
var readOnlyCommands = map[string]bool{
	"find":             true,
	"count":            true,
	"distinct":         true,
	"listDatabases":    true,
	"listCollections":  true,
	"listIndexes":      true,
	"dbStats":          true,
	"collStats":        true,
	"dataSize":         true,
	"buildInfo":        true,
	"hello":            true,
	"isMaster":         true,
	"ping":             true,
	"serverStatus":     true,
	"hostInfo":         true,
	"replSetGetStatus": true,
	"replSetGetConfig": true,
	"currentOp":        true,
	"connectionStatus": true,
	"getParameter":     true,
	"getLog":           true,
	"getCmdLineOpts":   true,
	"usersInfo":        true,
	"rolesInfo":        true,
	"getMore":          true,
	"killCursors":      true,
}

// knownWriteCommands are commands whose write nature is unambiguous and never
// destructive to a whole collection/database.
var knownWriteCommands = map[string]bool{
	"create":                         true,
	"insert":                         true,
	"update":                         true,
	"delete":                         true,
	"findAndModify":                  true,
	"renameCollection":               true,
	"createIndexes":                  true,
	"dropIndex":                      true,
	"collMod":                        true,
	"createUser":                     true,
	"dropUser":                       true,
	"updateUser":                     true,
	"dropAllUsersFromDatabase":       true,
	"createRole":                     true,
	"updateRole":                     true,
	"dropRole":                       true,
	"killOp":                         true,
	"convertToCapped":                true,
	"setFeatureCompatibilityVersion": true,
}

// classifyJSMethod classifies a JS collection/db method from its name and args.
func classifyJSMethod(op WriteOp) OpCategory {
	switch op.Name {
	// Read methods.
	case "getName", "getFullName", "find", "findOne", "countDocuments", "count",
		"estimatedDocumentCount", "distinct", "getIndexes", "stats", "dataSize",
		"storageSize", "totalIndexSize", "totalSize", "isCapped", "validate",
		"getSiblingDB", "getCollection", "getCollectionNames", "getCollectionInfos",
		"version", "getProfilingStatus", "getUsers", "serverStatus", "hostInfo",
		"hello", "currentOp", "toString":
		return OpRead

	case "aggregate":
		return classifyPipeline(op.Pipeline)

	// Plain write methods (no confirmation).
	case "insertOne", "insertMany", "insert", "save", "updateOne", "replaceOne",
		"deleteOne", "createIndex", "createIndexes", "dropIndex", "renameCollection",
		"createCollection", "createView", "createUser", "dropUser",
		"setProfilingLevel", "killOp":
		return OpWrite

	case "update":
		if op.Multi && isEmptyFilter(op) {
			return OpDestructive
		}
		return OpWrite

	case "updateMany", "deleteMany", "remove":
		if isEmptyFilter(op) {
			return OpDestructive
		}
		return OpWrite

	case "findOneAndUpdate", "findOneAndReplace", "findOneAndDelete":
		if isEmptyFilter(op) {
			return OpDestructive
		}
		return OpWrite

	case "bulkWrite":
		return classifyBulkActions(op.BulkActions)

	case "drop", "dropDatabase":
		return OpDestructive

	case "dropIndexes":
		if op.DropAll {
			return OpDestructive
		}
		return OpWrite
	}
	return OpUnknown
}

func isEmptyFilter(op WriteOp) bool {
	return !op.FilterProvided || len(op.Filter) == 0
}

func classifyBulkActions(actions []BulkAction) OpCategory {
	for _, a := range actions {
		switch a.Name {
		case "deleteMany", "updateMany", "remove", "update":
			if !a.FilterProvided || len(a.Filter) == 0 {
				return OpDestructive
			}
		}
	}
	return OpWrite
}

func commandName(cmd bson.D) string {
	for _, kv := range cmd {
		if kv.Key == "" || strings.HasPrefix(kv.Key, "$") {
			continue
		}
		return kv.Key
	}
	return ""
}

func commandField(cmd bson.D, key string) (any, bool) {
	for _, kv := range cmd {
		if kv.Key == key {
			return kv.Value, true
		}
	}
	return nil, false
}

func numericValue(v any) (float64, bool) {
	switch n := v.(type) {
	case int:
		return float64(n), true
	case int8:
		return float64(n), true
	case int16:
		return float64(n), true
	case int32:
		return float64(n), true
	case int64:
		return float64(n), true
	case uint:
		return float64(n), true
	case uint32:
		return float64(n), true
	case uint64:
		return float64(n), true
	case float32:
		return float64(n), true
	case float64:
		return n, true
	}
	return 0, false
}

// classifyCommand applies the fail-closed server command whitelist, including
// recursive checks for explain/aggregate/mapReduce.
func classifyCommand(cmd bson.D) OpCategory {
	name := commandName(cmd)
	if name == "" {
		return OpUnknown
	}
	switch name {
	case "explain":
		inner, ok := commandField(cmd, "explain")
		if !ok {
			return OpUnknown
		}
		switch v := inner.(type) {
		case bson.D:
			return classifyCommand(v)
		case bson.M:
			return classifyCommand(mapToDoc(v))
		case string:
			if v == "" {
				return OpUnknown
			}
			return classifyCommand(bson.D{{Key: v, Value: 1}})
		default:
			return OpUnknown
		}
	case "aggregate":
		pipeline, ok := commandField(cmd, "pipeline")
		if !ok || pipeline == nil {
			return OpRead
		}
		return classifyPipeline(pipeline)
	case "mapReduce":
		out, ok := commandField(cmd, "out")
		if !ok {
			return OpWrite
		}
		return classifyMapReduceOut(out)
	case "profile":
		val, _ := commandField(cmd, "profile")
		if n, ok := numericValue(val); ok && n == -1 {
			return OpRead
		}
		return OpWrite
	case "dropIndexes":
		idx, ok := commandField(cmd, "index")
		if !ok || idx == nil {
			return OpDestructive
		}
		if s, ok := idx.(string); ok {
			if s == "*" {
				return OpDestructive
			}
			return OpWrite
		}
		return OpWrite
	case "drop", "dropDatabase", "shutdown", "replSetStepDown", "replSetReconfig":
		return OpDestructive
	case "fsync":
		if lock, ok := commandField(cmd, "lock"); ok && isTruthyInline(lock) {
			return OpDestructive
		}
		return OpWrite
	case "delete":
		if deletes, ok := commandField(cmd, "deletes"); ok && hasDestructiveDeleteSpec(deletes) {
			return OpDestructive
		}
		return OpWrite
	case "update":
		if updates, ok := commandField(cmd, "updates"); ok && hasDestructiveUpdateSpec(updates) {
			return OpDestructive
		}
		return OpWrite
	}
	if readOnlyCommands[name] {
		return OpRead
	}
	if knownWriteCommands[name] {
		return OpWrite
	}
	return OpUnknown
}

func specDocs(v any) []bson.D {
	switch s := v.(type) {
	case bson.A:
		out := make([]bson.D, 0, len(s))
		for _, item := range s {
			if d, ok := asBSONDoc(item); ok {
				out = append(out, d)
			}
		}
		return out
	case []any:
		out := make([]bson.D, 0, len(s))
		for _, item := range s {
			if d, ok := asBSONDoc(item); ok {
				out = append(out, d)
			}
		}
		return out
	case []bson.D:
		return s
	case []bson.M:
		out := make([]bson.D, 0, len(s))
		for _, item := range s {
			out = append(out, mapToDoc(item))
		}
		return out
	}
	return nil
}

func asBSONDoc(v any) (bson.D, bool) {
	switch d := v.(type) {
	case bson.D:
		return d, true
	case bson.M:
		return mapToDoc(d), true
	case map[string]any:
		out := make(bson.D, 0, len(d))
		for k, val := range d {
			out = append(out, bson.E{Key: k, Value: val})
		}
		return out, true
	}
	return nil, false
}

func isEmptyFilterValue(v any) bool {
	if v == nil {
		return true
	}
	if d, ok := asBSONDoc(v); ok {
		return len(d) == 0
	}
	return false
}

func hasDestructiveDeleteSpec(v any) bool {
	for _, spec := range specDocs(v) {
		q, hasQ := commandField(spec, "q")
		lim, hasLim := commandField(spec, "limit")
		if !hasLim {
			continue
		}
		n, ok := numericValue(lim)
		if ok && n == 0 && (!hasQ || isEmptyFilterValue(q)) {
			return true
		}
	}
	return false
}

func hasDestructiveUpdateSpec(v any) bool {
	for _, spec := range specDocs(v) {
		q, hasQ := commandField(spec, "q")
		multi, hasMulti := commandField(spec, "multi")
		if hasMulti && isTruthyInline(multi) && (!hasQ || isEmptyFilterValue(q)) {
			return true
		}
	}
	return false
}

func mapToDoc(m bson.M) bson.D {
	doc := make(bson.D, 0, len(m))
	for _, k := range []string{"explain", "aggregate", "mapReduce", "profile", "drop", "dropDatabase", "dropIndexes", "shutdown", "replSetStepDown", "replSetReconfig", "fsync", "delete", "update", "pipeline", "out"} {
		if v, ok := m[k]; ok {
			doc = append(doc, bson.E{Key: k, Value: v})
		}
	}
	for k, v := range m {
		found := false
		for _, e := range doc {
			if e.Key == k {
				found = true
				break
			}
		}
		if !found {
			doc = append(doc, bson.E{Key: k, Value: v})
		}
	}
	return doc
}

func isTruthyInline(v any) bool {
	switch x := v.(type) {
	case bool:
		return x
	case int:
		return x != 0
	case int8:
		return x != 0
	case int16:
		return x != 0
	case int32:
		return x != 0
	case int64:
		return x != 0
	case uint:
		return x != 0
	case uint8:
		return x != 0
	case uint16:
		return x != 0
	case uint32:
		return x != 0
	case uint64:
		return x != 0
	case float32:
		return x != 0 && !math.IsNaN(float64(x))
	case float64:
		return x != 0 && !math.IsNaN(x)
	default:
		// Fail closed: anything that is not a truthy number/bool is not a
		// valid inline output marker.
		return false
	}
}

// classifyMapReduceOut only treats the document form out: {inline: <truthy>}
// (with no other keys such as replace/merge/reduce/sharded/db) as read-only.
// A string out value is always a target collection name on the server — even
// out: "inline" writes to a collection named "inline" — so it is OpWrite.
func classifyMapReduceOut(out any) OpCategory {
	classifyEntries := func(keys []string, vals []any) OpCategory {
		if len(keys) == 0 {
			return OpWrite
		}
		inlineTruthy := false
		for i, k := range keys {
			if !strings.EqualFold(k, "inline") {
				// Any other key (replace/merge/reduce/sharded/db/unknown)
				// could direct output to a write target: fail closed.
				return OpWrite
			}
			if !isTruthyInline(vals[i]) {
				return OpWrite
			}
			inlineTruthy = true
		}
		if inlineTruthy {
			return OpRead
		}
		return OpWrite
	}
	switch v := out.(type) {
	case bson.D:
		keys := make([]string, len(v))
		vals := make([]any, len(v))
		for i, kv := range v {
			keys[i] = kv.Key
			vals[i] = kv.Value
		}
		return classifyEntries(keys, vals)
	case bson.M:
		keys := make([]string, 0, len(v))
		vals := make([]any, 0, len(v))
		for k, val := range v {
			keys = append(keys, k)
			vals = append(vals, val)
		}
		return classifyEntries(keys, vals)
	case map[string]any:
		keys := make([]string, 0, len(v))
		vals := make([]any, 0, len(v))
		for k, val := range v {
			keys = append(keys, k)
			vals = append(vals, val)
		}
		return classifyEntries(keys, vals)
	default:
		// Strings (including "inline"), arrays, nil, and unknown types all
		// fail closed as writes.
		return OpWrite
	}
}

func maxCategory(a, b OpCategory) OpCategory {
	rank := func(c OpCategory) int {
		switch c {
		case OpRead:
			return 0
		case OpWrite:
			return 1
		case OpDestructive:
			return 2
		default:
			return 1
		}
	}
	if rank(b) > rank(a) {
		return b
	}
	return a
}

// classifyPipeline recursively scans an aggregation pipeline (including
// $unionWith and $facet sub-pipelines) for $out (destructive) and
// $merge (write).
func classifyPipeline(p any) OpCategory {
	cat := OpRead
	scanStage := func(doc bson.D) {
		for _, kv := range doc {
			switch kv.Key {
			case "$out":
				cat = maxCategory(cat, OpDestructive)
			case "$merge":
				cat = maxCategory(cat, OpWrite)
			case "$unionWith":
				if subDoc, ok := asBSONDoc(kv.Value); ok {
					if sub, ok := commandField(subDoc, "pipeline"); ok {
						cat = maxCategory(cat, classifyPipeline(sub))
					}
				}
			case "$facet":
				if facetDoc, ok := asBSONDoc(kv.Value); ok {
					for _, branch := range facetDoc {
						cat = maxCategory(cat, classifyPipeline(branch.Value))
					}
				}
			}
		}
	}
	switch v := p.(type) {
	case bson.A:
		for _, item := range v {
			cat = maxCategory(cat, classifyPipeline(item))
		}
	case []any:
		for _, item := range v {
			cat = maxCategory(cat, classifyPipeline(item))
		}
	case []bson.D:
		for _, item := range v {
			scanStage(item)
		}
	case bson.D:
		scanStage(v)
	case bson.M:
		scanStage(mapToDoc(v))
	case map[string]any:
		doc := bson.D{}
		for k, val := range v {
			doc = append(doc, bson.E{Key: k, Value: val})
		}
		scanStage(doc)
	}
	return cat
}

// pipelineCommandDoc detects the embedded aggregation command for warnings.
func pipelineHasOut(p any) bool {
	return classifyPipeline(p) == OpDestructive
}

func pipelineHasMerge(p any) bool {
	// Re-scan specifically for $merge because classifyPipeline returns the max.
	found := false
	var scan func(any)
	scanDoc := func(doc bson.D) {
		for _, kv := range doc {
			if found {
				return
			}
			switch kv.Key {
			case "$merge":
				found = true
				return
			case "$unionWith":
				if subDoc, ok := asBSONDoc(kv.Value); ok {
					if sub, ok := commandField(subDoc, "pipeline"); ok {
						scan(sub)
					}
				}
			case "$facet":
				if facetDoc, ok := asBSONDoc(kv.Value); ok {
					for _, branch := range facetDoc {
						scan(branch.Value)
					}
				}
			}
		}
	}
	scan = func(x any) {
		if found {
			return
		}
		switch v := x.(type) {
		case bson.A:
			for _, item := range v {
				scan(item)
			}
		case []any:
			for _, item := range v {
				scan(item)
			}
		case []bson.D:
			for _, item := range v {
				scanDoc(item)
			}
		default:
			if doc, ok := asBSONDoc(v); ok {
				scanDoc(doc)
			}
		}
	}
	scan(p)
	return found
}

// opServerJSOperator reports whether op contains a server-side JavaScript
// execution operator ($where, $function, or $accumulator) in its filter,
// aggregation pipeline, or raw command document.
func opServerJSOperator(op WriteOp) (string, bool) {
	if op.FilterProvided {
		if name, ok := containsServerJS(op.Filter); ok {
			return name, true
		}
	}
	if op.Pipeline != nil {
		if name, ok := containsServerJS(op.Pipeline); ok {
			return name, true
		}
	}
	if len(op.Command) > 0 {
		if name, ok := containsServerJS(op.Command); ok {
			return name, true
		}
	}
	return "", false
}

func containsServerJS(v any) (string, bool) {
	switch x := v.(type) {
	case bson.D:
		for _, kv := range x {
			switch kv.Key {
			case "$where", "$function", "$accumulator":
				return kv.Key, true
			}
			if name, ok := containsServerJS(kv.Value); ok {
				return name, true
			}
		}
	case bson.M:
		for k, val := range x {
			switch k {
			case "$where", "$function", "$accumulator":
				return k, true
			}
			if name, ok := containsServerJS(val); ok {
				return name, true
			}
		}
	case map[string]any:
		for k, val := range x {
			switch k {
			case "$where", "$function", "$accumulator":
				return k, true
			}
			if name, ok := containsServerJS(val); ok {
				return name, true
			}
		}
	case bson.A:
		for _, item := range x {
			if name, ok := containsServerJS(item); ok {
				return name, true
			}
		}
	case []any:
		for _, item := range x {
			if name, ok := containsServerJS(item); ok {
				return name, true
			}
		}
	case []bson.D:
		for _, item := range x {
			if name, ok := containsServerJS(item); ok {
				return name, true
			}
		}
	case []bson.M:
		for _, item := range x {
			if name, ok := containsServerJS(item); ok {
				return name, true
			}
		}
	}
	return "", false
}

// Check classifies op and applies the session policy:
// --readonly > --dry-run > destructive confirmation (--yes / REPL) > execute.
func (g *WriteGuard) Check(op WriteOp, policy SafetyPolicy) CheckResult {
	res := CheckResult{
		Summary: op.Summary,
		Warning: op.Warning,
	}
	switch op.Kind {
	case OpKindCommand:
		res.Category = classifyCommand(op.Command)
	case OpKindBulkExecute:
		res.Category = classifyBulkActions(op.BulkActions)
	case OpKindSQL:
		if op.SQLDestructive {
			res.Category = OpDestructive
		} else {
			res.Category = OpWrite
		}
	default:
		res.Category = classifyJSMethod(op)
	}
	if res.Warning == "" && res.Category == OpDestructive {
		res.Warning = defaultDestructiveWarning(op)
	}
	if res.Summary == "" {
		res.Summary = fmt.Sprintf("%s op", res.Category)
	}

	if policy.ReadOnly {
		if res.Category == OpRead {
			if opName, found := opServerJSOperator(op); found {
				res.Decision = GuardBlockedReadOnly
				res.Reason = fmt.Sprintf("server-side JavaScript operator %s is blocked by --readonly: %s", opName, res.Summary)
				return res
			}
			res.Decision = GuardAllow
			return res
		}
		res.Decision = GuardBlockedReadOnly
		if res.Category == OpUnknown {
			res.Reason = fmt.Sprintf("write blocked by --readonly: command not allowed under --readonly (or --dry-run): %s", res.Summary)
		} else {
			res.Reason = fmt.Sprintf("write blocked by --readonly: %s", res.Summary)
		}
		return res
	}

	if policy.DryRun {
		switch res.Category {
		case OpRead:
			res.Decision = GuardAllow
		case OpUnknown:
			res.Decision = GuardBlockedUnknown
			res.Reason = fmt.Sprintf("command not allowed under --dry-run: %s", res.Summary)
		default:
			res.Decision = GuardDryRunPreview
			summary := res.Summary
			if op.DryRunMatched != nil {
				if detail := op.DryRunMatched(); detail != "" {
					summary += " " + detail
				}
			}
			res.Reason = summary
		}
		return res
	}

	if res.Category == OpDestructive {
		switch {
		case policy.Yes:
			res.Decision = GuardAllow
		case policy.IsREPL:
			res.Decision = GuardNeedsConfirm
		default:
			res.Decision = GuardNeedsYes
			res.Reason = fmt.Sprintf("destructive operation blocked (re-run with --yes to confirm, or --dry-run to preview): %s", res.Summary)
		}
		return res
	}
	res.Decision = GuardAllow
	return res
}

func defaultDestructiveWarning(op WriteOp) string {
	ns := op.DB
	if op.Collection != "" {
		ns = op.DB + "." + op.Collection
	}
	cmdName := ""
	if op.Kind == OpKindCommand {
		cmdName = commandName(op.Command)
		switch cmdName {
		case "drop", "dropIndexes", "delete", "update":
			if coll, ok := commandField(op.Command, cmdName); ok {
				if s, ok := coll.(string); ok && s != "" {
					ns = op.DB + "." + s
				}
			}
		}
	}
	name := op.Name
	if name == "" {
		name = cmdName
	}
	// Aggregation $out (JS aggregate or raw aggregate command).
	if (op.Kind == OpKindCommand && cmdName == "aggregate" && pipelineHasOut(docFieldOrNil(op.Command, "pipeline"))) ||
		(op.Kind == OpKindJS && name == "aggregate" && pipelineHasOut(op.Pipeline)) {
		return fmt.Sprintf("this will WRITE ALL AGGREGATION RESULTS via $out in %q", ns)
	}
	if name == "drop" || cmdName == "drop" {
		return fmt.Sprintf("this will DROP collection %q", ns)
	}
	if name == "dropDatabase" || cmdName == "dropDatabase" {
		if op.DB != "" {
			return fmt.Sprintf("this will DROP DATABASE %q", op.DB)
		}
		return "this will DROP the current DATABASE"
	}
	if name == "dropIndexes" || cmdName == "dropIndexes" {
		return fmt.Sprintf("this will DROP ALL INDEXES on %q", ns)
	}
	switch name {
	case "shutdown":
		return "this will SHUT DOWN the MongoDB server"
	case "replSetStepDown":
		return "this will STEP DOWN the replica set primary"
	case "replSetReconfig":
		return "this will RECONFIGURE the replica set"
	case "fsync":
		return "this will LOCK the MongoDB server for writes via fsync"
	case "findOneAndDelete":
		return fmt.Sprintf("this will DELETE a document in %q using an empty filter (all documents may match)", ns)
	case "findOneAndUpdate", "findOneAndReplace":
		return fmt.Sprintf("this will MODIFY a document in %q using an empty filter (all documents may match)", ns)
	}
	if op.Kind == OpKindSQL {
		if strings.HasPrefix(op.Summary, "DELETE") {
			return fmt.Sprintf("this will DELETE ALL DOCUMENTS in %q", ns)
		}
		if strings.HasPrefix(op.Summary, "UPDATE") {
			return fmt.Sprintf("this will UPDATE ALL DOCUMENTS in %q", ns)
		}
	}
	switch name {
	case "deleteMany", "remove", "delete":
		return fmt.Sprintf("this will DELETE ALL DOCUMENTS in %q", ns)
	case "updateMany", "update":
		return fmt.Sprintf("this will UPDATE ALL DOCUMENTS in %q", ns)
	}
	if op.Collection != "" {
		return fmt.Sprintf("this will perform a destructive operation on %q", ns)
	}
	return fmt.Sprintf("this will perform a destructive operation: %s", op.Summary)
}

func docFieldOrNil(doc bson.D, key string) any {
	if v, ok := commandField(doc, key); ok {
		return v
	}
	return nil
}

// redactSummaryDoc masks password-like fields before documents are echoed in
// dry-run previews or error messages.
func redactSummaryDoc(v any) any {
	switch d := v.(type) {
	case bson.D:
		out := make(bson.D, len(d))
		for i, kv := range d {
			if strings.EqualFold(kv.Key, "pwd") || strings.EqualFold(kv.Key, "password") {
				out[i] = bson.E{Key: kv.Key, Value: "***"}
			} else {
				out[i] = bson.E{Key: kv.Key, Value: redactSummaryDoc(kv.Value)}
			}
		}
		return out
	case bson.A:
		out := make(bson.A, len(d))
		for i, item := range d {
			out[i] = redactSummaryDoc(item)
		}
		return out
	case []any:
		out := make([]any, len(d))
		for i, item := range d {
			out[i] = redactSummaryDoc(item)
		}
		return out
	case bson.M:
		out := make(bson.M, len(d))
		for k, val := range d {
			if strings.EqualFold(k, "pwd") || strings.EqualFold(k, "password") {
				out[k] = "***"
			} else {
				out[k] = redactSummaryDoc(val)
			}
		}
		return out
	case map[string]any:
		out := make(map[string]any, len(d))
		for k, val := range d {
			if strings.EqualFold(k, "pwd") || strings.EqualFold(k, "password") {
				out[k] = "***"
			} else {
				out[k] = redactSummaryDoc(val)
			}
		}
		return out
	}
	return v
}

// formatBSONSummary renders a command/argument document deterministically for
// dry-run previews and error messages.
func formatBSONSummary(v any) string {
	v = redactSummaryDoc(v)
	if b, err := bson.MarshalExtJSON(v, false, false); err == nil {
		s := strings.ReplaceAll(string(b), "\n", " ")
		if len(s) > 240 {
			s = s[:240] + "..."
		}
		return s
	}
	s := strings.ReplaceAll(fmt.Sprintf("%v", v), "\n", " ")
	if len(s) > 240 {
		s = s[:240] + "..."
	}
	return s
}

// ---- Engine-side policy, confirmation and output handling ----

// SetSafetyPolicy replaces the session-level safety policy.
func (e *Engine) SetSafetyPolicy(p SafetyPolicy) {
	e.policy = p
}

// SafetyPolicy returns the current session-level safety policy.
func (e *Engine) SafetyPolicy() SafetyPolicy {
	return e.policy
}

// SetREPL toggles whether the engine runs inside an interactive REPL session
// (the only mode where destructive operations prompt for confirmation).
func (e *Engine) SetREPL(v bool) {
	e.policy.IsREPL = v
}

// SetConfirmInput configures the reader used for REPL confirmation prompts.
// It is injectable for tests; nil restores os.Stdin.
func (e *Engine) SetConfirmInput(r io.Reader) {
	e.confirmMu.Lock()
	defer e.confirmMu.Unlock()
	if r == nil {
		r = os.Stdin
	}
	e.confirmInput = r
	e.confirmBuf = nil
}

// DryRunPreviewed reports whether at least one write operation was previewed
// under --dry-run.
func (e *Engine) DryRunPreviewed() bool {
	return e.dryRunPreviewed
}

// FinalExitCode returns the process exit code at the end of a run:
// an explicit quit(n)/exit(n) code wins, otherwise 4 when --dry-run previewed
// any write, otherwise 0. Errors are reported by the caller before this is used.
func (e *Engine) FinalExitCode() int {
	if e.exitReq {
		return e.exitCode
	}
	if e.securityBlocked && !e.policy.IsREPL {
		return 3
	}
	if e.dryRunPreviewed {
		return 4
	}
	return 0
}

// SecurityBlocked reports whether any WriteGuard refusal (readonly, unknown
// command under dry-run, or non-REPL destructive without --yes) occurred
// during this session, even if a JS try/catch swallowed the SecurityError.
func (e *Engine) SecurityBlocked() bool {
	return e.securityBlocked
}

// ResetSecurityBlocked clears the recorded security refusal state (useful for
// tests or callers starting a new logical run).
func (e *Engine) ResetSecurityBlocked() {
	e.securityBlocked = false
}

func (e *Engine) readConfirmLine() string {
	e.confirmMu.Lock()
	defer e.confirmMu.Unlock()
	if e.confirmBuf == nil {
		in := e.confirmInput
		if in == nil {
			in = os.Stdin
		}
		e.confirmBuf = bufio.NewReader(in)
	}
	line, err := e.confirmBuf.ReadString('\n')
	if err != nil && line == "" {
		return ""
	}
	return strings.TrimSpace(line)
}

// checkWrite runs WriteGuard.Check and executes its policy side effects:
// refusing with SecurityError, printing dry-run previews to stderr, or asking
// for REPL confirmation. It returns GuardAllow when the caller may proceed.
func (e *Engine) checkWrite(op WriteOp) (GuardDecision, error) {
	if e.watchReplaying || e.queryProbe != nil {
		category := e.guard.Check(op, SafetyPolicy{Yes: true}).Category
		if e.queryProbe != nil && category != OpRead {
			e.queryProbe.wrote = true
		}
		if e.watchReplaying && category != OpRead {
			return GuardBlockedReadOnly, fmt.Errorf(`%s (\watch only replays read-only queries): %s`, watchReadOnlyMessage, op.Summary)
		}
	}
	res := e.guard.Check(op, e.policy)
	switch res.Decision {
	case GuardAllow:
		return GuardAllow, nil
	case GuardBlockedReadOnly, GuardBlockedUnknown, GuardNeedsYes:
		e.securityBlocked = true
		return GuardBlockedReadOnly, &SecurityError{Msg: res.Reason}
	case GuardDryRunPreview:
		w := e.errWriter()
		fmt.Fprintf(w, "[dry-run] NOT EXECUTED: %s\n", res.Reason)
		fmt.Fprintln(w, "DRY-RUN: nothing executed")
		e.dryRunPreviewed = true
		return GuardDryRunPreview, nil
	case GuardNeedsConfirm:
		w := e.errWriter()
		warning := res.Warning
		if warning == "" {
			warning = "this will perform a destructive operation"
		}
		fmt.Fprintf(w, "WARNING: %s. Continue? [y/N]: ", warning)
		answer := strings.ToLower(e.readConfirmLine())
		if answer == "y" || answer == "yes" {
			return GuardAllow, nil
		}
		fmt.Fprintln(w, "Cancelled: no changes were made.")
		return GuardCancelled, nil
	default:
		return GuardAllow, nil
	}
}

// guardSkipValue is the JS return value for a write skipped by dry-run or
// cancelled by the user.
func (e *Engine) guardSkipValue(dec GuardDecision) goja.Value {
	e.guardSkipped = true
	switch dec {
	case GuardDryRunPreview:
		return bsonconv.BSONToJS(e.vm, bson.D{
			{Key: "acknowledged", Value: false},
			{Key: "dryRun", Value: true},
		})
	case GuardCancelled:
		return bsonconv.BSONToJS(e.vm, bson.D{
			{Key: "acknowledged", Value: false},
			{Key: "cancelled", Value: true},
		})
	}
	return goja.Undefined()
}

// guardAggregateSkipValue is the JS value returned when a terminal-write
// aggregation ($out/$merge) is skipped by --dry-run or cancelled in the REPL.
// It keeps the {acknowledged:false, dryRun:true} marker used by other writes
// and also implements common cursor methods so scripts such as
// aggregate([{$out:"bak"}]).toArray() continue without a TypeError.
func (e *Engine) guardAggregateSkipValue(dec GuardDecision) goja.Value {
	e.guardSkipped = true
	var doc bson.D
	switch dec {
	case GuardDryRunPreview:
		doc = bson.D{
			{Key: "acknowledged", Value: false},
			{Key: "dryRun", Value: true},
		}
	case GuardCancelled:
		doc = bson.D{
			{Key: "acknowledged", Value: false},
			{Key: "cancelled", Value: true},
		}
	default:
		return goja.Undefined()
	}
	val := bsonconv.BSONToJS(e.vm, doc)
	obj, ok := val.(*goja.Object)
	if !ok {
		return val
	}
	vm := e.vm
	_ = obj.Set("toArray", func(goja.FunctionCall) goja.Value {
		return vm.ToValue([]any{})
	})
	_ = obj.Set("hasNext", func(goja.FunctionCall) goja.Value {
		return vm.ToValue(false)
	})
	_ = obj.Set("next", func(goja.FunctionCall) goja.Value {
		return goja.Null()
	})
	_ = obj.Set("forEach", func(goja.FunctionCall) goja.Value {
		return goja.Undefined()
	})
	_ = obj.Set("count", func(goja.FunctionCall) goja.Value {
		return vm.ToValue(int64(0))
	})
	_ = obj.Set("close", func(goja.FunctionCall) goja.Value {
		return goja.Undefined()
	})
	_ = obj.Set("isClosed", func(goja.FunctionCall) goja.Value {
		return vm.ToValue(true)
	})
	for _, method := range []string{
		"sort", "limit", "skip", "projection", "batchSize", "hint", "comment",
		"maxTimeMS", "pretty",
	} {
		_ = obj.Set(method, func(goja.FunctionCall) goja.Value {
			return obj
		})
	}
	return obj
}

// extractGoError unwraps a goja.Exception created with vm.NewGoError so that
// typed errors (such as *SecurityError) remain inspectable with errors.As.
func extractGoError(err error) error {
	if err == nil {
		return nil
	}
	var ex *goja.Exception
	if !errors.As(err, &ex) {
		return err
	}
	if inner := ex.Unwrap(); inner != nil {
		return inner
	}
	v := ex.Value()
	if v == nil {
		return err
	}
	if obj, ok := v.(*goja.Object); ok {
		if exported, ok := obj.Export().(error); ok {
			return exported
		}
	}
	if exported, ok := v.Export().(error); ok {
		return exported
	}
	return err
}
