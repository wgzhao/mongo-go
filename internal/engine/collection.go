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

func (e *Engine) newCollectionObject(dbName, collName string) *goja.Object {
	vm := e.vm
	obj := vm.NewObject()

	getColl := func() *mongo.Collection {
		if !e.session.Connected() {
			panic(vm.NewGoError(fmt.Errorf("not connected to a MongoDB server (--nodb mode)")))
		}
		return e.session.SiblingDB(dbName).Collection(collName)
	}

	_ = obj.Set("getName", func() string { return collName })
	_ = obj.Set("getFullName", func() string { return dbName + "." + collName })

	_ = obj.Set("find", func(call goja.FunctionCall) goja.Value {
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
		return newFindCursor(e, dbName, collName, filter, proj).toJSObject(vm)
	})

	_ = obj.Set("findOne", func(call goja.FunctionCall) goja.Value {
		coll := getColl()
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
		ctx, cancel := e.session.OpContext()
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
	})

	insertOneFn := func(call goja.FunctionCall) goja.Value {
		if len(call.Arguments) < 1 {
			panic(vm.NewTypeError("insertOne requires a document"))
		}
		coll := getColl()
		doc, err := bsonconv.JSToDoc(vm, call.Arguments[0])
		if err != nil {
			panic(vm.NewTypeError("insertOne: %v", err))
		}
		ctx, cancel := e.session.OpContext()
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
	_ = obj.Set("insertOne", insertOneFn)

	insertManyFn := func(call goja.FunctionCall) goja.Value {
		if len(call.Arguments) < 1 {
			panic(vm.NewTypeError("insertMany requires an array of documents"))
		}
		coll := getColl()
		raw := bsonconv.JSToBSON(vm, call.Arguments[0])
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
		ctx, cancel := e.session.OpContext()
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
	_ = obj.Set("insertMany", insertManyFn)

	// Legacy mongo shell alias: insert(doc | docs)
	_ = obj.Set("insert", func(call goja.FunctionCall) goja.Value {
		if len(call.Arguments) < 1 {
			panic(vm.NewTypeError("insert requires a document or array"))
		}
		if o, ok := call.Arguments[0].(*goja.Object); ok && o.ClassName() == "Array" {
			return insertManyFn(call)
		}
		return insertOneFn(call)
	})

	updateOneFn := func(call goja.FunctionCall) goja.Value {
		if len(call.Arguments) < 2 {
			panic(vm.NewTypeError("updateOne requires (filter, update)"))
		}
		coll := getColl()
		filter, err := bsonconv.JSToDoc(vm, call.Arguments[0])
		if err != nil {
			panic(vm.NewTypeError("updateOne filter: %v", err))
		}
		update := bsonconv.JSToBSON(vm, call.Arguments[1])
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
		ctx, cancel := e.session.OpContext()
		defer cancel()
		res, err := coll.UpdateOne(ctx, filter, update, opts)
		if err != nil {
			panic(vm.NewGoError(err))
		}
		return bsonconv.BSONToJS(vm, updateResultDoc(res))
	}
	_ = obj.Set("updateOne", updateOneFn)

	updateManyFn := func(call goja.FunctionCall) goja.Value {
		if len(call.Arguments) < 2 {
			panic(vm.NewTypeError("updateMany requires (filter, update)"))
		}
		coll := getColl()
		filter, err := bsonconv.JSToDoc(vm, call.Arguments[0])
		if err != nil {
			panic(vm.NewTypeError("updateMany filter: %v", err))
		}
		update := bsonconv.JSToBSON(vm, call.Arguments[1])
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
		ctx, cancel := e.session.OpContext()
		defer cancel()
		res, err := coll.UpdateMany(ctx, filter, update, opts)
		if err != nil {
			panic(vm.NewGoError(err))
		}
		return bsonconv.BSONToJS(vm, updateResultDoc(res))
	}
	_ = obj.Set("updateMany", updateManyFn)

	// Legacy alias: update(filter, update, { multi, upsert })
	_ = obj.Set("update", func(call goja.FunctionCall) goja.Value {
		multi := false
		if len(call.Arguments) >= 3 {
			if optDoc, err := bsonconv.JSToDoc(vm, call.Arguments[2]); err == nil {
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
			return updateManyFn(call)
		}
		return updateOneFn(call)
	})

	_ = obj.Set("replaceOne", func(call goja.FunctionCall) goja.Value {
		if len(call.Arguments) < 2 {
			panic(vm.NewTypeError("replaceOne requires (filter, replacement)"))
		}
		coll := getColl()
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
		ctx, cancel := e.session.OpContext()
		defer cancel()
		res, err := coll.ReplaceOne(ctx, filter, replacement, opts)
		if err != nil {
			panic(vm.NewGoError(err))
		}
		return bsonconv.BSONToJS(vm, updateResultDoc(res))
	})

	_ = obj.Set("deleteOne", func(call goja.FunctionCall) goja.Value {
		coll := getColl()
		filter := bson.D{}
		if len(call.Arguments) >= 1 {
			var err error
			filter, err = bsonconv.JSToDoc(vm, call.Arguments[0])
			if err != nil {
				panic(vm.NewTypeError("deleteOne filter: %v", err))
			}
		}
		ctx, cancel := e.session.OpContext()
		defer cancel()
		res, err := coll.DeleteOne(ctx, filter)
		if err != nil {
			panic(vm.NewGoError(err))
		}
		return bsonconv.BSONToJS(vm, bson.D{
			{Key: "acknowledged", Value: res.Acknowledged},
			{Key: "deletedCount", Value: countVal(res.DeletedCount)},
		})
	})

	deleteManyFn := func(call goja.FunctionCall) goja.Value {
		coll := getColl()
		filter := bson.D{}
		if len(call.Arguments) >= 1 {
			var err error
			filter, err = bsonconv.JSToDoc(vm, call.Arguments[0])
			if err != nil {
				panic(vm.NewTypeError("deleteMany filter: %v", err))
			}
		}
		ctx, cancel := e.session.OpContext()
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
	_ = obj.Set("deleteMany", deleteManyFn)
	_ = obj.Set("remove", deleteManyFn)

	_ = obj.Set("findOneAndUpdate", func(call goja.FunctionCall) goja.Value {
		if len(call.Arguments) < 2 {
			panic(vm.NewTypeError("findOneAndUpdate requires (filter, update)"))
		}
		coll := getColl()
		filter, err := bsonconv.JSToDoc(vm, call.Arguments[0])
		if err != nil {
			panic(vm.NewTypeError("findOneAndUpdate filter: %v", err))
		}
		update := bsonconv.JSToBSON(vm, call.Arguments[1])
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
		ctx, cancel := e.session.OpContext()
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
	})

	_ = obj.Set("findOneAndReplace", func(call goja.FunctionCall) goja.Value {
		if len(call.Arguments) < 2 {
			panic(vm.NewTypeError("findOneAndReplace requires (filter, replacement)"))
		}
		coll := getColl()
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
		ctx, cancel := e.session.OpContext()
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
	})

	_ = obj.Set("findOneAndDelete", func(call goja.FunctionCall) goja.Value {
		coll := getColl()
		filter := bson.D{}
		if len(call.Arguments) >= 1 {
			var err error
			filter, err = bsonconv.JSToDoc(vm, call.Arguments[0])
			if err != nil {
				panic(vm.NewTypeError("findOneAndDelete filter: %v", err))
			}
		}
		ctx, cancel := e.session.OpContext()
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
	})

	_ = obj.Set("bulkWrite", func(call goja.FunctionCall) goja.Value {
		if len(call.Arguments) < 1 {
			panic(vm.NewTypeError("bulkWrite requires an array of operations"))
		}
		coll := getColl()
		raw := bsonconv.JSToBSON(vm, call.Arguments[0])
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
		ctx, cancel := e.session.OpContext()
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
	})

	countDocsFn := func(call goja.FunctionCall) goja.Value {
		coll := getColl()
		filter := bson.D{}
		if len(call.Arguments) >= 1 {
			var err error
			filter, err = bsonconv.JSToDoc(vm, call.Arguments[0])
			if err != nil {
				panic(vm.NewTypeError("countDocuments filter: %v", err))
			}
		}
		ctx, cancel := e.session.OpContext()
		defer cancel()
		n, err := coll.CountDocuments(ctx, filter)
		if err != nil {
			panic(vm.NewGoError(err))
		}
		return vm.ToValue(n)
	}
	_ = obj.Set("countDocuments", countDocsFn)
	_ = obj.Set("count", countDocsFn)

	_ = obj.Set("estimatedDocumentCount", func(call goja.FunctionCall) goja.Value {
		coll := getColl()
		ctx, cancel := e.session.OpContext()
		defer cancel()
		n, err := coll.EstimatedDocumentCount(ctx)
		if err != nil {
			panic(vm.NewGoError(err))
		}
		return vm.ToValue(n)
	})

	_ = obj.Set("distinct", func(call goja.FunctionCall) goja.Value {
		if len(call.Arguments) < 1 {
			panic(vm.NewTypeError("distinct requires a field name"))
		}
		coll := getColl()
		field := call.Arguments[0].String()
		filter := bson.D{}
		if len(call.Arguments) >= 2 {
			var err error
			filter, err = bsonconv.JSToDoc(vm, call.Arguments[1])
			if err != nil {
				panic(vm.NewTypeError("distinct filter: %v", err))
			}
		}
		ctx, cancel := e.session.OpContext()
		defer cancel()
		var vals []any
		if err := coll.Distinct(ctx, field, filter).Decode(&vals); err != nil {
			panic(vm.NewGoError(err))
		}
		return bsonconv.BSONToJS(vm, vals)
	})

	_ = obj.Set("aggregate", func(call goja.FunctionCall) goja.Value {
		if len(call.Arguments) < 1 {
			panic(vm.NewTypeError("aggregate requires a pipeline array"))
		}
		raw := bsonconv.JSToBSON(vm, call.Arguments[0])
		pipeline, ok := raw.(bson.A)
		if !ok {
			panic(vm.NewTypeError("aggregate pipeline must be an array"))
		}
		return newAggCursor(e, dbName, collName, pipeline).toJSObject(vm)
	})

	_ = obj.Set("createIndex", func(call goja.FunctionCall) goja.Value {
		if len(call.Arguments) < 1 {
			panic(vm.NewTypeError("createIndex requires a keys document"))
		}
		coll := getColl()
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
		ctx, cancel := e.session.OpContext()
		defer cancel()
		name, err := coll.Indexes().CreateOne(ctx, mongo.IndexModel{Keys: keys, Options: idxOpts})
		if err != nil {
			panic(vm.NewGoError(err))
		}
		return vm.ToValue(name)
	})

	_ = obj.Set("createIndexes", func(call goja.FunctionCall) goja.Value {
		if len(call.Arguments) < 1 {
			panic(vm.NewTypeError("createIndexes requires an array of key documents"))
		}
		coll := getColl()
		raw := bsonconv.JSToBSON(vm, call.Arguments[0])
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
		ctx, cancel := e.session.OpContext()
		defer cancel()
		names, err := coll.Indexes().CreateMany(ctx, models)
		if err != nil {
			panic(vm.NewGoError(err))
		}
		return vm.ToValue(names)
	})

	_ = obj.Set("getIndexes", func(call goja.FunctionCall) goja.Value {
		coll := getColl()
		ctx, cancel := e.session.OpContext()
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
	})

	_ = obj.Set("dropIndex", func(call goja.FunctionCall) goja.Value {
		if len(call.Arguments) < 1 {
			panic(vm.NewTypeError("dropIndex requires an index name"))
		}
		coll := getColl()
		ctx, cancel := e.session.OpContext()
		defer cancel()
		if err := coll.Indexes().DropOne(ctx, call.Arguments[0].String()); err != nil {
			panic(vm.NewGoError(err))
		}
		return bsonconv.BSONToJS(vm, bson.D{{Key: "ok", Value: 1}})
	})

	_ = obj.Set("dropIndexes", func(call goja.FunctionCall) goja.Value {
		coll := getColl()
		ctx, cancel := e.session.OpContext()
		defer cancel()
		if err := coll.Indexes().DropAll(ctx); err != nil {
			panic(vm.NewGoError(err))
		}
		return bsonconv.BSONToJS(vm, bson.D{{Key: "ok", Value: 1}})
	})

	_ = obj.Set("drop", func(call goja.FunctionCall) goja.Value {
		coll := getColl()
		ctx, cancel := e.session.OpContext()
		defer cancel()
		if err := coll.Drop(ctx); err != nil {
			panic(vm.NewGoError(err))
		}
		e.invalidateCache()
		return vm.ToValue(true)
	})

	getCollStats := func() bson.D {
		_ = getColl()
		ctx, cancel := e.session.OpContext()
		defer cancel()
		var res bson.D
		if err := e.session.SiblingDB(dbName).RunCommand(ctx, bson.D{{Key: "collStats", Value: collName}}).Decode(&res); err != nil {
			panic(vm.NewGoError(err))
		}
		return res
	}

	_ = obj.Set("stats", func() goja.Value { return bsonconv.BSONToJS(vm, getCollStats()) })
	_ = obj.Set("dataSize", func() goja.Value { return vm.ToValue(docField(getCollStats(), "size")) })
	_ = obj.Set("storageSize", func() goja.Value { return vm.ToValue(docField(getCollStats(), "storageSize")) })
	_ = obj.Set("totalIndexSize", func() goja.Value { return vm.ToValue(docField(getCollStats(), "totalIndexSize")) })
	_ = obj.Set("totalSize", func() goja.Value {
		st := getCollStats()
		return vm.ToValue(toInt64(docField(st, "storageSize")) + toInt64(docField(st, "totalIndexSize")))
	})
	_ = obj.Set("isCapped", func() bool {
		b, _ := docField(getCollStats(), "capped").(bool)
		return b
	})

	_ = obj.Set("validate", func(call goja.FunctionCall) goja.Value {
		_ = getColl()
		cmd := bson.D{{Key: "validate", Value: collName}}
		if len(call.Arguments) >= 1 && !goja.IsUndefined(call.Arguments[0]) {
			cmd = append(cmd, bson.E{Key: "full", Value: call.Arguments[0].ToBoolean()})
		}
		ctx, cancel := e.session.OpContext()
		defer cancel()
		var res bson.D
		if err := e.session.SiblingDB(dbName).RunCommand(ctx, cmd).Decode(&res); err != nil {
			panic(vm.NewGoError(err))
		}
		return bsonconv.BSONToJS(vm, res)
	})

	_ = obj.Set("renameCollection", func(call goja.FunctionCall) goja.Value {
		if len(call.Arguments) < 1 {
			panic(vm.NewTypeError("renameCollection requires a target name"))
		}
		_ = getColl()
		target := call.Arguments[0].String()
		dropTarget := false
		if len(call.Arguments) >= 2 {
			dropTarget = call.Arguments[1].ToBoolean()
		}
		ctx, cancel := e.session.OpContext()
		defer cancel()
		var res bson.D
		cmd := bson.D{
			{Key: "renameCollection", Value: dbName + "." + collName},
			{Key: "to", Value: dbName + "." + target},
			{Key: "dropTarget", Value: dropTarget},
		}
		if err := e.session.SiblingDB("admin").RunCommand(ctx, cmd).Decode(&res); err != nil {
			panic(vm.NewGoError(err))
		}
		e.invalidateCache()
		return bsonconv.BSONToJS(vm, res)
	})

	return obj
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
			if n, ok := kv.Value.(int32); ok {
				idxOpts.SetExpireAfterSeconds(n)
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

func toInt64(v any) int64 {
	switch n := v.(type) {
	case int32:
		return int64(n)
	case int64:
		return n
	case float64:
		return int64(n)
	default:
		return 0
	}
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
