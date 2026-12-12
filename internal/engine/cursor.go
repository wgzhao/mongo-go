package engine

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/dop251/goja"
	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/mongo/options"

	"github.com/wgzhao/mongo-go/internal/bsonconv"
)

const (
	cursorMarkerKey  = "__mongo_go_cursor__"
	defaultBatchSize = 20
)

type ShellCursor struct {
	eng        *Engine
	dbName     string
	collName   string
	isAgg      bool
	filter     bson.D
	pipeline   bson.A
	projection bson.D
	sortSpec   bson.D
	limitVal   *int64
	skipVal    *int64
	batchSize  *int32
	hintVal    any
	commentVal string
	maxTimeMS  *int64

	executed bool
	docs     []bson.D
	offset   int
}

func newFindCursor(eng *Engine, dbName, collName string, filter, projection bson.D) *ShellCursor {
	return &ShellCursor{
		eng:        eng,
		dbName:     dbName,
		collName:   collName,
		filter:     filter,
		projection: projection,
	}
}

func newAggCursor(eng *Engine, dbName, collName string, pipeline bson.A) *ShellCursor {
	return &ShellCursor{
		eng:      eng,
		dbName:   dbName,
		collName: collName,
		isAgg:    true,
		pipeline: pipeline,
	}
}

func (c *ShellCursor) execute() error {
	if c.executed {
		return nil
	}
	if !c.eng.session.Connected() {
		return fmt.Errorf("not connected to a MongoDB server (--nodb mode)")
	}
	ctx, cancel := c.eng.session.OpContext()
	defer cancel()
	if c.maxTimeMS != nil && *c.maxTimeMS > 0 {
		var cancel2 context.CancelFunc
		ctx, cancel2 = context.WithTimeout(context.Background(), time.Duration(*c.maxTimeMS)*time.Millisecond)
		defer cancel2()
	}

	coll := c.eng.session.SiblingDB(c.dbName).Collection(c.collName)

	var (
		mc  *mongo.Cursor
		err error
	)
	if c.isAgg {
		aggOpts := options.Aggregate()
		if c.batchSize != nil {
			aggOpts.SetBatchSize(*c.batchSize)
		}
		if c.hintVal != nil {
			aggOpts.SetHint(c.hintVal)
		}
		if c.commentVal != "" {
			aggOpts.SetComment(c.commentVal)
		}
		mc, err = coll.Aggregate(ctx, c.pipeline, aggOpts)
	} else {
		findOpts := options.Find()
		if len(c.projection) > 0 {
			findOpts.SetProjection(c.projection)
		}
		if len(c.sortSpec) > 0 {
			findOpts.SetSort(c.sortSpec)
		}
		if c.limitVal != nil {
			findOpts.SetLimit(*c.limitVal)
		}
		if c.skipVal != nil {
			findOpts.SetSkip(*c.skipVal)
		}
		if c.batchSize != nil {
			findOpts.SetBatchSize(*c.batchSize)
		}
		if c.hintVal != nil {
			findOpts.SetHint(c.hintVal)
		}
		if c.commentVal != "" {
			findOpts.SetComment(c.commentVal)
		}
		mc, err = coll.Find(ctx, c.filter, findOpts)
	}
	if err != nil {
		if c.maxTimeMS != nil && *c.maxTimeMS > 0 && errors.Is(err, context.DeadlineExceeded) {
			return fmt.Errorf("operation exceeded time limit (%dms)", *c.maxTimeMS)
		}
		return err
	}
	defer mc.Close(ctx)

	var docs []bson.D
	if err := mc.All(ctx, &docs); err != nil {
		if c.maxTimeMS != nil && *c.maxTimeMS > 0 && errors.Is(err, context.DeadlineExceeded) {
			return fmt.Errorf("operation exceeded time limit (%dms)", *c.maxTimeMS)
		}
		return err
	}
	if docs == nil {
		docs = []bson.D{}
	}
	c.docs = docs
	c.executed = true
	return nil
}

