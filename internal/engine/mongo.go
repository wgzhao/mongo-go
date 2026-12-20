package engine

import (
	"fmt"
	"sort"

	"github.com/dop251/goja"
	"go.mongodb.org/mongo-driver/v2/bson"
)

const mongoMarkerKey = "__mongo_go_mongo__"

// ignoredMongoDynamicKeys lists JS built-in property names that must not be
// synthesized as unsupported Mongo methods by mongoDynamic.Get.
var ignoredMongoDynamicKeys = map[string]bool{
	"":                     true,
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

var mongoUnsupportedHints = map[string]string{
	"startSession":      "sessions and transactions are not available; each operation runs directly; use db.runCommand(...) instead",
	"startTransaction":  "transactions are not available; use db.runCommand(...) instead",
	"commitTransaction": "transactions are not available; use db.runCommand(...) instead",
	"abortTransaction":  "transactions are not available; use db.runCommand(...) instead",
	"endSession":        "sessions are not available; each operation runs directly; use db.runCommand(...) instead",
	"withTransaction":   "transactions are not available; use db.runCommand(...) instead",
	"watch":             "change streams are not available; use db.runCommand({...}) or poll a collection instead",
	"setReadPref":       "Mongo read preference helpers are not available; set readPreference in the connection URI or use db.runCommand(...) instead",
	"getReadPref":       "Mongo read preference helpers are not available; set readPreference in the connection URI or use db.runCommand(...) instead",
	"setReadConcern":    "read concern helpers are not available; pass readConcern in operation options/db.runCommand(...) instead",
	"getReadConcern":    "read concern helpers are not available; pass readConcern in operation options/db.runCommand(...) instead",
	"setWriteConcern":   "write concern helpers are not available; set writeConcern in the connection URI or use db.runCommand(...) instead",
	"getWriteConcern":   "write concern helpers are not available; set writeConcern in the connection URI or use db.runCommand(...) instead",
	"close":             "closing a Mongo handle directly is not available; exit the shell with exit()/quit() instead",
	"connect":           "connect() on a handle is not available; use the shell command \\connect <mongodb-uri> instead",
	"getCollection":     "Mongo.getCollection() is not available; use db.getCollection(name) on the target DB",
}

type mongoDynamic struct {
	eng     *Engine
	methods map[string]goja.Value
	gen     uint64
}

func (e *Engine) newMongoObject() *goja.Object {
	m := &mongoDynamic{
		eng:     e,
		methods: make(map[string]goja.Value),
		gen:     e.session.Generation(),
	}
	m.initMethods()
	return e.vm.NewDynamicObject(m)
}

func (m *mongoDynamic) requireCurrent(vm *goja.Runtime) {
	if m.gen != m.eng.session.Generation() {
		panic(vm.NewGoError(staleConnectionErr()))
	}
}

func (m *mongoDynamic) initMethods() {
	vm := m.eng.vm
	e := m.eng

	requireConn := func() {
		if !e.session.Connected() {
			panic(vm.NewGoError(fmt.Errorf("not connected to a MongoDB server (--nodb mode)")))
		}
	}

	m.methods[mongoMarkerKey] = vm.ToValue(m)
	m.methods["toString"] = vm.ToValue(func() string {
		m.requireCurrent(vm)
		if e.session.Connected() {
			return fmt.Sprintf("Mongo(%s)", e.session.CurrentDB())
		}
		return "Mongo(disconnected)"
	})
	m.methods["getDB"] = vm.ToValue(func(call goja.FunctionCall) goja.Value {
		m.requireCurrent(vm)
		if len(call.Arguments) < 1 || call.Arguments[0] == nil || goja.IsUndefined(call.Arguments[0]) || goja.IsNull(call.Arguments[0]) {
			panic(vm.NewTypeError("Mongo.getDB requires a database name"))
		}
		name, ok := call.Arguments[0].Export().(string)
		if !ok {
			panic(vm.NewTypeError("Mongo.getDB requires a string database name"))
		}
		if name == "" {
			panic(vm.NewTypeError("Mongo.getDB requires a non-empty database name"))
		}
		return e.newDBObject(name)
	})
	m.methods["getDBNames"] = vm.ToValue(func() goja.Value {
		m.requireCurrent(vm)
		requireConn()
		ctx, cancel := e.session.OpContext()
		defer cancel()
		names, err := e.session.Client().ListDatabaseNames(ctx, bson.D{})
		if err != nil {
			panic(vm.NewGoError(err))
		}
		sort.Strings(names)
		if names == nil {
			names = []string{}
		}
		return vm.ToValue(names)
	})
}

func (m *mongoDynamic) Get(key string) goja.Value {
	if fn, ok := m.methods[key]; ok {
		return fn
	}
	if ignoredMongoDynamicKeys[key] {
		return nil
	}
	vm := m.eng.vm
	hint := mongoUnsupportedHints[key]
	if hint == "" {
		hint = "this mongosh Mongo connection method is not implemented; available methods are getDB(name) and getDBNames()"
	}
	return vm.ToValue(func(call goja.FunctionCall) goja.Value {
		m.requireCurrent(vm)
		panic(vm.NewTypeError("Mongo.%s is not supported yet (暂不支持); %s; see %s for supported alternatives", key, hint, MongoshCompatDocPath))
	})
}

func (m *mongoDynamic) Set(key string, val goja.Value) bool { m.methods[key] = val; return true }
func (m *mongoDynamic) Has(key string) bool                 { _, ok := m.methods[key]; return ok }
func (m *mongoDynamic) Delete(key string) bool              { delete(m.methods, key); return true }
func (m *mongoDynamic) Keys() []string {
	keys := make([]string, 0, len(m.methods))
	for k := range m.methods {
		if k == mongoMarkerKey {
			continue
		}
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

func extractMongo(v goja.Value) *mongoDynamic {
	obj, ok := v.(*goja.Object)
	if !ok || obj == nil {
		return nil
	}
	marker := obj.Get(mongoMarkerKey)
	if marker == nil || goja.IsUndefined(marker) {
		return nil
	}
	m, _ := marker.Export().(*mongoDynamic)
	return m
}

// getMongoObject returns the connection handle exposed by db.getMongo().
func (e *Engine) getMongoObject() *goja.Object {
	gen := e.session.Generation()
	if e.mongoObj == nil || e.mongoObjGen != gen {
		e.mongoObj = e.newMongoObject()
		e.mongoObjGen = gen
	}
	return e.mongoObj
}
