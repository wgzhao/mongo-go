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

// docIterator abstracts *mongo.Cursor so cursor state machines can be unit-tested without MongoDB.
type docIterator interface {
	Next(ctx context.Context) bool
	Decode(val any) error
	Err() error
	Close(ctx context.Context) error
}

// liveCursor manages single-document lookahead, decoding, and cleanup for a docIterator.
type liveCursor struct {
	iter    docIterator
	closed  bool
	peeked  *bson.D
	onClose func()
}

func (lc *liveCursor) close() {
	if lc.closed {
		return
	}
	lc.closed = true
	lc.peeked = nil
	if lc.iter != nil {
		ctx, cancel := context.WithTimeout(context.Background(), cursorCloseTimeout)
		_ = lc.iter.Close(ctx)
		cancel()
		lc.iter = nil
	}
	if lc.onClose != nil {
		lc.onClose()
	}
}

func (lc *liveCursor) next(ctx context.Context) (bson.D, bool, error) {
	if lc.peeked != nil {
		doc := *lc.peeked
		lc.peeked = nil
		return doc, true, nil
	}
	if lc.closed || lc.iter == nil {
		return nil, false, nil
	}
	if lc.iter.Next(ctx) {
		var doc bson.D
		if err := lc.iter.Decode(&doc); err != nil {
			lc.close()
			return nil, false, err
		}
		return doc, true, nil
	}
	err := lc.iter.Err()
	lc.close()
	return nil, false, err
}

func (lc *liveCursor) hasNext(ctx context.Context) (bool, error) {
	if lc.peeked != nil {
		return true, nil
	}
	if lc.closed || lc.iter == nil {
		return false, nil
	}
	doc, ok, err := lc.next(ctx)
	if err != nil || !ok {
		return false, err
	}
	lc.peeked = &doc
	return true, nil
}

type ShellCursor struct {
	eng        *Engine
	connGen    uint64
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

	opened bool
	live   liveCursor
}

func newFindCursor(eng *Engine, dbName, collName string, filter, projection bson.D) *ShellCursor {
	c := &ShellCursor{
		eng:        eng,
		connGen:    eng.session.Generation(),
		dbName:     dbName,
		collName:   collName,
		filter:     filter,
		projection: projection,
	}
	c.registerWithEngine()
	return c
}

func newAggCursor(eng *Engine, dbName, collName string, pipeline bson.A) *ShellCursor {
	c := &ShellCursor{
		eng:      eng,
		connGen:  eng.session.Generation(),
		dbName:   dbName,
		collName: collName,
		isAgg:    true,
		pipeline: pipeline,
	}
	c.registerWithEngine()
	return c
}

func (c *ShellCursor) registerWithEngine() {
	if c.eng == nil {
		return
	}
	c.eng.trackCursor(c)
	c.live.onClose = func() {
		c.eng.untrackCursor(c)
	}
}

// IsClosed reports whether the cursor has been closed or exhausted.
func (c *ShellCursor) IsClosed() bool {
	if c == nil {
		return true
	}
	return c.live.closed
}

func (c *ShellCursor) opContext() (context.Context, context.CancelFunc) {
	if c.maxTimeMS != nil && *c.maxTimeMS > 0 {
		return c.eng.session.OpContextWithTimeout(time.Duration(*c.maxTimeMS) * time.Millisecond)
	}
	return c.eng.session.OpContext()
}

func (c *ShellCursor) wrapTimeoutErr(err error) error {
	if err != nil && c.maxTimeMS != nil && *c.maxTimeMS > 0 && errors.Is(err, context.DeadlineExceeded) {
		return fmt.Errorf("operation exceeded time limit (%dms)", *c.maxTimeMS)
	}
	return err
}

func (c *ShellCursor) ensureCurrent() error {
	if c.connGen != c.eng.session.Generation() {
		return staleConnectionErr()
	}
	return nil
}

func (c *ShellCursor) open(ctx context.Context) error {
	if err := c.ensureCurrent(); err != nil {
		return err
	}
	if c.opened {
		return nil
	}
	if !c.eng.session.Connected() {
		return fmt.Errorf("not connected to a MongoDB server (--nodb mode)")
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
		return c.wrapTimeoutErr(err)
	}
	c.live.iter = mc
	c.opened = true
	return nil
}

// Close releases the underlying MongoDB server cursor if open.
func (c *ShellCursor) Close() {
	if c == nil {
		return
	}
	c.live.close()
}

func (c *ShellCursor) nextDocWithCtx(ctx context.Context) (bson.D, bool, error) {
	if err := c.ensureCurrent(); err != nil {
		return nil, false, err
	}
	if c.live.closed {
		return nil, false, nil
	}
	if err := c.open(ctx); err != nil {
		return nil, false, err
	}
	doc, ok, err := c.live.next(ctx)
	return doc, ok, c.wrapTimeoutErr(err)
}

