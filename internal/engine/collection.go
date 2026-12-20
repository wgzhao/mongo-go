package engine

import (
	"errors"
	"fmt"
	"strings"

	"github.com/dop251/goja"
	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/mongo/options"

	"github.com/wgzhao/mongo-go/internal/bsonconv"
)

type collectionWrapper struct {
	eng      *Engine
	dbName   string
	collName string
	gen      uint64
}

func (e *Engine) newCollectionObject(dbName, collName string) *goja.Object {
	w := &collectionWrapper{
		eng:      e,
		dbName:   dbName,
		collName: collName,
		gen:      e.session.Generation(),
	}
	obj := e.vm.NewObject()

	_ = obj.Set("getName", w.getName)
	_ = obj.Set("getFullName", w.getFullName)
	_ = obj.Set("find", w.find)
	_ = obj.Set("findOne", w.findOne)
	_ = obj.Set("insertOne", w.insertOne)
	_ = obj.Set("insertMany", w.insertMany)
	_ = obj.Set("insert", w.insert)
	_ = obj.Set("save", w.save)
	_ = obj.Set("updateOne", w.updateOne)
	_ = obj.Set("updateMany", w.updateMany)
	_ = obj.Set("update", w.update)
	_ = obj.Set("replaceOne", w.replaceOne)
	_ = obj.Set("deleteOne", w.deleteOne)
	_ = obj.Set("deleteMany", w.deleteMany)
	_ = obj.Set("remove", w.remove)
	_ = obj.Set("findOneAndUpdate", w.findOneAndUpdate)
	_ = obj.Set("findOneAndReplace", w.findOneAndReplace)
	_ = obj.Set("findOneAndDelete", w.findOneAndDelete)
	_ = obj.Set("bulkWrite", w.bulkWrite)
	_ = obj.Set("initializeOrderedBulkOp", w.initializeOrderedBulkOp)
	_ = obj.Set("initializeUnorderedBulkOp", w.initializeUnorderedBulkOp)
	_ = obj.Set("mapReduce", w.mapReduce)
	_ = obj.Set("countDocuments", w.countDocuments)
	_ = obj.Set("count", w.countDocuments)
	_ = obj.Set("estimatedDocumentCount", w.estimatedDocumentCount)
	_ = obj.Set("distinct", w.distinct)
	_ = obj.Set("aggregate", w.aggregate)
	_ = obj.Set("createIndex", w.createIndex)
	_ = obj.Set("createIndexes", w.createIndexes)
	_ = obj.Set("getIndexes", w.getIndexes)
	_ = obj.Set("dropIndex", w.dropIndex)
	_ = obj.Set("dropIndexes", w.dropIndexes)
	_ = obj.Set("drop", w.drop)
	_ = obj.Set("stats", w.stats)
	_ = obj.Set("dataSize", w.dataSize)
	_ = obj.Set("storageSize", w.storageSize)
	_ = obj.Set("totalIndexSize", w.totalIndexSize)
	_ = obj.Set("totalSize", w.totalSize)
	_ = obj.Set("isCapped", w.isCapped)
	_ = obj.Set("validate", w.validate)
	_ = obj.Set("renameCollection", w.renameCollection)

	return obj
}

func (w *collectionWrapper) ensureCurrent() {
	if w.gen != 0 && w.gen != w.eng.session.Generation() {
		panic(w.eng.vm.NewGoError(staleConnectionErr()))
	}
}

func (w *collectionWrapper) getColl() *mongo.Collection {
	w.ensureCurrent()
	if !w.eng.session.Connected() {
		panic(w.eng.vm.NewGoError(fmt.Errorf("not connected to a MongoDB server (--nodb mode)")))
	}
	return w.eng.session.SiblingDB(w.dbName).Collection(w.collName)
}

func (w *collectionWrapper) resolvedDB() string {
	if w.dbName != "" {
		return w.dbName
	}
	if w.eng.session != nil {
		return w.eng.session.CurrentDB()
	}
	return ""
}

func formatJSArgSummary(vm *goja.Runtime, a goja.Value) string {
	if a == nil || goja.IsUndefined(a) {
		return "undefined"
	}
	if obj, ok := a.(*goja.Object); ok && obj.ClassName() == "Function" {
		s := strings.ReplaceAll(a.String(), "\n", " ")
		if len(s) > 160 {
			s = s[:160] + "..."
		}
		return s
	}
	if raw, err := bsonconv.JSToBSON(vm, a); err == nil {
		return formatBSONSummary(raw)
	}
	s := strings.ReplaceAll(a.String(), "\n", " ")
	if len(s) > 160 {
		s = s[:160] + "..."
	}
	return s
}

