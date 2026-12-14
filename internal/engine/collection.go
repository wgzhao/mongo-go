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
	"github.com/wgzhao/mongo-go/internal/bsonutil"
)

type collectionWrapper struct {
	eng      *Engine
	dbName   string
	collName string
}

func (e *Engine) newCollectionObject(dbName, collName string) *goja.Object {
	w := &collectionWrapper{
		eng:      e,
		dbName:   dbName,
		collName: collName,
	}
	obj := e.vm.NewObject()

	_ = obj.Set("getName", w.getName)
	_ = obj.Set("getFullName", w.getFullName)
	_ = obj.Set("find", w.find)
	_ = obj.Set("findOne", w.findOne)
	_ = obj.Set("insertOne", w.insertOne)
	_ = obj.Set("insertMany", w.insertMany)
	_ = obj.Set("insert", w.insert)
	_ = obj.Set("updateOne", w.updateOne)
	_ = obj.Set("updateMany", w.updateMany)
	_ = obj.Set("update", w.update)
	_ = obj.Set("replaceOne", w.replaceOne)
	_ = obj.Set("deleteOne", w.deleteOne)
	_ = obj.Set("deleteMany", w.deleteMany)
	_ = obj.Set("remove", w.deleteMany)
	_ = obj.Set("findOneAndUpdate", w.findOneAndUpdate)
	_ = obj.Set("findOneAndReplace", w.findOneAndReplace)
	_ = obj.Set("findOneAndDelete", w.findOneAndDelete)
	_ = obj.Set("bulkWrite", w.bulkWrite)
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

func (w *collectionWrapper) getColl() *mongo.Collection {
	if !w.eng.session.Connected() {
		panic(w.eng.vm.NewGoError(fmt.Errorf("not connected to a MongoDB server (--nodb mode)")))
	}
	return w.eng.session.SiblingDB(w.dbName).Collection(w.collName)
}

func (w *collectionWrapper) getName() string     { return w.collName }
func (w *collectionWrapper) getFullName() string { return w.dbName + "." + w.collName }

func (w *collectionWrapper) find(call goja.FunctionCall) goja.Value {
	vm := w.eng.vm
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
	coll := w.getColl()
	filter := bson.D{}
	findOpts := options.FindOne()
	if len(call.Arguments) >= 1 {
		var err error
		filter, err = bsonconv.JSToDoc(vm, call.Arguments[0])
		if err != nil {
			panic(vm.NewTypeError("findOne filter: %v", err))
		}
	}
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
	vm := w.eng.vm
	if len(call.Arguments) < 1 {
		panic(vm.NewTypeError("insertOne requires a document"))
	}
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
	vm := w.eng.vm
	if len(call.Arguments) < 1 {
		panic(vm.NewTypeError("insertMany requires an array of documents"))
	}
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
	if o, ok := call.Arguments[0].(*goja.Object); ok && o.ClassName() == "Array" {
		return w.insertMany(call)
	}
	return w.insertOne(call)
}

func (w *collectionWrapper) updateOne(call goja.FunctionCall) goja.Value {
	vm := w.eng.vm
	if len(call.Arguments) < 2 {
		panic(vm.NewTypeError("updateOne requires (filter, update)"))
	}
	coll := w.getColl()
	filter, err := bsonconv.JSToDoc(vm, call.Arguments[0])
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
	vm := w.eng.vm
	if len(call.Arguments) < 2 {
		panic(vm.NewTypeError("updateMany requires (filter, update)"))
	}
	coll := w.getColl()
	filter, err := bsonconv.JSToDoc(vm, call.Arguments[0])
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
	if multi {
		return w.updateMany(call)
	}
	return w.updateOne(call)
}

func (w *collectionWrapper) replaceOne(call goja.FunctionCall) goja.Value {
	vm := w.eng.vm
	if len(call.Arguments) < 2 {
		panic(vm.NewTypeError("replaceOne requires (filter, replacement)"))
	}
	coll := w.getColl()
	filter, err := bsonconv.JSToDoc(vm, call.Arguments[0])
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
	coll := w.getColl()
	filter := bson.D{}
	if len(call.Arguments) >= 1 {
		var err error
		filter, err = bsonconv.JSToDoc(vm, call.Arguments[0])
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
	vm := w.eng.vm
	coll := w.getColl()
	filter := bson.D{}
	if len(call.Arguments) >= 1 {
		var err error
		filter, err = bsonconv.JSToDoc(vm, call.Arguments[0])
		if err != nil {
			panic(vm.NewTypeError("deleteMany filter: %v", err))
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
	coll := w.getColl()
	filter, err := bsonconv.JSToDoc(vm, call.Arguments[0])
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
	coll := w.getColl()
	filter, err := bsonconv.JSToDoc(vm, call.Arguments[0])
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
	coll := w.getColl()
	filter := bson.D{}
	if len(call.Arguments) >= 1 {
		var err error
		filter, err = bsonconv.JSToDoc(vm, call.Arguments[0])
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

func (w *collectionWrapper) bulkWrite(call goja.FunctionCall) goja.Value {
	vm := w.eng.vm
	if len(call.Arguments) < 1 {
		panic(vm.NewTypeError("bulkWrite requires an array of operations"))
	}
	coll := w.getColl()
	raw, err := bsonconv.JSToBSON(vm, call.Arguments[0])
	if err != nil {
		panic(vm.NewTypeError("bulkWrite operations: %v", err))
	}
	arr, ok := raw.(bson.A)
	if !ok {
		panic(vm.NewTypeError("bulkWrite operations must be an array"))
	}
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
	coll := w.getColl()
	filter := bson.D{}
	if len(call.Arguments) >= 1 {
		var err error
		filter, err = bsonconv.JSToDoc(vm, call.Arguments[0])
		if err != nil {
			panic(vm.NewTypeError("countDocuments filter: %v", err))
		}
	}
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
	coll := w.getColl()
	field := call.Arguments[0].String()
	filter := bson.D{}
	if len(call.Arguments) >= 2 {
		var err error
		filter, err = bsonconv.JSToDoc(vm, call.Arguments[1])
		if err != nil {
			panic(vm.NewTypeError("distinct filter: %v", err))
		}
	}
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
	return newAggCursor(w.eng, w.dbName, w.collName, pipeline).toJSObject(vm)
}

func (w *collectionWrapper) createIndex(call goja.FunctionCall) goja.Value {
	vm := w.eng.vm
	if len(call.Arguments) < 1 {
		panic(vm.NewTypeError("createIndex requires a keys document"))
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

func (w *collectionWrapper) dropIndexes(call goja.FunctionCall) goja.Value {
	vm := w.eng.vm
	coll := w.getColl()
	ctx, cancel := w.eng.session.OpContext()
	defer cancel()
	if err := coll.Indexes().DropAll(ctx); err != nil {
		panic(vm.NewGoError(err))
	}
	return bsonconv.BSONToJS(vm, bson.D{{Key: "ok", Value: 1}})
}

func (w *collectionWrapper) drop(call goja.FunctionCall) goja.Value {
	vm := w.eng.vm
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
