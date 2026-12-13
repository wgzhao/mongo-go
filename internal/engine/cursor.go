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
	cursorMarkerKey    = "__mongo_go_cursor__"
	defaultBatchSize   = 20
	defaultSQLPageSize = 50
	cursorCloseTimeout = 5 * time.Second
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

	mc     *mongo.Cursor
	opened bool
	closed bool
	peeked *bson.D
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

func (c *ShellCursor) opContext() (context.Context, context.CancelFunc) {
	if c.maxTimeMS != nil && *c.maxTimeMS > 0 {
		return context.WithTimeout(context.Background(), time.Duration(*c.maxTimeMS)*time.Millisecond)
	}
	return c.eng.session.OpContext()
}

func (c *ShellCursor) wrapTimeoutErr(err error) error {
	if err != nil && c.maxTimeMS != nil && *c.maxTimeMS > 0 && errors.Is(err, context.DeadlineExceeded) {
		return fmt.Errorf("operation exceeded time limit (%dms)", *c.maxTimeMS)
	}
	return err
}

func (c *ShellCursor) open() error {
	if c.opened {
		return nil
	}
	if !c.eng.session.Connected() {
		return fmt.Errorf("not connected to a MongoDB server (--nodb mode)")
	}
	ctx, cancel := c.opContext()
	defer cancel()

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
		return c.wrapTimeoutErr(err)
	}
	c.mc = mc
	c.opened = true
	return nil
}

// Close releases the underlying MongoDB server cursor if open.
func (c *ShellCursor) Close() {
	if c == nil || c.closed {
		return
	}
	c.closed = true
	c.peeked = nil
	if c.mc != nil {
		ctx, cancel := context.WithTimeout(context.Background(), cursorCloseTimeout)
		_ = c.mc.Close(ctx)
		cancel()
		c.mc = nil
	}
}

func (c *ShellCursor) nextDoc() (bson.D, bool, error) {
	if c.peeked != nil {
		doc := *c.peeked
		c.peeked = nil
		return doc, true, nil
	}
	if c.closed {
		return nil, false, nil
	}
	if err := c.open(); err != nil {
		return nil, false, err
	}
	ctx, cancel := c.opContext()
	defer cancel()
	if c.mc.Next(ctx) {
		var doc bson.D
		if err := c.mc.Decode(&doc); err != nil {
			c.Close()
			return nil, false, err
		}
		return doc, true, nil
	}
	err := c.wrapTimeoutErr(c.mc.Err())
	c.Close()
	return nil, false, err
}

func (c *ShellCursor) hasMore() (bool, error) {
	if c.peeked != nil {
		return true, nil
	}
	if c.closed {
		return false, nil
	}
	doc, ok, err := c.nextDoc()
	if err != nil || !ok {
		return false, err
	}
	c.peeked = &doc
	return true, nil
}

