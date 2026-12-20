package sql

import (
	"fmt"
	"strings"

	"go.mongodb.org/mongo-driver/v2/bson"

	"github.com/wgzhao/mongo-go/internal/bsonutil"
)

// isAggregateFunc reports whether name (uppercase) is a SQL aggregate function.
func isAggregateFunc(name string) bool {
	switch name {
	case "COUNT", "SUM", "AVG", "MIN", "MAX":
		return true
	}
	return false
}

// containsAggregate reports whether expr contains any aggregate function call.
func containsAggregate(e Expr) bool {
	switch node := e.(type) {
	case *FuncExpr:
		if isAggregateFunc(node.Name) {
			return true
		}
		for _, a := range node.Args {
			if containsAggregate(a) {
				return true
			}
		}
		if len(node.Args) == 0 && node.Arg != nil {
			return containsAggregate(node.Arg)
		}
	case *CaseExpr:
		if node.Operand != nil && containsAggregate(node.Operand) {
			return true
		}
		for _, w := range node.Whens {
			if containsAggregate(w.Cond) || containsAggregate(w.Then) {
				return true
			}
		}
		if node.Else != nil && containsAggregate(node.Else) {
			return true
		}
	case *ArithExpr:
		return containsAggregate(node.Left) || containsAggregate(node.Right)
	case *BinaryExpr:
		return containsAggregate(node.Left) || containsAggregate(node.Right)
	case *UnaryExpr:
		return containsAggregate(node.Expr)
	case *InExpr:
		if containsAggregate(node.Expr) {
			return true
		}
		for _, v := range node.Values {
			if containsAggregate(v) {
				return true
			}
		}
	case *BetweenExpr:
		return containsAggregate(node.Expr) || containsAggregate(node.Low) || containsAggregate(node.High)
	case *IsNullExpr:
		return containsAggregate(node.Expr)
	}
	return false
}

func funcArgs(fn *FuncExpr) []Expr {
	if len(fn.Args) > 0 {
		return fn.Args
	}
	if fn.Arg != nil {
		return []Expr{fn.Arg}
	}
	return nil
}

// exprKey builds a canonical key for an AST expression so GROUP BY / SELECT / HAVING / ORDER BY
// can match identical expressions reliably.
func exprKey(e Expr, resolve func(string) string) string {
	switch node := e.(type) {
	case *IdentExpr:
		return "id:" + resolve(node.Name)
	case *LiteralExpr:
		return fmt.Sprintf("lit:%T:%v", node.Value, node.Value)
	case *FuncExpr:
		if node.Star {
			return "fn:" + node.Name + "(*)"
		}
		args := funcArgs(node)
		parts := make([]string, len(args))
		for i, a := range args {
			parts[i] = exprKey(a, resolve)
		}
		prefix := ""
		if node.Distinct {
			prefix = "DISTINCT "
		}
		return fmt.Sprintf("fn:%s(%s%s)", node.Name, prefix, strings.Join(parts, ","))
	case *CaseExpr:
		var sb strings.Builder
		sb.WriteString("case(")
		if node.Operand != nil {
			sb.WriteString(exprKey(node.Operand, resolve))
		}
		sb.WriteByte('|')
		for i, w := range node.Whens {
			if i > 0 {
				sb.WriteByte(';')
			}
			sb.WriteString(exprKey(w.Cond, resolve))
			sb.WriteString("=>")
			sb.WriteString(exprKey(w.Then, resolve))
		}
		sb.WriteByte('|')
		if node.Else != nil {
			sb.WriteString(exprKey(node.Else, resolve))
		}
		sb.WriteByte(')')
		return sb.String()
	case *ArithExpr:
		return fmt.Sprintf("arith(%s,%s,%s)", node.Op, exprKey(node.Left, resolve), exprKey(node.Right, resolve))
	case *BinaryExpr:
		return fmt.Sprintf("bin(%s,%s,%s)", node.Op, exprKey(node.Left, resolve), exprKey(node.Right, resolve))
	case *UnaryExpr:
		return fmt.Sprintf("un(%s,%s)", node.Op, exprKey(node.Expr, resolve))
	case *InExpr:
		parts := make([]string, len(node.Values))
		for i, v := range node.Values {
			parts[i] = exprKey(v, resolve)
		}
		return fmt.Sprintf("in(%v,%s,%s)", node.Not, exprKey(node.Expr, resolve), strings.Join(parts, ","))
	case *BetweenExpr:
		return fmt.Sprintf("between(%v,%s,%s,%s)", node.Not, exprKey(node.Expr, resolve), exprKey(node.Low, resolve), exprKey(node.High, resolve))
	case *IsNullExpr:
		return fmt.Sprintf("isnull(%v,%s)", node.Not, exprKey(node.Expr, resolve))
	default:
		return fmt.Sprintf("expr:%T", e)
	}
}

