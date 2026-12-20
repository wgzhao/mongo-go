package engine

import (
	"context"
	"sort"
	"strings"
	"time"

	"github.com/dop251/goja/ast"
	"github.com/dop251/goja/parser"
	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
)

const (
	// completionSampleLimit is the hard upper bound on documents read when
	// listIndexes is insufficient to provide field-name candidates.
	completionSampleLimit = 20
	// completionSampleMaxTimeMS keeps the bounded field sample within the REPL's
	// 200ms completion budget; it is further reduced to the remaining context
	// deadline when one is present.
	completionSampleMaxTimeMS = 200
	completionFieldCap        = 200
)

var errCompletionDisconnected = errCompletionNotConnected{}

type errCompletionNotConnected struct{}

func (errCompletionNotConnected) Error() string {
	return "not connected to a MongoDB server (--nodb mode)"
}

// CompletionDatabaseNames lists database names for REPL completion using the
// caller's context so the REPL can enforce its own short timeout.
func (e *Engine) CompletionDatabaseNames(ctx context.Context) ([]string, error) {
	if !e.session.Connected() {
		return nil, errCompletionDisconnected
	}
	names, err := e.session.Client().ListDatabaseNames(ctx, bson.D{})
	if err != nil {
		return nil, err
	}
	return sortedUniqueStrings(names), nil
}

// CompletionCollectionNames lists collection names for a database for REPL
// completion.
func (e *Engine) CompletionCollectionNames(ctx context.Context, dbName string) ([]string, error) {
	if !e.session.Connected() {
		return nil, errCompletionDisconnected
	}
	db := e.session.Database()
	if dbName != "" {
		db = e.session.SiblingDB(dbName)
	}
	if db == nil {
		return nil, errCompletionDisconnected
	}
	names, err := db.ListCollectionNames(ctx, bson.D{})
	if err != nil {
		return nil, err
	}
	return sortedUniqueStrings(names), nil
}

// CompletionFields discovers field name candidates for a collection. Index key
// fields from listIndexes are preferred; only when index information is
// insufficient does it fall back to a bounded, read-only sample of at most 20
// documents with maxTimeMS. The sample is used solely to extract field names:
// document contents are discarded immediately and are never cached, logged, or
// displayed. system.* collections are skipped. It never performs writes and
// never executes user queries.
func (e *Engine) CompletionFields(ctx context.Context, dbName, collName string) ([]string, error) {
	if !e.session.Connected() {
		return nil, errCompletionDisconnected
	}
	if collName == "" || strings.HasPrefix(collName, "system.") {
		return nil, nil
	}
	db := e.session.Database()
	if dbName != "" {
		db = e.session.SiblingDB(dbName)
	}
	if db == nil {
		return nil, errCompletionDisconnected
	}
	coll := db.Collection(collName)

	indexFields, indexErr := completionIndexFields(ctx, coll)
	if hasUsableIndexFields(indexFields) {
		return capCompletionFields(indexFields), nil
	}

	// Index information is insufficient (missing/only the default _id key):
	// fall back to one bounded read-only sample. Timeout, failure, or exhausted
	// budget returns an error so the completer degrades to no field candidates.
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	sampleFields, sampleErr := completionSampleFields(ctx, coll)
	if sampleErr != nil {
		return nil, sampleErr
	}
	fields := capCompletionFields(sampleFields)
	if len(fields) > 0 {
		return fields, nil
	}
	if len(indexFields) > 0 {
		return capCompletionFields(indexFields), nil
	}
	if indexErr != nil {
		return nil, indexErr
	}
	return nil, nil
}

func hasUsableIndexFields(fields []string) bool {
	for _, field := range fields {
		if field == "" || field == "_id" || strings.HasPrefix(field, "_id.") {
			continue
		}
		return true
	}
	return false
}

func capCompletionFields(fields []string) []string {
	fields = sortedUniqueStrings(fields)
	if len(fields) > completionFieldCap {
		fields = fields[:completionFieldCap]
	}
	return fields
}

func completionIndexFields(ctx context.Context, coll *mongo.Collection) ([]string, error) {
	cur, err := coll.Indexes().List(ctx)
	if err != nil {
		return nil, err
	}
	defer cur.Close(ctx)
	var fields []string
	for cur.Next(ctx) {
		var doc bson.D
		if err := cur.Decode(&doc); err != nil {
			continue
		}
		keyVal, ok := bsonDocValue(doc, "key")
		if !ok {
			continue
		}
		collectKeyPaths(keyVal, "", 0, &fields)
	}
	if err := cur.Err(); err != nil {
		return sortedUniqueStrings(fields), err
	}
	return sortedUniqueStrings(fields), nil
}