func (c *ShellCursor) hasMoreWithCtx(ctx context.Context) (bool, error) {
	if err := c.ensureCurrent(); err != nil {
		return false, err
	}
	if c.live.closed {
		return false, nil
	}
	if err := c.open(ctx); err != nil {
		return false, err
	}
	more, err := c.live.hasNext(ctx)
	return more, c.wrapTimeoutErr(err)
}

func (c *ShellCursor) nextDoc() (bson.D, bool, error) {
	if c.live.closed {
		return nil, false, nil
	}
	ctx, cancel := c.opContext()
	defer cancel()
	return c.nextDocWithCtx(ctx)
}

func (c *ShellCursor) hasMore() (bool, error) {
	if c.live.closed {
		return false, nil
	}
	ctx, cancel := c.opContext()
	defer cancel()
	return c.hasMoreWithCtx(ctx)
}

// countDocs counts matching documents server-side without consuming or advancing c.live.
func (c *ShellCursor) countDocs() (int64, error) {
	if err := c.ensureCurrent(); err != nil {
		return 0, err
	}
	if !c.eng.session.Connected() {
		return 0, fmt.Errorf("not connected to a MongoDB server (--nodb mode)")
	}
	ctx, cancel := c.opContext()
	defer cancel()

	coll := c.eng.session.SiblingDB(c.dbName).Collection(c.collName)
	if !c.isAgg {
		countOpts := options.Count()
		if c.skipVal != nil {
			countOpts.SetSkip(*c.skipVal)
		}
		if c.limitVal != nil {
			countOpts.SetLimit(*c.limitVal)
		}
		if c.hintVal != nil {
			countOpts.SetHint(c.hintVal)
		}
		n, err := coll.CountDocuments(ctx, c.filter, countOpts)
		return n, c.wrapTimeoutErr(err)
	}

	if hasTerminalWriteStage(c.pipeline) {
		var n int64
		for {
			_, ok, err := c.nextDocWithCtx(ctx)
			if err != nil {
				return 0, err
			}
			if !ok {
				break
			}
			n++
		}
		return n, nil
	}

	aggOpts := options.Aggregate()
	if c.hintVal != nil {
		aggOpts.SetHint(c.hintVal)
	}

	countPipe := make(bson.A, 0, len(c.pipeline)+1)
	countPipe = append(countPipe, c.pipeline...)
	countPipe = append(countPipe, bson.D{{Key: "$count", Value: "n"}})
	mc, err := coll.Aggregate(ctx, countPipe, aggOpts)
	if err != nil {
		return 0, c.wrapTimeoutErr(err)
	}
	defer mc.Close(ctx)
	if !mc.Next(ctx) {
		return 0, c.wrapTimeoutErr(mc.Err())
	}
	var res struct {
		N int64 `bson:"n"`
	}
	if err := mc.Decode(&res); err != nil {
		return 0, err
	}
	return res.N, nil
}

func hasTerminalWriteStage(pipeline bson.A) bool {
	if len(pipeline) == 0 {
		return false
	}
	switch last := pipeline[len(pipeline)-1].(type) {
	case bson.D:
		for _, elem := range last {
			if elem.Key == "$out" || elem.Key == "$merge" {
				return true
			}
		}
	case bson.M:
		if _, ok := last["$out"]; ok {
			return true
		}
		if _, ok := last["$merge"]; ok {
			return true
		}
	}
	return false
}

