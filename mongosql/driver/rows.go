package driver

import (
	"context"
	"database/sql/driver"
	"io"

	"go.mongodb.org/mongo-driver/v2/bson"

	"github.com/wgzhao/mongo-go/mongosql"
)

type rows struct {
	ctx      context.Context
	cur      *mongosql.Cursor
	columns  []string
	jsonMode bool
	buffered []bson.D
	bufIdx   int
	closed   bool
}

func newRows(ctx context.Context, cur *mongosql.Cursor, starMode StarMode, sampleSize int) (*rows, error) {
	cols := cur.Columns()
	if len(cols) > 0 {
		return &rows{
			ctx:     ctx,
			cur:     cur,
			columns: cols,
		}, nil
	}

	if starMode == StarModeJSON {
		return &rows{
			ctx:      ctx,
			cur:      cur,
			columns:  []string{"doc"},
			jsonMode: true,
		}, nil
	}

	// SELECT * with StarModeInfer: sample up to sampleSize rows to discover columns.
	if sampleSize < 1 {
		sampleSize = defaultSchemaSampleSize
	}
	buf := make([]bson.D, 0, min(sampleSize, 64))
	for len(buf) < sampleSize && cur.Next(ctx) {
		buf = append(buf, cur.Doc())
	}
	if err := cur.Err(); err != nil {
		_ = cur.Close(ctx)
		return nil, err
	}

	return &rows{
		ctx:      ctx,
		cur:      cur,
		columns:  inferColumns(buf),
		buffered: buf,
	}, nil
}

func inferColumns(docs []bson.D) []string {
	if len(docs) == 0 {
		return []string{}
	}
	seen := make(map[string]bool)
	hasID := false
	var rest []string
	for _, doc := range docs {
		for _, elem := range doc {
			if seen[elem.Key] {
				continue
			}
			seen[elem.Key] = true
			if elem.Key == "_id" {
				hasID = true
			} else {
				rest = append(rest, elem.Key)
			}
		}
	}
	if hasID {
		return append([]string{"_id"}, rest...)
	}
	return rest
}

func (r *rows) Columns() []string {
	return r.columns
}

func (r *rows) Close() error {
	if r.closed {
		return nil
	}
	r.closed = true
	if r.cur != nil {
		return r.cur.Close(context.Background())
	}
	return nil
}

func (r *rows) Next(dest []driver.Value) error {
	if r.closed {
		return io.EOF
	}

	var doc bson.D
	if r.bufIdx < len(r.buffered) {
		doc = r.buffered[r.bufIdx]
		r.bufIdx++
	} else {
		if r.cur == nil || !r.cur.Next(r.ctx) {
			if r.cur != nil && r.cur.Err() != nil {
				return r.cur.Err()
			}
			return io.EOF
		}
		doc = r.cur.Doc()
	}

	if r.jsonMode {
		val, err := marshalExtJSONDoc(doc)
		if err != nil {
			return err
		}
		if len(dest) > 0 {
			dest[0] = val
		}
		return nil
	}

	for i, col := range r.columns {
		if i >= len(dest) {
			break
		}
		raw, ok := lookupDocValue(doc, col)
		if !ok {
			dest[i] = nil
			continue
		}
		val, err := bsonToDriverValue(raw)
		if err != nil {
			return err
		}
		dest[i] = val
	}
	return nil
}
