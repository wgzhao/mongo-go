package mongosql

import (
	"go.mongodb.org/mongo-driver/v2/bson"

	isql "github.com/wgzhao/mongo-go/internal/sql"
	"github.com/wgzhao/mongo-go/internal/sqlexec"
)

// PlanKind identifies the compiled MongoDB operation for a SQL statement.
type PlanKind string

const (
	PlanFind      PlanKind = "find"
	PlanAggregate PlanKind = "aggregate"
	PlanInsert    PlanKind = "insert"
	PlanUpsert    PlanKind = "upsert"
	PlanUpdate    PlanKind = "update"
	PlanDelete    PlanKind = "delete"
)

// Plan is the compiled MongoDB execution plan for a SQL statement.
// A Plan returned by Compile should be treated as read-only; mutating its
// exported fields does not alter execution or FormatExplain behavior.
type Plan struct {
	Kind       PlanKind
	Collection string

	// Find / Update / Delete parameters.
	Filter     bson.D
	Projection bson.D
	Sort       bson.D
	Skip       *int64
	Limit      *int64

	// Aggregate pipeline (when Kind == PlanAggregate).
	Pipeline []bson.D

	// DML payloads (when Kind == PlanInsert or PlanUpdate).
	Documents []bson.D
	Update    bson.D

	// Columns holds the explicit SELECT projection column order (empty for SELECT *).
	Columns []string

	// EmptyAggregateRow is synthesized when an ungrouped aggregate query
	// (no GROUP BY, no HAVING) matches zero documents, per SQL standard.
	EmptyAggregateRow bson.D

	// Warnings holds non-fatal compiler advisories (for example, implicit
	// 24-hex _id string conversion to ObjectId).
	Warnings []string

	// FilterFields holds base-collection fields referenced in equality/range predicates.
	FilterFields []string

	// Destructive is true for UPDATE/DELETE plans that operate on the whole
	// collection (missing WHERE or empty compiled filter).
	Destructive bool

	// raw retains the compiled internal plan so FormatExplain and execution avoid
	// redundant field copying. When a Plan is hand-constructed (raw == nil),
	// internalPlan() constructs one on demand.
	raw *isql.Plan
}

// IsWrite reports whether the plan mutates data (INSERT, UPSERT, UPDATE, or DELETE).
func (p *Plan) IsWrite() bool {
	if p == nil {
		return false
	}
	return sqlexec.IsWritePlan(p.internalPlan())
}

// FormatExplain renders the plan as a human-readable, copy-pasteable mongosh command.
func (p *Plan) FormatExplain() string {
	if p == nil {
		return ""
	}
	return p.internalPlan().FormatExplain()
}

// Compile parses, binds args, and compiles a SQL statement into a MongoDB
// execution Plan offline (no database connection required).
func Compile(query string, args ...any) (*Plan, error) {
	ip, err := isql.ParseAndCompile(query, args...)
	if err != nil {
		return nil, err
	}
	return fromInternalPlan(ip), nil
}

// Explain compiles a SQL statement offline and returns a human-readable
// equivalent MongoDB Find/Aggregate/DML command string.
func Explain(query string, args ...any) (string, error) {
	p, err := Compile(query, args...)
	if err != nil {
		return "", err
	}
	return p.FormatExplain(), nil
}

// CountParams parses query and returns the number of parameter placeholders
// expected by the statement (highest 1-based index for $N, or count of ?).
func CountParams(query string) (int, error) {
	stmt, err := isql.ParseStmt(query)
	if err != nil {
		return 0, err
	}
	return isql.CountParams(stmt), nil
}

func fromInternalPlan(ip *isql.Plan) *Plan {
	if ip == nil {
		return nil
	}
	return &Plan{
		Kind:              PlanKind(ip.Kind),
		Collection:        ip.Collection,
		Filter:            ip.Filter,
		Projection:        ip.Projection,
		Sort:              ip.Sort,
		Skip:              ip.Skip,
		Limit:             ip.Limit,
		Pipeline:          ip.Pipeline,
		Documents:         ip.Documents,
		Update:            ip.Update,
		Columns:           ip.Columns,
		EmptyAggregateRow: ip.EmptyAggregateRow,
		Warnings:          ip.Warnings,
		FilterFields:      ip.FilterFields,
		Destructive:       ip.Destructive,
		raw:               ip,
	}
}

func (p *Plan) internalPlan() *isql.Plan {
	if p == nil {
		return nil
	}
	if p.raw != nil {
		return p.raw
	}
	return &isql.Plan{
		Kind:              isql.PlanKind(p.Kind),
		Collection:        p.Collection,
		Filter:            p.Filter,
		Projection:        p.Projection,
		Sort:              p.Sort,
		Skip:              p.Skip,
		Limit:             p.Limit,
		Pipeline:          p.Pipeline,
		Documents:         p.Documents,
		Update:            p.Update,
		Columns:           p.Columns,
		EmptyAggregateRow: p.EmptyAggregateRow,
		Warnings:          p.Warnings,
		FilterFields:      p.FilterFields,
		Destructive:       p.Destructive,
	}
}
