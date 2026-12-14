package sql

import (
	"fmt"
	"regexp"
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

// UpsertOp represents a single compiled updateOne(..., {upsert: true}) operation.
type UpsertOp struct {
	Filter bson.D
	Update any // bson.D (classic update operators) or bson.A (update pipeline)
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
}

// CompileStmt compiles any parsed SQL Statement (SELECT, INSERT, UPDATE, DELETE) into a Plan.
func CompileStmt(stmt Statement) (*Plan, error) {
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

type compiledSubquery struct {
	Collection string
	Pipeline   []bson.D
	Columns    []string
	HasStar    bool
	Warnings   []string
}

type compileScope struct {
	ctes         map[string]*compiledSubquery
	pendingCTEs  map[string]bool
	outerAliases map[string]bool
}

func copyBoolMap(m map[string]bool) map[string]bool {
	out := make(map[string]bool, len(m))
	for k, v := range m {
		out[k] = v
	}
	return out
}

func compileSelect(stmt *SelectStmt, scope compileScope, forcePipeline bool) (*Plan, error) {
	visibleCTEs := make(map[string]*compiledSubquery, len(scope.ctes)+len(stmt.CTEs))
	for k, v := range scope.ctes {
		visibleCTEs[k] = v
	}
	pending := copyBoolMap(scope.pendingCTEs)
	localCTEs := make(map[string]bool, len(stmt.CTEs))
	for _, cte := range stmt.CTEs {
		if localCTEs[cte.Name] {
			return nil, fmt.Errorf("duplicate CTE name %q", cte.Name)
		}
		localCTEs[cte.Name] = true
		pending[cte.Name] = true
	}
	var cteWarnings []string
	for _, cte := range stmt.CTEs {
		sub, err := compileToSubquery(cte.Query, compileScope{
			ctes:         visibleCTEs,
			pendingCTEs:  pending,
			outerAliases: scope.outerAliases,
		})
		if err != nil {
			return nil, fmt.Errorf("CTE %q: %w", cte.Name, err)
		}
		delete(pending, cte.Name)
		visibleCTEs[cte.Name] = sub
		cteWarnings = append(cteWarnings, sub.Warnings...)
	}

	if stmt.From.Subquery == nil && pending[stmt.From.Name] {
		return nil, fmt.Errorf("forward or self-referencing CTE %q is not supported", stmt.From.Name)
	}

	c := &compiler{
		stmt:               stmt,
		baseAliases:        make(map[string]bool),
		joinAliases:        make(map[string]string),
		unnestTableAliases: make(map[string]bool),
		ctes:               visibleCTEs,
		pendingCTEs:        pending,
		outerAliases:       scope.outerAliases,
		subqueryLookup:     make(map[*InSubqueryExpr]string),
		warnings:           cteWarnings,
	}
	if stmt.From.Name != "" {
		c.baseAliases[stmt.From.Name] = true
	}
	if stmt.From.Alias != "" {
		c.baseAliases[stmt.From.Alias] = true
	}
	for _, j := range stmt.Joins {
		if j.Unnest != nil {
			if j.Unnest.TableAlias != "" {
				c.unnestTableAliases[j.Unnest.TableAlias] = true
			}
			continue
		}
		if j.Table.Subquery == nil && pending[j.Table.Name] {
			return nil, fmt.Errorf("forward or self-referencing CTE %q is not supported", j.Table.Name)
		}
		if j.Table.Subquery != nil && j.Table.Alias == "" {
			return nil, fmt.Errorf("subquery in JOIN requires an alias")
		}
		eff := j.Table.EffectiveName()
		c.joinAliases[eff] = eff
		if j.Table.Name != "" {
			c.joinAliases[j.Table.Name] = eff
		}
	}

	if len(scope.outerAliases) > 0 {
		if err := c.checkCorrelatedRefs(scope.outerAliases); err != nil {
			return nil, err
		}
	}

	if forcePipeline || c.needsPipeline() {
		return c.compileAggregate()
	}
	return c.compileFind()
}

func compileToSubquery(stmt *SelectStmt, scope compileScope) (*compiledSubquery, error) {
	plan, err := compileSelect(stmt, scope, true)
	if err != nil {
		return nil, err
	}
	p := append([]bson.D(nil), plan.Pipeline...)
	if plan.Limit != nil && *plan.Limit == 0 {
		p = append(p, bson.D{{Key: "$match", Value: bson.D{{Key: "$expr", Value: false}}}})
	} else if len(plan.EmptyAggregateRow) > 0 {
		// Preserve SQL ungrouped-aggregate empty-input row (e.g. COUNT(*)=0) inside CTEs/subqueries.
		p = []bson.D{
			{{Key: "$facet", Value: bson.D{{Key: "r", Value: p}}}},
			{{Key: "$replaceWith", Value: bson.D{{Key: "$ifNull", Value: bson.A{
				bson.D{{Key: "$arrayElemAt", Value: bson.A{"$r", int32(0)}}},
				plan.EmptyAggregateRow,
			}}}}},
		}
	}
	hasStar := false
	for _, col := range stmt.Columns {
		if col.Star {
			hasStar = true
			break
		}
	}
	return &compiledSubquery{
		Collection: plan.Collection,
		Pipeline:   p,
		Columns:    plan.Columns,
		HasStar:    hasStar,
		Warnings:   plan.Warnings,
	}, nil
}

func clonePipeline(p []bson.D) []bson.D {
	out := make([]bson.D, len(p))
	copy(out, p)
	return out
}

func compileInsert(stmt *InsertStmt) (*Plan, error) {
	if len(stmt.Rows) == 0 {
		return nil, fmt.Errorf("INSERT requires at least one row")
	}
	seenCols := make(map[string]bool, len(stmt.Columns))
	for _, col := range stmt.Columns {
		if seenCols[col] {
			return nil, fmt.Errorf("duplicate column %q in INSERT", col)
		}
		seenCols[col] = true
	}
	if stmt.OnConflict != nil {
		return compileUpsert(stmt, seenCols)
	}
	c := &compiler{}
	docs := make([]bson.D, 0, len(stmt.Rows))
	for _, row := range stmt.Rows {
		doc := bson.D{}
		for i, col := range stmt.Columns {
			lit, ok := row[i].(*LiteralExpr)
			if !ok {
				return nil, fmt.Errorf("INSERT value for column %q must be a literal", col)
			}
			val := c.maybeCoerceObjectIDIn("INSERT", col, lit.Value)
			doc = setNestedField(doc, col, val)
		}
		docs = append(docs, doc)
	}
	return &Plan{
		Kind:       PlanInsert,
		Collection: stmt.Collection,
		Documents:  docs,
		Warnings:   c.warnings,
	}, nil
}

func compileUpsert(stmt *InsertStmt, insertCols map[string]bool) (*Plan, error) {
	oc := stmt.OnConflict
	targetCols := oc.TargetColumns
	if len(targetCols) == 0 {
		if !insertCols["_id"] {
			return nil, fmt.Errorf("ON CONFLICT without target columns requires _id in INSERT column list (or specify ON CONFLICT (col, ...))")
		}
		targetCols = []string{"_id"}
	}
	targetSet := make(map[string]bool, len(targetCols))
	for _, col := range targetCols {
		if targetSet[col] {
			return nil, fmt.Errorf("duplicate column %q in ON CONFLICT target", col)
		}
		if !insertCols[col] {
			return nil, fmt.Errorf("ON CONFLICT column %q must appear in INSERT column list", col)
		}
		targetSet[col] = true
	}
	if !oc.DoNothing && len(oc.Assignments) == 0 {
		return nil, fmt.Errorf("ON CONFLICT DO UPDATE requires at least one SET assignment")
	}

	c := &compiler{baseAliases: map[string]bool{stmt.Collection: true}}
	ops := make([]UpsertOp, 0, len(stmt.Rows))

	for _, row := range stmt.Rows {
		rowMap := make(map[string]any, len(stmt.Columns))
		for i, col := range stmt.Columns {
			lit, ok := row[i].(*LiteralExpr)
			if !ok {
				return nil, fmt.Errorf("INSERT value for column %q must be a literal", col)
			}
			rowMap[col] = c.maybeCoerceObjectIDIn("INSERT", col, lit.Value)
		}

		filter := make(bson.D, 0, len(targetCols))
		for _, col := range targetCols {
			if rowMap[col] == nil {
				return nil, fmt.Errorf("ON CONFLICT target column %q cannot be NULL (MongoDB treats {field: null} as matching missing fields)", col)
			}
			filter = append(filter, bson.E{Key: col, Value: rowMap[col]})
		}

		if oc.DoNothing {
			setOnInsert := make(bson.D, 0, len(stmt.Columns))
			for _, col := range stmt.Columns {
				setOnInsert = append(setOnInsert, bson.E{Key: col, Value: rowMap[col]})
			}
			ops = append(ops, UpsertOp{
				Filter: filter,
				Update: bson.D{{Key: "$setOnInsert", Value: setOnInsert}},
			})
			continue
		}

		var setDoc, incDoc bson.D
		updatedFields := make(map[string]bool, len(oc.Assignments))
		needsPipeline := false

		for _, a := range oc.Assignments {
			field := c.resolveField(a.Field)
			if field == "_id" {
				return nil, fmt.Errorf("cannot update immutable _id field in ON CONFLICT DO UPDATE SET")
			}
			if updatedFields[field] {
				return nil, fmt.Errorf("duplicate column %q in ON CONFLICT DO UPDATE SET", field)
			}
			updatedFields[field] = true

			switch val := a.Value.(type) {
			case *LiteralExpr:
				coerced := c.maybeCoerceObjectIDIn("UPSERT", field, val.Value)
				setDoc = append(setDoc, bson.E{Key: field, Value: coerced})
				if initVal, hasInit := rowMap[field]; !hasInit || !valuesEqual(initVal, coerced) {
					needsPipeline = true
				}
			case *IdentExpr:
				exCol, ok := extractExcludedField(val.Name)
				if !ok {
					return nil, fmt.Errorf("ON CONFLICT DO UPDATE SET for %q only supports literals, EXCLUDED.<col>, or '%s = %s +/- <number|EXCLUDED.col>'", field, field, field)
				}
				exVal, exists := rowMap[exCol]
				if !exists {
					return nil, fmt.Errorf("ON CONFLICT DO UPDATE references unknown EXCLUDED column %q", exCol)
				}
				setDoc = append(setDoc, bson.E{Key: field, Value: exVal})
				if initVal, hasInit := rowMap[field]; !hasInit || !valuesEqual(initVal, exVal) {
					needsPipeline = true
				}
			case *ArithExpr:
				lhs, ok1 := val.Left.(*IdentExpr)
				if !ok1 || c.resolveField(lhs.Name) != field || (val.Op != "+" && val.Op != "-") {
					return nil, fmt.Errorf("ON CONFLICT DO UPDATE arithmetic for %q only supports '%s = %s +/- <number|EXCLUDED.col>'", field, field, field)
				}
				var rawDelta any
				switch rhs := val.Right.(type) {
				case *LiteralExpr:
					rawDelta = rhs.Value
				case *IdentExpr:
					exCol, ok := extractExcludedField(rhs.Name)
					if !ok {
						return nil, fmt.Errorf("ON CONFLICT DO UPDATE arithmetic for %q only supports '%s = %s +/- <number|EXCLUDED.col>'", field, field, field)
					}
					exVal, exists := rowMap[exCol]
					if !exists {
						return nil, fmt.Errorf("ON CONFLICT DO UPDATE references unknown EXCLUDED column %q", exCol)
					}
					rawDelta = exVal
				default:
					return nil, fmt.Errorf("ON CONFLICT DO UPDATE arithmetic for %q only supports '%s = %s +/- <number|EXCLUDED.col>'", field, field, field)
				}
				delta, err := signedNumber(rawDelta, val.Op == "-")
				if err != nil {
					return nil, fmt.Errorf("ON CONFLICT DO UPDATE %q: %w", field, err)
				}
				incDoc = append(incDoc, bson.E{Key: field, Value: delta})
				if initVal, hasInit := rowMap[field]; !hasInit || !valuesEqual(initVal, delta) {
					needsPipeline = true
				}
			default:
				return nil, fmt.Errorf("unsupported ON CONFLICT DO UPDATE SET expression for %q", field)
			}
		}

		if needsPipeline {
			isInsert := upsertIsInsertExpr(targetCols, targetSet)
			stage := bson.D{}
			for _, col := range stmt.Columns {
				if targetSet[col] || hasPathOverlap(col, updatedFields) {
					continue
				}
				stage = append(stage, bson.E{
					Key: col,
					Value: bson.D{{Key: "$cond", Value: bson.A{
						isInsert,
						pipelineLiteral(rowMap[col]),
						"$" + col,
					}}},
				})
			}
			for _, e := range setDoc {
				if initVal, hasInit := rowMap[e.Key]; hasInit {
					if valuesEqual(initVal, e.Value) {
						stage = append(stage, bson.E{Key: e.Key, Value: pipelineLiteral(e.Value)})
					} else {
						stage = append(stage, bson.E{
							Key: e.Key,
							Value: bson.D{{Key: "$cond", Value: bson.A{
								isInsert,
								pipelineLiteral(initVal),
								pipelineLiteral(e.Value),
							}}},
						})
					}
				} else {
					stage = append(stage, bson.E{
						Key: e.Key,
						Value: bson.D{{Key: "$cond", Value: bson.A{
							isInsert,
							"$$REMOVE",
							pipelineLiteral(e.Value),
						}}},
					})
				}
			}
			for _, e := range incDoc {
				addExpr := bson.D{{Key: "$add", Value: bson.A{bson.D{{Key: "$ifNull", Value: bson.A{"$" + e.Key, int32(0)}}}, e.Value}}}
				if initVal, hasInit := rowMap[e.Key]; hasInit {
					stage = append(stage, bson.E{
						Key: e.Key,
						Value: bson.D{{Key: "$cond", Value: bson.A{
							isInsert,
							pipelineLiteral(initVal),
							addExpr,
						}}},
					})
				} else {
					stage = append(stage, bson.E{
						Key: e.Key,
						Value: bson.D{{Key: "$cond", Value: bson.A{
							isInsert,
							"$$REMOVE",
							addExpr,
						}}},
					})
				}
			}
			ops = append(ops, UpsertOp{
				Filter: filter,
				Update: bson.A{bson.D{{Key: "$set", Value: stage}}},
			})
			continue
		}

		var setOnInsert bson.D
		for _, col := range stmt.Columns {
			if targetSet[col] || hasPathOverlap(col, updatedFields) {
				continue
			}
			setOnInsert = append(setOnInsert, bson.E{Key: col, Value: rowMap[col]})
		}
		updateDoc := bson.D{}
		if len(setDoc) > 0 {
			updateDoc = append(updateDoc, bson.E{Key: "$set", Value: setDoc})
		}
		if len(incDoc) > 0 {
			updateDoc = append(updateDoc, bson.E{Key: "$inc", Value: incDoc})
		}
		if len(setOnInsert) > 0 {
			updateDoc = append(updateDoc, bson.E{Key: "$setOnInsert", Value: setOnInsert})
		}
		ops = append(ops, UpsertOp{Filter: filter, Update: updateDoc})
	}

	return &Plan{
		Kind:       PlanUpsert,
		Collection: stmt.Collection,
		UpsertOps:  ops,
		Warnings:   c.warnings,
	}, nil
}

func upsertIsInsertExpr(targetCols []string, targetSet map[string]bool) bson.D {
	if !targetSet["_id"] {
		return bson.D{{Key: "$eq", Value: bson.A{bson.D{{Key: "$type", Value: "$_id"}}, "missing"}}}
	}
	topKeys := make(map[string]bool, len(targetCols))
	for _, col := range targetCols {
		if dot := strings.IndexByte(col, '.'); dot > 0 {
			topKeys[col[:dot]] = true
		} else {
			topKeys[col] = true
		}
	}
	return bson.D{{
		Key: "$eq",
		Value: bson.A{
			bson.D{{Key: "$size", Value: bson.D{{Key: "$objectToArray", Value: "$$ROOT"}}}},
			int32(len(topKeys)),
		},
	}}
}

func valuesEqual(a, b any) bool {
	if a == nil && b == nil {
		return true
	}
	if a == nil || b == nil {
		return false
	}
	if matched, ok := evalConstCompare("=", a, b); ok {
		return matched
	}
	return a == b
}

func extractExcludedField(name string) (string, bool) {
	if len(name) > 9 && strings.EqualFold(name[:9], "EXCLUDED.") {
		return name[9:], true
	}
	return "", false
}

func hasPathOverlap(path string, fields map[string]bool) bool {
	if fields[path] {
		return true
	}
	for f := range fields {
		if strings.HasPrefix(path, f+".") || strings.HasPrefix(f, path+".") {
			return true
		}
	}
	return false
}

func pipelineLiteral(v any) any {
	if s, ok := v.(string); ok && strings.HasPrefix(s, "$") {
		return bson.D{{Key: "$literal", Value: s}}
	}
	return v
}

func setNestedField(doc bson.D, path string, val any) bson.D {
	parts := strings.Split(path, ".")
	if len(parts) == 1 {
		for i := range doc {
			if doc[i].Key == path {
				doc[i].Value = val
				return doc
			}
		}
		return append(doc, bson.E{Key: path, Value: val})
	}
	head, rest := parts[0], strings.Join(parts[1:], ".")
	for i := range doc {
		if doc[i].Key == head {
			sub, _ := doc[i].Value.(bson.D)
			doc[i].Value = setNestedField(sub, rest, val)
			return doc
		}
	}
	return append(doc, bson.E{Key: head, Value: setNestedField(bson.D{}, rest, val)})
}

func compileUpdate(stmt *UpdateStmt) (*Plan, error) {
	if stmt.Where == nil {
		return nil, fmt.Errorf("refusing to execute UPDATE without WHERE clause (add WHERE 1 = 1 to update all documents)")
	}
	c := &compiler{baseAliases: map[string]bool{stmt.Collection: true}}
	filter, err := c.compileFilter(stmt.Where, c.resolveField)
	if err != nil {
		return nil, err
	}

	var setDoc, incDoc bson.D
	seenFields := make(map[string]bool, len(stmt.Assignments))
	for _, a := range stmt.Assignments {
		field := c.resolveField(a.Field)
		if seenFields[field] {
			return nil, fmt.Errorf("duplicate column %q in UPDATE SET", field)
		}
		seenFields[field] = true
		switch val := a.Value.(type) {
		case *LiteralExpr:
			setDoc = append(setDoc, bson.E{Key: field, Value: val.Value})
		case *ArithExpr:
			lhs, ok1 := val.Left.(*IdentExpr)
			rhs, ok2 := val.Right.(*LiteralExpr)
			if !ok1 || !ok2 || c.resolveField(lhs.Name) != field || (val.Op != "+" && val.Op != "-") {
				return nil, fmt.Errorf("UPDATE arithmetic for %q only supports '%s = %s +/- <number>'", field, field, field)
			}
			delta, err := signedNumber(rhs.Value, val.Op == "-")
			if err != nil {
				return nil, fmt.Errorf("UPDATE %q: %w", field, err)
			}
			incDoc = append(incDoc, bson.E{Key: field, Value: delta})
		default:
			return nil, fmt.Errorf("unsupported UPDATE SET expression for %q", field)
		}
	}

	updateDoc := bson.D{}
	if len(setDoc) > 0 {
		updateDoc = append(updateDoc, bson.E{Key: "$set", Value: setDoc})
	}
	if len(incDoc) > 0 {
		updateDoc = append(updateDoc, bson.E{Key: "$inc", Value: incDoc})
	}
	if len(updateDoc) == 0 {
		return nil, fmt.Errorf("UPDATE requires at least one SET assignment")
	}

	return &Plan{
		Kind:       PlanUpdate,
		Collection: stmt.Collection,
		Filter:     filter,
		Update:     updateDoc,
		Warnings:   c.warnings,
	}, nil
}

func signedNumber(v any, negate bool) (any, error) {
	switch n := v.(type) {
	case int64:
		if negate {
			return -n, nil
		}
		return n, nil
	case float64:
		if negate {
			return -n, nil
		}
		return n, nil
	default:
		return nil, fmt.Errorf("increment operand must be a number")
	}
}

func compileDelete(stmt *DeleteStmt) (*Plan, error) {
	if stmt.Where == nil {
		return nil, fmt.Errorf("refusing to execute DELETE without WHERE clause (add WHERE 1 = 1 to delete all documents)")
	}
	c := &compiler{baseAliases: map[string]bool{stmt.Collection: true}}
	filter, err := c.compileFilter(stmt.Where, c.resolveField)
	if err != nil {
		return nil, err
	}
	return &Plan{
		Kind:       PlanDelete,
		Collection: stmt.Collection,
		Filter:     filter,
		Warnings:   c.warnings,
	}, nil
}

// FormatExplain renders the compiled plan as a copy-pasteable mongosh command.
func (p *Plan) FormatExplain() string {
	switch p.Kind {
	case PlanFind:
		var sb strings.Builder
		filterJSON := mustExtJSON(p.Filter)
		sb.WriteString(fmt.Sprintf("db.%s.find(%s", p.Collection, filterJSON))
		if len(p.Projection) > 0 {
			sb.WriteString(", " + mustExtJSON(p.Projection))
		}
		sb.WriteString(")")
		if len(p.Sort) > 0 {
			sb.WriteString(".sort(" + mustExtJSON(p.Sort) + ")")
		}
		if p.Skip != nil {
			sb.WriteString(fmt.Sprintf(".skip(%d)", *p.Skip))
		}
		if p.Limit != nil && *p.Limit > 0 {
			sb.WriteString(fmt.Sprintf(".limit(%d)", *p.Limit))
		}
		if p.Limit != nil && *p.Limit == 0 {
			sb.WriteString(" // LIMIT 0: short-circuited to 0 rows")
		}
		return sb.String()

	case PlanInsert:
		if len(p.Documents) == 1 {
			return fmt.Sprintf("db.%s.insertOne(%s)", p.Collection, mustExtJSON(p.Documents[0]))
		}
		var sb strings.Builder
		sb.WriteString(fmt.Sprintf("db.%s.insertMany([\n", p.Collection))
		for i, doc := range p.Documents {
			sb.WriteString("  " + mustExtJSON(doc))
			if i < len(p.Documents)-1 {
				sb.WriteByte(',')
			}
			sb.WriteByte('\n')
		}
		sb.WriteString("])")
		return sb.String()

	case PlanUpsert:
		if len(p.UpsertOps) == 1 {
			op := p.UpsertOps[0]
			return fmt.Sprintf("db.%s.updateOne(%s, %s, {\"upsert\":true})", p.Collection, mustExtJSON(op.Filter), mustExtJSONUpdate(op.Update))
		}
		var sb strings.Builder
		sb.WriteString(fmt.Sprintf("db.%s.bulkWrite([\n", p.Collection))
		for i, op := range p.UpsertOps {
			sb.WriteString(fmt.Sprintf("  {\"updateOne\":{\"filter\":%s,\"update\":%s,\"upsert\":true}}", mustExtJSON(op.Filter), mustExtJSONUpdate(op.Update)))
			if i < len(p.UpsertOps)-1 {
				sb.WriteByte(',')
			}
			sb.WriteByte('\n')
		}
		sb.WriteString("])")
		return sb.String()

	case PlanUpdate:
		return fmt.Sprintf("db.%s.updateMany(%s, %s)", p.Collection, mustExtJSON(p.Filter), mustExtJSON(p.Update))

	case PlanDelete:
		return fmt.Sprintf("db.%s.deleteMany(%s)", p.Collection, mustExtJSON(p.Filter))

	default:
		var sb strings.Builder
		sb.WriteString(fmt.Sprintf("db.%s.aggregate([\n", p.Collection))
		for i, stage := range p.Pipeline {
			b, err := bson.MarshalExtJSONIndent(stage, false, false, "  ", "  ")
			if err != nil {
				sb.WriteString("  " + fmt.Sprintf("%v", stage))
			} else {
				sb.WriteString("  ")
				sb.Write(b)
			}
			if i < len(p.Pipeline)-1 {
				sb.WriteByte(',')
			}
			sb.WriteByte('\n')
		}
		sb.WriteString("])")
		if p.Limit != nil && *p.Limit == 0 {
			sb.WriteString(" // LIMIT 0: short-circuited to 0 rows")
		}
		return sb.String()
	}
}

func mustExtJSONUpdate(u any) string {
	switch v := u.(type) {
	case bson.D:
		return mustExtJSON(v)
	case bson.A:
		parts := make([]string, 0, len(v))
		for _, elem := range v {
			if d, ok := elem.(bson.D); ok {
				parts = append(parts, mustExtJSON(d))
			} else {
				parts = append(parts, fmt.Sprintf("%v", elem))
			}
		}
		return "[" + strings.Join(parts, ",") + "]"
	default:
		return fmt.Sprintf("%v", u)
	}
}

func mustExtJSON(doc bson.D) string {
	if len(doc) == 0 {
		return "{}"
	}
	b, err := bson.MarshalExtJSON(doc, false, false)
	if err != nil {
		return fmt.Sprintf("%v", doc)
	}
	return string(b)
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

func (c *compiler) checkCorrelatedRefs(outerAliases map[string]bool) error {
	checkIdent := func(name string) error {
		if dot := strings.IndexByte(name, '.'); dot > 0 {
			prefix := name[:dot]
			if !c.baseAliases[prefix] && !c.unnestTableAliases[prefix] {
				if _, isJoin := c.joinAliases[prefix]; !isJoin && outerAliases[prefix] {
					return fmt.Errorf("correlated subquery referencing outer alias %q is not supported", prefix)
				}
			}
		}
		return nil
	}
	var walk func(e Expr) error
	walk = func(e Expr) error {
		if e == nil {
			return nil
		}
		switch node := e.(type) {
		case *IdentExpr:
			return checkIdent(node.Name)
		case *FuncExpr:
			for _, a := range funcArgs(node) {
				if err := walk(a); err != nil {
					return err
				}
			}
		case *CaseExpr:
			if err := walk(node.Operand); err != nil {
				return err
			}
			for _, w := range node.Whens {
				if err := walk(w.Cond); err != nil {
					return err
				}
				if err := walk(w.Then); err != nil {
					return err
				}
			}
			return walk(node.Else)
		case *ArithExpr:
			if err := walk(node.Left); err != nil {
				return err
			}
			return walk(node.Right)
		case *BinaryExpr:
			if err := walk(node.Left); err != nil {
				return err
			}
			return walk(node.Right)
		case *UnaryExpr:
			return walk(node.Expr)
		case *InExpr:
			if err := walk(node.Expr); err != nil {
				return err
			}
			for _, v := range node.Values {
				if err := walk(v); err != nil {
					return err
				}
			}
		case *InSubqueryExpr:
			return walk(node.Expr)
		case *BetweenExpr:
			if err := walk(node.Expr); err != nil {
				return err
			}
			if err := walk(node.Low); err != nil {
				return err
			}
			return walk(node.High)
		case *IsNullExpr:
			return walk(node.Expr)
		}
		return nil
	}
	for _, col := range c.stmt.Columns {
		if err := walk(col.Expr); err != nil {
			return err
		}
	}
	for _, j := range c.stmt.Joins {
		if j.Unnest != nil {
			if err := walk(j.Unnest.Expr); err != nil {
				return err
			}
		} else {
			if err := checkIdent(j.LeftField); err != nil {
				return err
			}
			if err := checkIdent(j.RightField); err != nil {
				return err
			}
		}
	}
	if err := walk(c.stmt.Where); err != nil {
		return err
	}
	for _, g := range c.stmt.GroupBy {
		if err := walk(g); err != nil {
			return err
		}
	}
	if err := walk(c.stmt.Having); err != nil {
		return err
	}
	for _, o := range c.stmt.OrderBy {
		if err := walk(o.Expr); err != nil {
			return err
		}
	}
	return nil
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

func (c *compiler) needsPipeline() bool {
	if c.stmt.From.Subquery != nil || c.ctes[c.stmt.From.Name] != nil {
		return true
	}
	if len(c.stmt.Joins) > 0 || len(c.stmt.GroupBy) > 0 || c.stmt.Having != nil || c.stmt.Distinct {
		return true
	}
	if containsSubquery(c.stmt.Where) {
		return true
	}
	for _, col := range c.stmt.Columns {
		if col.Star {
			continue
		}
		id, ok := col.Expr.(*IdentExpr)
		if !ok {
			return true
		}
		if col.Alias != "" && col.Alias != c.resolveField(id.Name) {
			return true
		}
	}
	for _, ord := range c.stmt.OrderBy {
		if _, ok := ord.Expr.(*IdentExpr); !ok {
			return true
		}
	}
	return false
}

func containsSubquery(e Expr) bool {
	if e == nil {
		return false
	}
	switch node := e.(type) {
	case *InSubqueryExpr:
		return true
	case *BinaryExpr:
		return containsSubquery(node.Left) || containsSubquery(node.Right)
	case *UnaryExpr:
		return containsSubquery(node.Expr)
	}
	return false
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

func (c *compiler) compileFind() (*Plan, error) {
	plan := &Plan{
		Kind:       PlanFind,
		Collection: c.stmt.From.Name,
		Filter:     bson.D{},
		Skip:       c.stmt.Offset,
		Limit:      c.stmt.Limit,
	}

	if c.stmt.Where != nil {
		filter, err := c.compileFilter(c.stmt.Where, c.resolveField)
		if err != nil {
			return nil, err
		}
		plan.Filter = filter
	}

	hasStar := false
	explicitID := false
	seenCols := make(map[string]bool, len(c.stmt.Columns))
	for _, col := range c.stmt.Columns {
		if col.Star {
			hasStar = true
			break
		}
		id, ok := col.Expr.(*IdentExpr)
		if !ok {
			return nil, fmt.Errorf("unsupported expression in SELECT list")
		}
		field := c.resolveField(id.Name)
		if seenCols[field] {
			return nil, fmt.Errorf("duplicate output column or alias %q in SELECT", field)
		}
		seenCols[field] = true
		if field == "_id" {
			explicitID = true
		}
		plan.Projection = append(plan.Projection, bson.E{Key: field, Value: int32(1)})
		plan.Columns = append(plan.Columns, field)
	}
	if !hasStar && !explicitID && len(plan.Projection) > 0 {
		plan.Projection = append(bson.D{{Key: "_id", Value: int32(0)}}, plan.Projection...)
	}

	for _, ord := range c.stmt.OrderBy {
		id, ok := ord.Expr.(*IdentExpr)
		if !ok {
			return nil, fmt.Errorf("ORDER BY requires a column name")
		}
		dir := int32(1)
		if ord.Desc {
			dir = -1
		}
		plan.Sort = append(plan.Sort, bson.E{Key: c.resolveField(id.Name), Value: dir})
	}

	plan.Warnings = c.warnings
	return plan, nil
}

type aggSpec struct {
	key      string
	field    string
	fn       *FuncExpr
	distinct bool
}

func (c *compiler) compileAggregate() (*Plan, error) {
	plan := &Plan{
		Kind:       PlanAggregate,
		Collection: c.stmt.From.Name,
		Skip:       c.stmt.Offset,
		Limit:      c.stmt.Limit,
	}

	// 0. Derived table or CTE in FROM -> prepend inner pipeline
	if c.stmt.From.Subquery != nil {
		sub, err := compileToSubquery(c.stmt.From.Subquery, compileScope{ctes: c.ctes, pendingCTEs: c.pendingCTEs, outerAliases: c.outerAliases})
		if err != nil {
			return nil, fmt.Errorf("FROM subquery: %w", err)
		}
		plan.Collection = sub.Collection
		plan.Pipeline = append(plan.Pipeline, sub.Pipeline...)
		c.warnings = append(c.warnings, sub.Warnings...)
	} else if cte, ok := c.ctes[c.stmt.From.Name]; ok {
		plan.Collection = cte.Collection
		plan.Pipeline = append(plan.Pipeline, clonePipeline(cte.Pipeline)...)
	}

	// 1. JOINs ($lookup + $unwind) & UNNESTs ($addFields + $unwind) in FROM-clause order
	joinSubIdx := 0
	for _, j := range c.stmt.Joins {
		if j.Unnest != nil {
			u := j.Unnest
			needAddField := true
			if id, ok := u.Expr.(*IdentExpr); ok && c.resolveField(id.Name) == u.Alias {
				needAddField = false
			}
			if needAddField {
				compiledExpr, err := c.compileAggExpr(u.Expr, c.resolveField)
				if err != nil {
					return nil, fmt.Errorf("UNNEST: %w", err)
				}
				plan.Pipeline = append(plan.Pipeline, bson.D{{
					Key:   "$addFields",
					Value: bson.D{{Key: u.Alias, Value: compiledExpr}},
				}})
			}
			unwindDoc := bson.D{
				{Key: "path", Value: "$" + u.Alias},
				{Key: "preserveNullAndEmptyArrays", Value: j.Type == JoinLeft},
			}
			if u.OrdinalityAlias != "" {
				unwindDoc = append(unwindDoc, bson.E{Key: "includeArrayIndex", Value: u.OrdinalityAlias})
			}
			plan.Pipeline = append(plan.Pipeline, bson.D{{Key: "$unwind", Value: unwindDoc}})
			if u.OrdinalityAlias != "" && u.OrdinalityOneBased {
				ordRef := "$" + u.OrdinalityAlias
				plan.Pipeline = append(plan.Pipeline, bson.D{{
					Key: "$addFields",
					Value: bson.D{{
						Key: u.OrdinalityAlias,
						Value: bson.D{{
							Key: "$cond",
							Value: bson.A{
								bson.D{{Key: "$eq", Value: bson.A{bson.D{{Key: "$ifNull", Value: bson.A{ordRef, nil}}}, nil}}},
								nil,
								bson.D{{Key: "$add", Value: bson.A{ordRef, int32(1)}}},
							},
						}},
					}},
				}})
			}
			continue
		}
		joinAlias := j.Table.EffectiveName()
		localField, foreignField, err := c.resolveJoinFields(j, joinAlias)
		if err != nil {
			return nil, err
		}
		var joinSub *compiledSubquery
		if j.Table.Subquery != nil {
			joinSub, err = compileToSubquery(j.Table.Subquery, compileScope{ctes: c.ctes, pendingCTEs: c.pendingCTEs, outerAliases: c.allVisibleAliases()})
			if err != nil {
				return nil, fmt.Errorf("JOIN subquery: %w", err)
			}
			c.warnings = append(c.warnings, joinSub.Warnings...)
		} else if cte, ok := c.ctes[j.Table.Name]; ok {
			joinSub = cte
		}
		if joinSub != nil {
			letVar := fmt.Sprintf("mgJoin%d", joinSubIdx)
			joinSubIdx++
			lookupPipe := clonePipeline(joinSub.Pipeline)
			lookupPipe = append(lookupPipe, bson.D{{
				Key: "$match",
				Value: bson.D{{
					Key: "$expr",
					Value: bson.D{{
						Key: "$and",
						Value: bson.A{
							bson.D{{Key: "$ne", Value: bson.A{bson.D{{Key: "$type", Value: "$$" + letVar}}, "missing"}}},
							bson.D{{Key: "$ne", Value: bson.A{"$$" + letVar, nil}}},
							bson.D{{Key: "$eq", Value: bson.A{"$" + foreignField, "$$" + letVar}}},
						},
					}},
				}},
			}})
			plan.Pipeline = append(plan.Pipeline, bson.D{{
				Key: "$lookup",
				Value: bson.D{
					{Key: "from", Value: joinSub.Collection},
					{Key: "let", Value: bson.D{{Key: letVar, Value: "$" + localField}}},
					{Key: "pipeline", Value: lookupPipe},
					{Key: "as", Value: joinAlias},
				},
			}})
		} else {
			plan.Pipeline = append(plan.Pipeline, bson.D{{
				Key: "$lookup",
				Value: bson.D{
					{Key: "from", Value: j.Table.Name},
					{Key: "localField", Value: localField},
					{Key: "foreignField", Value: foreignField},
					{Key: "as", Value: joinAlias},
				},
			}})
		}
		plan.Pipeline = append(plan.Pipeline, bson.D{{
			Key: "$unwind",
			Value: bson.D{
				{Key: "path", Value: "$" + joinAlias},
				{Key: "preserveNullAndEmptyArrays", Value: j.Type == JoinLeft},
			},
		}})
	}

	// 2. Hoist WHERE IN (SELECT ...) subqueries into $lookup stages, then emit $match
	if c.stmt.Where != nil {
		if err := c.hoistWhereSubqueries(c.stmt.Where, plan); err != nil {
			return nil, err
		}
		filter, err := c.compileFilter(c.stmt.Where, c.resolveField)
		if err != nil {
			return nil, err
		}
		plan.Pipeline = append(plan.Pipeline, bson.D{{Key: "$match", Value: filter}})
	}

	isGrouped := len(c.stmt.GroupBy) > 0 || c.stmt.Having != nil || c.hasAggregates()

	if isGrouped {
		if err := c.appendGroupStages(plan); err != nil {
			return nil, err
		}
	} else {
		if err := c.appendNonGroupStages(plan); err != nil {
			return nil, err
		}
	}

	if c.stmt.Offset != nil {
		plan.Pipeline = append(plan.Pipeline, bson.D{{Key: "$skip", Value: *c.stmt.Offset}})
	}
	if c.stmt.Limit != nil && *c.stmt.Limit > 0 {
		plan.Pipeline = append(plan.Pipeline, bson.D{{Key: "$limit", Value: *c.stmt.Limit}})
	}

	plan.Warnings = c.warnings
	return plan, nil
}

func (c *compiler) hoistWhereSubqueries(e Expr, plan *Plan) error {
	if e == nil {
		return nil
	}
	switch node := e.(type) {
	case *BinaryExpr:
		if err := c.hoistWhereSubqueries(node.Left, plan); err != nil {
			return err
		}
		return c.hoistWhereSubqueries(node.Right, plan)
	case *UnaryExpr:
		return c.hoistWhereSubqueries(node.Expr, plan)
	case *InSubqueryExpr:
		sub, err := compileToSubquery(node.Subquery, compileScope{ctes: c.ctes, pendingCTEs: c.pendingCTEs, outerAliases: c.allVisibleAliases()})
		if err != nil {
			return fmt.Errorf("IN subquery: %w", err)
		}
		if sub.HasStar || len(sub.Columns) != 1 {
			return fmt.Errorf("IN subquery must return exactly 1 column")
		}
		lhsExpr, err := c.compileAggExpr(node.Expr, c.resolveField)
		if err != nil {
			return fmt.Errorf("IN subquery LHS: %w", err)
		}
		idx := len(c.subqueryFields)
		tmpField := fmt.Sprintf("__sub_%d", idx)
		letVar := fmt.Sprintf("mgIn%d", idx)
		lookupPipe := clonePipeline(sub.Pipeline)
		lookupPipe = append(lookupPipe,
			bson.D{{
				Key: "$match",
				Value: bson.D{{
					Key: "$expr",
					Value: bson.D{{
						Key: "$and",
						Value: bson.A{
							bson.D{{Key: "$ne", Value: bson.A{bson.D{{Key: "$type", Value: "$$" + letVar}}, "missing"}}},
							bson.D{{Key: "$ne", Value: bson.A{"$$" + letVar, nil}}},
							bson.D{{Key: "$eq", Value: bson.A{"$" + sub.Columns[0], "$$" + letVar}}},
						},
					}},
				}},
			}},
			bson.D{{Key: "$limit", Value: int64(1)}},
		)
		plan.Pipeline = append(plan.Pipeline, bson.D{{
			Key: "$lookup",
			Value: bson.D{
				{Key: "from", Value: sub.Collection},
				{Key: "let", Value: bson.D{{Key: letVar, Value: lhsExpr}}},
				{Key: "pipeline", Value: lookupPipe},
				{Key: "as", Value: tmpField},
			},
		}})
		c.subqueryLookup[node] = tmpField
		c.subqueryFields = append(c.subqueryFields, tmpField)
		c.warnings = append(c.warnings, sub.Warnings...)
	}
	return nil
}

func (c *compiler) resolveJoinFields(j JoinClause, joinAlias string) (localField, foreignField string, err error) {
	isJoinSide := func(f string) (string, bool) {
		if dot := strings.IndexByte(f, '.'); dot > 0 {
			prefix := f[:dot]
			if prefix == joinAlias || (j.Table.Name != "" && prefix == j.Table.Name) {
				return f[dot+1:], true
			}
		}
		return "", false
	}

	if stripped, ok := isJoinSide(j.RightField); ok {
		return c.resolveField(j.LeftField), stripped, nil
	}
	if stripped, ok := isJoinSide(j.LeftField); ok {
		return c.resolveField(j.RightField), stripped, nil
	}
	return c.resolveField(j.LeftField), j.RightField, nil
}

func (c *compiler) hasAggregates() bool {
	for _, col := range c.stmt.Columns {
		if containsAggregate(col.Expr) {
			return true
		}
	}
	return false
}

func (c *compiler) appendGroupStages(plan *Plan) error {
	// Map SELECT aliases of non-aggregate expressions so GROUP BY <alias> works
	// (e.g. SELECT YEAR(createdAt) AS yr, COUNT(*) FROM orders GROUP BY yr).
	selectAliasExpr := make(map[string]Expr)
	for _, col := range c.stmt.Columns {
		if col.Alias != "" && !col.Star && !containsAggregate(col.Expr) {
			selectAliasExpr[col.Alias] = col.Expr
		}
	}

	groupKeyPath := make(map[string]string)
	var groupID any
	if len(c.stmt.GroupBy) == 0 {
		groupID = nil
	} else if len(c.stmt.GroupBy) == 1 {
		gExpr := c.stmt.GroupBy[0]
		if id, ok := gExpr.(*IdentExpr); ok {
			if aliased, exists := selectAliasExpr[id.Name]; exists {
				gExpr = aliased
			}
		}
		compiledKey, err := c.compileAggExpr(gExpr, c.resolveField)
		if err != nil {
			return fmt.Errorf("GROUP BY: %w", err)
		}
		groupID = compiledKey
		groupKeyPath[exprKey(gExpr, c.resolveField)] = "_id"
		if id, ok := c.stmt.GroupBy[0].(*IdentExpr); ok {
			groupKeyPath[exprKey(id, c.resolveField)] = "_id"
		}
	} else {
		idDoc := make(bson.D, 0, len(c.stmt.GroupBy))
		for i, rawExpr := range c.stmt.GroupBy {
			gExpr := rawExpr
			if id, ok := gExpr.(*IdentExpr); ok {
				if aliased, exists := selectAliasExpr[id.Name]; exists {
					gExpr = aliased
				}
			}
			compiledKey, err := c.compileAggExpr(gExpr, c.resolveField)
			if err != nil {
				return fmt.Errorf("GROUP BY: %w", err)
			}
			k := fmt.Sprintf("k%d", i)
			idDoc = append(idDoc, bson.E{Key: k, Value: compiledKey})
			groupKeyPath[exprKey(gExpr, c.resolveField)] = "_id." + k
			if id, ok := rawExpr.(*IdentExpr); ok {
				groupKeyPath[exprKey(id, c.resolveField)] = "_id." + k
			}
		}
		groupID = idDoc
	}

	aggBySig := make(map[string]*aggSpec)
	var aggList []*aggSpec
	aliasToGroupField := make(map[string]string)

	registerAgg := func(fn *FuncExpr, preferredName string) (*aggSpec, error) {
		sig := c.funcSignature(fn)
		if existing, ok := aggBySig[sig]; ok {
			return existing, nil
		}
		field := preferredName
		if field == "" {
			field = defaultFuncAlias(fn, c.resolveField)
		}
		for _, a := range aggList {
			if a.field == field {
				field = fmt.Sprintf("%s_%d", field, len(aggList))
				break
			}
		}
		spec := &aggSpec{
			key:      sig,
			field:    field,
			fn:       fn,
			distinct: fn.Distinct,
		}
		aggBySig[sig] = spec
		aggList = append(aggList, spec)
		return spec, nil
	}

	var walkForAggs func(e Expr, preferredName string) error
	walkForAggs = func(e Expr, preferredName string) error {
		switch node := e.(type) {
		case *FuncExpr:
			if isAggregateFunc(node.Name) {
				_, err := registerAgg(node, preferredName)
				return err
			}
			for _, a := range funcArgs(node) {
				if err := walkForAggs(a, ""); err != nil {
					return err
				}
			}
		case *CaseExpr:
			if node.Operand != nil {
				if err := walkForAggs(node.Operand, ""); err != nil {
					return err
				}
			}
			for _, w := range node.Whens {
				if err := walkForAggs(w.Cond, ""); err != nil {
					return err
				}
				if err := walkForAggs(w.Then, ""); err != nil {
					return err
				}
			}
			if node.Else != nil {
				return walkForAggs(node.Else, "")
			}
		case *ArithExpr:
			if err := walkForAggs(node.Left, ""); err != nil {
				return err
			}
			return walkForAggs(node.Right, "")
		case *BinaryExpr:
			if err := walkForAggs(node.Left, ""); err != nil {
				return err
			}
			return walkForAggs(node.Right, "")
		case *UnaryExpr:
			return walkForAggs(node.Expr, "")
		case *InExpr:
			if err := walkForAggs(node.Expr, ""); err != nil {
				return err
			}
			for _, v := range node.Values {
				if err := walkForAggs(v, ""); err != nil {
					return err
				}
			}
		case *BetweenExpr:
			if err := walkForAggs(node.Expr, ""); err != nil {
				return err
			}
			if err := walkForAggs(node.Low, ""); err != nil {
				return err
			}
			return walkForAggs(node.High, "")
		case *IsNullExpr:
			return walkForAggs(node.Expr, "")
		}
		return nil
	}

	for _, col := range c.stmt.Columns {
		if col.Star {
			continue
		}
		if fn, ok := col.Expr.(*FuncExpr); ok && isAggregateFunc(fn.Name) {
			spec, err := registerAgg(fn, col.Alias)
			if err != nil {
				return err
			}
			if col.Alias != "" {
				aliasToGroupField[col.Alias] = spec.field
			}
		} else {
			if err := walkForAggs(col.Expr, ""); err != nil {
				return err
			}
			if col.Alias != "" {
				if path, ok := groupKeyPath[exprKey(col.Expr, c.resolveField)]; ok {
					aliasToGroupField[col.Alias] = path
				}
			}
		}
	}

	if c.stmt.Having != nil {
		if err := walkForAggs(c.stmt.Having, ""); err != nil {
			return err
		}
	}
	for _, ord := range c.stmt.OrderBy {
		if err := walkForAggs(ord.Expr, ""); err != nil {
			return err
		}
	}

	groupStage := bson.D{{Key: "_id", Value: groupID}}
	var distinctSpecs []*aggSpec
	for _, spec := range aggList {
		acc, err := c.buildAccumulator(spec.fn)
		if err != nil {
			return err
		}
		groupStage = append(groupStage, bson.E{Key: spec.field, Value: acc})
		if spec.distinct {
			distinctSpecs = append(distinctSpecs, spec)
		}
	}
	plan.Pipeline = append(plan.Pipeline, bson.D{{Key: "$group", Value: groupStage}})

	if len(distinctSpecs) > 0 {
		addFields := bson.D{}
		for _, spec := range distinctSpecs {
			nonNull := bson.D{{
				Key: "$filter",
				Value: bson.D{
					{Key: "input", Value: "$" + spec.field},
					{Key: "cond", Value: bson.D{{Key: "$ne", Value: bson.A{"$$this", nil}}}},
				},
			}}
			var expr any
			switch spec.fn.Name {
			case "COUNT":
				expr = bson.D{{Key: "$size", Value: nonNull}}
			case "SUM":
				expr = bson.D{{
					Key: "$cond",
					Value: bson.A{
						bson.D{{Key: "$eq", Value: bson.A{bson.D{{Key: "$size", Value: nonNull}}, int32(0)}}},
						nil,
						bson.D{{Key: "$sum", Value: nonNull}},
					},
				}}
			case "AVG":
				expr = bson.D{{Key: "$avg", Value: nonNull}}
			case "MIN":
				expr = bson.D{{Key: "$min", Value: nonNull}}
			case "MAX":
				expr = bson.D{{Key: "$max", Value: nonNull}}
			default:
				return fmt.Errorf("unsupported DISTINCT aggregate %q", spec.fn.Name)
			}
			addFields = append(addFields, bson.E{Key: spec.field, Value: expr})
		}
		plan.Pipeline = append(plan.Pipeline, bson.D{{Key: "$addFields", Value: addFields}})
	}

	groupHook := func(e Expr) (any, bool, error) {
		if path, ok := groupKeyPath[exprKey(e, c.resolveField)]; ok {
			return "$" + path, true, nil
		}
		if fn, ok := e.(*FuncExpr); ok && isAggregateFunc(fn.Name) {
			if spec, ok := aggBySig[c.funcSignature(fn)]; ok {
				return "$" + spec.field, true, nil
			}
		}
		if id, ok := e.(*IdentExpr); ok {
			if mapped, ok := aliasToGroupField[id.Name]; ok {
				return "$" + mapped, true, nil
			}
			return nil, true, fmt.Errorf("column %q must appear in GROUP BY or be used in an aggregate function", id.Name)
		}
		return nil, false, nil
	}

	if c.stmt.Having != nil {
		resolveHaving := func(name string) string {
			if mapped, ok := aliasToGroupField[name]; ok {
				return mapped
			}
			if path, ok := groupKeyPath[exprKey(&IdentExpr{Name: name}, c.resolveField)]; ok {
				return path
			}
			return name
		}
		havingFilter, err := c.compileHavingFilterWithHook(c.stmt.Having, resolveHaving, aggBySig, groupHook)
		if err != nil {
			return err
		}
		plan.Pipeline = append(plan.Pipeline, bson.D{{Key: "$match", Value: havingFilter}})
	}

	// Sort BEFORE $project so ORDER BY can reference group keys or aggregates
	// that are omitted from the final SELECT list.
	if len(c.stmt.OrderBy) > 0 {
		sortDoc := bson.D{}
		var sortAddFields bson.D
		for i, ord := range c.stmt.OrderBy {
			dir := int32(1)
			if ord.Desc {
				dir = -1
			}
			if path, ok := groupKeyPath[exprKey(ord.Expr, c.resolveField)]; ok {
				sortDoc = append(sortDoc, bson.E{Key: path, Value: dir})
				continue
			}
			switch node := ord.Expr.(type) {
			case *FuncExpr:
				if isAggregateFunc(node.Name) {
					sig := c.funcSignature(node)
					if spec, ok := aggBySig[sig]; ok {
						sortDoc = append(sortDoc, bson.E{Key: spec.field, Value: dir})
						continue
					}
					return fmt.Errorf("unknown aggregate in ORDER BY")
				}
				compiled, err := c.compileAggExprWith(node, c.resolveField, groupHook)
				if err != nil {
					return err
				}
				tmp := fmt.Sprintf("__sort_%d", i)
				sortAddFields = append(sortAddFields, bson.E{Key: tmp, Value: compiled})
				sortDoc = append(sortDoc, bson.E{Key: tmp, Value: dir})
			case *IdentExpr:
				if mapped, ok := aliasToGroupField[node.Name]; ok {
					sortDoc = append(sortDoc, bson.E{Key: mapped, Value: dir})
				} else {
					sortDoc = append(sortDoc, bson.E{Key: c.resolveField(node.Name), Value: dir})
				}
			default:
				compiled, err := c.compileAggExprWith(node, c.resolveField, groupHook)
				if err != nil {
					return fmt.Errorf("unsupported expression in ORDER BY: %w", err)
				}
				tmp := fmt.Sprintf("__sort_%d", i)
				sortAddFields = append(sortAddFields, bson.E{Key: tmp, Value: compiled})
				sortDoc = append(sortDoc, bson.E{Key: tmp, Value: dir})
			}
		}
		if len(sortAddFields) > 0 {
			plan.Pipeline = append(plan.Pipeline, bson.D{{Key: "$addFields", Value: sortAddFields}})
		}
		plan.Pipeline = append(plan.Pipeline, bson.D{{Key: "$sort", Value: sortDoc}})
	}

	projectDoc := bson.D{}
	explicitID := false
	seenOut := make(map[string]bool, len(c.stmt.Columns))
	synthesizeEmpty := len(c.stmt.GroupBy) == 0
	if synthesizeEmpty && c.stmt.Having != nil {
		emptyVals := make(map[string]any, len(aggList))
		for _, spec := range aggList {
			if spec.fn.Name == "COUNT" {
				emptyVals[spec.field] = int64(0)
			} else {
				emptyVals[spec.field] = nil
			}
		}
		resolveHaving := func(name string) string {
			if mapped, ok := aliasToGroupField[name]; ok {
				return mapped
			}
			if path, ok := groupKeyPath[exprKey(&IdentExpr{Name: name}, c.resolveField)]; ok {
				return path
			}
			return name
		}
		synthesizeEmpty = c.evalEmptyHaving(c.stmt.Having, resolveHaving, aggBySig, emptyVals)
	}
	var emptyRow bson.D
	for i, col := range c.stmt.Columns {
		if col.Star {
			return fmt.Errorf("SELECT * cannot be combined with GROUP BY or aggregate functions")
		}
		compiledVal, err := c.compileAggExprWith(col.Expr, c.resolveField, groupHook)
		if err != nil {
			return err
		}
		outName := col.Alias
		if outName == "" {
			if fn, ok := col.Expr.(*FuncExpr); ok && isAggregateFunc(fn.Name) {
				outName = aggBySig[c.funcSignature(fn)].field
			} else {
				outName = defaultExprAlias(col.Expr, c.resolveField, i)
			}
		}
		if seenOut[outName] {
			return fmt.Errorf("duplicate output column or alias %q in SELECT", outName)
		}
		seenOut[outName] = true
		if outName == "_id" {
			explicitID = true
		}
		projectDoc = append(projectDoc, bson.E{Key: outName, Value: compiledVal})
		plan.Columns = append(plan.Columns, outName)
		if synthesizeEmpty {
			var emptyVal any
			if fn, ok := col.Expr.(*FuncExpr); ok && fn.Name == "COUNT" {
				emptyVal = int32(0)
			}
			emptyRow = append(emptyRow, bson.E{Key: outName, Value: emptyVal})
		}
	}
	if !explicitID {
		projectDoc = append(bson.D{{Key: "_id", Value: int32(0)}}, projectDoc...)
	}
	plan.Pipeline = append(plan.Pipeline, bson.D{{Key: "$project", Value: projectDoc}})
	if synthesizeEmpty && len(emptyRow) > 0 {
		plan.EmptyAggregateRow = emptyRow
	}

	return nil
}

func (c *compiler) appendNonGroupStages(plan *Plan) error {
	aliasMap := make(map[string]string)
	computedAliases := make(map[string]Expr)
	sourceToOut := make(map[string]string)
	seenOut := make(map[string]bool, len(c.stmt.Columns))
	hasStar := false
	explicitID := false
	projectDoc := bson.D{}
	starAddFields := bson.D{}

	for i, col := range c.stmt.Columns {
		if col.Star {
			hasStar = true
			continue
		}
		if id, ok := col.Expr.(*IdentExpr); ok {
			field := c.resolveField(id.Name)
			outName := col.Alias
			if outName == "" {
				outName = field
			}
			if seenOut[outName] {
				return fmt.Errorf("duplicate output column or alias %q in SELECT", outName)
			}
			seenOut[outName] = true
			if outName == "_id" {
				explicitID = true
			}
			aliasMap[outName] = field
			sourceToOut[field] = outName
			if outName == field {
				projectDoc = append(projectDoc, bson.E{Key: outName, Value: int32(1)})
			} else {
				projectDoc = append(projectDoc, bson.E{Key: outName, Value: "$" + field})
				starAddFields = append(starAddFields, bson.E{Key: outName, Value: "$" + field})
			}
			plan.Columns = append(plan.Columns, outName)
			continue
		}

		compiledVal, err := c.compileAggExpr(col.Expr, c.resolveField)
		if err != nil {
			return err
		}
		outName := col.Alias
		if outName == "" {
			outName = defaultExprAlias(col.Expr, c.resolveField, i)
		}
		if seenOut[outName] {
			return fmt.Errorf("duplicate output column or alias %q in SELECT", outName)
		}
		seenOut[outName] = true
		if outName == "_id" {
			explicitID = true
		}
		computedAliases[outName] = col.Expr
		projectDoc = append(projectDoc, bson.E{Key: outName, Value: compiledVal})
		starAddFields = append(starAddFields, bson.E{Key: outName, Value: compiledVal})
		plan.Columns = append(plan.Columns, outName)
	}

	if c.stmt.Distinct {
		if hasStar || len(plan.Columns) == 0 {
			return fmt.Errorf("SELECT DISTINCT requires explicit column names")
		}
		idDoc := bson.D{}
		distinctProj := bson.D{{Key: "_id", Value: int32(0)}}
		for i, col := range c.stmt.Columns {
			compiledVal, err := c.compileAggExpr(col.Expr, c.resolveField)
			if err != nil {
				return err
			}
			outName := plan.Columns[i]
			k := fmt.Sprintf("k%d", i)
			idDoc = append(idDoc, bson.E{Key: k, Value: compiledVal})
			distinctProj = append(distinctProj, bson.E{Key: outName, Value: "$_id." + k})
		}
		plan.Pipeline = append(plan.Pipeline,
			bson.D{{Key: "$group", Value: bson.D{{Key: "_id", Value: idDoc}}}},
			bson.D{{Key: "$project", Value: distinctProj}},
		)
		if len(c.stmt.OrderBy) > 0 {
			sortDoc := bson.D{}
			for _, ord := range c.stmt.OrderBy {
				id, ok := ord.Expr.(*IdentExpr)
				if !ok {
					return fmt.Errorf("ORDER BY on SELECT DISTINCT requires a column or alias name")
				}
				dir := int32(1)
				if ord.Desc {
					dir = -1
				}
				sortKey := id.Name
				if !seenOut[id.Name] {
					if outName, ok := sourceToOut[c.resolveField(id.Name)]; ok {
						sortKey = outName
					}
				}
				sortDoc = append(sortDoc, bson.E{Key: sortKey, Value: dir})
			}
			plan.Pipeline = append(plan.Pipeline, bson.D{{Key: "$sort", Value: sortDoc}})
		}
		return nil
	}

	if len(c.stmt.OrderBy) > 0 {
		orderByHook := func(e Expr) (any, bool, error) {
			id, ok := e.(*IdentExpr)
			if !ok {
				return nil, false, nil
			}
			if compExpr, isComp := computedAliases[id.Name]; isComp {
				val, err := c.compileAggExpr(compExpr, c.resolveField)
				return val, true, err
			}
			if orig, isAlias := aliasMap[id.Name]; isAlias {
				return "$" + orig, true, nil
			}
			return nil, false, nil
		}

		sortDoc := bson.D{}
		var sortAddFields bson.D
		var sortTmpKeys bson.A
		for i, ord := range c.stmt.OrderBy {
			dir := int32(1)
			if ord.Desc {
				dir = -1
			}
			if id, ok := ord.Expr.(*IdentExpr); ok {
				if compExpr, isComp := computedAliases[id.Name]; isComp {
					compiled, err := c.compileAggExpr(compExpr, c.resolveField)
					if err != nil {
						return err
					}
					tmp := fmt.Sprintf("__sort_%d", i)
					sortAddFields = append(sortAddFields, bson.E{Key: tmp, Value: compiled})
					sortTmpKeys = append(sortTmpKeys, tmp)
					sortDoc = append(sortDoc, bson.E{Key: tmp, Value: dir})
					continue
				}
				field := c.resolveField(id.Name)
				if orig, ok := aliasMap[id.Name]; ok {
					field = orig
				}
				sortDoc = append(sortDoc, bson.E{Key: field, Value: dir})
				continue
			}
			compiled, err := c.compileAggExprWith(ord.Expr, c.resolveField, orderByHook)
			if err != nil {
				return err
			}
			tmp := fmt.Sprintf("__sort_%d", i)
			sortAddFields = append(sortAddFields, bson.E{Key: tmp, Value: compiled})
			sortTmpKeys = append(sortTmpKeys, tmp)
			sortDoc = append(sortDoc, bson.E{Key: tmp, Value: dir})
		}
		if len(sortAddFields) > 0 {
			plan.Pipeline = append(plan.Pipeline, bson.D{{Key: "$addFields", Value: sortAddFields}})
		}
		plan.Pipeline = append(plan.Pipeline, bson.D{{Key: "$sort", Value: sortDoc}})
		if hasStar && len(sortTmpKeys) > 0 {
			plan.Pipeline = append(plan.Pipeline, bson.D{{Key: "$unset", Value: sortTmpKeys}})
		}
	}

	if hasStar {
		plan.Columns = nil
		if len(starAddFields) > 0 {
			plan.Pipeline = append(plan.Pipeline, bson.D{{Key: "$addFields", Value: starAddFields}})
		}
		if len(c.subqueryFields) > 0 {
			plan.Pipeline = append(plan.Pipeline, bson.D{{Key: "$unset", Value: c.subqueryFields}})
		}
	} else if len(projectDoc) > 0 {
		if !explicitID {
			projectDoc = append(bson.D{{Key: "_id", Value: int32(0)}}, projectDoc...)
		}
		plan.Pipeline = append(plan.Pipeline, bson.D{{Key: "$project", Value: projectDoc}})
	}

	return nil
}

func (c *compiler) funcSignature(fn *FuncExpr) string {
	return exprKey(fn, c.resolveField)
}

func defaultFuncAlias(fn *FuncExpr, resolve func(string) string) string {
	lower := strings.ToLower(fn.Name)
	if fn.Star {
		return lower
	}
	args := funcArgs(fn)
	if len(args) > 0 {
		if id, ok := args[0].(*IdentExpr); ok {
			clean := strings.ReplaceAll(resolve(id.Name), ".", "_")
			if fn.Distinct {
				return fmt.Sprintf("%s_distinct_%s", lower, clean)
			}
			return fmt.Sprintf("%s_%s", lower, clean)
		}
	}
	return lower
}

func (c *compiler) buildAccumulator(fn *FuncExpr) (bson.D, error) {
	args := funcArgs(fn)
	switch fn.Name {
	case "COUNT":
		if fn.Star {
			return bson.D{{Key: "$sum", Value: int32(1)}}, nil
		}
		if len(args) != 1 {
			return nil, fmt.Errorf("COUNT() requires * or 1 argument")
		}
		val, err := c.compileAggExpr(args[0], c.resolveField)
		if err != nil {
			return nil, err
		}
		if fn.Distinct {
			return bson.D{{Key: "$addToSet", Value: val}}, nil
		}
		return bson.D{{
			Key: "$sum",
			Value: bson.D{{
				Key: "$cond",
				Value: bson.A{
					bson.D{{
						Key: "$and",
						Value: bson.A{
							bson.D{{Key: "$ne", Value: bson.A{bson.D{{Key: "$type", Value: val}}, "missing"}}},
							bson.D{{Key: "$ne", Value: bson.A{val, nil}}},
						},
					}},
					int32(1),
					int32(0),
				},
			}},
		}}, nil
	case "SUM", "AVG", "MIN", "MAX":
		if len(args) != 1 {
			return nil, fmt.Errorf("%s() requires 1 argument", fn.Name)
		}
		val, err := c.compileAggExpr(args[0], c.resolveField)
		if err != nil {
			return nil, err
		}
		if fn.Distinct {
			return bson.D{{Key: "$addToSet", Value: val}}, nil
		}
		op := "$" + strings.ToLower(fn.Name)
		return bson.D{{Key: op, Value: val}}, nil
	default:
		return nil, fmt.Errorf("unsupported aggregate function %q", fn.Name)
	}
}

func (c *compiler) compileFilter(expr Expr, resolve func(string) string) (bson.D, error) {
	return c.compileHavingFilterWithHook(expr, resolve, nil, nil)
}

func (c *compiler) compileHavingFilterWithHook(
	expr Expr,
	resolve func(string) string,
	aggBySig map[string]*aggSpec,
	hook func(Expr) (any, bool, error),
) (bson.D, error) {
	resolveLHS := func(lhs Expr) (string, bool, error) {
		switch node := lhs.(type) {
		case *IdentExpr:
			return resolve(node.Name), true, nil
		case *FuncExpr:
			if isAggregateFunc(node.Name) {
				if aggBySig != nil {
					if spec, ok := aggBySig[c.funcSignature(node)]; ok {
						return spec.field, true, nil
					}
				}
				return "", false, fmt.Errorf("aggregate function %s is only allowed in SELECT/HAVING/ORDER BY", node.Name)
			}
			return "", false, nil
		default:
			return "", false, nil
		}
	}

	compileAsExpr := func(e Expr) (bson.D, error) {
		agg, err := c.compileAggExprWith(e, resolve, hook)
		if err != nil {
			return nil, err
		}
		return bson.D{{Key: "$expr", Value: agg}}, nil
	}

	switch node := expr.(type) {
	case *BinaryExpr:
		switch node.Op {
		case "AND":
			l, err := c.compileHavingFilterWithHook(node.Left, resolve, aggBySig, hook)
			if err != nil {
				return nil, err
			}
			r, err := c.compileHavingFilterWithHook(node.Right, resolve, aggBySig, hook)
			if err != nil {
				return nil, err
			}
			return bson.D{{Key: "$and", Value: bson.A{l, r}}}, nil
		case "OR":
			l, err := c.compileHavingFilterWithHook(node.Left, resolve, aggBySig, hook)
			if err != nil {
				return nil, err
			}
			r, err := c.compileHavingFilterWithHook(node.Right, resolve, aggBySig, hook)
			if err != nil {
				return nil, err
			}
			return bson.D{{Key: "$or", Value: bson.A{l, r}}}, nil
		case "=", "!=", "<", "<=", ">", ">=":
			// Handle constant predicates such as WHERE 1 = 1, WHERE 1 = 2, WHERE 5 > 3.
			if lLit, okL := node.Left.(*LiteralExpr); okL {
				if rLit, okR := node.Right.(*LiteralExpr); okR {
					matched, ok := evalConstCompare(node.Op, lLit.Value, rLit.Value)
					if !ok {
						return nil, fmt.Errorf("cannot compare constant values with %s", node.Op)
					}
					if matched {
						return bson.D{}, nil
					}
					return bson.D{{Key: "$expr", Value: false}}, nil
				}
			}
			field, isSimpleLHS, err := resolveLHS(node.Left)
			if err != nil {
				return nil, err
			}
			lit, isLitRHS := node.Right.(*LiteralExpr)
			if !isSimpleLHS || !isLitRHS {
				return compileAsExpr(node)
			}
			val := lit.Value
			if aggBySig == nil && (node.Op == "=" || node.Op == "!=") {
				val = c.maybeCoerceObjectID(field, val)
			}
			switch node.Op {
			case "=":
				return bson.D{{Key: field, Value: val}}, nil
			case "!=":
				return bson.D{{Key: field, Value: bson.D{{Key: "$ne", Value: val}}}}, nil
			case "<":
				return bson.D{{Key: field, Value: bson.D{{Key: "$lt", Value: lit.Value}}}}, nil
			case "<=":
				return bson.D{{Key: field, Value: bson.D{{Key: "$lte", Value: lit.Value}}}}, nil
			case ">":
				return bson.D{{Key: field, Value: bson.D{{Key: "$gt", Value: lit.Value}}}}, nil
			case ">=":
				return bson.D{{Key: field, Value: bson.D{{Key: "$gte", Value: lit.Value}}}}, nil
			}
		case "LIKE", "ILIKE", "NOT LIKE", "NOT ILIKE":
			field, isSimpleLHS, err := resolveLHS(node.Left)
			if err != nil {
				return nil, err
			}
			if !isSimpleLHS {
				return compileAsExpr(node)
			}
			lit, ok := node.Right.(*LiteralExpr)
			if !ok {
				return nil, fmt.Errorf("LIKE pattern must be a string literal")
			}
			pat, ok := lit.Value.(string)
			if !ok {
				return nil, fmt.Errorf("LIKE pattern must be a string literal")
			}
			opts := ""
			if node.Op == "ILIKE" || node.Op == "NOT ILIKE" {
				opts = "i"
			}
			re := bson.Regex{Pattern: sqlLikeToRegex(pat), Options: opts}
			if node.Op == "NOT LIKE" || node.Op == "NOT ILIKE" {
				return bson.D{{Key: field, Value: bson.D{{Key: "$not", Value: re}}}}, nil
			}
			return bson.D{{Key: field, Value: re}}, nil
		}

	case *UnaryExpr:
		if node.Op == "NOT" {
			inner, err := c.compileHavingFilterWithHook(node.Expr, resolve, aggBySig, hook)
			if err != nil {
				return nil, err
			}
			return bson.D{{Key: "$nor", Value: bson.A{inner}}}, nil
		}

	case *InExpr:
		field, isSimpleLHS, err := resolveLHS(node.Expr)
		if err != nil {
			return nil, err
		}
		allLit := true
		for _, ve := range node.Values {
			if _, ok := ve.(*LiteralExpr); !ok {
				allLit = false
				break
			}
		}
		if !isSimpleLHS || !allLit {
			return compileAsExpr(node)
		}
		vals := make(bson.A, 0, len(node.Values))
		for _, ve := range node.Values {
			lit := ve.(*LiteralExpr)
			val := lit.Value
			if aggBySig == nil {
				val = c.maybeCoerceObjectID(field, val)
			}
			vals = append(vals, val)
		}
		op := "$in"
		if node.Not {
			op = "$nin"
		}
		return bson.D{{Key: field, Value: bson.D{{Key: op, Value: vals}}}}, nil

	case *InSubqueryExpr:
		tmpField, ok := c.subqueryLookup[node]
		if !ok {
			return nil, fmt.Errorf("IN (SELECT ...) subquery is only supported in SELECT WHERE clauses (not UPDATE/DELETE or HAVING)")
		}
		if !node.Not {
			return bson.D{{Key: tmpField + ".0", Value: bson.D{{Key: "$exists", Value: true}}}}, nil
		}
		lhsExpr, err := c.compileAggExpr(node.Expr, c.resolveField)
		if err != nil {
			return nil, err
		}
		return bson.D{{
			Key: "$expr",
			Value: bson.D{{
				Key: "$and",
				Value: bson.A{
					bson.D{{Key: "$ne", Value: bson.A{bson.D{{Key: "$type", Value: lhsExpr}}, "missing"}}},
					bson.D{{Key: "$ne", Value: bson.A{lhsExpr, nil}}},
					bson.D{{Key: "$eq", Value: bson.A{bson.D{{Key: "$size", Value: "$" + tmpField}}, int32(0)}}},
				},
			}},
		}}, nil

	case *BetweenExpr:
		field, isSimpleLHS, err := resolveLHS(node.Expr)
		if err != nil {
			return nil, err
		}
		low, ok1 := node.Low.(*LiteralExpr)
		high, ok2 := node.High.(*LiteralExpr)
		if !isSimpleLHS || !ok1 || !ok2 {
			return compileAsExpr(node)
		}
		if node.Not {
			return bson.D{{Key: "$or", Value: bson.A{
				bson.D{{Key: field, Value: bson.D{{Key: "$lt", Value: low.Value}}}},
				bson.D{{Key: field, Value: bson.D{{Key: "$gt", Value: high.Value}}}},
			}}}, nil
		}
		return bson.D{{Key: field, Value: bson.D{{Key: "$gte", Value: low.Value}, {Key: "$lte", Value: high.Value}}}}, nil

	case *IsNullExpr:
		field, isSimpleLHS, err := resolveLHS(node.Expr)
		if err != nil {
			return nil, err
		}
		if !isSimpleLHS {
			return compileAsExpr(node)
		}
		if node.Not {
			return bson.D{{Key: field, Value: bson.D{{Key: "$ne", Value: nil}}}}, nil
		}
		return bson.D{{Key: field, Value: nil}}, nil

	case *CaseExpr, *FuncExpr:
		return compileAsExpr(node)

	case *LiteralExpr:
		if b, ok := node.Value.(bool); ok {
			if b {
				return bson.D{}, nil
			}
			return bson.D{{Key: "$expr", Value: false}}, nil
		}
	}

	return nil, fmt.Errorf("unsupported filter expression")
}

func (c *compiler) evalEmptyHaving(expr Expr, resolve func(string) string, aggBySig map[string]*aggSpec, vals map[string]any) bool {
	resolveVal := func(e Expr) (any, bool) {
		switch node := e.(type) {
		case *LiteralExpr:
			return node.Value, true
		case *FuncExpr:
			if spec, ok := aggBySig[c.funcSignature(node)]; ok {
				v, exists := vals[spec.field]
				return v, exists
			}
			return nil, false
		case *IdentExpr:
			v, exists := vals[resolve(node.Name)]
			return v, exists
		}
		return nil, false
	}

	switch node := expr.(type) {
	case *BinaryExpr:
		switch node.Op {
		case "AND":
			return c.evalEmptyHaving(node.Left, resolve, aggBySig, vals) && c.evalEmptyHaving(node.Right, resolve, aggBySig, vals)
		case "OR":
			return c.evalEmptyHaving(node.Left, resolve, aggBySig, vals) || c.evalEmptyHaving(node.Right, resolve, aggBySig, vals)
		case "=", "!=", "<", "<=", ">", ">=":
			lv, okL := resolveVal(node.Left)
			rv, okR := resolveVal(node.Right)
			if !okL || !okR {
				return false
			}
			m, ok := evalConstCompare(node.Op, lv, rv)
			return ok && m
		}
	case *UnaryExpr:
		if node.Op == "NOT" {
			return !c.evalEmptyHaving(node.Expr, resolve, aggBySig, vals)
		}
	case *IsNullExpr:
		v, ok := resolveVal(node.Expr)
		if !ok {
			return !node.Not
		}
		if node.Not {
			return v != nil
		}
		return v == nil
	case *InExpr:
		lv, ok := resolveVal(node.Expr)
		if !ok || lv == nil {
			return false
		}
		found := false
		for _, ve := range node.Values {
			rv, okR := resolveVal(ve)
			if okR {
				if m, cmpOK := evalConstCompare("=", lv, rv); cmpOK && m {
					found = true
					break
				}
			}
		}
		if node.Not {
			return !found
		}
		return found
	case *BetweenExpr:
		lv, okL := resolveVal(node.Expr)
		lo, ok1 := resolveVal(node.Low)
		hi, ok2 := resolveVal(node.High)
		if !okL || !ok1 || !ok2 || lv == nil || lo == nil || hi == nil {
			return false
		}
		gte, okA := evalConstCompare(">=", lv, lo)
		lte, okB := evalConstCompare("<=", lv, hi)
		if !okA || !okB {
			return false
		}
		inRange := gte && lte
		if node.Not {
			return !inRange
		}
		return inRange
	case *LiteralExpr:
		if b, ok := node.Value.(bool); ok {
			return b
		}
	}
	return false
}

func evalConstCompare(op string, a, b any) (bool, bool) {
	// SQL three-valued logic: comparisons with NULL evaluate to UNKNOWN (falsy in WHERE/HAVING).
	if a == nil || b == nil {
		return false, true
	}
	// Exact int64 comparison (avoids float64 precision loss for large 64-bit integers).
	ai, okAI := toInt64(a)
	bi, okBI := toInt64(b)
	if okAI && okBI {
		switch op {
		case "=":
			return ai == bi, true
		case "!=":
			return ai != bi, true
		case "<":
			return ai < bi, true
		case "<=":
			return ai <= bi, true
		case ">":
			return ai > bi, true
		case ">=":
			return ai >= bi, true
		}
	}
	// Floating-point comparison when at least one side is float64.
	af, okA := toFloat64(a)
	bf, okB := toFloat64(b)
	if okA && okB {
		switch op {
		case "=":
			return af == bf, true
		case "!=":
			return af != bf, true
		case "<":
			return af < bf, true
		case "<=":
			return af <= bf, true
		case ">":
			return af > bf, true
		case ">=":
			return af >= bf, true
		}
	}
	// String comparison.
	as, okAS := a.(string)
	bs, okBS := b.(string)
	if okAS && okBS {
		switch op {
		case "=":
			return as == bs, true
		case "!=":
			return as != bs, true
		case "<":
			return as < bs, true
		case "<=":
			return as <= bs, true
		case ">":
			return as > bs, true
		case ">=":
			return as >= bs, true
		}
	}
	// Boolean / equality fallback.
	switch op {
	case "=":
		return a == b, true
	case "!=":
		return a != b, true
	}
	return false, false
}

func toInt64(v any) (int64, bool) {
	switch n := v.(type) {
	case int64:
		return n, true
	case int32:
		return int64(n), true
	case int:
		return int64(n), true
	default:
		return 0, false
	}
}

func toFloat64(v any) (float64, bool) {
	switch n := v.(type) {
	case int64:
		return float64(n), true
	case int32:
		return float64(n), true
	case int:
		return float64(n), true
	case float64:
		return n, true
	default:
		return 0, false
	}
}

// sqlLikeToRegex converts a SQL LIKE pattern (% and _) into an anchored regex.
func sqlLikeToRegex(pattern string) string {
	var sb strings.Builder
	sb.WriteByte('^')
	for i := 0; i < len(pattern); i++ {
		switch pattern[i] {
		case '%':
			sb.WriteString(".*")
		case '_':
			sb.WriteByte('.')
		default:
			sb.WriteString(regexp.QuoteMeta(pattern[i : i+1]))
		}
	}
	sb.WriteByte('$')
	return sb.String()
}
