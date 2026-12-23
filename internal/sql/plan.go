package sql

import (
	"fmt"
	"strings"

	"go.mongodb.org/mongo-driver/v2/bson"
)

// PlanKind indicates the compiled MongoDB operation for a SQL statement.
type PlanKind string

const (
	PlanFind      PlanKind = "find"
	PlanAggregate PlanKind = "aggregate"
	PlanInsert    PlanKind = "insert"
	PlanUpsert    PlanKind = "upsert"
	PlanUpdate    PlanKind = "update"
	PlanDelete    PlanKind = "delete"
)

// UpsertOp represents a single compiled upsert operation.
// When InsertDoc is non-empty, execution performs UpdateOne(Filter, Update) without
// upsert and falls back to InsertOne(InsertDoc) on zero matches (with duplicate-key
// retry), avoiding ambiguity for existing _id-only documents on ON CONFLICT (_id).
type UpsertOp struct {
	Filter    bson.D
	Update    any    // bson.D (classic update operators) or bson.A (update pipeline)
	InsertDoc bson.D // non-empty when two-phase update-or-insert is required
}

// Plan is the compiled MongoDB execution plan for a SQL statement.
type Plan struct {
	Kind       PlanKind
	Collection string

	// Find / Update / Delete filter.
	Filter     bson.D
	Projection bson.D
	Sort       bson.D
	Skip       *int64
	Limit      *int64

	// Aggregate fields (when Kind == PlanAggregate).
	Pipeline []bson.D

	// DML fields (when Kind == PlanInsert, PlanUpsert, or PlanUpdate).
	Documents []bson.D
	UpsertOps []UpsertOp
	Update    bson.D

	// Columns holds the preferred column order for table rendering (empty for SELECT *).
	Columns []string

	// EmptyAggregateRow is synthesized when an ungrouped aggregate query (no GROUP BY,
	// no HAVING) matches zero documents, per SQL standard (COUNT=0, SUM/AVG/MIN/MAX=null).
	EmptyAggregateRow bson.D

	// Warnings holds non-fatal compiler advisories (e.g. implicit _id ObjectId conversion).
	Warnings []string

	// FilterFields holds base-collection fields that appear in actual equality or
	// range predicates (WHERE / pushed filter), in query order. It is used to
	// suggest indexes when EXPLAIN ANALYZE detects a collection scan.
	FilterFields []string

	// Destructive marks UPDATE/DELETE plans that operate on the whole collection:
	// no WHERE clause, or a fixed tautological WHERE (TRUE / 1 / 1=1 and their
	// parenthesized/AND combinations) that compiles to an empty filter.
	Destructive bool
}

// CompileStmt compiles any parsed SQL Statement (SELECT, INSERT, UPDATE, DELETE) into a Plan.
func CompileStmt(stmt Statement) (*Plan, error) {
	if n := CountParams(stmt); n > 0 {
		return nil, fmt.Errorf("unbound parameter placeholder(s): query expects %d argument(s)", n)
	}
	switch s := stmt.(type) {
	case *SelectStmt:
		return Compile(s)
	case *InsertStmt:
		return compileInsert(s)
	case *UpdateStmt:
		return compileUpdate(s)
	case *DeleteStmt:
		return compileDelete(s)
	default:
		return nil, fmt.Errorf("unsupported SQL statement type %T", stmt)
	}
}

// Compile compiles a parsed SelectStmt into a MongoDB execution Plan.
func Compile(stmt *SelectStmt) (*Plan, error) {
	return compileSelect(stmt, compileScope{}, false)
}

type compiler struct {
	stmt               *SelectStmt
	baseAliases        map[string]bool
	joinAliases        map[string]string
	unnestTableAliases map[string]bool
	ctes               map[string]*compiledSubquery
	pendingCTEs        map[string]bool
	outerAliases       map[string]bool
	subqueryLookup     map[*InSubqueryExpr]string
	subqueryFields     bson.A
	warnings           []string
}

func copyBoolMap(m map[string]bool) map[string]bool {
	out := make(map[string]bool, len(m))
	for k, v := range m {
		out[k] = v
	}
	return out
}

func clonePipeline(p []bson.D) []bson.D {
	out := make([]bson.D, len(p))
	copy(out, p)
	return out
}

func (c *compiler) allVisibleAliases() map[string]bool {
	out := copyBoolMap(c.outerAliases)
	for k := range c.baseAliases {
		out[k] = true
	}
	for k := range c.joinAliases {
		out[k] = true
	}
	for k := range c.unnestTableAliases {
		out[k] = true
	}
	return out
}

func (c *compiler) maybeCoerceObjectID(field string, val any) any {
	return c.maybeCoerceObjectIDIn("WHERE", field, val)
}

func (c *compiler) maybeCoerceObjectIDIn(clause, field string, val any) any {
	if field != "_id" && !strings.HasSuffix(field, "._id") {
		return val
	}
	s, ok := val.(string)
	if !ok {
		return val
	}
	oid, err := bson.ObjectIDFromHex(s)
	if err != nil {
		return val
	}
	msg := fmt.Sprintf("Warning: auto-converted 24-char hex string %q in %s %s to ObjectId('%s'); use ObjectId('%s') explicitly to silence this warning.", s, clause, field, oid.Hex(), oid.Hex())
	for _, existing := range c.warnings {
		if existing == msg {
			return oid
		}
	}
	c.warnings = append(c.warnings, msg)
	return oid
}

func (c *compiler) resolveField(name string) string {
	if dot := strings.IndexByte(name, '.'); dot > 0 {
		prefix := name[:dot]
		rest := name[dot+1:]
		if c.baseAliases[prefix] || c.unnestTableAliases[prefix] {
			return rest
		}
		if mapped, ok := c.joinAliases[prefix]; ok {
			return mapped + "." + rest
		}
	}
	return name
}