func (c *ShellCursor) NextBatch() ([]bson.D, bool, error) {
	if err := c.execute(); err != nil {
		return nil, false, err
	}
	size := defaultBatchSize
	if c.batchSize != nil && *c.batchSize > 0 {
		size = int(*c.batchSize)
	}
	if c.offset >= len(c.docs) {
		return nil, false, nil
	}
	end := c.offset + size
	if end > len(c.docs) {
		end = len(c.docs)
	}
	batch := c.docs[c.offset:end]
	c.offset = end
	return batch, c.offset < len(c.docs), nil
}

func (c *ShellCursor) toJSObject(vm *goja.Runtime) *goja.Object {
	obj := vm.NewObject()
	_ = obj.Set(cursorMarkerKey, c)

	_ = obj.Set("sort", func(call goja.FunctionCall) goja.Value {
		if len(call.Arguments) > 0 {
			doc, err := bsonconv.JSToDoc(vm, call.Arguments[0])
			if err != nil {
				panic(vm.NewTypeError("sort() requires a document: %v", err))
			}
			c.sortSpec = doc
		}
		return obj
	})
	_ = obj.Set("limit", func(call goja.FunctionCall) goja.Value {
		if len(call.Arguments) > 0 {
			v := call.Arguments[0].ToInteger()
			c.limitVal = &v
		}
		return obj
	})
	_ = obj.Set("skip", func(call goja.FunctionCall) goja.Value {
		if len(call.Arguments) > 0 {
			v := call.Arguments[0].ToInteger()
			c.skipVal = &v
		}
		return obj
	})
	_ = obj.Set("projection", func(call goja.FunctionCall) goja.Value {
		if len(call.Arguments) > 0 {
			doc, err := bsonconv.JSToDoc(vm, call.Arguments[0])
			if err != nil {
				panic(vm.NewTypeError("projection() requires a document: %v", err))
			}
			c.projection = doc
		}
		return obj
	})
	_ = obj.Set("batchSize", func(call goja.FunctionCall) goja.Value {
		if len(call.Arguments) > 0 {
			v := int32(call.Arguments[0].ToInteger())
			c.batchSize = &v
		}
		return obj
	})
	_ = obj.Set("hint", func(call goja.FunctionCall) goja.Value {
		if len(call.Arguments) > 0 {
			c.hintVal = bsonconv.JSToBSON(vm, call.Arguments[0])
		}
		return obj
	})
	_ = obj.Set("comment", func(call goja.FunctionCall) goja.Value {
		if len(call.Arguments) > 0 {
			c.commentVal = call.Arguments[0].String()
		}
		return obj
	})
	_ = obj.Set("maxTimeMS", func(call goja.FunctionCall) goja.Value {
		if len(call.Arguments) > 0 {
			v := call.Arguments[0].ToInteger()
			c.maxTimeMS = &v
		}
		return obj
	})
	_ = obj.Set("pretty", func(call goja.FunctionCall) goja.Value { return obj })
	_ = obj.Set("toArray", func(call goja.FunctionCall) goja.Value {
		if err := c.execute(); err != nil {
			panic(vm.NewGoError(err))
		}
		rem := c.docs[c.offset:]
		c.offset = len(c.docs)
		return bsonconv.BSONToJS(vm, rem)
	})
	_ = obj.Set("count", func(call goja.FunctionCall) goja.Value {
		if err := c.execute(); err != nil {
			panic(vm.NewGoError(err))
		}
		return vm.ToValue(len(c.docs))
	})
	_ = obj.Set("hasNext", func(call goja.FunctionCall) goja.Value {
		if err := c.execute(); err != nil {
			panic(vm.NewGoError(err))
		}
		return vm.ToValue(c.offset < len(c.docs))
	})
	_ = obj.Set("next", func(call goja.FunctionCall) goja.Value {
		if err := c.execute(); err != nil {
			panic(vm.NewGoError(err))
		}
		if c.offset >= len(c.docs) {
			panic(vm.NewTypeError("cursor is exhausted"))
		}
		doc := c.docs[c.offset]
		c.offset++
		return bsonconv.BSONToJS(vm, doc)
	})
	_ = obj.Set("forEach", func(call goja.FunctionCall) goja.Value {
		if len(call.Arguments) == 0 {
			panic(vm.NewTypeError("forEach requires a callback function"))
		}
		fn, ok := goja.AssertFunction(call.Arguments[0])
		if !ok {
			panic(vm.NewTypeError("forEach argument must be a function"))
		}
		if err := c.execute(); err != nil {
			panic(vm.NewGoError(err))
		}
		for c.offset < len(c.docs) {
			doc := c.docs[c.offset]
			c.offset++
			if _, err := fn(goja.Undefined(), bsonconv.BSONToJS(vm, doc)); err != nil {
				panic(err)
			}
		}
		return goja.Undefined()
	})
	_ = obj.Set("map", func(call goja.FunctionCall) goja.Value {
		if len(call.Arguments) == 0 {
			panic(vm.NewTypeError("map requires a callback function"))
		}
		fn, ok := goja.AssertFunction(call.Arguments[0])
		if !ok {
			panic(vm.NewTypeError("map argument must be a function"))
		}
		if err := c.execute(); err != nil {
			panic(vm.NewGoError(err))
		}
		rem := len(c.docs) - c.offset
		if rem < 0 {
			rem = 0
		}
		results := make([]any, 0, rem)
		for c.offset < len(c.docs) {
			doc := c.docs[c.offset]
			c.offset++
			res, err := fn(goja.Undefined(), bsonconv.BSONToJS(vm, doc))
			if err != nil {
				panic(err)
			}
			results = append(results, res)
		}
		return vm.ToValue(results)
	})
	_ = obj.Set("explain", func(call goja.FunctionCall) goja.Value {
		verbosity := "queryPlanner"
		if len(call.Arguments) > 0 && !goja.IsUndefined(call.Arguments[0]) {
			verbosity = call.Arguments[0].String()
		}
		innerCmd := bson.D{{Key: "find", Value: c.collName}, {Key: "filter", Value: c.filter}}
		if c.isAgg {
			cursorDoc := bson.D{}
			if c.batchSize != nil {
				cursorDoc = append(cursorDoc, bson.E{Key: "batchSize", Value: *c.batchSize})
			}
			innerCmd = bson.D{{Key: "aggregate", Value: c.collName}, {Key: "pipeline", Value: c.pipeline}, {Key: "cursor", Value: cursorDoc}}
		} else {
			if len(c.sortSpec) > 0 {
				innerCmd = append(innerCmd, bson.E{Key: "sort", Value: c.sortSpec})
			}
			if len(c.projection) > 0 {
				innerCmd = append(innerCmd, bson.E{Key: "projection", Value: c.projection})
			}
			if c.limitVal != nil {
				innerCmd = append(innerCmd, bson.E{Key: "limit", Value: *c.limitVal})
			}
			if c.skipVal != nil {
				innerCmd = append(innerCmd, bson.E{Key: "skip", Value: *c.skipVal})
			}
			if c.batchSize != nil {
				innerCmd = append(innerCmd, bson.E{Key: "batchSize", Value: *c.batchSize})
			}
		}
		if c.hintVal != nil {
			innerCmd = append(innerCmd, bson.E{Key: "hint", Value: c.hintVal})
		}
		if c.maxTimeMS != nil && *c.maxTimeMS > 0 {
			innerCmd = append(innerCmd, bson.E{Key: "maxTimeMS", Value: *c.maxTimeMS})
		}
		if c.commentVal != "" {
			innerCmd = append(innerCmd, bson.E{Key: "comment", Value: c.commentVal})
		}
		explainCmd := bson.D{
			{Key: "explain", Value: innerCmd},
			{Key: "verbosity", Value: verbosity},
		}
		ctx, cancel := c.eng.session.OpContext()
		defer cancel()
		var res bson.D
		if err := c.eng.session.SiblingDB(c.dbName).RunCommand(ctx, explainCmd).Decode(&res); err != nil {
			panic(vm.NewGoError(err))
		}
		return bsonconv.BSONToJS(vm, res)
	})

	return obj
}

func extractCursor(v goja.Value) *ShellCursor {
	obj, ok := v.(*goja.Object)
	if !ok || obj == nil {
		return nil
	}
	marker := obj.Get(cursorMarkerKey)
	if marker == nil || goja.IsUndefined(marker) {
		return nil
	}
	cur, _ := marker.Export().(*ShellCursor)
	return cur
}