func (c *ShellCursor) NextBatch() ([]bson.D, bool, error) {
	size := defaultBatchSize
	if c.batchSize != nil && *c.batchSize > 0 {
		size = int(*c.batchSize)
	}
	batch := make([]bson.D, 0, size)
	for len(batch) < size {
		doc, ok, err := c.nextDoc()
		if err != nil {
			return nil, false, err
		}
		if !ok {
			break
		}
		batch = append(batch, doc)
	}
	if len(batch) < size {
		return batch, false, nil
	}
	more, err := c.hasMore()
	if err != nil {
		return batch, false, err
	}
	return batch, more, nil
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
		docs := []bson.D{}
		for {
			doc, ok, err := c.nextDoc()
			if err != nil {
				panic(vm.NewGoError(err))
			}
			if !ok {
				break
			}
			docs = append(docs, doc)
		}
		return bsonconv.BSONToJS(vm, docs)
	})
	_ = obj.Set("count", func(call goja.FunctionCall) goja.Value {
		var n int64
		for {
			_, ok, err := c.nextDoc()
			if err != nil {
				panic(vm.NewGoError(err))
			}
			if !ok {
				break
			}
			n++
		}
		return vm.ToValue(n)
	})
	_ = obj.Set("hasNext", func(call goja.FunctionCall) goja.Value {
		more, err := c.hasMore()
		if err != nil {
			panic(vm.NewGoError(err))
		}
		return vm.ToValue(more)
	})
	_ = obj.Set("next", func(call goja.FunctionCall) goja.Value {
		doc, ok, err := c.nextDoc()
		if err != nil {
			panic(vm.NewGoError(err))
		}
		if !ok {
			panic(vm.NewTypeError("cursor is exhausted"))
		}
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
		for {
			doc, ok, err := c.nextDoc()
			if err != nil {
				panic(vm.NewGoError(err))
			}
			if !ok {
				break
			}
			if _, err := fn(goja.Undefined(), bsonconv.BSONToJS(vm, doc)); err != nil {
				c.Close()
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
		results := []any{}
		for {
			doc, ok, err := c.nextDoc()
			if err != nil {
				panic(vm.NewGoError(err))
			}
			if !ok {
				break
			}
			res, err := fn(goja.Undefined(), bsonconv.BSONToJS(vm, doc))
			if err != nil {
				c.Close()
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

// SQLCursor lazily streams rows from a live MongoDB cursor for SQL SELECT queries,
// supporting interactive "it" pagination and optional row-cap truncation detection.
type SQLCursor struct {
	eng       *Engine
	mc        *mongo.Cursor
	columns   []string
	format    string
	pageSize  int
	maxRows   int64
	returned  int64
	emptyRow  bson.D
	warnings  []string
	truncated bool
	closed    bool
	peeked    *bson.D
}

func newSQLCursor(eng *Engine, mc *mongo.Cursor, columns []string, format string, pageSize int, maxRows int64, emptyRow bson.D, warnings []string) *SQLCursor {
	if pageSize <= 0 {
		pageSize = defaultSQLPageSize
	}
	return &SQLCursor{
		eng:      eng,
		mc:       mc,
		columns:  columns,
		format:   format,
		pageSize: pageSize,
		maxRows:  maxRows,
		emptyRow: emptyRow,
		warnings: warnings,
	}
}

// Close releases the underlying MongoDB server cursor if open.
func (sc *SQLCursor) Close() {
	if sc == nil || sc.closed {
		return
	}
	sc.closed = true
	sc.peeked = nil
	if sc.mc != nil {
		ctx, cancel := context.WithTimeout(context.Background(), cursorCloseTimeout)
		_ = sc.mc.Close(ctx)
		cancel()
		sc.mc = nil
	}
}

func (sc *SQLCursor) rawNext() (bson.D, bool, error) {
	if sc.peeked != nil {
		doc := *sc.peeked
		sc.peeked = nil
		return doc, true, nil
	}
	if sc.closed || sc.mc == nil {
		return nil, false, nil
	}
	ctx, cancel := sc.eng.session.OpContext()
	defer cancel()
	if sc.mc.Next(ctx) {
		var doc bson.D
		if err := sc.mc.Decode(&doc); err != nil {
			sc.Close()
			return nil, false, err
		}
		return doc, true, nil
	}
	err := sc.mc.Err()
	sc.Close()
	return nil, false, err
}

func (sc *SQLCursor) nextDoc() (bson.D, bool, error) {
	if sc.maxRows > 0 && sc.returned >= sc.maxRows {
		if !sc.closed {
			_, ok, err := sc.rawNext()
			if err != nil {
				return nil, false, err
			}
			if ok {
				sc.truncated = true
			}
			sc.Close()
		}
		return nil, false, nil
	}
	doc, ok, err := sc.rawNext()
	if err != nil {
		return nil, false, err
	}
	if !ok {
		if sc.returned == 0 && len(sc.emptyRow) > 0 {
			row := sc.emptyRow
			sc.emptyRow = nil
			sc.returned = 1
			return row, true, nil
		}
		return nil, false, nil
	}
	sc.returned++
	return doc, true, nil
}

func (sc *SQLCursor) hasMore() (bool, error) {
	if sc.maxRows > 0 && sc.returned >= sc.maxRows {
		if !sc.closed {
			_, ok, err := sc.rawNext()
			if err != nil {
				return false, err
			}
			if ok {
				sc.truncated = true
			}
			sc.Close()
		}
		return false, nil
	}
	if sc.peeked != nil {
		return true, nil
	}
	if sc.closed || sc.mc == nil {
		return false, nil
	}
	doc, ok, err := sc.rawNext()
	if err != nil || !ok {
		return false, err
	}
	sc.peeked = &doc
	return true, nil
}

// NextPage fetches up to pageSize documents for interactive SQL pagination.
func (sc *SQLCursor) NextPage() (docs []bson.D, startRow, endRow int64, hasMore bool, truncated bool, err error) {
	startRow = sc.returned + 1
	docs = make([]bson.D, 0, sc.pageSize)
	for len(docs) < sc.pageSize {
		doc, ok, nerr := sc.nextDoc()
		if nerr != nil {
			return nil, startRow, sc.returned, false, sc.truncated, nerr
		}
		if !ok {
			break
		}
		docs = append(docs, doc)
	}
	endRow = sc.returned
	hasMore, err = sc.hasMore()
	return docs, startRow, endRow, hasMore, sc.truncated, err
}