// defaultExprAlias generates a deterministic output column name when no explicit AS alias is provided.
func defaultExprAlias(e Expr, resolve func(string) string, idx int) string {
	switch node := e.(type) {
	case *IdentExpr:
		return resolve(node.Name)
	case *FuncExpr:
		return defaultFuncAlias(node, resolve)
	case *CaseExpr:
		return fmt.Sprintf("case_%d", idx+1)
	default:
		return fmt.Sprintf("expr_%d", idx+1)
	}
}

// compileAggExpr compiles a SQL expression into a MongoDB aggregation expression
// in pre-$group document context.
func (c *compiler) compileAggExpr(e Expr, resolve func(string) string) (any, error) {
	return c.compileAggExprWith(e, resolve, nil)
}

// compileAggExprWith compiles a SQL expression into a MongoDB aggregation expression.
// If hook returns handled=true, its result overrides default compilation for that node.
func (c *compiler) compileAggExprWith(
	e Expr,
	resolve func(string) string,
	hook func(Expr) (any, bool, error),
) (any, error) {
	if hook != nil {
		if val, handled, err := hook(e); handled || err != nil {
			return val, err
		}
	}

	sub := func(child Expr) (any, error) {
		return c.compileAggExprWith(child, resolve, hook)
	}

	switch node := e.(type) {
	case *IdentExpr:
		return "$" + resolve(node.Name), nil

	case *LiteralExpr:
		if s, ok := node.Value.(string); ok && strings.HasPrefix(s, "$") {
			return bson.D{{Key: "$literal", Value: s}}, nil
		}
		return node.Value, nil

	case *ArithExpr:
		l, err := sub(node.Left)
		if err != nil {
			return nil, err
		}
		r, err := sub(node.Right)
		if err != nil {
			return nil, err
		}
		var op string
		switch node.Op {
		case "+":
			op = "$add"
		case "-":
			op = "$subtract"
		case "*":
			op = "$multiply"
		case "/":
			op = "$divide"
		case "%":
			op = "$mod"
		default:
			return nil, fmt.Errorf("unsupported arithmetic operator %q", node.Op)
		}
		return bson.D{{Key: op, Value: bson.A{l, r}}}, nil

	case *CaseExpr:
		return c.compileCaseExpr(node, sub)

	case *FuncExpr:
		if isAggregateFunc(node.Name) {
			return nil, fmt.Errorf("aggregate function %s is only allowed in SELECT/HAVING/ORDER BY", node.Name)
		}
		return c.compileScalarFunc(node, sub)

	case *BinaryExpr:
		switch node.Op {
		case "AND", "OR":
			l, err := sub(node.Left)
			if err != nil {
				return nil, err
			}
			r, err := sub(node.Right)
			if err != nil {
				return nil, err
			}
			if node.Op == "OR" {
				return sqlBoolOr(l, r), nil
			}
			return sqlBoolAnd(l, r), nil

		case "=", "!=", "<", "<=", ">", ">=":
			l, err := sub(node.Left)
			if err != nil {
				return nil, err
			}
			r, err := sub(node.Right)
			if err != nil {
				return nil, err
			}
			return sqlCompareExpr(node.Op, l, r), nil

		case "LIKE", "ILIKE", "NOT LIKE", "NOT ILIKE":
			l, err := sub(node.Left)
			if err != nil {
				return nil, err
			}
			lit, ok := node.Right.(*LiteralExpr)
			if !ok {
				return nil, fmt.Errorf("LIKE pattern must be a string literal")
			}
			pat, ok := lit.Value.(string)
			if !ok {
				return nil, fmt.Errorf("LIKE pattern must be a string literal")
			}
			ci := node.Op == "ILIKE" || node.Op == "NOT ILIKE"
			negated := node.Op == "NOT LIKE" || node.Op == "NOT ILIKE"
			return sqlLikeExpr(l, pat, node.Escape, ci, negated)
		}

	case *UnaryExpr:
		if node.Op == "NOT" {
			inner, err := sub(node.Expr)
			if err != nil {
				return nil, err
			}
			return sqlBoolNot(inner), nil
		}

	case *InSubqueryExpr:
		tmpField, ok := c.subqueryLookup[node]
		if !ok {
			return nil, fmt.Errorf("IN (SELECT ...) subquery is only supported in SELECT WHERE clauses (not UPDATE/DELETE or HAVING); run two queries (fetch keys first, then filter with IN (...)) or use a JOIN; %s", SQLSupportMatrixHint)
		}
		if !node.Not {
			return bson.D{{Key: "$gt", Value: bson.A{bson.D{{Key: "$size", Value: "$" + tmpField}}, int32(0)}}}, nil
		}
		lhsExpr, err := sub(node.Expr)
		if err != nil {
			return nil, err
		}
		return bson.D{{
			Key: "$and",
			Value: bson.A{
				bson.D{{Key: "$ne", Value: bson.A{bson.D{{Key: "$type", Value: lhsExpr}}, "missing"}}},
				bson.D{{Key: "$ne", Value: bson.A{lhsExpr, nil}}},
				bson.D{{Key: "$eq", Value: bson.A{bson.D{{Key: "$size", Value: "$" + tmpField}}, int32(0)}}},
			},
		}}, nil

	case *InExpr:
		lhs, err := sub(node.Expr)
		if err != nil {
			return nil, err
		}
		vals := make([]any, 0, len(node.Values))
		for _, ve := range node.Values {
			v, err := sub(ve)
			if err != nil {
				return nil, err
			}
			vals = append(vals, v)
		}
		return sqlInExpr(lhs, vals, node.Not), nil

	case *BetweenExpr:
		lhs, err := sub(node.Expr)
		if err != nil {
			return nil, err
		}
		lo, err := sub(node.Low)
		if err != nil {
			return nil, err
		}
		hi, err := sub(node.High)
		if err != nil {
			return nil, err
		}
		return sqlBetweenExpr(lhs, lo, hi, node.Not), nil

	case *IsNullExpr:
		lhs, err := sub(node.Expr)
		if err != nil {
			return nil, err
		}
		coalesced := sqlNormalize(lhs)
		if node.Not {
			return bson.D{{Key: "$ne", Value: bson.A{coalesced, nil}}}, nil
		}
		return bson.D{{Key: "$eq", Value: bson.A{coalesced, nil}}}, nil
	}

	return nil, fmt.Errorf("unsupported expression %T", e)
}