func (c *ShellCursor) NextBatch() ([]bson.D, bool, error) {
	if err := c.ensureCurrent(); err != nil {
		return nil, false, err
	}
	if c.live.closed {
		return nil, false, nil
	}
	size := defaultBatchSize
	if c.batchSize != nil && *c.batchSize > 0 {
		size = int(*c.batchSize)
	}
	ctx, cancel := c.opContext()
	defer cancel()

	batch := make([]bson.D, 0, size)
	for len(batch) < size {
		doc, ok, err := c.nextDocWithCtx(ctx)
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
	more, err := c.hasMoreWithCtx(ctx)
	if err != nil {
		return batch, false, err
	}
	return batch, more, nil
}

func (c *ShellCursor) toJSObject(vm *goja.Runtime) *goja.Object {
	obj := vm.NewObject()
	mustCurrent := func() {
		if err := c.ensureCurrent(); err != nil {
			panic(vm.NewGoError(err))
		}
	}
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
			val, err := bsonconv.JSToBSON(vm, call.Arguments[0])
			if err != nil {
				panic(vm.NewTypeError("hint(): %v", err))
			}
			c.hintVal = val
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
		mustCurrent()
		ctx, cancel := c.opContext()
		defer cancel()
		docs := []bson.D{}
		for {
			doc, ok, err := c.nextDocWithCtx(ctx)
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
		mustCurrent()
		n, err := c.countDocs()
		if err != nil {
			panic(vm.NewGoError(err))
		}
		return vm.ToValue(n)
	})
	_ = obj.Set("hasNext", func(call goja.FunctionCall) goja.Value {
		mustCurrent()
		more, err := c.hasMore()
		if err != nil {
			panic(vm.NewGoError(err))
		}
		return vm.ToValue(more)
	})
	_ = obj.Set("next", func(call goja.FunctionCall) goja.Value {
		mustCurrent()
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
		mustCurrent()
		if len(call.Arguments) == 0 {
			panic(vm.NewTypeError("forEach requires a callback function"))
		}
		fn, ok := goja.AssertFunction(call.Arguments[0])
		if !ok {
			panic(vm.NewTypeError("forEach argument must be a function"))
		}
		ctx, cancel := c.opContext()
		defer cancel()
		for {
			doc, ok, err := c.nextDocWithCtx(ctx)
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
		mustCurrent()
		if len(call.Arguments) == 0 {
			panic(vm.NewTypeError("map requires a callback function"))
		}
		fn, ok := goja.AssertFunction(call.Arguments[0])
		if !ok {
			panic(vm.NewTypeError("map argument must be a function"))
		}
		ctx, cancel := c.opContext()
		defer cancel()
		results := []any{}
		for {
			doc, ok, err := c.nextDocWithCtx(ctx)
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
	_ = obj.Set("close", func(call goja.FunctionCall) goja.Value {
		c.Close()
		return goja.Undefined()
	})
	_ = obj.Set("isClosed", func(call goja.FunctionCall) goja.Value {
		return vm.ToValue(c.IsClosed())
	})
	_ = obj.Set("explain", func(call goja.FunctionCall) goja.Value {
		mustCurrent()
		if !c.eng.session.Connected() {
			panic(vm.NewGoError(fmt.Errorf("not connected to a MongoDB server (--nodb mode)")))
		}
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

// SQLCursor lazily streams rows from a live MongoDB cursor (or test docIterator)
// for SQL SELECT queries, supporting interactive "it" pagination and optional
// row-cap truncation detection.
type SQLCursor struct {
	eng       *Engine
	live      liveCursor
	columns   []string
	format    string
	pageSize  int
	maxRows   int64
	returned  int64
	emptyRow  bson.D
	warnings  []string
	truncated bool
}

func newSQLCursor(eng *Engine, iter docIterator, columns []string, format string, pageSize int, maxRows int64, emptyRow bson.D, warnings []string) *SQLCursor {
	if pageSize <= 0 {
		pageSize = defaultSQLPageSize
	}
	return &SQLCursor{
		eng:      eng,
		live:     liveCursor{iter: iter},
		columns:  columns,
		format:   format,
		pageSize: pageSize,
		maxRows:  maxRows,
		emptyRow: emptyRow,
		warnings: warnings,
	}
}

// Close releases the underlying cursor if open.
func (sc *SQLCursor) Close() {
	if sc == nil {
		return
	}
	sc.live.close()
}

func (sc *SQLCursor) opContext() (context.Context, context.CancelFunc) {
	return sc.eng.session.OpContext()
}

func (sc *SQLCursor) probeTruncation(ctx context.Context) error {
	if sc.live.closed {
		return nil
	}
	_, ok, err := sc.live.next(ctx)
	if err != nil {
		return err
	}
	if ok {
		sc.truncated = true
	}
	sc.live.close()
	return nil
}

func (sc *SQLCursor) nextDocWithCtx(ctx context.Context) (bson.D, bool, error) {
	if sc.maxRows > 0 && sc.returned >= sc.maxRows {
		if err := sc.probeTruncation(ctx); err != nil {
			return nil, false, err
		}
		return nil, false, nil
	}
	doc, ok, err := sc.live.next(ctx)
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

func (sc *SQLCursor) hasMoreWithCtx(ctx context.Context) (bool, error) {
	if sc.maxRows > 0 && sc.returned >= sc.maxRows {
		if err := sc.probeTruncation(ctx); err != nil {
			return false, err
		}
		return false, nil
	}
	return sc.live.hasNext(ctx)
}

// NextPage fetches up to pageSize documents for interactive SQL pagination using a single scoped context.
func (sc *SQLCursor) NextPage() (docs []bson.D, startRow, endRow int64, hasMore bool, truncated bool, err error) {
	startRow = sc.returned + 1
	docs = make([]bson.D, 0, sc.pageSize)
	if sc.live.closed && len(sc.emptyRow) == 0 {
		return docs, startRow, sc.returned, false, sc.truncated, nil
	}
	ctx, cancel := sc.opContext()
	defer cancel()

	for len(docs) < sc.pageSize {
		doc, ok, nerr := sc.nextDocWithCtx(ctx)
		if nerr != nil {
			return nil, startRow, sc.returned, false, sc.truncated, nerr
		}
		if !ok {
			break
		}
		docs = append(docs, doc)
	}
	endRow = sc.returned
	hasMore, err = sc.hasMoreWithCtx(ctx)
	return docs, startRow, endRow, hasMore, sc.truncated, err
}