func formatJSCallArgs(vm *goja.Runtime, call goja.FunctionCall) string {
	parts := make([]string, 0, len(call.Arguments))
	for _, a := range call.Arguments {
		parts = append(parts, formatJSArgSummary(vm, a))
	}
	return strings.Join(parts, ", ")
}

func (w *collectionWrapper) guardOp(method string, call goja.FunctionCall, configure func(*WriteOp)) (GuardDecision, error) {
	w.ensureCurrent()
	op := WriteOp{
		Kind:       OpKindJS,
		Name:       method,
		DB:         w.resolvedDB(),
		Collection: w.collName,
		Summary:    fmt.Sprintf("db.%s.%s.%s(%s)", w.resolvedDB(), w.collName, method, formatJSCallArgs(w.eng.vm, call)),
	}
	if configure != nil {
		configure(&op)
	}
	return w.eng.checkWrite(op)
}

// optionalFilter extracts a filter argument for WriteGuard classification
// without failing on missing/undefined/null values. Parse errors are deferred
// to the method's own argument handling.
func optionalFilter(vm *goja.Runtime, call goja.FunctionCall, idx int) (bson.D, bool) {
	if idx >= len(call.Arguments) {
		return bson.D{}, false
	}
	a := call.Arguments[idx]
	if a == nil || goja.IsUndefined(a) || goja.IsNull(a) {
		return bson.D{}, false
	}
	doc, err := bsonconv.JSToDoc(vm, a)
	if err != nil {
		return bson.D{{Key: "__invalid__", Value: true}}, true
	}
	return doc, true
}

// optionalFilterDoc converts a filter argument to bson.D, treating missing,
// undefined, and null as an empty filter.
func optionalFilterDoc(vm *goja.Runtime, call goja.FunctionCall, idx int, _ string) (bson.D, error) {
	if idx >= len(call.Arguments) {
		return bson.D{}, nil
	}
	a := call.Arguments[idx]
	if a == nil || goja.IsUndefined(a) || goja.IsNull(a) {
		return bson.D{}, nil
	}
	return bsonconv.JSToDoc(vm, a)
}

func (w *collectionWrapper) beginWrite(method string, call goja.FunctionCall, configure func(*WriteOp)) (bool, goja.Value) {
	vm := w.eng.vm
	dec, err := w.guardOp(method, call, configure)
	if err != nil {
		panic(vm.NewGoError(err))
	}
	if dec != GuardAllow {
		return false, w.eng.guardSkipValue(dec)
	}
	return true, nil
}

func asBsonDoc(v any) (bson.D, bool) {
	switch d := v.(type) {
	case bson.D:
		return d, true
	case bson.M:
		out := make(bson.D, 0, len(d))
		for k, val := range d {
			out = append(out, bson.E{Key: k, Value: val})
		}
		return out, true
	}
	return nil, false
}

func nonNilArg(call goja.FunctionCall, idx int) bool {
	if idx >= len(call.Arguments) {
		return false
	}
	a := call.Arguments[idx]
	return a != nil && !goja.IsUndefined(a) && !goja.IsNull(a)
}

func (w *collectionWrapper) getName() string     { return w.collName }
func (w *collectionWrapper) getFullName() string { return w.dbName + "." + w.collName }

func (w *collectionWrapper) checkReadFilter(method string, call goja.FunctionCall, filter bson.D) {
	if !w.eng.policy.ReadOnly || len(filter) == 0 {
		return
	}
	if _, err := w.guardOp(method, call, func(op *WriteOp) {
		op.Filter = filter
		op.FilterProvided = true
	}); err != nil {
		panic(w.eng.vm.NewGoError(err))
	}
}

func (w *collectionWrapper) find(call goja.FunctionCall) goja.Value {
	vm := w.eng.vm
	w.ensureCurrent()
	var (
		filter bson.D
		proj   bson.D
		err    error
	)
	if len(call.Arguments) >= 1 {
		filter, err = bsonconv.JSToDoc(vm, call.Arguments[0])
		if err != nil {
			panic(vm.NewTypeError("find filter: %v", err))
		}
	} else {
		filter = bson.D{}
	}
	w.checkReadFilter("find", call, filter)
	if len(call.Arguments) >= 2 {
		proj, err = bsonconv.JSToDoc(vm, call.Arguments[1])
		if err != nil {
			panic(vm.NewTypeError("find projection: %v", err))
		}
	}
	return newFindCursor(w.eng, w.dbName, w.collName, filter, proj).toJSObject(vm)
}