func (c *compiler) compileCaseExpr(node *CaseExpr, sub func(Expr) (any, error)) (any, error) {
	if len(node.Whens) == 0 {
		return nil, fmt.Errorf("CASE expression requires at least one WHEN branch")
	}
	var opVal any
	if node.Operand != nil {
		var err error
		opVal, err = sub(node.Operand)
		if err != nil {
			return nil, err
		}
	}

	branches := make(bson.A, 0, len(node.Whens))
	for _, w := range node.Whens {
		var branchCond any
		var err error
		if node.Operand != nil {
			wVal, werr := sub(w.Cond)
			if werr != nil {
				return nil, werr
			}
			// Simple CASE uses SQL equality, so NULL never matches NULL.
			branchCond = sqlTruthExpr(sqlCompareExpr("=", opVal, wVal))
		} else {
			rawCond, cerr := sub(w.Cond)
			if cerr != nil {
				return nil, cerr
			}
			branchCond = sqlTruthExpr(rawCond)
		}
		thenVal, err := sub(w.Then)
		if err != nil {
			return nil, err
		}
		branches = append(branches, bson.D{
			{Key: "case", Value: branchCond},
			{Key: "then", Value: thenVal},
		})
	}

	var defVal any
	if node.Else != nil {
		var err error
		defVal, err = sub(node.Else)
		if err != nil {
			return nil, err
		}
	}

	return bson.D{{
		Key: "$switch",
		Value: bson.D{
			{Key: "branches", Value: branches},
			{Key: "default", Value: defVal},
		},
	}}, nil
}