func collectKeyPaths(v any, prefix string, depth int, out *[]string) {
	if depth > 2 {
		return
	}
	switch d := v.(type) {
	case bson.D:
		for _, elem := range d {
			name := elem.Key
			if name == "" || name == "$meta" || name == "$**" {
				continue
			}
			full := name
			if prefix != "" {
				full = prefix + "." + name
			}
			*out = append(*out, full)
			collectKeyPaths(elem.Value, full, depth+1, out)
		}
	case bson.M:
		for name, val := range d {
			if name == "" {
				continue
			}
			full := name
			if prefix != "" {
				full = prefix + "." + name
			}
			*out = append(*out, full)
			collectKeyPaths(val, full, depth+1, out)
		}
	}
}

func completionSampleFields(ctx context.Context, coll *mongo.Collection) ([]string, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	maxTimeMS := int64(completionSampleMaxTimeMS)
	if deadline, ok := ctx.Deadline(); ok {
		remaining := time.Until(deadline)
		if remaining <= 0 {
			return nil, context.DeadlineExceeded
		}
		ms := remaining.Milliseconds()
		if ms < 1 {
			ms = 1
		}
		if ms < maxTimeMS {
			maxTimeMS = ms
		}
	}
	// Use a single-batch raw find command so maxTimeMS and the 20-document
	// limit are enforced server-side too. Projection only omits _id; values are
	// decoded transiently to collect field names and immediately discarded.
	cmd := bson.D{
		{Key: "find", Value: coll.Name()},
		{Key: "filter", Value: bson.D{}},
		{Key: "projection", Value: bson.D{{Key: "_id", Value: 0}}},
		{Key: "limit", Value: int64(completionSampleLimit)},
		{Key: "batchSize", Value: int64(completionSampleLimit)},
		{Key: "singleBatch", Value: true},
		{Key: "maxTimeMS", Value: maxTimeMS},
	}
	var res struct {
		Cursor struct {
			FirstBatch []bson.D `bson:"firstBatch"`
		} `bson:"cursor"`
	}
	if err := coll.Database().RunCommand(ctx, cmd).Decode(&res); err != nil {
		return nil, err
	}
	var fields []string
	for _, doc := range res.Cursor.FirstBatch {
		collectDocumentFields(doc, "", 0, &fields)
		if len(fields) >= completionFieldCap*4 {
			break
		}
	}
	return sortedUniqueStrings(fields), nil
}

func collectDocumentFields(doc bson.D, prefix string, depth int, out *[]string) {
	if depth > 1 {
		return
	}
	for _, elem := range doc {
		if elem.Key == "" {
			continue
		}
		full := elem.Key
		if prefix != "" {
			full = prefix + "." + elem.Key
		}
		*out = append(*out, full)
		switch nested := elem.Value.(type) {
		case bson.D:
			collectDocumentFields(nested, full, depth+1, out)
		case bson.M:
			for k, v := range nested {
				if k == "" {
					continue
				}
				child := full + "." + k
				*out = append(*out, child)
				if sub, ok := v.(bson.D); ok && depth+1 < 1 {
					collectDocumentFields(sub, child, depth+2, out)
				}
			}
		}
	}
}

func bsonDocValue(doc bson.D, key string) (any, bool) {
	for _, elem := range doc {
		if elem.Key == key {
			return elem.Value, true
		}
	}
	return nil, false
}

// CompletionCurrentDB reports the current database for completion cache keys.
func (e *Engine) CompletionCurrentDB() string {
	if e.session == nil {
		return ""
	}
	return e.session.CurrentDB()
}

// CompletionGeneration reports the connection generation for cache keys.
func (e *Engine) CompletionGeneration() uint64 {
	if e.session == nil {
		return 0
	}
	return e.session.Generation()
}

// CompletionRevision reports the catalog revision for cache invalidation.
func (e *Engine) CompletionRevision() uint64 {
	if e.session == nil {
		return 0
	}
	return e.session.CatalogRevision()
}

// CompletionJSVariables returns current session JS variable/function names for
// REPL completion (user declarations plus non-builtin global properties).
func (e *Engine) CompletionJSVariables() []string {
	names := make(map[string]struct{})
	e.varsMu.RLock()
	for name := range e.declaredVars {
		names[name] = struct{}{}
	}
	e.varsMu.RUnlock()

	if e.vm != nil {
		for _, key := range e.vm.GlobalObject().Keys() {
			if isCompletionBuiltin(key) {
				continue
			}
			if !isJSIdentifier(key) {
				continue
			}
			names[key] = struct{}{}
		}
	}
	out := make([]string, 0, len(names))
	for name := range names {
		if isCompletionBuiltin(name) || !isJSIdentifier(name) {
			continue
		}
		out = append(out, name)
	}
	sort.Strings(out)
	return out
}

