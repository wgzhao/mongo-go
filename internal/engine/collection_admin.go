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