func (c *compiler) compileScalarFunc(fn *FuncExpr, sub func(Expr) (any, error)) (any, error) {
	if fn.Star || fn.Distinct {
		return nil, fmt.Errorf("scalar function %s does not support * or DISTINCT", fn.Name)
	}
	rawArgs := funcArgs(fn)

	compileArg := func(i int) (any, error) {
		return sub(rawArgs[i])
	}
	expectArgs := func(min, max int) error {
		n := len(rawArgs)
		if min == max && n != min {
			return fmt.Errorf("%s() expects %d argument(s), got %d", fn.Name, min, n)
		}
		if n < min || (max >= 0 && n > max) {
			if max < 0 {
				return fmt.Errorf("%s() expects at least %d argument(s), got %d", fn.Name, min, n)
			}
			return fmt.Errorf("%s() expects %d to %d arguments, got %d", fn.Name, min, max, n)
		}
		return nil
	}
	dateUnitLit := func(idx int) (string, error) {
		lit, ok := rawArgs[idx].(*LiteralExpr)
		if !ok {
			return "", fmt.Errorf("%s() date unit must be a string literal", fn.Name)
		}
		s, ok := lit.Value.(string)
		if !ok {
			return "", fmt.Errorf("%s() date unit must be a string literal", fn.Name)
		}
		unit := strings.ToLower(strings.TrimSpace(s))
		switch unit {
		case "year", "quarter", "month", "week", "day", "hour", "minute", "second", "millisecond":
			return unit, nil
		default:
			return "", fmt.Errorf("%s() unsupported date unit %q", fn.Name, s)
		}
	}

	switch fn.Name {
	// --- String functions ---
	case "LOWER", "LCASE":
		if err := expectArgs(1, 1); err != nil {
			return nil, err
		}
		a0, err := compileArg(0)
		if err != nil {
			return nil, err
		}
		return bson.D{{Key: "$toLower", Value: a0}}, nil

	case "UPPER", "UCASE":
		if err := expectArgs(1, 1); err != nil {
			return nil, err
		}
		a0, err := compileArg(0)
		if err != nil {
			return nil, err
		}
		return bson.D{{Key: "$toUpper", Value: a0}}, nil

	case "TRIM", "LTRIM", "RTRIM":
		if err := expectArgs(1, 2); err != nil {
			return nil, err
		}
		a0, err := compileArg(0)
		if err != nil {
			return nil, err
		}
		doc := bson.D{{Key: "input", Value: a0}}
		if len(rawArgs) == 2 {
			a1, err := compileArg(1)
			if err != nil {
				return nil, err
			}
			doc = append(doc, bson.E{Key: "chars", Value: a1})
		}
		op := "$" + strings.ToLower(fn.Name)
		return bson.D{{Key: op, Value: doc}}, nil

	case "LENGTH", "CHAR_LENGTH", "CHARACTER_LENGTH":
		if err := expectArgs(1, 1); err != nil {
			return nil, err
		}
		a0, err := compileArg(0)
		if err != nil {
			return nil, err
		}
		return bson.D{{Key: "$strLenCP", Value: a0}}, nil

	case "CONCAT":
		if err := expectArgs(1, -1); err != nil {
			return nil, err
		}
		items := make(bson.A, 0, len(rawArgs))
		for i := range rawArgs {
			v, err := compileArg(i)
			if err != nil {
				return nil, err
			}
			items = append(items, v)
		}
		return bson.D{{Key: "$concat", Value: items}}, nil

	case "SUBSTR", "SUBSTRING":
		if err := expectArgs(2, 3); err != nil {
			return nil, err
		}
		a0, err := compileArg(0)
		if err != nil {
			return nil, err
		}
		// SQL SUBSTR is 1-based; MongoDB $substrCP is 0-based.
		var startExpr any
		if lit, ok := rawArgs[1].(*LiteralExpr); ok {
			if n, okInt := bsonutil.ExactInt64(lit.Value); okInt {
				idx := n - 1
				if idx < 0 {
					idx = 0
				}
				startExpr = idx
			}
		}
		if startExpr == nil {
			a1, err := compileArg(1)
			if err != nil {
				return nil, err
			}
			startExpr = bson.D{{Key: "$max", Value: bson.A{
				int64(0),
				bson.D{{Key: "$subtract", Value: bson.A{a1, int64(1)}}},
			}}}
		}
		var lenExpr any
		if len(rawArgs) == 3 {
			lenExpr, err = compileArg(2)
			if err != nil {
				return nil, err
			}
		} else {
			lenExpr = bson.D{{Key: "$strLenCP", Value: a0}}
		}
		return bson.D{{Key: "$substrCP", Value: bson.A{a0, startExpr, lenExpr}}}, nil

	case "LEFT":
		if err := expectArgs(2, 2); err != nil {
			return nil, err
		}
		a0, err := compileArg(0)
		if err != nil {
			return nil, err
		}
		a1, err := compileArg(1)
		if err != nil {
			return nil, err
		}
		return bson.D{{Key: "$substrCP", Value: bson.A{a0, int64(0), a1}}}, nil

	case "RIGHT":
		if err := expectArgs(2, 2); err != nil {
			return nil, err
		}
		a0, err := compileArg(0)
		if err != nil {
			return nil, err
		}
		a1, err := compileArg(1)
		if err != nil {
			return nil, err
		}
		startExpr := bson.D{{Key: "$max", Value: bson.A{
			int64(0),
			bson.D{{Key: "$subtract", Value: bson.A{bson.D{{Key: "$strLenCP", Value: a0}}, a1}}},
		}}}
		return bson.D{{Key: "$substrCP", Value: bson.A{a0, startExpr, a1}}}, nil

	case "REPLACE":
		if err := expectArgs(3, 3); err != nil {
			return nil, err
		}
		a0, err := compileArg(0)
		if err != nil {
			return nil, err
		}
		a1, err := compileArg(1)
		if err != nil {
			return nil, err
		}
		a2, err := compileArg(2)
		if err != nil {
			return nil, err
		}
		return bson.D{{
			Key: "$replaceAll",
			Value: bson.D{
				{Key: "input", Value: a0},
				{Key: "find", Value: a1},
				{Key: "replacement", Value: a2},
			},
		}}, nil

	case "SPLIT":
		if err := expectArgs(2, 2); err != nil {
			return nil, err
		}
		a0, err := compileArg(0)
		if err != nil {
			return nil, err
		}
		a1, err := compileArg(1)
		if err != nil {
			return nil, err
		}
		return bson.D{{Key: "$split", Value: bson.A{a0, a1}}}, nil

	case "STRPOS", "INSTR":
		if err := expectArgs(2, 2); err != nil {
			return nil, err
		}
		a0, err := compileArg(0)
		if err != nil {
			return nil, err
		}
		a1, err := compileArg(1)
		if err != nil {
			return nil, err
		}
		// SQL STRPOS/INSTR is 1-based (0 if not found); $indexOfCP is 0-based (-1 if not found).
		return bson.D{{Key: "$add", Value: bson.A{bson.D{{Key: "$indexOfCP", Value: bson.A{a0, a1}}}, int32(1)}}}, nil

	// --- Date functions ---
	case "YEAR", "MONTH", "WEEK", "HOUR", "MINUTE", "SECOND":
		if err := expectArgs(1, 1); err != nil {
			return nil, err
		}
		a0, err := compileArg(0)
		if err != nil {
			return nil, err
		}
		return bson.D{{Key: "$" + strings.ToLower(fn.Name), Value: a0}}, nil

	case "DAY", "DAYOFMONTH":
		if err := expectArgs(1, 1); err != nil {
			return nil, err
		}
		a0, err := compileArg(0)
		if err != nil {
			return nil, err
		}
		return bson.D{{Key: "$dayOfMonth", Value: a0}}, nil

	case "DAYOFWEEK":
		if err := expectArgs(1, 1); err != nil {
			return nil, err
		}
		a0, err := compileArg(0)
		if err != nil {
			return nil, err
		}
		return bson.D{{Key: "$dayOfWeek", Value: a0}}, nil

	case "DAYOFYEAR":
		if err := expectArgs(1, 1); err != nil {
			return nil, err
		}
		a0, err := compileArg(0)
		if err != nil {
			return nil, err
		}
		return bson.D{{Key: "$dayOfYear", Value: a0}}, nil

	case "DATE_FORMAT":
		if err := expectArgs(2, 3); err != nil {
			return nil, err
		}
		a0, err := compileArg(0)
		if err != nil {
			return nil, err
		}
		a1, err := compileArg(1)
		if err != nil {
			return nil, err
		}
		doc := bson.D{
			{Key: "date", Value: a0},
			{Key: "format", Value: a1},
		}
		if len(rawArgs) == 3 {
			a2, err := compileArg(2)
			if err != nil {
				return nil, err
			}
			doc = append(doc, bson.E{Key: "timezone", Value: a2})
		}
		return bson.D{{Key: "$dateToString", Value: doc}}, nil

	case "DATE_TRUNC":
		if err := expectArgs(2, 3); err != nil {
			return nil, err
		}
		unit, err := dateUnitLit(0)
		if err != nil {
			return nil, err
		}
		a1, err := compileArg(1)
		if err != nil {
			return nil, err
		}
		doc := bson.D{
			{Key: "date", Value: a1},
			{Key: "unit", Value: unit},
		}
		if len(rawArgs) == 3 {
			a2, err := compileArg(2)
			if err != nil {
				return nil, err
			}
			doc = append(doc, bson.E{Key: "timezone", Value: a2})
		}
		return bson.D{{Key: "$dateTrunc", Value: doc}}, nil

	case "DATE_ADD", "DATE_SUB":
		if err := expectArgs(3, 3); err != nil {
			return nil, err
		}
		a0, err := compileArg(0)
		if err != nil {
			return nil, err
		}
		a1, err := compileArg(1)
		if err != nil {
			return nil, err
		}
		unit, err := dateUnitLit(2)
		if err != nil {
			return nil, err
		}
		op := "$dateAdd"
		if fn.Name == "DATE_SUB" {
			op = "$dateSubtract"
		}
		return bson.D{{
			Key: op,
			Value: bson.D{
				{Key: "startDate", Value: a0},
				{Key: "unit", Value: unit},
				{Key: "amount", Value: a1},
			},
		}}, nil

	case "DATE_DIFF":
		if err := expectArgs(3, 3); err != nil {
			return nil, err
		}
		endDate, err := compileArg(0)
		if err != nil {
			return nil, err
		}
		startDate, err := compileArg(1)
		if err != nil {
			return nil, err
		}
		unit, err := dateUnitLit(2)
		if err != nil {
			return nil, err
		}
		return bson.D{{
			Key: "$dateDiff",
			Value: bson.D{
				{Key: "startDate", Value: startDate},
				{Key: "endDate", Value: endDate},
				{Key: "unit", Value: unit},
			},
		}}, nil

	case "NOW", "CURRENT_TIMESTAMP":
		if err := expectArgs(0, 0); err != nil {
			return nil, err
		}
		return "$$NOW", nil

	case "TO_DATE":
		if err := expectArgs(1, 1); err != nil {
			return nil, err
		}
		a0, err := compileArg(0)
		if err != nil {
			return nil, err
		}
		return bson.D{{Key: "$toDate", Value: a0}}, nil

	// --- Null & Math helpers ---
	case "COALESCE":
		if err := expectArgs(2, -1); err != nil {
			return nil, err
		}
		items := make(bson.A, 0, len(rawArgs))
		for i := range rawArgs {
			v, err := compileArg(i)
			if err != nil {
				return nil, err
			}
			items = append(items, v)
		}
		return bson.D{{Key: "$ifNull", Value: items}}, nil

	case "IFNULL":
		if err := expectArgs(2, 2); err != nil {
			return nil, err
		}
		a0, err := compileArg(0)
		if err != nil {
			return nil, err
		}
		a1, err := compileArg(1)
		if err != nil {
			return nil, err
		}
		return bson.D{{Key: "$ifNull", Value: bson.A{a0, a1}}}, nil

	case "NULLIF":
		if err := expectArgs(2, 2); err != nil {
			return nil, err
		}
		a0, err := compileArg(0)
		if err != nil {
			return nil, err
		}
		a1, err := compileArg(1)
		if err != nil {
			return nil, err
		}
		return bson.D{{
			Key:   "$cond",
			Value: bson.A{bson.D{{Key: "$eq", Value: bson.A{a0, a1}}}, nil, a0},
		}}, nil

	case "ABS":
		if err := expectArgs(1, 1); err != nil {
			return nil, err
		}
		a0, err := compileArg(0)
		if err != nil {
			return nil, err
		}
		return bson.D{{Key: "$abs", Value: a0}}, nil

	case "CEIL", "CEILING":
		if err := expectArgs(1, 1); err != nil {
			return nil, err
		}
		a0, err := compileArg(0)
		if err != nil {
			return nil, err
		}
		return bson.D{{Key: "$ceil", Value: a0}}, nil

	case "FLOOR":
		if err := expectArgs(1, 1); err != nil {
			return nil, err
		}
		a0, err := compileArg(0)
		if err != nil {
			return nil, err
		}
		return bson.D{{Key: "$floor", Value: a0}}, nil

	case "ROUND":
		if err := expectArgs(1, 2); err != nil {
			return nil, err
		}
		a0, err := compileArg(0)
		if err != nil {
			return nil, err
		}
		args := bson.A{a0}
		if len(rawArgs) == 2 {
			a1, err := compileArg(1)
			if err != nil {
				return nil, err
			}
			args = append(args, a1)
		}
		return bson.D{{Key: "$round", Value: args}}, nil

	default:
		return nil, fmt.Errorf("unsupported function %q; %s", fn.Name, SQLSupportMatrixHint)
	}
}

