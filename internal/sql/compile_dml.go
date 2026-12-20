package sql

import (
	"fmt"
	"strings"

	"go.mongodb.org/mongo-driver/v2/bson"
)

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
			rawVal, err := evalInsertValue(row[i])
			if err != nil {
				return nil, fmt.Errorf("INSERT value for column %q: %w", col, err)
			}
			val := c.maybeCoerceObjectIDIn("INSERT", col, rawVal)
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
			rawVal, err := evalInsertValue(row[i])
			if err != nil {
				return nil, fmt.Errorf("INSERT value for column %q: %w", col, err)
			}
			rowMap[col] = c.maybeCoerceObjectIDIn("INSERT", col, rawVal)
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
			if targetSet["_id"] {
				// MongoDB's single pipelined updateOne({_id: x}, pipeline, {upsert: true})
				// receives an identical {_id: x} document for both an existing _id-only
				// document and a synthesized upsert seed. Emit an exact conflict-update
				// plus InsertDoc so existing _id-only documents are never misclassified
				// as fresh inserts.
				insertDoc := bson.D{}
				for _, col := range stmt.Columns {
					insertDoc = setNestedField(insertDoc, col, rowMap[col])
				}
				conflictStage := bson.D{}
				for _, e := range setDoc {
					conflictStage = append(conflictStage, bson.E{Key: e.Key, Value: pipelineLiteral(e.Value)})
				}
				for _, e := range incDoc {
					addExpr := bson.D{{Key: "$add", Value: bson.A{bson.D{{Key: "$ifNull", Value: bson.A{"$" + e.Key, int32(0)}}}, e.Value}}}
					conflictStage = append(conflictStage, bson.E{Key: e.Key, Value: addExpr})
				}
				ops = append(ops, UpsertOp{
					Filter:    filter,
					Update:    bson.A{bson.D{{Key: "$set", Value: conflictStage}}},
					InsertDoc: insertDoc,
				})
				continue
			}

			// Non-_id conflict targets can reliably detect fresh inserts because MongoDB
			// omits _id from the synthesized upsert seed document while every existing
			// document is guaranteed to contain _id.
			isInsert := upsertIsInsertExpr()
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

func evalInsertValue(e Expr) (any, error) {
	switch node := e.(type) {
	case *LiteralExpr:
		return node.Value, nil
	case *ArithExpr:
		lv, err := evalInsertValue(node.Left)
		if err != nil {
			return nil, err
		}
		rv, err := evalInsertValue(node.Right)
		if err != nil {
			return nil, err
		}
		res, ok := evalConstArith(node.Op, lv, rv)
		if !ok {
			return nil, fmt.Errorf("invalid constant arithmetic expression in VALUES")
		}
		return res, nil
	default:
		return nil, fmt.Errorf("must be a literal or constant expression")
	}
}

func upsertIsInsertExpr() bson.D {
	return bson.D{{Key: "$eq", Value: bson.A{bson.D{{Key: "$type", Value: "$_id"}}, "missing"}}}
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
	c := &compiler{baseAliases: map[string]bool{stmt.Collection: true}}
	filter := bson.D{}
	destructive := false
	if stmt.Where == nil {
		destructive = true
	} else {
		var err error
		filter, err = c.compileFilter(stmt.Where, c.resolveField)
		if err != nil {
			return nil, err
		}
		if isTautologyWhere(stmt.Where) && len(filter) == 0 {
			destructive = true
		}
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
		Kind:        PlanUpdate,
		Collection:  stmt.Collection,
		Filter:      filter,
		Update:      updateDoc,
		Warnings:    c.warnings,
		Destructive: destructive,
	}, nil
}

// isTautologyWhere recognizes the fixed always-true WHERE forms that make an
// UPDATE/DELETE equivalent to an unfiltered whole-collection operation:
// TRUE, 1, 1 = 1 (case/whitespace/outer parentheses ignored by the parser)
// and AND combinations of those forms.
func isTautologyWhere(expr Expr) bool {
	switch n := expr.(type) {
	case *LiteralExpr:
		if b, ok := n.Value.(bool); ok {
			return b
		}
		if v, ok := literalNumber(n); ok {
			return v == 1
		}
	case *BinaryExpr:
		switch n.Op {
		case "AND":
			return isTautologyWhere(n.Left) && isTautologyWhere(n.Right)
		case "=":
			l, okL := literalNumber(n.Left)
			r, okR := literalNumber(n.Right)
			return okL && okR && l == 1 && r == 1
		}
	}
	return false
}

func literalNumber(expr Expr) (float64, bool) {
	lit, ok := expr.(*LiteralExpr)
	if !ok {
		return 0, false
	}
	switch v := lit.Value.(type) {
	case int:
		return float64(v), true
	case int8:
		return float64(v), true
	case int16:
		return float64(v), true
	case int32:
		return float64(v), true
	case int64:
		return float64(v), true
	case uint:
		return float64(v), true
	case uint64:
		return float64(v), true
	case float32:
		return float64(v), true
	case float64:
		return v, true
	}
	return 0, false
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
	c := &compiler{baseAliases: map[string]bool{stmt.Collection: true}}
	filter := bson.D{}
	destructive := false
	if stmt.Where == nil {
		destructive = true
	} else {
		var err error
		filter, err = c.compileFilter(stmt.Where, c.resolveField)
		if err != nil {
			return nil, err
		}
		if isTautologyWhere(stmt.Where) && len(filter) == 0 {
			destructive = true
		}
	}
	return &Plan{
		Kind:        PlanDelete,
		Collection:  stmt.Collection,
		Filter:      filter,
		Warnings:    c.warnings,
		Destructive: destructive,
	}, nil
}
