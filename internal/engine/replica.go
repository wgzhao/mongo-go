package engine

import (
	"fmt"

	"github.com/dop251/goja"
	"go.mongodb.org/mongo-driver/v2/bson"

	"github.com/wgzhao/mongo-go/internal/bsonconv"
)

func (e *Engine) newRSObject() *goja.Object {
	vm := e.vm
	obj := vm.NewObject()

	runAdmin := func(cmdName string) goja.Value {
		if !e.session.Connected() {
			panic(vm.NewGoError(fmt.Errorf("not connected to a MongoDB server (--nodb mode)")))
		}
		ctx, cancel := e.session.OpContext()
		defer cancel()
		var res bson.D
		if err := e.session.SiblingDB("admin").RunCommand(ctx, bson.D{{Key: cmdName, Value: 1}}).Decode(&res); err != nil {
			panic(vm.NewGoError(err))
		}
		return bsonconv.BSONToJS(vm, res)
	}

	_ = obj.Set("status", func() goja.Value { return runAdmin("replSetGetStatus") })
	_ = obj.Set("conf", func() goja.Value { return runAdmin("replSetGetConfig") })
	_ = obj.Set("hello", func() goja.Value { return runAdmin("hello") })
	_ = obj.Set("isMaster", func() goja.Value { return runAdmin("isMaster") })
	return obj
}