// sqlNormalize turns a missing field (or NULL) into a BSON null so SQL
// three-valued logic can test for NULL uniformly.
func sqlNormalize(e any) any {
	return bson.D{{Key: "$ifNull", Value: bson.A{e, nil}}}
}

func sqlEqNull(expr any) any {
	return bson.D{{Key: "$eq", Value: bson.A{expr, nil}}}
}

// sqlTruthExpr converts a 3-valued expression into a boolean that is true only
// when the expression is SQL TRUE (NULL/UNKNOWN is false).
func sqlTruthExpr(e any) any {
	return bson.D{{Key: "$eq", Value: bson.A{sqlNormalize(e), true}}}
}

// sqlLet binds named variables once so nested 3-valued expressions stay compact
// instead of duplicating their subexpressions on every reference.
func sqlLet(vars bson.D, in any) any {
	return bson.D{{Key: "$let", Value: bson.D{
		{Key: "vars", Value: vars},
		{Key: "in", Value: in},
	}}}
}

func sqlBoolNot(e any) any {
	return sqlLet(bson.D{{Key: "e", Value: sqlNormalize(e)}}, bson.D{{Key: "$cond", Value: bson.A{
		sqlEqNull("$$e"),
		nil,
		bson.D{{Key: "$not", Value: bson.A{"$$e"}}},
	}}})
}