func isJSIdentifier(s string) bool {
	if s == "" {
		return false
	}
	for i, r := range s {
		if i == 0 {
			if !(r == '_' || r == '$' || (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || r > 127 && isUnicodeLetter(r)) {
				return false
			}
			continue
		}
		if !(r == '_' || r == '$' || (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r > 127 && isUnicodeLetter(r)) {
			return false
		}
	}
	return true
}

func isUnicodeLetter(r rune) bool {
	return (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || r >= 0x80
}

var completionBuiltins = map[string]bool{
	"db": true, "rs": true, "sh": true, "print": true, "printjson": true,
	"sleep": true, "load": true, "pwd": true, "ls": true, "cat": true,
	"version": true, "cls": true, "quit": true, "exit": true, "help": true,
	"ObjectId": true, "ISODate": true, "NumberInt": true, "NumberLong": true,
	"Long": true, "NumberDecimal": true, "Decimal128": true, "UUID": true,
	"BinData": true, "Timestamp": true, "EJSON": true,
	"globalThis": true, "console": true,
	"Object": true, "Function": true, "Array": true, "String": true,
	"Number": true, "BigInt": true, "Boolean": true, "RegExp": true,
	"Date": true, "Proxy": true, "Reflect": true, "Error": true,
	"AggregateError": true, "TypeError": true, "ReferenceError": true,
	"SyntaxError": true, "RangeError": true, "EvalError": true, "URIError": true,
	"GoError": true, "eval": true, "Math": true, "JSON": true,
	"ArrayBuffer": true, "DataView": true, "Uint8Array": true, "Uint8ClampedArray": true,
	"Int8Array": true, "Uint16Array": true, "Int16Array": true, "Uint32Array": true,
	"Int32Array": true, "Float32Array": true, "Float64Array": true,
	"BigInt64Array": true, "BigUint64Array": true, "Symbol": true,
	"WeakSet": true, "WeakMap": true, "Map": true, "Set": true, "Promise": true,
	"NaN": true, "undefined": true, "Infinity": true, "isNaN": true,
	"parseInt": true, "parseFloat": true, "isFinite": true,
	"decodeURI": true, "decodeURIComponent": true, "encodeURI": true,
	"encodeURIComponent": true, "escape": true, "unescape": true,
}

func isCompletionBuiltin(name string) bool {
	return completionBuiltins[name]
}

// recordJSVariables parses successful JS input and remembers declared variable,
// function, class, and direct global assignment names. This supplements goja's
// global object (which does not enumerate let/const) for completion.
func (e *Engine) recordJSVariables(src string) {
	prog, err := parser.ParseFile(nil, "", src, 0)
	if err != nil || prog == nil {
		return
	}
	found := make([]string, 0, 4)
	for _, stmt := range prog.Body {
		switch st := stmt.(type) {
		case *ast.VariableStatement:
			for _, b := range st.List {
				collectBindingNames(b.Target, &found)
			}
		case *ast.LexicalDeclaration:
			for _, b := range st.List {
				collectBindingNames(b.Target, &found)
			}
		case *ast.FunctionDeclaration:
			if st.Function != nil && st.Function.Name != nil {
				found = append(found, string(st.Function.Name.Name))
			}
		case *ast.ClassDeclaration:
			if st.Class != nil && st.Class.Name != nil {
				found = append(found, string(st.Class.Name.Name))
			}
		case *ast.ExpressionStatement:
			if assign, ok := st.Expression.(*ast.AssignExpression); ok {
				if id, ok := assign.Left.(*ast.Identifier); ok {
					found = append(found, string(id.Name))
				}
			}
		}
	}
	if len(found) == 0 {
		return
	}
	e.varsMu.Lock()
	if e.declaredVars == nil {
		e.declaredVars = make(map[string]struct{})
	}
	for _, name := range found {
		if name != "" {
			e.declaredVars[name] = struct{}{}
		}
	}
	e.varsMu.Unlock()
}

func collectBindingNames(target ast.BindingTarget, out *[]string) {
	switch t := target.(type) {
	case *ast.Identifier:
		if t != nil {
			*out = append(*out, string(t.Name))
		}
	case *ast.ArrayPattern:
		for _, el := range t.Elements {
			if el == nil {
				continue
			}
			if bt, ok := el.(ast.BindingTarget); ok {
				collectBindingNames(bt, out)
			}
		}
		if t.Rest != nil {
			if bt, ok := t.Rest.(ast.BindingTarget); ok {
				collectBindingNames(bt, out)
			}
		}
	case *ast.ObjectPattern:
		for _, prop := range t.Properties {
			switch p := prop.(type) {
			case *ast.PropertyShort:
				*out = append(*out, string(p.Name.Name))
			case *ast.PropertyKeyed:
				if bt, ok := p.Value.(ast.BindingTarget); ok {
					collectBindingNames(bt, out)
				}
			}
		}
		if t.Rest != nil {
			if bt, ok := t.Rest.(ast.BindingTarget); ok {
				collectBindingNames(bt, out)
			}
		}
	}
}

func sortedUniqueStrings(in []string) []string {
	if len(in) == 0 {
		return nil
	}
	seen := make(map[string]struct{}, len(in))
	out := make([]string, 0, len(in))
	for _, s := range in {
		if s == "" {
			continue
		}
		if _, ok := seen[s]; ok {
			continue
		}
		seen[s] = struct{}{}
		out = append(out, s)
	}
	sort.Strings(out)
	return out
}
