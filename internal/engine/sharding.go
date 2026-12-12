package engine

import (
	"fmt"

	"github.com/dop251/goja"
	"go.mongodb.org/mongo-driver/v2/bson"

	"github.com/wgzhao/mongo-go/internal/bsonconv"
)

func (e *Engine) newSHObject() *goja.Object {
	vm := e.vm
	obj := vm.NewObject()

	requireConn := func() {
		if !e.session.Connected() {
			panic(vm.NewGoError(fmt.Errorf("not connected to a MongoDB server (--nodb mode)")))
		}
	}

	_ = obj.Set("status", func() goja.Value {
		requireConn()
		ctx, cancel := e.session.OpContext()
		defer cancel()

		cfgDB := e.session.SiblingDB("config")
		var shards []bson.D
		if cur, err := cfgDB.Collection("shards").Find(ctx, bson.D{}); err == nil {
			_ = cur.All(ctx, &shards)
			_ = cur.Close(ctx)
		}
		var dbs []bson.D
		if cur, err := cfgDB.Collection("databases").Find(ctx, bson.D{}); err == nil {
			_ = cur.All(ctx, &dbs)
			_ = cur.Close(ctx)
		}
		var balancer bson.D
		_ = e.session.SiblingDB("admin").RunCommand(ctx, bson.D{{Key: "balancerStatus", Value: 1}}).Decode(&balancer)

		return bsonconv.BSONToJS(vm, bson.D{
			{Key: "shards", Value: shards},
			{Key: "balancer", Value: balancer},
			{Key: "databases", Value: dbs},
		})
	})

	_ = obj.Set("getBalancerState", func() bool {
		requireConn()
		ctx, cancel := e.session.OpContext()
		defer cancel()
		var res struct {
			Mode string `bson:"mode"`
		}
		if err := e.session.SiblingDB("admin").RunCommand(ctx, bson.D{{Key: "balancerStatus", Value: 1}}).Decode(&res); err != nil {
			panic(vm.NewGoError(err))
		}
		return res.Mode != "off"
	})

	_ = obj.Set("isBalancerRunning", func() bool {
		requireConn()
		ctx, cancel := e.session.OpContext()
		defer cancel()
		var res struct {
			InBalancerRound bool `bson:"inBalancerRound"`
		}
		if err := e.session.SiblingDB("admin").RunCommand(ctx, bson.D{{Key: "balancerStatus", Value: 1}}).Decode(&res); err != nil {
			panic(vm.NewGoError(err))
		}
		return res.InBalancerRound
	})

	return obj
}