func sqlBoolAnd(a, b any) any {
	return sqlLet(bson.D{
		{Key: "a", Value: sqlNormalize(a)},
		{Key: "b", Value: sqlNormalize(b)},
	}, bson.D{{Key: "$cond", Value: bson.A{
		bson.D{{Key: "$eq", Value: bson.A{"$$a", false}}},
		false,
		bson.D{{Key: "$cond", Value: bson.A{
			bson.D{{Key: "$eq", Value: bson.A{"$$b", false}}},
			false,
			bson.D{{Key: "$cond", Value: bson.A{
				bson.D{{Key: "$or", Value: bson.A{sqlEqNull("$$a"), sqlEqNull("$$b")}}},
				nil,
				true,
			}}},
		}}},
	}}})
}

func sqlBoolOr(a, b any) any {
	return sqlLet(bson.D{
		{Key: "a", Value: sqlNormalize(a)},
		{Key: "b", Value: sqlNormalize(b)},
	}, bson.D{{Key: "$cond", Value: bson.A{
		bson.D{{Key: "$eq", Value: bson.A{"$$a", true}}},
		true,
		bson.D{{Key: "$cond", Value: bson.A{
			bson.D{{Key: "$eq", Value: bson.A{"$$b", true}}},
			true,
			bson.D{{Key: "$cond", Value: bson.A{
				bson.D{{Key: "$or", Value: bson.A{sqlEqNull("$$a"), sqlEqNull("$$b")}}},
				nil,
				false,
			}}},
		}}},
	}}})
}

