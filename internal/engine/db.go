package engine

import (
	"fmt"
	"sort"

	"github.com/dop251/goja"
	"go.mongodb.org/mongo-driver/v2/bson"

	"github.com/wgzhao/mongo-go/internal/bsonconv"
)

const dbMarkerKey = "__mongo_go_db__"

// ignoredDBDynamicKeys lists JS built-in / Object.prototype / internal marker
// property names that must not be synthesized as collection objects by dbDynamic.Get.
var ignoredDBDynamicKeys = map[string]bool{
	"":                     true,
	cursorMarkerKey:        true,
	"constructor":          true,
	"hasOwnProperty":       true,
	"isPrototypeOf":        true,
	"propertyIsEnumerable": true,
	"toLocaleString":       true,
	"toJSON":               true,
	"valueOf":              true,
	"then":                 true,
	"__proto__":            true,
	"__defineGetter__":     true,
	"__defineSetter__":     true,
	"__lookupGetter__":     true,
	"__lookupSetter__":     true,
}

type dbDynamic struct {
	eng     *Engine
	dbName  string
	methods map[string]goja.Value
	gen     uint64 // 0 for the global root db object (always current connection)
}

func (e *Engine) newDBObject(fixedDB string) *goja.Object {
	return e.newDBObjectAt(fixedDB, e.session.Generation())
}

func (e *Engine) newGlobalDBObject() *goja.Object {
	return e.newDBObjectAt("", 0)
}

func (e *Engine) newDBObjectAt(fixedDB string, gen uint64) *goja.Object {
	d := &dbDynamic{
		eng:     e,
		dbName:  fixedDB,
		methods: make(map[string]goja.Value),
		gen:     gen,
	}
	d.initMethods()
	return e.vm.NewDynamicObject(d)
}

func (d *dbDynamic) requireCurrent() {
	if d.gen != 0 && d.gen != d.eng.session.Generation() {
		panic(d.eng.vm.NewGoError(staleConnectionErr()))
	}
}

func extractDB(v goja.Value) *dbDynamic {
	obj, ok := v.(*goja.Object)
	if !ok || obj == nil {
		return nil
	}
	marker := obj.Get(dbMarkerKey)
	if marker == nil || goja.IsUndefined(marker) {
		return nil
	}
	d, _ := marker.Export().(*dbDynamic)
	return d
}

func (d *dbDynamic) activeName() string {
	if d.dbName != "" {
		return d.dbName
	}
	return d.eng.session.CurrentDB()
}

