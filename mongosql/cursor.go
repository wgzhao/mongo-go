package mongosql

import (
	"context"
	"fmt"

	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"

	"github.com/wgzhao/mongo-go/internal/sqlexec"
)

// Cursor streams result documents from a compiled SELECT query without buffering
// the entire result set in memory.
type Cursor struct {
	mc        *mongo.Cursor
	columns   []string
	warnings  []string
	maxRows   int64
	emptyRow  bson.D
	delivered int64
	truncated bool
	current   bson.D
	err       error
	closed    bool
}

// Columns returns the explicit projection column names in SELECT order.
// It is empty for SELECT * queries.
func (c *Cursor) Columns() []string {
	if c == nil || len(c.columns) == 0 {
		return nil
	}
	out := make([]string, len(c.columns))
	copy(out, c.columns)
	return out
}

// Warnings returns non-fatal compiler advisories associated with the query.
func (c *Cursor) Warnings() []string {
	if c == nil || len(c.warnings) == 0 {
		return nil
	}
	out := make([]string, len(c.warnings))
	copy(out, c.warnings)
	return out
}

// Truncated reports whether additional rows existed beyond the WithMaxRows cap.
// This becomes accurate once Next returns false.
func (c *Cursor) Truncated() bool {
	if c == nil {
		return false
	}
	return c.truncated
}

// Next advances the cursor to the next document. It returns false when there
// are no more documents or an error occurs (check Err()).
func (c *Cursor) Next(ctx context.Context) bool {
	if c == nil || c.closed || c.err != nil {
		return false
	}
	if c.mc == nil {
		c.closed = true
		return false
	}

	if c.mc.Next(ctx) {
		if c.maxRows > 0 && c.delivered >= c.maxRows {
			c.truncated = true
			_ = c.Close(ctx)
			return false
		}
		var doc bson.D
		if err := c.mc.Decode(&doc); err != nil {
			c.err = err
			_ = c.Close(ctx)
			return false
		}
		c.current = doc
		c.delivered++
		return true
	}

	if err := c.mc.Err(); err != nil {
		c.err = err
		_ = c.Close(ctx)
		return false
	}

	if c.delivered == 0 && len(c.emptyRow) > 0 {
		c.current = cloneDoc(c.emptyRow)
		c.emptyRow = nil
		c.delivered++
		return true
	}

	_ = c.Close(ctx)
	return false
}

// Doc returns the current document decoded by the most recent Next call.
func (c *Cursor) Doc() bson.D {
	if c == nil {
		return nil
	}
	return c.current
}

// Decode decodes the current document into val (for example, a pointer to a struct or bson.M).
func (c *Cursor) Decode(val any) error {
	if c == nil || c.current == nil {
		return fmt.Errorf("mongosql: no current document")
	}
	raw, err := bson.Marshal(c.current)
	if err != nil {
		return err
	}
	return bson.Unmarshal(raw, val)
}

// Err returns the first error encountered during iteration.
func (c *Cursor) Err() error {
	if c == nil {
		return nil
	}
	return c.err
}

// Close closes the underlying MongoDB cursor. It is safe to call multiple times.
func (c *Cursor) Close(ctx context.Context) error {
	if c == nil || c.closed {
		return nil
	}
	c.closed = true
	if c.mc != nil {
		return c.mc.Close(ctx)
	}
	return nil
}

func openPlanCursor(ctx context.Context, db *mongo.Database, plan *Plan, opts sqlexec.Options) (*Cursor, error) {
	if plan == nil {
		return nil, ErrNilPlan
	}
	opened, err := sqlexec.OpenCursor(ctx, db, plan.internalPlan(), opts)
	if err != nil {
		return nil, err
	}
	return &Cursor{
		mc:       opened.Cursor,
		columns:  plan.Columns,
		warnings: plan.Warnings,
		maxRows:  opened.EffectiveMaxRows,
		emptyRow: opened.EmptyRow,
	}, nil
}

func cloneDoc(d bson.D) bson.D {
	if len(d) == 0 {
		return nil
	}
	out := make(bson.D, len(d))
	copy(out, d)
	return out
}
