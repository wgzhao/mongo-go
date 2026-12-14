package sql

import (
	"fmt"
	"regexp"
	"strings"

	"go.mongodb.org/mongo-driver/v2/bson"
)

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