func (d *dbDynamic) initMethods() {
	vm := d.eng.vm
	e := d.eng

	requireConn := func() {
		d.requireCurrent()
		if !e.session.Connected() {
			panic(vm.NewGoError(fmt.Errorf("not connected to a MongoDB server (--nodb mode)")))
		}
	}

	d.methods[dbMarkerKey] = vm.ToValue(d)
	d.methods["getName"] = vm.ToValue(func() string { return d.activeName() })
	d.methods["toString"] = vm.ToValue(func() string { return d.activeName() })
	d.methods["getSiblingDB"] = vm.ToValue(func(name string) *goja.Object {
		return e.newDBObject(name)
	})
	d.methods["getMongo"] = vm.ToValue(func() *goja.Object {
		return e.getMongoObject()
	})
	d.methods["getCollection"] = vm.ToValue(func(name string) *goja.Object {
		return e.getCollectionObject(d.activeName(), name)
	})

	d.methods["getCollectionNames"] = vm.ToValue(func() goja.Value {
		requireConn()
		ctx, cancel := e.session.OpContext()
		defer cancel()
		names, err := e.session.SiblingDB(d.activeName()).ListCollectionNames(ctx, bson.D{})
		if err != nil {
			panic(vm.NewGoError(err))
		}
		sort.Strings(names)
		return vm.ToValue(names)
	})

	d.methods["getCollectionInfos"] = vm.ToValue(func(call goja.FunctionCall) goja.Value {
		requireConn()
		filter := bson.D{}
		if len(call.Arguments) >= 1 {
			var err error
			filter, err = bsonconv.JSToDoc(vm, call.Arguments[0])
			if err != nil {
				panic(vm.NewTypeError("getCollectionInfos filter: %v", err))
			}
		}
		ctx, cancel := e.session.OpContext()
		defer cancel()
		cur, err := e.session.SiblingDB(d.activeName()).ListCollections(ctx, filter)
		if err != nil {
			panic(vm.NewGoError(err))
		}
		defer cur.Close(ctx)
		var infos []bson.D
		if err := cur.All(ctx, &infos); err != nil {
			panic(vm.NewGoError(err))
		}
		return bsonconv.BSONToJS(vm, infos)
	})

	d.methods["createCollection"] = vm.ToValue(func(call goja.FunctionCall) goja.Value {
		if len(call.Arguments) < 1 {
			panic(vm.NewTypeError("createCollection requires a collection name"))
		}
		name := call.Arguments[0].String()
		dec, gerr := e.checkWrite(WriteOp{
			Kind:       OpKindJS,
			Name:       "createCollection",
			DB:         d.activeName(),
			Collection: name,
			Summary:    fmt.Sprintf("db.%s.createCollection(%q)", d.activeName(), name),
		})
		if gerr != nil {
			panic(vm.NewGoError(gerr))
		}
		if dec != GuardAllow {
			return e.guardSkipValue(dec)
		}
		requireConn()
		ctx, cancel := e.session.OpContext()
		defer cancel()
		if err := e.session.SiblingDB(d.activeName()).CreateCollection(ctx, name); err != nil {
			panic(vm.NewGoError(err))
		}
		e.invalidateCache()
		return bsonconv.BSONToJS(vm, bson.D{{Key: "ok", Value: 1}})
	})

	d.methods["createView"] = vm.ToValue(func(call goja.FunctionCall) goja.Value {
		if len(call.Arguments) < 2 {
			panic(vm.NewTypeError("createView requires (name, source [, pipeline])"))
		}
		name := call.Arguments[0].String()
		source := call.Arguments[1].String()
		pipeline := bson.A{}
		if len(call.Arguments) >= 3 && nonNilArg(call, 2) {
			raw, err := bsonconv.JSToBSON(vm, call.Arguments[2])
			if err != nil {
				panic(vm.NewTypeError("createView pipeline: %v", err))
			}
			arr, ok := raw.(bson.A)
			if !ok {
				panic(vm.NewTypeError("createView pipeline must be an array"))
			}
			pipeline = arr
		}
		dec, gerr := e.checkWrite(WriteOp{
			Kind:       OpKindJS,
			Name:       "createView",
			DB:         d.activeName(),
			Collection: name,
			Summary:    fmt.Sprintf("db.%s.createView(%q, %q, %s)", d.activeName(), name, source, formatBSONSummary(pipeline)),
		})
		if gerr != nil {
			panic(vm.NewGoError(gerr))
		}
		if dec != GuardAllow {
			return e.guardSkipValue(dec)
		}
		requireConn()
		ctx, cancel := e.session.OpContext()
		defer cancel()
		if err := e.session.SiblingDB(d.activeName()).CreateView(ctx, name, source, pipeline); err != nil {
			panic(vm.NewGoError(err))
		}
		e.invalidateCache()
		return bsonconv.BSONToJS(vm, bson.D{{Key: "ok", Value: 1}})
	})

	d.methods["dropDatabase"] = vm.ToValue(func(call goja.FunctionCall) goja.Value {
		dec, gerr := e.checkWrite(WriteOp{
			Kind:    OpKindJS,
			Name:    "dropDatabase",
			DB:      d.activeName(),
			Summary: fmt.Sprintf("db.%s.dropDatabase()", d.activeName()),
		})
		if gerr != nil {
			panic(vm.NewGoError(gerr))
		}
		if dec != GuardAllow {
			return e.guardSkipValue(dec)
		}
		requireConn()
		ctx, cancel := e.session.OpContext()
		defer cancel()
		name := d.activeName()
		if err := e.session.SiblingDB(name).Drop(ctx); err != nil {
			panic(vm.NewGoError(err))
		}
		e.invalidateCache()
		return bsonconv.BSONToJS(vm, bson.D{
			{Key: "ok", Value: 1},
			{Key: "dropped", Value: name},
		})
	})

	runCmd := func(targetDB string, call goja.FunctionCall) goja.Value {
		if len(call.Arguments) < 1 {
			panic(vm.NewTypeError("command document is required"))
		}
		var cmd bson.D
		if s, ok := call.Arguments[0].Export().(string); ok {
			cmd = bson.D{{Key: s, Value: 1}}
		} else {
			var err error
			cmd, err = bsonconv.JSToDoc(vm, call.Arguments[0])
			if err != nil {
				panic(vm.NewTypeError("invalid command: %v", err))
			}
		}
		cmdName := commandName(cmd)
		collName := ""
		if v, ok := commandField(cmd, cmdName); ok {
			if s, ok := v.(string); ok {
				switch cmdName {
				case "drop", "dropIndexes", "collMod", "createIndexes", "insert", "update", "delete", "findAndModify", "aggregate", "mapReduce", "renameCollection", "create":
					collName = s
				}
			}
		}
		dec, gerr := e.checkWrite(WriteOp{
			Kind:       OpKindCommand,
			Name:       cmdName,
			DB:         targetDB,
			Collection: collName,
			Summary:    fmt.Sprintf("db.%s.runCommand(%s)", targetDB, formatBSONSummary(cmd)),
			Command:    cmd,
		})
		if gerr != nil {
			panic(vm.NewGoError(gerr))
		}
		if dec != GuardAllow {
			return e.guardSkipValue(dec)
		}
		requireConn()
		ctx, cancel := e.session.OpContext()
		defer cancel()
		var res bson.D
		if err := e.session.SiblingDB(targetDB).RunCommand(ctx, cmd).Decode(&res); err != nil {
			panic(vm.NewGoError(err))
		}
		return bsonconv.BSONToJS(vm, res)
	}

	d.methods["runCommand"] = vm.ToValue(func(call goja.FunctionCall) goja.Value {
		return runCmd(d.activeName(), call)
	})
	d.methods["adminCommand"] = vm.ToValue(func(call goja.FunctionCall) goja.Value {
		return runCmd("admin", call)
	})

	simpleAdminCmd := func(cmdName string) goja.Value {
		return vm.ToValue(func() goja.Value {
			requireConn()
			ctx, cancel := e.session.OpContext()
			defer cancel()
			var res bson.D
			if err := e.session.SiblingDB("admin").RunCommand(ctx, bson.D{{Key: cmdName, Value: 1}}).Decode(&res); err != nil {
				panic(vm.NewGoError(err))
			}
			return bsonconv.BSONToJS(vm, res)
		})
	}

	d.methods["stats"] = vm.ToValue(func() goja.Value {
		requireConn()
		ctx, cancel := e.session.OpContext()
		defer cancel()
		var res bson.D
		if err := e.session.SiblingDB(d.activeName()).RunCommand(ctx, bson.D{{Key: "dbStats", Value: 1}}).Decode(&res); err != nil {
			panic(vm.NewGoError(err))
		}
		return bsonconv.BSONToJS(vm, res)
	})
	d.methods["version"] = vm.ToValue(func() string {
		requireConn()
		ctx, cancel := e.session.OpContext()
		defer cancel()
		var res struct {
			Version string `bson:"version"`
		}
		if err := e.session.SiblingDB("admin").RunCommand(ctx, bson.D{{Key: "buildInfo", Value: 1}}).Decode(&res); err != nil {
			panic(vm.NewGoError(err))
		}
		return res.Version
	})
	d.methods["killOp"] = vm.ToValue(func(opID int64) goja.Value {
		dec, gerr := e.checkWrite(WriteOp{
			Kind:    OpKindJS,
			Name:    "killOp",
			DB:      d.activeName(),
			Summary: fmt.Sprintf("db.killOp(%d)", opID),
		})
		if gerr != nil {
			panic(vm.NewGoError(gerr))
		}
		if dec != GuardAllow {
			return e.guardSkipValue(dec)
		}
		requireConn()
		ctx, cancel := e.session.OpContext()
		defer cancel()
		var res bson.D
		if err := e.session.SiblingDB("admin").RunCommand(ctx, bson.D{{Key: "killOp", Value: 1}, {Key: "op", Value: opID}}).Decode(&res); err != nil {
			panic(vm.NewGoError(err))
		}
		return bsonconv.BSONToJS(vm, res)
	})
	d.methods["getProfilingStatus"] = vm.ToValue(func() goja.Value {
		requireConn()
		ctx, cancel := e.session.OpContext()
		defer cancel()
		var res bson.D
		if err := e.session.SiblingDB(d.activeName()).RunCommand(ctx, bson.D{{Key: "profile", Value: -1}}).Decode(&res); err != nil {
			panic(vm.NewGoError(err))
		}
		return bsonconv.BSONToJS(vm, res)
	})
	d.methods["setProfilingLevel"] = vm.ToValue(func(call goja.FunctionCall) goja.Value {
		if len(call.Arguments) < 1 {
			panic(vm.NewTypeError("setProfilingLevel requires level (0, 1, or 2)"))
		}
		level := int32(call.Arguments[0].ToInteger())
		dec, gerr := e.checkWrite(WriteOp{
			Kind:    OpKindJS,
			Name:    "setProfilingLevel",
			DB:      d.activeName(),
			Summary: fmt.Sprintf("db.%s.setProfilingLevel(%d)", d.activeName(), level),
		})
		if gerr != nil {
			panic(vm.NewGoError(gerr))
		}
		if dec != GuardAllow {
			return e.guardSkipValue(dec)
		}
		requireConn()
		cmd := bson.D{{Key: "profile", Value: level}}
		if len(call.Arguments) >= 2 && !goja.IsUndefined(call.Arguments[1]) {
			cmd = append(cmd, bson.E{Key: "slowms", Value: int32(call.Arguments[1].ToInteger())})
		}
		ctx, cancel := e.session.OpContext()
		defer cancel()
		var res bson.D
		if err := e.session.SiblingDB(d.activeName()).RunCommand(ctx, cmd).Decode(&res); err != nil {
			panic(vm.NewGoError(err))
		}
		return bsonconv.BSONToJS(vm, res)
	})
	d.methods["getUsers"] = vm.ToValue(func() goja.Value {
		requireConn()
		ctx, cancel := e.session.OpContext()
		defer cancel()
		var res bson.D
		if err := e.session.SiblingDB(d.activeName()).RunCommand(ctx, bson.D{{Key: "usersInfo", Value: 1}}).Decode(&res); err != nil {
			panic(vm.NewGoError(err))
		}
		return bsonconv.BSONToJS(vm, res)
	})
	d.methods["createUser"] = vm.ToValue(func(call goja.FunctionCall) goja.Value {
		if len(call.Arguments) < 1 {
			panic(vm.NewTypeError("createUser requires a user document"))
		}
		userDoc, err := bsonconv.JSToDoc(vm, call.Arguments[0])
		if err != nil {
			panic(vm.NewTypeError("createUser: %v", err))
		}
		dec, gerr := e.checkWrite(WriteOp{
			Kind:    OpKindJS,
			Name:    "createUser",
			DB:      d.activeName(),
			Summary: fmt.Sprintf("db.%s.createUser(%s)", d.activeName(), formatBSONSummary(userDoc)),
		})
		if gerr != nil {
			panic(vm.NewGoError(gerr))
		}
		if dec != GuardAllow {
			return e.guardSkipValue(dec)
		}
		requireConn()
		var cmd bson.D
		for _, kv := range userDoc {
			if kv.Key == "user" {
				cmd = append(bson.D{{Key: "createUser", Value: kv.Value}}, cmd...)
			} else {
				cmd = append(cmd, kv)
			}
		}
		ctx, cancel := e.session.OpContext()
		defer cancel()
		var res bson.D
		if err := e.session.SiblingDB(d.activeName()).RunCommand(ctx, cmd).Decode(&res); err != nil {
			panic(vm.NewGoError(err))
		}
		return bsonconv.BSONToJS(vm, res)
	})
	d.methods["dropUser"] = vm.ToValue(func(username string) goja.Value {
		dec, gerr := e.checkWrite(WriteOp{
			Kind:    OpKindJS,
			Name:    "dropUser",
			DB:      d.activeName(),
			Summary: fmt.Sprintf("db.%s.dropUser(%q)", d.activeName(), username),
		})
		if gerr != nil {
			panic(vm.NewGoError(gerr))
		}
		if dec != GuardAllow {
			return e.guardSkipValue(dec)
		}
		requireConn()
		ctx, cancel := e.session.OpContext()
		defer cancel()
		var res bson.D
		if err := e.session.SiblingDB(d.activeName()).RunCommand(ctx, bson.D{{Key: "dropUser", Value: username}}).Decode(&res); err != nil {
			panic(vm.NewGoError(err))
		}
		return bsonconv.BSONToJS(vm, res)
	})

	d.methods["serverStatus"] = simpleAdminCmd("serverStatus")
	d.methods["hostInfo"] = simpleAdminCmd("hostInfo")
	d.methods["hello"] = simpleAdminCmd("hello")
	d.methods["currentOp"] = simpleAdminCmd("currentOp")
}

func (d *dbDynamic) Get(key string) goja.Value {
	if fn, ok := d.methods[key]; ok {
		if key != dbMarkerKey {
			d.requireCurrent()
		}
		return fn
	}
	if ignoredDBDynamicKeys[key] {
		return nil
	}
	d.requireCurrent()
	return d.eng.getCollectionObject(d.activeName(), key)
}
func (d *dbDynamic) Set(key string, val goja.Value) bool { d.methods[key] = val; return true }
func (d *dbDynamic) Has(key string) bool                 { _, ok := d.methods[key]; return ok }
func (d *dbDynamic) Delete(key string) bool              { delete(d.methods, key); return true }
func (d *dbDynamic) Keys() []string {
	keys := make([]string, 0, len(d.methods))
	for k := range d.methods {
		if k == dbMarkerKey {
			continue
		}
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}