func sqlCompareExpr(op string, l, r any) any {
	var mongoOp string
	switch op {
	case "=":
		mongoOp = "$eq"
	case "!=":
		mongoOp = "$ne"
	case "<":
		mongoOp = "$lt"
	case "<=":
		mongoOp = "$lte"
	case ">":
		mongoOp = "$gt"
	case ">=":
		mongoOp = "$gte"
	default:
		return nil
	}
	return sqlLet(bson.D{
		{Key: "l", Value: sqlNormalize(l)},
		{Key: "r", Value: sqlNormalize(r)},
	}, bson.D{{Key: "$cond", Value: bson.A{
		bson.D{{Key: "$or", Value: bson.A{sqlEqNull("$$l"), sqlEqNull("$$r")}}},
		nil,
		bson.D{{Key: mongoOp, Value: bson.A{"$$l", "$$r"}}},
	}}})
}

func sqlLikeExpr(input any, pattern, escape string, caseInsensitive, negated bool) (any, error) {
	regexPat, err := sqlLikeToRegexWithEscape(pattern, escape)
	if err != nil {
		return nil, err
	}
	regexDoc := bson.D{
		{Key: "input", Value: "$$v"},
		{Key: "regex", Value: regexPat},
	}
	if caseInsensitive {
		regexDoc = append(regexDoc, bson.E{Key: "options", Value: "i"})
	}
	match := bson.D{{Key: "$regexMatch", Value: regexDoc}}
	res := any(sqlLet(bson.D{{Key: "v", Value: sqlNormalize(input)}}, bson.D{{Key: "$cond", Value: bson.A{
		sqlEqNull("$$v"),
		nil,
		bson.D{{Key: "$cond", Value: bson.A{
			bson.D{{Key: "$eq", Value: bson.A{bson.D{{Key: "$type", Value: "$$v"}}, "string"}}},
			match,
			nil,
		}}},
	}}}))
	if negated {
		res = sqlBoolNot(res)
	}
	return res, nil
}

