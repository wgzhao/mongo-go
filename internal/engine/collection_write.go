package engine

import (
	"errors"
	"fmt"
	"math"

	"github.com/dop251/goja"
	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/mongo/options"

	"github.com/wgzhao/mongo-go/internal/bsonconv"
)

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
