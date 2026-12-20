package engine

import (
	"errors"
	"fmt"
	"math"
	"strings"

	"github.com/dop251/goja"
	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/mongo/options"

	"github.com/wgzhao/mongo-go/internal/bsonconv"
	"github.com/wgzhao/mongo-go/internal/bsonutil"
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

func (w *collectionWrapper) insertOne(call goja.FunctionCall) goja.Value {
	if len(call.Arguments) < 1 {
		panic(w.eng.vm.NewTypeError("insertOne requires a document"))
	}
	if ok, skip := w.beginWrite("insertOne", call, nil); !ok {
		return skip
	}
	return w.insertOneExec(call)
}

func (w *collectionWrapper) insertOneExec(call goja.FunctionCall) goja.Value {
	vm := w.eng.vm
	coll := w.getColl()
	doc, err := bsonconv.JSToDoc(vm, call.Arguments[0])
	if err != nil {
		panic(vm.NewTypeError("insertOne: %v", err))
	}
	ctx, cancel := w.eng.session.OpContext()
	defer cancel()
	res, err := coll.InsertOne(ctx, doc)
	if err != nil {
		panic(vm.NewGoError(err))
	}
	return bsonconv.BSONToJS(vm, bson.D{
		{Key: "acknowledged", Value: res.Acknowledged},
		{Key: "insertedId", Value: res.InsertedID},
	})
}

func (w *collectionWrapper) insertMany(call goja.FunctionCall) goja.Value {
	if len(call.Arguments) < 1 {
		panic(w.eng.vm.NewTypeError("insertMany requires an array of documents"))
	}
	if ok, skip := w.beginWrite("insertMany", call, nil); !ok {
		return skip
	}
	return w.insertManyExec(call)
}

func (w *collectionWrapper) insertManyExec(call goja.FunctionCall) goja.Value {
	vm := w.eng.vm
	coll := w.getColl()
	raw, err := bsonconv.JSToBSON(vm, call.Arguments[0])
	if err != nil {
		panic(vm.NewTypeError("insertMany: %v", err))
	}
	arr, ok := raw.(bson.A)
	if !ok {
		panic(vm.NewTypeError("insertMany requires an array of documents"))
	}
	docs := make([]any, len(arr))
	copy(docs, arr)

	opts := options.InsertMany()
	if len(call.Arguments) >= 2 {
		if optDoc, err := bsonconv.JSToDoc(vm, call.Arguments[1]); err == nil {
			for _, kv := range optDoc {
				if kv.Key == "ordered" {
					if b, ok := kv.Value.(bool); ok {
						opts.SetOrdered(b)
					}
				}
			}
		}
	}
	ctx, cancel := w.eng.session.OpContext()
	defer cancel()
	res, err := coll.InsertMany(ctx, docs, opts)
	if err != nil {
		panic(vm.NewGoError(err))
	}
	idsDoc := make(bson.D, 0, len(res.InsertedIDs))
	for i, id := range res.InsertedIDs {
		idsDoc = append(idsDoc, bson.E{Key: fmt.Sprintf("%d", i), Value: id})
	}
	return bsonconv.BSONToJS(vm, bson.D{
		{Key: "acknowledged", Value: res.Acknowledged},
		{Key: "insertedIds", Value: idsDoc},
	})
}

// Legacy mongo shell alias: insert(doc | docs)
func (w *collectionWrapper) insert(call goja.FunctionCall) goja.Value {
	if len(call.Arguments) < 1 {
		panic(w.eng.vm.NewTypeError("insert requires a document or array"))
	}
	if ok, skip := w.beginWrite("insert", call, nil); !ok {
		return skip
	}
	if o, ok := call.Arguments[0].(*goja.Object); ok && o.ClassName() == "Array" {
		return w.insertManyExec(call)
	}
	return w.insertOneExec(call)
}

// Legacy mongo shell save(doc): insert when _id is absent, otherwise upsert.
func (w *collectionWrapper) save(call goja.FunctionCall) goja.Value {
	vm := w.eng.vm
	if len(call.Arguments) < 1 {
		panic(vm.NewTypeError("save requires a document"))
	}
	if ok, skip := w.beginWrite("save", call, nil); !ok {
		return skip
	}
	doc, err := bsonconv.JSToDoc(vm, call.Arguments[0])
	if err != nil {
		panic(vm.NewTypeError("save: %v", err))
	}
	coll := w.getColl()
	ctx, cancel := w.eng.session.OpContext()
	defer cancel()
	idVal := docField(doc, "_id")
	if idVal == nil {
		res, err := coll.InsertOne(ctx, doc)
		if err != nil {
			panic(vm.NewGoError(err))
		}
		return bsonconv.BSONToJS(vm, bson.D{
			{Key: "acknowledged", Value: res.Acknowledged},
			{Key: "insertedId", Value: res.InsertedID},
		})
	}
	res, err := coll.ReplaceOne(ctx, bson.D{{Key: "_id", Value: idVal}}, doc, options.Replace().SetUpsert(true))
	if err != nil {
		panic(vm.NewGoError(err))
	}
	return bsonconv.BSONToJS(vm, updateResultDoc(res))
}

func (w *collectionWrapper) updateOne(call goja.FunctionCall) goja.Value {
	if len(call.Arguments) < 2 {
		panic(w.eng.vm.NewTypeError("updateOne requires (filter, update)"))
	}
	if ok, skip := w.beginWrite("updateOne", call, nil); !ok {
		return skip
	}
	return w.updateOneExec(call)
}

func (w *collectionWrapper) updateOneExec(call goja.FunctionCall) goja.Value {
	vm := w.eng.vm
	coll := w.getColl()
	filter, err := optionalFilterDoc(vm, call, 0, "updateOne")
	if err != nil {
		panic(vm.NewTypeError("updateOne filter: %v", err))
	}
	update, err := bsonconv.JSToBSON(vm, call.Arguments[1])
	if err != nil {
		panic(vm.NewTypeError("updateOne update: %v", err))
	}
	opts := options.UpdateOne()
	if len(call.Arguments) >= 3 {
		if optDoc, err := bsonconv.JSToDoc(vm, call.Arguments[2]); err == nil {
			for _, kv := range optDoc {
				if kv.Key == "upsert" {
					if b, ok := kv.Value.(bool); ok {
						opts.SetUpsert(b)
					}
				}
			}
		}
	}
	ctx, cancel := w.eng.session.OpContext()
	defer cancel()
	res, err := coll.UpdateOne(ctx, filter, update, opts)
	if err != nil {
		panic(vm.NewGoError(err))
	}
	return bsonconv.BSONToJS(vm, updateResultDoc(res))
}

func (w *collectionWrapper) updateMany(call goja.FunctionCall) goja.Value {
	if len(call.Arguments) < 2 {
		panic(w.eng.vm.NewTypeError("updateMany requires (filter, update)"))
	}
	if ok, skip := w.beginWrite("updateMany", call, func(op *WriteOp) {
		op.Filter, op.FilterProvided = optionalFilter(w.eng.vm, call, 0)
		op.Multi = true
	}); !ok {
		return skip
	}
	return w.updateManyExec(call)
}

func (w *collectionWrapper) updateManyExec(call goja.FunctionCall) goja.Value {
	vm := w.eng.vm
	coll := w.getColl()
	filter, err := optionalFilterDoc(vm, call, 0, "updateMany")
	if err != nil {
		panic(vm.NewTypeError("updateMany filter: %v", err))
	}
	update, err := bsonconv.JSToBSON(vm, call.Arguments[1])
	if err != nil {
		panic(vm.NewTypeError("updateMany update: %v", err))
	}
	opts := options.UpdateMany()
	if len(call.Arguments) >= 3 {
		if optDoc, err := bsonconv.JSToDoc(vm, call.Arguments[2]); err == nil {
			for _, kv := range optDoc {
				if kv.Key == "upsert" {
					if b, ok := kv.Value.(bool); ok {
						opts.SetUpsert(b)
					}
				}
			}
		}
	}
	ctx, cancel := w.eng.session.OpContext()
	defer cancel()
	res, err := coll.UpdateMany(ctx, filter, update, opts)
	if err != nil {
		panic(vm.NewGoError(err))
	}
	return bsonconv.BSONToJS(vm, updateResultDoc(res))
}

// Legacy alias: update(filter, update, { multi, upsert })
func (w *collectionWrapper) update(call goja.FunctionCall) goja.Value {
	if len(call.Arguments) < 2 {
		panic(w.eng.vm.NewTypeError("update requires (filter, update)"))
	}
	multi := false
	if len(call.Arguments) >= 3 {
		if optDoc, err := bsonconv.JSToDoc(w.eng.vm, call.Arguments[2]); err == nil {
			for _, kv := range optDoc {
				if kv.Key == "multi" {
					if b, ok := kv.Value.(bool); ok {
						multi = b
					}
				}
			}
		}
	}
	if ok, skip := w.beginWrite("update", call, func(op *WriteOp) {
		op.Filter, op.FilterProvided = optionalFilter(w.eng.vm, call, 0)
		op.Multi = multi
	}); !ok {
		return skip
	}
	if multi {
		return w.updateManyExec(call)
	}
	return w.updateOneExec(call)
}

func (w *collectionWrapper) replaceOne(call goja.FunctionCall) goja.Value {
	vm := w.eng.vm
	if len(call.Arguments) < 2 {
		panic(vm.NewTypeError("replaceOne requires (filter, replacement)"))
	}
	if ok, skip := w.beginWrite("replaceOne", call, func(op *WriteOp) {
		op.Filter, op.FilterProvided = optionalFilter(vm, call, 0)
	}); !ok {
		return skip
	}
	coll := w.getColl()
	filter, err := optionalFilterDoc(vm, call, 0, "replaceOne")
	if err != nil {
		panic(vm.NewTypeError("replaceOne filter: %v", err))
	}
	replacement, err := bsonconv.JSToDoc(vm, call.Arguments[1])
	if err != nil {
		panic(vm.NewTypeError("replaceOne replacement: %v", err))
	}
	opts := options.Replace()
	if len(call.Arguments) >= 3 {
		if optDoc, err := bsonconv.JSToDoc(vm, call.Arguments[2]); err == nil {
			for _, kv := range optDoc {
				if kv.Key == "upsert" {
					if b, ok := kv.Value.(bool); ok {
						opts.SetUpsert(b)
					}
				}
			}
		}
	}
	ctx, cancel := w.eng.session.OpContext()
	defer cancel()
	res, err := coll.ReplaceOne(ctx, filter, replacement, opts)
	if err != nil {
		panic(vm.NewGoError(err))
	}
	return bsonconv.BSONToJS(vm, updateResultDoc(res))
}

func (w *collectionWrapper) deleteOne(call goja.FunctionCall) goja.Value {
	vm := w.eng.vm
	if ok, skip := w.beginWrite("deleteOne", call, func(op *WriteOp) {
		op.Filter, op.FilterProvided = optionalFilter(vm, call, 0)
	}); !ok {
		return skip
	}
	coll := w.getColl()
	filter := bson.D{}
	if len(call.Arguments) >= 1 {
		var err error
		filter, err = optionalFilterDoc(vm, call, 0, "deleteOne")
		if err != nil {
			panic(vm.NewTypeError("deleteOne filter: %v", err))
		}
	}
	ctx, cancel := w.eng.session.OpContext()
	defer cancel()
	res, err := coll.DeleteOne(ctx, filter)
	if err != nil {
		panic(vm.NewGoError(err))
	}
	return bsonconv.BSONToJS(vm, bson.D{
		{Key: "acknowledged", Value: res.Acknowledged},
		{Key: "deletedCount", Value: countVal(res.DeletedCount)},
	})
}

func (w *collectionWrapper) deleteMany(call goja.FunctionCall) goja.Value {
	return w.deleteManyNamed(call, "deleteMany")
}

// Legacy mongo shell alias: remove(filter)
func (w *collectionWrapper) remove(call goja.FunctionCall) goja.Value {
	return w.deleteManyNamed(call, "remove")
}

func (w *collectionWrapper) deleteManyNamed(call goja.FunctionCall, method string) goja.Value {
	vm := w.eng.vm
	if ok, skip := w.beginWrite(method, call, func(op *WriteOp) {
		op.Filter, op.FilterProvided = optionalFilter(vm, call, 0)
		op.Multi = true
	}); !ok {
		return skip
	}
	return w.deleteManyExec(call, method)
}

func (w *collectionWrapper) deleteManyExec(call goja.FunctionCall, method string) goja.Value {
	vm := w.eng.vm
	coll := w.getColl()
	filter := bson.D{}
	if len(call.Arguments) >= 1 {
		var err error
		filter, err = optionalFilterDoc(vm, call, 0, method)
		if err != nil {
			panic(vm.NewTypeError("%s filter: %v", method, err))
		}
	}
	ctx, cancel := w.eng.session.OpContext()
	defer cancel()
	res, err := coll.DeleteMany(ctx, filter)
	if err != nil {
		panic(vm.NewGoError(err))
	}
	return bsonconv.BSONToJS(vm, bson.D{
		{Key: "acknowledged", Value: res.Acknowledged},
		{Key: "deletedCount", Value: countVal(res.DeletedCount)},
	})
}

func (w *collectionWrapper) findOneAndUpdate(call goja.FunctionCall) goja.Value {
	vm := w.eng.vm
	if len(call.Arguments) < 2 {
		panic(vm.NewTypeError("findOneAndUpdate requires (filter, update)"))
	}
	if ok, skip := w.beginWrite("findOneAndUpdate", call, func(op *WriteOp) {
		op.Filter, op.FilterProvided = optionalFilter(vm, call, 0)
	}); !ok {
		return skip
	}
	coll := w.getColl()
	filter, err := optionalFilterDoc(vm, call, 0, "findOneAndUpdate")
	if err != nil {
		panic(vm.NewTypeError("findOneAndUpdate filter: %v", err))
	}
	update, err := bsonconv.JSToBSON(vm, call.Arguments[1])
	if err != nil {
		panic(vm.NewTypeError("findOneAndUpdate update: %v", err))
	}
	opts := options.FindOneAndUpdate()
	if len(call.Arguments) >= 3 {
		if optDoc, err := bsonconv.JSToDoc(vm, call.Arguments[2]); err == nil {
			for _, kv := range optDoc {
				switch kv.Key {
				case "upsert":
					if b, ok := kv.Value.(bool); ok {
						opts.SetUpsert(b)
					}
				case "returnDocument":
					if s, ok := kv.Value.(string); ok && s == "after" {
						opts.SetReturnDocument(options.After)
					}
				case "returnNewDocument":
					if b, ok := kv.Value.(bool); ok && b {
						opts.SetReturnDocument(options.After)
					}
				case "projection":
					opts.SetProjection(kv.Value)
				case "sort":
					opts.SetSort(kv.Value)
				}
			}
		}
	}
	ctx, cancel := w.eng.session.OpContext()
	defer cancel()
	var doc bson.D
	err = coll.FindOneAndUpdate(ctx, filter, update, opts).Decode(&doc)
	if errors.Is(err, mongo.ErrNoDocuments) {
		return goja.Null()
	}
	if err != nil {
		panic(vm.NewGoError(err))
	}
	return bsonconv.BSONToJS(vm, doc)
}

func (w *collectionWrapper) findOneAndReplace(call goja.FunctionCall) goja.Value {
	vm := w.eng.vm
	if len(call.Arguments) < 2 {
		panic(vm.NewTypeError("findOneAndReplace requires (filter, replacement)"))
	}
	if ok, skip := w.beginWrite("findOneAndReplace", call, func(op *WriteOp) {
		op.Filter, op.FilterProvided = optionalFilter(vm, call, 0)
	}); !ok {
		return skip
	}
	coll := w.getColl()
	filter, err := optionalFilterDoc(vm, call, 0, "findOneAndReplace")
	if err != nil {
		panic(vm.NewTypeError("findOneAndReplace filter: %v", err))
	}
	replacement, err := bsonconv.JSToDoc(vm, call.Arguments[1])
	if err != nil {
		panic(vm.NewTypeError("findOneAndReplace replacement: %v", err))
	}
	opts := options.FindOneAndReplace()
	if len(call.Arguments) >= 3 {
		if optDoc, err := bsonconv.JSToDoc(vm, call.Arguments[2]); err == nil {
			for _, kv := range optDoc {
				switch kv.Key {
				case "upsert":
					if b, ok := kv.Value.(bool); ok {
						opts.SetUpsert(b)
					}
				case "returnDocument":
					if s, ok := kv.Value.(string); ok && s == "after" {
						opts.SetReturnDocument(options.After)
					}
				case "returnNewDocument":
					if b, ok := kv.Value.(bool); ok && b {
						opts.SetReturnDocument(options.After)
					}
				}
			}
		}
	}
	ctx, cancel := w.eng.session.OpContext()
	defer cancel()
	var doc bson.D
	err = coll.FindOneAndReplace(ctx, filter, replacement, opts).Decode(&doc)
	if errors.Is(err, mongo.ErrNoDocuments) {
		return goja.Null()
	}
	if err != nil {
		panic(vm.NewGoError(err))
	}
	return bsonconv.BSONToJS(vm, doc)
}

func (w *collectionWrapper) findOneAndDelete(call goja.FunctionCall) goja.Value {
	vm := w.eng.vm
	if ok, skip := w.beginWrite("findOneAndDelete", call, func(op *WriteOp) {
		op.Filter, op.FilterProvided = optionalFilter(vm, call, 0)
	}); !ok {
		return skip
	}
	coll := w.getColl()
	filter := bson.D{}
	if len(call.Arguments) >= 1 {
		var err error
		filter, err = optionalFilterDoc(vm, call, 0, "findOneAndDelete")
		if err != nil {
			panic(vm.NewTypeError("findOneAndDelete filter: %v", err))
		}
	}
	ctx, cancel := w.eng.session.OpContext()
	defer cancel()
	var doc bson.D
	err := coll.FindOneAndDelete(ctx, filter).Decode(&doc)
	if errors.Is(err, mongo.ErrNoDocuments) {
		return goja.Null()
	}
	if err != nil {
		panic(vm.NewGoError(err))
	}
	return bsonconv.BSONToJS(vm, doc)
}

func bulkWriteActions(vm *goja.Runtime, arr bson.A) []BulkAction {
	actions := make([]BulkAction, 0, len(arr))
	for _, item := range arr {
		opDoc, ok := item.(bson.D)
		if !ok || len(opDoc) == 0 {
			continue
		}
		opName := opDoc[0].Key
		spec, _ := asBsonDoc(opDoc[0].Value)
		action := BulkAction{Name: opName}
		if fv, exists := commandField(spec, "filter"); exists && fv != nil {
			action.FilterProvided = true
			if fd, ok := asBsonDoc(fv); ok {
				action.Filter = fd
			}
		}
		actions = append(actions, action)
	}
	return actions
}

func (w *collectionWrapper) bulkWrite(call goja.FunctionCall) goja.Value {
	vm := w.eng.vm
	if len(call.Arguments) < 1 {
		panic(vm.NewTypeError("bulkWrite requires an array of operations"))
	}
	raw, err := bsonconv.JSToBSON(vm, call.Arguments[0])
	if err != nil {
		panic(vm.NewTypeError("bulkWrite operations: %v", err))
	}
	arr, ok := raw.(bson.A)
	if !ok {
		panic(vm.NewTypeError("bulkWrite operations must be an array"))
	}
	actions := bulkWriteActions(vm, arr)
	if ok, skip := w.beginWrite("bulkWrite", call, func(op *WriteOp) {
		op.BulkActions = actions
	}); !ok {
		return skip
	}
	coll := w.getColl()
	models := make([]mongo.WriteModel, 0, len(arr))
	for _, item := range arr {
		opDoc, ok := item.(bson.D)
		if !ok || len(opDoc) == 0 {
			panic(vm.NewTypeError("invalid bulkWrite operation"))
		}
		opName := opDoc[0].Key
		spec, _ := opDoc[0].Value.(bson.D)
		switch opName {
		case "insertOne":
			models = append(models, mongo.NewInsertOneModel().SetDocument(docField(spec, "document")))
		case "updateOne":
			m := mongo.NewUpdateOneModel().SetFilter(docField(spec, "filter")).SetUpdate(docField(spec, "update"))
			if b, ok := docField(spec, "upsert").(bool); ok {
				m.SetUpsert(b)
			}
			models = append(models, m)
		case "updateMany":
			m := mongo.NewUpdateManyModel().SetFilter(docField(spec, "filter")).SetUpdate(docField(spec, "update"))
			if b, ok := docField(spec, "upsert").(bool); ok {
				m.SetUpsert(b)
			}
			models = append(models, m)
		case "replaceOne":
			m := mongo.NewReplaceOneModel().SetFilter(docField(spec, "filter")).SetReplacement(docField(spec, "replacement"))
			if b, ok := docField(spec, "upsert").(bool); ok {
				m.SetUpsert(b)
			}
			models = append(models, m)
		case "deleteOne":
			models = append(models, mongo.NewDeleteOneModel().SetFilter(docField(spec, "filter")))
		case "deleteMany":
			models = append(models, mongo.NewDeleteManyModel().SetFilter(docField(spec, "filter")))
		default:
			panic(vm.NewTypeError("unsupported bulkWrite operation %q", opName))
		}
	}
	opts := options.BulkWrite()
	if len(call.Arguments) >= 2 {
		if optDoc, err := bsonconv.JSToDoc(vm, call.Arguments[1]); err == nil {
			for _, kv := range optDoc {
				if kv.Key == "ordered" {
					if b, ok := kv.Value.(bool); ok {
						opts.SetOrdered(b)
					}
				}
			}
		}
	}
	ctx, cancel := w.eng.session.OpContext()
	defer cancel()
	res, err := coll.BulkWrite(ctx, models, opts)
	if err != nil {
		panic(vm.NewGoError(err))
	}
	return bsonconv.BSONToJS(vm, bson.D{
		{Key: "acknowledged", Value: res.Acknowledged},
		{Key: "insertedCount", Value: countVal(res.InsertedCount)},
		{Key: "matchedCount", Value: countVal(res.MatchedCount)},
		{Key: "modifiedCount", Value: countVal(res.ModifiedCount)},
		{Key: "deletedCount", Value: countVal(res.DeletedCount)},
		{Key: "upsertedCount", Value: countVal(res.UpsertedCount)},
	})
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

func (w *collectionWrapper) createIndex(call goja.FunctionCall) goja.Value {
	vm := w.eng.vm
	if len(call.Arguments) < 1 {
		panic(vm.NewTypeError("createIndex requires a keys document"))
	}
	if ok, skip := w.beginWrite("createIndex", call, nil); !ok {
		return skip
	}
	coll := w.getColl()
	keys, err := bsonconv.JSToDoc(vm, call.Arguments[0])
	if err != nil {
		panic(vm.NewTypeError("createIndex keys: %v", err))
	}
	idxOpts := options.Index()
	if len(call.Arguments) >= 2 {
		if optDoc, err := bsonconv.JSToDoc(vm, call.Arguments[1]); err == nil {
			applyIndexOpts(idxOpts, optDoc)
		}
	}
	ctx, cancel := w.eng.session.OpContext()
	defer cancel()
	name, err := coll.Indexes().CreateOne(ctx, mongo.IndexModel{Keys: keys, Options: idxOpts})
	if err != nil {
		panic(vm.NewGoError(err))
	}
	return vm.ToValue(name)
}

func (w *collectionWrapper) createIndexes(call goja.FunctionCall) goja.Value {
	vm := w.eng.vm
	if len(call.Arguments) < 1 {
		panic(vm.NewTypeError("createIndexes requires an array of key documents"))
	}
	if ok, skip := w.beginWrite("createIndexes", call, nil); !ok {
		return skip
	}
	coll := w.getColl()
	raw, err := bsonconv.JSToBSON(vm, call.Arguments[0])
	if err != nil {
		panic(vm.NewTypeError("createIndexes: %v", err))
	}
	arr, ok := raw.(bson.A)
	if !ok {
		panic(vm.NewTypeError("createIndexes requires an array"))
	}
	var sharedOpts bson.D
	if len(call.Arguments) >= 2 {
		sharedOpts, _ = bsonconv.JSToDoc(vm, call.Arguments[1])
	}
	models := make([]mongo.IndexModel, 0, len(arr))
	for _, item := range arr {
		io := options.Index()
		applyIndexOpts(io, sharedOpts)
		models = append(models, mongo.IndexModel{Keys: item, Options: io})
	}
	ctx, cancel := w.eng.session.OpContext()
	defer cancel()
	names, err := coll.Indexes().CreateMany(ctx, models)
	if err != nil {
		panic(vm.NewGoError(err))
	}
	return vm.ToValue(names)
}

func (w *collectionWrapper) getIndexes(call goja.FunctionCall) goja.Value {
	vm := w.eng.vm
	coll := w.getColl()
	ctx, cancel := w.eng.session.OpContext()
	defer cancel()
	cur, err := coll.Indexes().List(ctx)
	if err != nil {
		panic(vm.NewGoError(err))
	}
	defer cur.Close(ctx)
	var idxs []bson.D
	if err := cur.All(ctx, &idxs); err != nil {
		panic(vm.NewGoError(err))
	}
	return bsonconv.BSONToJS(vm, idxs)
}

func parseDropIndexArg(vm *goja.Runtime, arg goja.Value) (indexName string, keySpec bson.D, err error) {
	if arg == nil || goja.IsUndefined(arg) || goja.IsNull(arg) {
		return "", nil, fmt.Errorf("dropIndex requires an index name or key specification document")
	}
	if obj, ok := arg.(*goja.Object); ok {
		doc, err := bsonconv.JSToDoc(vm, obj)
		if err != nil {
			return "", nil, fmt.Errorf("dropIndex key specification: %w", err)
		}
		if len(doc) == 0 {
			return "", nil, fmt.Errorf("dropIndex key specification cannot be empty")
		}
		return "", doc, nil
	}
	name := arg.String()
	if name == "" {
		return "", nil, fmt.Errorf("dropIndex index name cannot be empty")
	}
	return name, nil, nil
}

func (w *collectionWrapper) dropIndex(call goja.FunctionCall) goja.Value {
	vm := w.eng.vm
	if len(call.Arguments) < 1 {
		panic(vm.NewTypeError("dropIndex requires an index name or key specification document"))
	}
	indexName, keySpec, err := parseDropIndexArg(vm, call.Arguments[0])
	if err != nil {
		panic(vm.NewTypeError("%v", err))
	}
	if ok, skip := w.beginWrite("dropIndex", call, nil); !ok {
		return skip
	}
	coll := w.getColl()
	ctx, cancel := w.eng.session.OpContext()
	defer cancel()
	if len(keySpec) > 0 {
		var res bson.D
		cmd := bson.D{
			{Key: "dropIndexes", Value: w.collName},
			{Key: "index", Value: keySpec},
		}
		if err := w.eng.session.SiblingDB(w.dbName).RunCommand(ctx, cmd).Decode(&res); err != nil {
			panic(vm.NewGoError(err))
		}
		return bsonconv.BSONToJS(vm, res)
	}
	if err := coll.Indexes().DropOne(ctx, indexName); err != nil {
		panic(vm.NewGoError(err))
	}
	return bsonconv.BSONToJS(vm, bson.D{{Key: "ok", Value: 1}})
}

// dropIndexes() or dropIndexes("*") drops all indexes (destructive);
// dropIndexes("<name>") / dropIndexes({field: 1}) drops a single index (write).
func (w *collectionWrapper) dropIndexes(call goja.FunctionCall) goja.Value {
	vm := w.eng.vm
	dropAll := true
	var indexName string
	var keySpec bson.D
	if nonNilArg(call, 0) {
		arg := call.Arguments[0]
		if s, ok := arg.Export().(string); ok {
			if s == "*" {
				dropAll = true
			} else {
				dropAll = false
				indexName = s
			}
		} else {
			name, spec, err := parseDropIndexArg(vm, arg)
			if err != nil {
				panic(vm.NewTypeError("%v", err))
			}
			dropAll = false
			indexName = name
			keySpec = spec
		}
	}
	if ok, skip := w.beginWrite("dropIndexes", call, func(op *WriteOp) {
		op.DropAll = dropAll
	}); !ok {
		return skip
	}
	coll := w.getColl()
	ctx, cancel := w.eng.session.OpContext()
	defer cancel()
	if dropAll {
		if err := coll.Indexes().DropAll(ctx); err != nil {
			panic(vm.NewGoError(err))
		}
		return bsonconv.BSONToJS(vm, bson.D{{Key: "ok", Value: 1}})
	}
	if len(keySpec) > 0 {
		var res bson.D
		cmd := bson.D{
			{Key: "dropIndexes", Value: w.collName},
			{Key: "index", Value: keySpec},
		}
		if err := w.eng.session.SiblingDB(w.dbName).RunCommand(ctx, cmd).Decode(&res); err != nil {
			panic(vm.NewGoError(err))
		}
		return bsonconv.BSONToJS(vm, res)
	}
	if err := coll.Indexes().DropOne(ctx, indexName); err != nil {
		panic(vm.NewGoError(err))
	}
	return bsonconv.BSONToJS(vm, bson.D{{Key: "ok", Value: 1}})
}

func (w *collectionWrapper) drop(call goja.FunctionCall) goja.Value {
	vm := w.eng.vm
	if ok, skip := w.beginWrite("drop", call, nil); !ok {
		return skip
	}
	coll := w.getColl()
	ctx, cancel := w.eng.session.OpContext()
	defer cancel()
	if err := coll.Drop(ctx); err != nil {
		panic(vm.NewGoError(err))
	}
	w.eng.invalidateCache()
	return vm.ToValue(true)
}

const mongoErrCodeNamespaceNotFound = 26

func isNamespaceNotFound(err error) bool {
	if err == nil {
		return false
	}
	var cmdErr mongo.CommandError
	if errors.As(err, &cmdErr) {
		if cmdErr.HasErrorCode(mongoErrCodeNamespaceNotFound) || cmdErr.Name == "NamespaceNotFound" {
			return true
		}
	}
	var srvErr mongo.ServerError
	if errors.As(err, &srvErr) && srvErr.HasErrorCode(mongoErrCodeNamespaceNotFound) {
		return true
	}
	return false
}

func defaultCollStats(ns string) bson.D {
	return flattenCollStatsWithNS(nil, ns)
}

func flattenCollStats(raw bson.D) bson.D {
	return flattenCollStatsWithNS(raw, "")
}

func flattenCollStatsWithNS(raw bson.D, fallbackNS string) bson.D {
	out := make(bson.D, 0, len(raw)+16)
	var storageStats bson.D
	for _, kv := range raw {
		if kv.Key == "storageStats" {
			if sub, ok := kv.Value.(bson.D); ok {
				storageStats = sub
				continue
			}
		}
		out = append(out, kv)
	}
	existing := make(map[string]bool, len(out)+len(storageStats)+10)
	for _, kv := range out {
		existing[kv.Key] = true
	}
	if !existing["ns"] && fallbackNS != "" {
		out = append(bson.D{{Key: "ns", Value: fallbackNS}}, out...)
		existing["ns"] = true
	}
	for _, kv := range storageStats {
		if !existing[kv.Key] {
			out = append(out, kv)
			existing[kv.Key] = true
		}
	}
	storage, _ := bsonutil.ToInt64(docField(out, "storageSize"))
	index, _ := bsonutil.ToInt64(docField(out, "totalIndexSize"))
	defaults := []bson.E{
		{Key: "size", Value: int64(0)},
		{Key: "count", Value: int64(0)},
		{Key: "storageSize", Value: int64(0)},
		{Key: "totalIndexSize", Value: int64(0)},
		{Key: "totalSize", Value: storage + index},
		{Key: "capped", Value: false},
		{Key: "nindexes", Value: int64(0)},
		{Key: "indexSizes", Value: bson.D{}},
		{Key: "ok", Value: int32(1)},
	}
	for _, def := range defaults {
		if !existing[def.Key] {
			out = append(out, def)
			existing[def.Key] = true
		}
	}
	return out
}

func (w *collectionWrapper) getCollStats() bson.D {
	ns := w.dbName + "." + w.collName
	coll := w.getColl()
	ctx, cancel := w.eng.session.OpContext()
	defer cancel()
	pipeline := bson.A{
		bson.D{{Key: "$collStats", Value: bson.D{{Key: "storageStats", Value: bson.D{}}}}},
	}
	cur, err := coll.Aggregate(ctx, pipeline)
	if err != nil {
		if isNamespaceNotFound(err) {
			return defaultCollStats(ns)
		}
		panic(w.eng.vm.NewGoError(err))
	}
	defer cur.Close(ctx)
	if !cur.Next(ctx) {
		if err := cur.Err(); err != nil {
			if isNamespaceNotFound(err) {
				return defaultCollStats(ns)
			}
			panic(w.eng.vm.NewGoError(err))
		}
		return defaultCollStats(ns)
	}
	var raw bson.D
	if err := cur.Decode(&raw); err != nil {
		panic(w.eng.vm.NewGoError(err))
	}
	return flattenCollStatsWithNS(raw, ns)
}

func (w *collectionWrapper) stats() goja.Value {
	return bsonconv.BSONToJS(w.eng.vm, w.getCollStats())
}

func (w *collectionWrapper) dataSize() goja.Value {
	return w.eng.vm.ToValue(docField(w.getCollStats(), "size"))
}

func (w *collectionWrapper) storageSize() goja.Value {
	return w.eng.vm.ToValue(docField(w.getCollStats(), "storageSize"))
}

func (w *collectionWrapper) totalIndexSize() goja.Value {
	return w.eng.vm.ToValue(docField(w.getCollStats(), "totalIndexSize"))
}

func (w *collectionWrapper) totalSize() goja.Value {
	st := w.getCollStats()
	if total := docField(st, "totalSize"); total != nil {
		if n, ok := bsonutil.ToInt64(total); ok {
			return w.eng.vm.ToValue(n)
		}
	}
	storage, _ := bsonutil.ToInt64(docField(st, "storageSize"))
	index, _ := bsonutil.ToInt64(docField(st, "totalIndexSize"))
	return w.eng.vm.ToValue(storage + index)
}

func (w *collectionWrapper) isCapped() bool {
	b, _ := docField(w.getCollStats(), "capped").(bool)
	return b
}

func (w *collectionWrapper) validate(call goja.FunctionCall) goja.Value {
	vm := w.eng.vm
	_ = w.getColl()
	cmd := bson.D{{Key: "validate", Value: w.collName}}
	if len(call.Arguments) >= 1 && !goja.IsUndefined(call.Arguments[0]) {
		cmd = append(cmd, bson.E{Key: "full", Value: call.Arguments[0].ToBoolean()})
	}
	ctx, cancel := w.eng.session.OpContext()
	defer cancel()
	var res bson.D
	if err := w.eng.session.SiblingDB(w.dbName).RunCommand(ctx, cmd).Decode(&res); err != nil {
		panic(vm.NewGoError(err))
	}
	return bsonconv.BSONToJS(vm, res)
}

func (w *collectionWrapper) renameCollection(call goja.FunctionCall) goja.Value {
	vm := w.eng.vm
	if len(call.Arguments) < 1 {
		panic(vm.NewTypeError("renameCollection requires a target name"))
	}
	if ok, skip := w.beginWrite("renameCollection", call, nil); !ok {
		return skip
	}
	_ = w.getColl()
	target := call.Arguments[0].String()
	dropTarget := false
	if len(call.Arguments) >= 2 {
		dropTarget = call.Arguments[1].ToBoolean()
	}
	ctx, cancel := w.eng.session.OpContext()
	defer cancel()
	var res bson.D
	cmd := bson.D{
		{Key: "renameCollection", Value: w.dbName + "." + w.collName},
		{Key: "to", Value: w.dbName + "." + target},
		{Key: "dropTarget", Value: dropTarget},
	}
	if err := w.eng.session.SiblingDB("admin").RunCommand(ctx, cmd).Decode(&res); err != nil {
		panic(vm.NewGoError(err))
	}
	w.eng.invalidateCache()
	return bsonconv.BSONToJS(vm, res)
}

func (w *collectionWrapper) mapReduce(call goja.FunctionCall) goja.Value {
	vm := w.eng.vm
	if len(call.Arguments) < 2 {
		panic(vm.NewTypeError("mapReduce requires (map, reduce [, options])"))
	}
	mapFn := call.Arguments[0].String()
	reduceFn := call.Arguments[1].String()
	cmd := bson.D{
		{Key: "mapReduce", Value: w.collName},
		{Key: "map", Value: mapFn},
		{Key: "reduce", Value: reduceFn},
	}
	hasOut := false
	if len(call.Arguments) >= 3 && nonNilArg(call, 2) {
		optDoc, err := bsonconv.JSToDoc(vm, call.Arguments[2])
		if err != nil {
			panic(vm.NewTypeError("mapReduce options: %v", err))
		}
		for _, kv := range optDoc {
			if kv.Key == "out" {
				hasOut = true
			}
			cmd = append(cmd, kv)
		}
	}
	if !hasOut {
		cmd = append(cmd, bson.E{Key: "out", Value: bson.D{{Key: "inline", Value: 1}}})
	}
	if ok, skip := w.beginWrite("mapReduce", call, func(op *WriteOp) {
		op.Kind = OpKindCommand
		op.Command = cmd
	}); !ok {
		return skip
	}
	if !w.eng.session.Connected() {
		panic(vm.NewGoError(fmt.Errorf("not connected to a MongoDB server (--nodb mode)")))
	}
	ctx, cancel := w.eng.session.OpContext()
	defer cancel()
	var res bson.D
	if err := w.eng.session.SiblingDB(w.resolvedDB()).RunCommand(ctx, cmd).Decode(&res); err != nil {
		panic(vm.NewGoError(err))
	}
	return bsonconv.BSONToJS(vm, res)
}

// ---- initializeOrderedBulkOp / initializeUnorderedBulkOp ----

type bulkBuilderOp struct {
	kind           string // insertOne, updateOne, updateMany, replaceOne, deleteOne, deleteMany
	filter         bson.D
	filterProvided bool
	update         any
	replacement    any
	doc            any
	upsert         bool
}

type bulkBuilder struct {
	w       *collectionWrapper
	ordered bool
	ops     []bulkBuilderOp
	obj     *goja.Object
}

func (w *collectionWrapper) initializeOrderedBulkOp(call goja.FunctionCall) goja.Value {
	return w.newBulkBuilder(true).toJSObject()
}

func (w *collectionWrapper) initializeUnorderedBulkOp(call goja.FunctionCall) goja.Value {
	return w.newBulkBuilder(false).toJSObject()
}

func (w *collectionWrapper) newBulkBuilder(ordered bool) *bulkBuilder {
	w.ensureCurrent()
	return &bulkBuilder{w: w, ordered: ordered}
}

func (b *bulkBuilder) toJSObject() goja.Value {
	vm := b.w.eng.vm
	obj := vm.NewObject()
	b.obj = obj

	_ = obj.Set("insert", func(call goja.FunctionCall) goja.Value {
		if len(call.Arguments) < 1 {
			panic(vm.NewTypeError("bulk insert requires a document"))
		}
		raw, err := bsonconv.JSToBSON(vm, call.Arguments[0])
		if err != nil {
			panic(vm.NewTypeError("bulk insert: %v", err))
		}
		b.ops = append(b.ops, bulkBuilderOp{kind: "insertOne", doc: raw})
		return obj
	})

	_ = obj.Set("find", func(call goja.FunctionCall) goja.Value {
		filter, err := optionalFilterDoc(vm, call, 0, "bulk find")
		if err != nil {
			panic(vm.NewTypeError("bulk find filter: %v", err))
		}
		provided := nonNilArg(call, 0)
		finder := vm.NewObject()
		_ = finder.Set("remove", func(goja.FunctionCall) goja.Value {
			b.ops = append(b.ops, bulkBuilderOp{kind: "deleteMany", filter: filter, filterProvided: provided})
			return obj
		})
		_ = finder.Set("removeOne", func(goja.FunctionCall) goja.Value {
			b.ops = append(b.ops, bulkBuilderOp{kind: "deleteOne", filter: filter, filterProvided: provided})
			return obj
		})
		_ = finder.Set("update", func(fc goja.FunctionCall) goja.Value {
			if len(fc.Arguments) < 1 {
				panic(vm.NewTypeError("bulk update requires an update document"))
			}
			upd, err := bsonconv.JSToBSON(vm, fc.Arguments[0])
			if err != nil {
				panic(vm.NewTypeError("bulk update: %v", err))
			}
			upsert := false
			if len(fc.Arguments) >= 2 && nonNilArg(fc, 1) {
				if od, err := bsonconv.JSToDoc(vm, fc.Arguments[1]); err == nil {
					if uv, ok := commandField(od, "upsert"); ok {
						if bv, ok := uv.(bool); ok {
							upsert = bv
						}
					}
				}
			}
			b.ops = append(b.ops, bulkBuilderOp{kind: "updateMany", filter: filter, filterProvided: provided, update: upd, upsert: upsert})
			return obj
		})
		_ = finder.Set("updateOne", func(fc goja.FunctionCall) goja.Value {
			if len(fc.Arguments) < 1 {
				panic(vm.NewTypeError("bulk updateOne requires an update document"))
			}
			upd, err := bsonconv.JSToBSON(vm, fc.Arguments[0])
			if err != nil {
				panic(vm.NewTypeError("bulk updateOne: %v", err))
			}
			upsert := false
			if len(fc.Arguments) >= 2 && nonNilArg(fc, 1) {
				if od, err := bsonconv.JSToDoc(vm, fc.Arguments[1]); err == nil {
					if uv, ok := commandField(od, "upsert"); ok {
						if bv, ok := uv.(bool); ok {
							upsert = bv
						}
					}
				}
			}
			b.ops = append(b.ops, bulkBuilderOp{kind: "updateOne", filter: filter, filterProvided: provided, update: upd, upsert: upsert})
			return obj
		})
		_ = finder.Set("replaceOne", func(fc goja.FunctionCall) goja.Value {
			if len(fc.Arguments) < 1 {
				panic(vm.NewTypeError("bulk replaceOne requires a replacement document"))
			}
			rep, err := bsonconv.JSToDoc(vm, fc.Arguments[0])
			if err != nil {
				panic(vm.NewTypeError("bulk replaceOne: %v", err))
			}
			upsert := false
			if len(fc.Arguments) >= 2 && nonNilArg(fc, 1) {
				if od, err := bsonconv.JSToDoc(vm, fc.Arguments[1]); err == nil {
					if uv, ok := commandField(od, "upsert"); ok {
						if bv, ok := uv.(bool); ok {
							upsert = bv
						}
					}
				}
			}
			b.ops = append(b.ops, bulkBuilderOp{kind: "replaceOne", filter: filter, filterProvided: provided, replacement: rep, upsert: upsert})
			return obj
		})
		return finder
	})

	_ = obj.Set("execute", func(call goja.FunctionCall) goja.Value {
		return b.execute(call)
	})
	return obj
}

func (b *bulkBuilder) execute(call goja.FunctionCall) goja.Value {
	w := b.w
	vm := w.eng.vm
	methodName := "initializeUnorderedBulkOp"
	if b.ordered {
		methodName = "initializeOrderedBulkOp"
	}
	actions := make([]BulkAction, 0, len(b.ops))
	for _, op := range b.ops {
		actions = append(actions, BulkAction{Name: op.kind, Filter: op.filter, FilterProvided: op.filterProvided})
	}
	op := WriteOp{
		Kind:        OpKindBulkExecute,
		Name:        methodName + ".execute",
		DB:          w.resolvedDB(),
		Collection:  w.collName,
		Summary:     fmt.Sprintf("db.%s.%s.%s().execute()", w.resolvedDB(), w.collName, methodName),
		BulkActions: actions,
	}
	dec, err := w.eng.checkWrite(op)
	if err != nil {
		panic(vm.NewGoError(err))
	}
	if dec != GuardAllow {
		return w.eng.guardSkipValue(dec)
	}
	coll := w.getColl()
	models := make([]mongo.WriteModel, 0, len(b.ops))
	for _, o := range b.ops {
		filter := o.filter
		if filter == nil {
			filter = bson.D{}
		}
		switch o.kind {
		case "insertOne":
			models = append(models, mongo.NewInsertOneModel().SetDocument(o.doc))
		case "updateOne":
			m := mongo.NewUpdateOneModel().SetFilter(filter).SetUpdate(o.update)
			if o.upsert {
				m.SetUpsert(true)
			}
			models = append(models, m)
		case "updateMany":
			m := mongo.NewUpdateManyModel().SetFilter(filter).SetUpdate(o.update)
			if o.upsert {
				m.SetUpsert(true)
			}
			models = append(models, m)
		case "replaceOne":
			m := mongo.NewReplaceOneModel().SetFilter(filter).SetReplacement(o.replacement)
			if o.upsert {
				m.SetUpsert(true)
			}
			models = append(models, m)
		case "deleteOne":
			models = append(models, mongo.NewDeleteOneModel().SetFilter(filter))
		case "deleteMany":
			models = append(models, mongo.NewDeleteManyModel().SetFilter(filter))
		}
	}
	opts := options.BulkWrite().SetOrdered(b.ordered)
	ctx, cancel := w.eng.session.OpContext()
	defer cancel()
	res, err := coll.BulkWrite(ctx, models, opts)
	if err != nil {
		panic(vm.NewGoError(err))
	}
	return bsonconv.BSONToJS(vm, bson.D{
		{Key: "acknowledged", Value: res.Acknowledged},
		{Key: "insertedCount", Value: countVal(res.InsertedCount)},
		{Key: "matchedCount", Value: countVal(res.MatchedCount)},
		{Key: "modifiedCount", Value: countVal(res.ModifiedCount)},
		{Key: "deletedCount", Value: countVal(res.DeletedCount)},
		{Key: "upsertedCount", Value: countVal(res.UpsertedCount)},
	})
}

func applyIndexOpts(idxOpts *options.IndexOptionsBuilder, optDoc bson.D) {
	for _, kv := range optDoc {
		switch kv.Key {
		case "name":
			if s, ok := kv.Value.(string); ok {
				idxOpts.SetName(s)
			}
		case "unique":
			if b, ok := kv.Value.(bool); ok {
				idxOpts.SetUnique(b)
			}
		case "sparse":
			if b, ok := kv.Value.(bool); ok {
				idxOpts.SetSparse(b)
			}
		case "expireAfterSeconds":
			if n, ok := bsonutil.ToInt64(kv.Value); ok && n >= math.MinInt32 && n <= math.MaxInt32 {
				idxOpts.SetExpireAfterSeconds(int32(n))
			}
		}
	}
}

func docField(doc bson.D, key string) any {
	for _, kv := range doc {
		if kv.Key == key {
			return kv.Value
		}
	}
	return nil
}

func countVal(n int64) any {
	if n >= math.MinInt32 && n <= math.MaxInt32 {
		return int32(n)
	}
	return n
}

func updateResultDoc(res *mongo.UpdateResult) bson.D {
	return bson.D{
		{Key: "acknowledged", Value: res.Acknowledged},
		{Key: "matchedCount", Value: countVal(res.MatchedCount)},
		{Key: "modifiedCount", Value: countVal(res.ModifiedCount)},
		{Key: "upsertedCount", Value: countVal(res.UpsertedCount)},
		{Key: "upsertedId", Value: res.UpsertedID},
	}
}
