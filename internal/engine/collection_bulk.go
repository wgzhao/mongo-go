package engine

import (
	"fmt"

	"github.com/dop251/goja"
	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/mongo/options"

	"github.com/wgzhao/mongo-go/internal/bsonconv"
)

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