func (w *collectionWrapper) findOne(call goja.FunctionCall) goja.Value {
	vm := w.eng.vm
	filter := bson.D{}
	findOpts := options.FindOne()
	if len(call.Arguments) >= 1 {
		var err error
		filter, err = bsonconv.JSToDoc(vm, call.Arguments[0])
		if err != nil {
			panic(vm.NewTypeError("findOne filter: %v", err))
		}
	}
	w.checkReadFilter("findOne", call, filter)
	coll := w.getColl()
	if len(call.Arguments) >= 2 {
		proj, err := bsonconv.JSToDoc(vm, call.Arguments[1])
		if err != nil {
			panic(vm.NewTypeError("findOne projection: %v", err))
		}
		if len(proj) > 0 {
			findOpts.SetProjection(proj)
		}
	}
	ctx, cancel := w.eng.session.OpContext()
	defer cancel()
	var doc bson.D
	err := coll.FindOne(ctx, filter, findOpts).Decode(&doc)
	if errors.Is(err, mongo.ErrNoDocuments) {
		return goja.Null()
	}
	if err != nil {
		panic(vm.NewGoError(err))
	}
	return bsonconv.BSONToJS(vm, doc)
}

func (w *collectionWrapper) countDocuments(call goja.FunctionCall) goja.Value {
	vm := w.eng.vm
	filter := bson.D{}
	if len(call.Arguments) >= 1 {
		var err error
		filter, err = bsonconv.JSToDoc(vm, call.Arguments[0])
		if err != nil {
			panic(vm.NewTypeError("countDocuments filter: %v", err))
		}
	}
	w.checkReadFilter("countDocuments", call, filter)
	coll := w.getColl()
	ctx, cancel := w.eng.session.OpContext()
	defer cancel()
	n, err := coll.CountDocuments(ctx, filter)
	if err != nil {
		panic(vm.NewGoError(err))
	}
	return vm.ToValue(n)
}

func (w *collectionWrapper) estimatedDocumentCount(call goja.FunctionCall) goja.Value {
	vm := w.eng.vm
	coll := w.getColl()
	ctx, cancel := w.eng.session.OpContext()
	defer cancel()
	n, err := coll.EstimatedDocumentCount(ctx)
	if err != nil {
		panic(vm.NewGoError(err))
	}
	return vm.ToValue(n)
}

func (w *collectionWrapper) distinct(call goja.FunctionCall) goja.Value {
	vm := w.eng.vm
	if len(call.Arguments) < 1 {
		panic(vm.NewTypeError("distinct requires a field name"))
	}
	field := call.Arguments[0].String()
	filter := bson.D{}
	if len(call.Arguments) >= 2 {
		var err error
		filter, err = bsonconv.JSToDoc(vm, call.Arguments[1])
		if err != nil {
			panic(vm.NewTypeError("distinct filter: %v", err))
		}
	}
	w.checkReadFilter("distinct", call, filter)
	coll := w.getColl()
	ctx, cancel := w.eng.session.OpContext()
	defer cancel()
	var vals []any
	if err := coll.Distinct(ctx, field, filter).Decode(&vals); err != nil {
		panic(vm.NewGoError(err))
	}
	return bsonconv.BSONToJS(vm, vals)
}

func (w *collectionWrapper) aggregate(call goja.FunctionCall) goja.Value {
	vm := w.eng.vm
	if len(call.Arguments) < 1 {
		panic(vm.NewTypeError("aggregate requires a pipeline array"))
	}
	raw, err := bsonconv.JSToBSON(vm, call.Arguments[0])
	if err != nil {
		panic(vm.NewTypeError("aggregate pipeline: %v", err))
	}
	pipeline, ok := raw.(bson.A)
	if !ok {
		panic(vm.NewTypeError("aggregate pipeline must be an array"))
	}
	dec, gerr := w.guardOp("aggregate", call, func(op *WriteOp) {
		op.Pipeline = pipeline
	})
	if gerr != nil {
		panic(vm.NewGoError(gerr))
	}
	if dec != GuardAllow {
		return w.eng.guardAggregateSkipValue(dec)
	}
	return newAggCursor(w.eng, w.dbName, w.collName, pipeline).toJSObject(vm)
}