func sqlInExpr(lhs any, vals []any, not bool) any {
	arr := make(bson.A, 0, len(vals))
	for _, v := range vals {
		arr = append(arr, sqlNormalize(v))
	}
	eqMap := bson.D{{Key: "$map", Value: bson.D{
		{Key: "input", Value: "$$vals"},
		{Key: "as", Value: "v"},
		{Key: "in", Value: bson.D{{Key: "$and", Value: bson.A{
			bson.D{{Key: "$ne", Value: bson.A{"$$v", nil}}},
			bson.D{{Key: "$eq", Value: bson.A{"$$l", "$$v"}}},
		}}}},
	}}}
	nullMap := bson.D{{Key: "$map", Value: bson.D{
		{Key: "input", Value: "$$vals"},
		{Key: "as", Value: "v"},
		{Key: "in", Value: sqlEqNull("$$v")},
	}}}
	inner := bson.D{{Key: "$cond", Value: bson.A{
		sqlEqNull("$$l"),
		nil,
		bson.D{{Key: "$cond", Value: bson.A{
			"$$eq",
			!not,
			bson.D{{Key: "$cond", Value: bson.A{
				"$$hasNull",
				nil,
				not,
			}}},
		}}},
	}}}
	return sqlLet(bson.D{
		{Key: "l", Value: sqlNormalize(lhs)},
		{Key: "vals", Value: arr},
	}, sqlLet(bson.D{
		{Key: "eq", Value: bson.D{{Key: "$anyElementTrue", Value: eqMap}}},
		{Key: "hasNull", Value: bson.D{{Key: "$anyElementTrue", Value: nullMap}}},
	}, inner))
}

func sqlBetweenExpr(lhs, low, high any, not bool) any {
	base := sqlBoolAnd(
		sqlCompareExpr(">=", lhs, low),
		sqlCompareExpr("<=", lhs, high),
	)
	if not {
		return sqlBoolNot(base)
	}
	return base
}
