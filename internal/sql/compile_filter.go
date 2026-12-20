package sql

import (
	"fmt"
	"math"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"

	"go.mongodb.org/mongo-driver/v2/bson"

	"github.com/wgzhao/mongo-go/internal/bsonutil"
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
		return bson.D{{Key: "$expr", Value: sqlTruthExpr(agg)}}, nil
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
			if len(l) == 0 && len(r) == 0 {
				return bson.D{}, nil
			}
			if len(l) == 0 {
				return r, nil
			}
			if len(r) == 0 {
				return l, nil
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
			if len(l) == 0 || len(r) == 0 {
				return bson.D{}, nil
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
			// SQL three-valued logic: any comparison with NULL is UNKNOWN and
			// therefore can never satisfy WHERE/HAVING (use IS [NOT] NULL instead).
			if lit.Value == nil {
				return bson.D{{Key: "$expr", Value: false}}, nil
			}
			val := lit.Value
			if aggBySig == nil && (node.Op == "=" || node.Op == "!=") {
				val = c.maybeCoerceObjectID(field, val)
			}
			switch node.Op {
			case "=":
				return bson.D{{Key: field, Value: val}}, nil
			case "!=":
				// MongoDB $ne alone also matches missing/null fields; SQL != is
				// UNKNOWN for NULL, so require an existing non-null field too.
				return bson.D{{Key: "$and", Value: bson.A{
					bson.D{{Key: field, Value: bson.D{{Key: "$ne", Value: val}}}},
					bson.D{{Key: field, Value: bson.D{{Key: "$ne", Value: nil}}}},
				}}}, nil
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
			regexPat, err := sqlLikeToRegexWithEscape(pat, node.Escape)
			if err != nil {
				return nil, err
			}
			re := bson.Regex{Pattern: regexPat, Options: opts}
			if node.Op == "NOT LIKE" || node.Op == "NOT ILIKE" {
				// SQL NOT LIKE is TRUE only for non-NULL strings that do not match;
				// MongoDB $not alone would also match missing, null, and non-string values.
				return bson.D{{Key: "$and", Value: bson.A{
					bson.D{{Key: field, Value: bson.D{{Key: "$type", Value: "string"}}}},
					bson.D{{Key: field, Value: bson.D{{Key: "$not", Value: re}}}},
				}}}, nil
			}
			return bson.D{{Key: field, Value: re}}, nil
		}

	case *UnaryExpr:
		if node.Op == "NOT" {
			// $nor cannot distinguish FALSE from UNKNOWN; use the 3-valued
			// expression compiler so NOT (NULL comparison) stays UNKNOWN.
			return compileAsExpr(node)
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
		hasNull := false
		for _, ve := range node.Values {
			lit := ve.(*LiteralExpr)
			if lit.Value == nil {
				hasNull = true
				continue
			}
			val := lit.Value
			if aggBySig == nil {
				val = c.maybeCoerceObjectID(field, val)
			}
			vals = append(vals, val)
		}
		if node.Not {
			// x NOT IN (..., NULL) is never TRUE under SQL three-valued logic.
			if hasNull || len(vals) == 0 {
				return bson.D{{Key: "$expr", Value: false}}, nil
			}
			// MongoDB $nin alone matches missing fields; SQL NOT IN is UNKNOWN
			// for NULL, so require an existing non-null field.
			return bson.D{{Key: "$and", Value: bson.A{
				bson.D{{Key: field, Value: bson.D{{Key: "$nin", Value: vals}}}},
				bson.D{{Key: field, Value: bson.D{{Key: "$ne", Value: nil}}}},
			}}}, nil
		}
		if len(vals) == 0 {
			// x IN (NULL) is UNKNOWN for every row.
			return bson.D{{Key: "$expr", Value: false}}, nil
		}
		return bson.D{{Key: field, Value: bson.D{{Key: "$in", Value: vals}}}}, nil

	case *InSubqueryExpr:
		tmpField, ok := c.subqueryLookup[node]
		if !ok {
			return nil, fmt.Errorf("IN (SELECT ...) subquery is only supported in SELECT WHERE clauses (not UPDATE/DELETE or HAVING); run two queries (fetch keys first, then filter with IN (...)) or use a JOIN; %s", SQLSupportMatrixHint)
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
		if !isSimpleLHS || !ok1 || !ok2 || low.Value == nil || high.Value == nil {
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
		if node.Value == nil {
			return bson.D{{Key: "$expr", Value: false}}, nil
		}
		if b, ok := node.Value.(bool); ok {
			if b {
				return bson.D{}, nil
			}
			return bson.D{{Key: "$expr", Value: false}}, nil
		}
		if n, ok := literalNumber(node); ok {
			if n == 0 {
				return bson.D{{Key: "$expr", Value: false}}, nil
			}
			return bson.D{}, nil
		}
	}

	return nil, fmt.Errorf("unsupported filter expression")
}

func (c *compiler) evalEmptyAggExpr(expr Expr, resolve func(string) string, aggBySig map[string]*aggSpec, vals map[string]any) (any, bool) {
	if expr == nil {
		return nil, true
	}
	switch node := expr.(type) {
	case *LiteralExpr:
		return node.Value, true
	case *IdentExpr:
		v, exists := vals[resolve(node.Name)]
		return v, exists
	case *FuncExpr:
		if isAggregateFunc(node.Name) {
			if node.Name == "COUNT" {
				return int32(0), true
			}
			if spec, ok := aggBySig[c.funcSignature(node)]; ok {
				if v, exists := vals[spec.field]; exists {
					return v, true
				}
			}
			return nil, true
		}
		return c.evalEmptyScalarFunc(node, resolve, aggBySig, vals)
	case *ArithExpr:
		lv, okL := c.evalEmptyAggExpr(node.Left, resolve, aggBySig, vals)
		rv, okR := c.evalEmptyAggExpr(node.Right, resolve, aggBySig, vals)
		if !okL || !okR {
			return nil, false
		}
		if lv == nil || rv == nil {
			return nil, true
		}
		return evalConstArith(node.Op, lv, rv)
	case *CaseExpr:
		if node.Operand == nil {
			for _, w := range node.Whens {
				state := c.evalEmptyBool(w.Cond, resolve, aggBySig, vals)
				if state == emptyBoolUnevaluable {
					return nil, false
				}
				if state == emptyBoolTrue {
					return c.evalEmptyAggExpr(w.Then, resolve, aggBySig, vals)
				}
			}
		} else {
			opVal, ok := c.evalEmptyAggExpr(node.Operand, resolve, aggBySig, vals)
			if !ok {
				return nil, false
			}
			if opVal != nil {
				for _, w := range node.Whens {
					cv, okC := c.evalEmptyAggExpr(w.Cond, resolve, aggBySig, vals)
					if !okC {
						return nil, false
					}
					if m, cmpOK := evalConstCompare("=", opVal, cv); cmpOK && m {
						return c.evalEmptyAggExpr(w.Then, resolve, aggBySig, vals)
					}
				}
			}
		}
		if node.Else != nil {
			return c.evalEmptyAggExpr(node.Else, resolve, aggBySig, vals)
		}
		return nil, true
	case *BinaryExpr, *UnaryExpr, *IsNullExpr, *InExpr, *BetweenExpr:
		switch c.evalEmptyBool(node, resolve, aggBySig, vals) {
		case emptyBoolTrue:
			return true, true
		case emptyBoolFalse:
			return false, true
		case emptyBoolNull:
			return nil, true
		default:
			return nil, false
		}
	}
	return nil, false
}

func (c *compiler) evalEmptyScalarFunc(fn *FuncExpr, resolve func(string) string, aggBySig map[string]*aggSpec, vals map[string]any) (any, bool) {
	args := funcArgs(fn)
	evalArg := func(i int) (any, bool) {
		if i < 0 || i >= len(args) {
			return nil, false
		}
		return c.evalEmptyAggExpr(args[i], resolve, aggBySig, vals)
	}
	switch fn.Name {
	case "COALESCE", "IFNULL":
		for i := range args {
			v, ok := evalArg(i)
			if !ok {
				return nil, false
			}
			if v != nil {
				return v, true
			}
		}
		return nil, true
	case "NULLIF":
		a, okA := evalArg(0)
		b, okB := evalArg(1)
		if !okA || !okB {
			return nil, false
		}
		if a == nil {
			return nil, true
		}
		if b != nil {
			if m, cmpOK := evalConstCompare("=", a, b); cmpOK && m {
				return nil, true
			}
		}
		return a, true
	case "ABS":
		v, ok := evalArg(0)
		if !ok || v == nil {
			return nil, ok
		}
		if i, okI := bsonutil.ExactInt64(v); okI {
			if i < 0 {
				return -i, true
			}
			return i, true
		}
		if f, okF := toFloat64(v); okF {
			return math.Abs(f), true
		}
	case "FLOOR":
		v, ok := evalArg(0)
		if !ok || v == nil {
			return nil, ok
		}
		if f, okF := toFloat64(v); okF {
			return math.Floor(f), true
		}
	case "CEIL", "CEILING":
		v, ok := evalArg(0)
		if !ok || v == nil {
			return nil, ok
		}
		if f, okF := toFloat64(v); okF {
			return math.Ceil(f), true
		}
	case "ROUND":
		v, ok := evalArg(0)
		if !ok || v == nil {
			return nil, ok
		}
		f, okF := toFloat64(v)
		if !okF {
			return nil, false
		}
		places := int64(0)
		if len(args) >= 2 {
			pv, okP := evalArg(1)
			if !okP || pv == nil {
				return nil, okP
			}
			p, okI := bsonutil.ExactInt64(pv)
			if !okI {
				return nil, false
			}
			places = p
		}
		// Match MongoDB $round semantics (round half to even).
		if places == 0 {
			return math.RoundToEven(f), true
		}
		if places > 0 {
			pow := math.Pow(10, float64(places))
			if math.IsInf(pow, 0) || pow == 0 {
				return nil, false
			}
			return math.RoundToEven(f*pow) / pow, true
		}
		div := math.Pow(10, float64(-places))
		if math.IsInf(div, 0) || div == 0 {
			return nil, false
		}
		return math.RoundToEven(f/div) * div, true
	case "LOWER", "LCASE":
		v, ok := evalArg(0)
		if !ok || v == nil {
			return nil, ok
		}
		if s, okS := v.(string); okS {
			return strings.ToLower(s), true
		}
	case "UPPER", "UCASE":
		v, ok := evalArg(0)
		if !ok || v == nil {
			return nil, ok
		}
		if s, okS := v.(string); okS {
			return strings.ToUpper(s), true
		}
	case "LENGTH", "CHAR_LENGTH", "CHARACTER_LENGTH":
		v, ok := evalArg(0)
		if !ok || v == nil {
			return nil, ok
		}
		if s, okS := v.(string); okS {
			return int64(utf8.RuneCountInString(s)), true
		}
	case "TRIM", "LTRIM", "RTRIM":
		v, ok := evalArg(0)
		if !ok || v == nil {
			return nil, ok
		}
		s, okS := v.(string)
		if !okS {
			return nil, false
		}
		if len(args) == 2 {
			cv, okC := evalArg(1)
			if !okC || cv == nil {
				return nil, okC
			}
			cutset, okCS := cv.(string)
			if !okCS {
				return nil, false
			}
			switch fn.Name {
			case "LTRIM":
				return strings.TrimLeft(s, cutset), true
			case "RTRIM":
				return strings.TrimRight(s, cutset), true
			default:
				return strings.Trim(s, cutset), true
			}
		}
		switch fn.Name {
		case "LTRIM":
			return strings.TrimLeftFunc(s, unicode.IsSpace), true
		case "RTRIM":
			return strings.TrimRightFunc(s, unicode.IsSpace), true
		default:
			return strings.TrimSpace(s), true
		}
	case "SUBSTR", "SUBSTRING":
		v, ok := evalArg(0)
		if !ok || v == nil {
			return nil, ok
		}
		s, okS := v.(string)
		if !okS {
			return nil, false
		}
		sv, okStart := evalArg(1)
		if !okStart || sv == nil {
			return nil, okStart
		}
		start1, okI := bsonutil.ExactInt64(sv)
		if !okI {
			return nil, false
		}
		runes := []rune(s)
		startIdx := int(start1 - 1)
		if startIdx < 0 {
			startIdx = 0
		}
		if len(args) >= 3 {
			lv, okLen := evalArg(2)
			if !okLen || lv == nil {
				return nil, okLen
			}
			length, okLI := bsonutil.ExactInt64(lv)
			if !okLI || length < 0 {
				return nil, false
			}
			if startIdx >= len(runes) || length == 0 {
				return "", true
			}
			endIdx := startIdx + int(length)
			if endIdx > len(runes) {
				endIdx = len(runes)
			}
			return string(runes[startIdx:endIdx]), true
		}
		if startIdx >= len(runes) {
			return "", true
		}
		return string(runes[startIdx:]), true
	case "LEFT", "RIGHT":
		v, ok := evalArg(0)
		if !ok || v == nil {
			return nil, ok
		}
		s, okS := v.(string)
		if !okS {
			return nil, false
		}
		nv, okN := evalArg(1)
		if !okN || nv == nil {
			return nil, okN
		}
		n, okI := bsonutil.ExactInt64(nv)
		if !okI || n < 0 {
			return nil, false
		}
		runes := []rune(s)
		if int(n) >= len(runes) {
			return s, true
		}
		if fn.Name == "LEFT" {
			return string(runes[:n]), true
		}
		return string(runes[len(runes)-int(n):]), true
	case "REPLACE":
		v, ok := evalArg(0)
		if !ok || v == nil {
			return nil, ok
		}
		fv, okF := evalArg(1)
		if !okF || fv == nil {
			return nil, okF
		}
		rv, okR := evalArg(2)
		if !okR || rv == nil {
			return nil, okR
		}
		s, okS := v.(string)
		find, okFS := fv.(string)
		repl, okRS := rv.(string)
		if !okS || !okFS || !okRS {
			return nil, false
		}
		return strings.ReplaceAll(s, find, repl), true
	case "STRPOS", "INSTR":
		v, ok := evalArg(0)
		if !ok || v == nil {
			return nil, ok
		}
		sv, okSub := evalArg(1)
		if !okSub || sv == nil {
			return nil, okSub
		}
		s, okS := v.(string)
		sub, okSS := sv.(string)
		if !okS || !okSS {
			return nil, false
		}
		idx := strings.Index(s, sub)
		if idx < 0 {
			return int64(0), true
		}
		return int64(utf8.RuneCountInString(s[:idx]) + 1), true
	case "CONCAT":
		var sb strings.Builder
		for i := range args {
			v, ok := evalArg(i)
			if !ok {
				return nil, false
			}
			if v == nil {
				return nil, true
			}
			sb.WriteString(fmt.Sprint(v))
		}
		return sb.String(), true
	}
	return nil, false
}

func evalConstArith(op string, a, b any) (any, bool) {
	if a == nil || b == nil {
		return nil, true
	}
	ai, okAI := bsonutil.ExactInt64(a)
	bi, okBI := bsonutil.ExactInt64(b)
	if okAI && okBI {
		switch op {
		case "+":
			return ai + bi, true
		case "-":
			return ai - bi, true
		case "*":
			return ai * bi, true
		case "/":
			if bi == 0 {
				return nil, false
			}
			if ai%bi == 0 {
				return ai / bi, true
			}
			return float64(ai) / float64(bi), true
		case "%":
			if bi == 0 {
				return nil, false
			}
			return ai % bi, true
		}
	}
	af, okA := toFloat64(a)
	bf, okB := toFloat64(b)
	if okA && okB {
		switch op {
		case "+":
			return af + bf, true
		case "-":
			return af - bf, true
		case "*":
			return af * bf, true
		case "/":
			if bf == 0 {
				return nil, false
			}
			return af / bf, true
		case "%":
			if bf == 0 {
				return nil, false
			}
			return math.Mod(af, bf), true
		}
	}
	return nil, false
}

type emptyBoolState uint8

const (
	emptyBoolUnevaluable emptyBoolState = iota
	emptyBoolFalse
	emptyBoolTrue
	emptyBoolNull
)

func (c *compiler) evalEmptyHaving(expr Expr, resolve func(string) string, aggBySig map[string]*aggSpec, vals map[string]any) bool {
	return c.evalEmptyBool(expr, resolve, aggBySig, vals) == emptyBoolTrue
}

func (c *compiler) evalEmptyBool(expr Expr, resolve func(string) string, aggBySig map[string]*aggSpec, vals map[string]any) emptyBoolState {
	resolveVal := func(e Expr) (any, bool) {
		return c.evalEmptyAggExpr(e, resolve, aggBySig, vals)
	}

	switch node := expr.(type) {
	case *BinaryExpr:
		switch node.Op {
		case "AND":
			l := c.evalEmptyBool(node.Left, resolve, aggBySig, vals)
			r := c.evalEmptyBool(node.Right, resolve, aggBySig, vals)
			if l == emptyBoolFalse || r == emptyBoolFalse {
				return emptyBoolFalse
			}
			if l == emptyBoolUnevaluable || r == emptyBoolUnevaluable {
				return emptyBoolUnevaluable
			}
			if l == emptyBoolNull || r == emptyBoolNull {
				return emptyBoolNull
			}
			return emptyBoolTrue
		case "OR":
			l := c.evalEmptyBool(node.Left, resolve, aggBySig, vals)
			r := c.evalEmptyBool(node.Right, resolve, aggBySig, vals)
			if l == emptyBoolTrue || r == emptyBoolTrue {
				return emptyBoolTrue
			}
			if l == emptyBoolUnevaluable || r == emptyBoolUnevaluable {
				return emptyBoolUnevaluable
			}
			if l == emptyBoolNull || r == emptyBoolNull {
				return emptyBoolNull
			}
			return emptyBoolFalse
		case "=", "!=", "<", "<=", ">", ">=":
			lv, okL := resolveVal(node.Left)
			rv, okR := resolveVal(node.Right)
			if !okL || !okR {
				return emptyBoolUnevaluable
			}
			if lv == nil || rv == nil {
				return emptyBoolNull
			}
			m, ok := evalConstCompare(node.Op, lv, rv)
			if !ok {
				return emptyBoolUnevaluable
			}
			if m {
				return emptyBoolTrue
			}
			return emptyBoolFalse
		case "LIKE", "ILIKE", "NOT LIKE", "NOT ILIKE":
			lv, okL := resolveVal(node.Left)
			rv, okR := resolveVal(node.Right)
			if !okL || !okR {
				return emptyBoolUnevaluable
			}
			if lv == nil || rv == nil {
				return emptyBoolNull
			}
			ls, okLS := lv.(string)
			pat, okPat := rv.(string)
			if !okLS || !okPat {
				return emptyBoolUnevaluable
			}
			rePat, err := sqlLikeToRegexWithEscape(pat, node.Escape)
			if err != nil {
				return emptyBoolUnevaluable
			}
			if node.Op == "ILIKE" || node.Op == "NOT ILIKE" {
				rePat = "(?i)" + rePat
			}
			matched, err := regexp.MatchString(rePat, ls)
			if err != nil {
				return emptyBoolUnevaluable
			}
			if node.Op == "NOT LIKE" || node.Op == "NOT ILIKE" {
				matched = !matched
			}
			if matched {
				return emptyBoolTrue
			}
			return emptyBoolFalse
		}
	case *UnaryExpr:
		if node.Op == "NOT" {
			switch c.evalEmptyBool(node.Expr, resolve, aggBySig, vals) {
			case emptyBoolTrue:
				return emptyBoolFalse
			case emptyBoolFalse:
				return emptyBoolTrue
			case emptyBoolNull:
				return emptyBoolNull
			default:
				return emptyBoolUnevaluable
			}
		}
	case *IsNullExpr:
		v, ok := resolveVal(node.Expr)
		if !ok {
			return emptyBoolUnevaluable
		}
		isNull := v == nil
		if node.Not {
			isNull = !isNull
		}
		if isNull {
			return emptyBoolTrue
		}
		return emptyBoolFalse
	case *InExpr:
		lv, ok := resolveVal(node.Expr)
		if !ok {
			return emptyBoolUnevaluable
		}
		if lv == nil {
			return emptyBoolNull
		}
		hasUnevaluable := false
		hasNull := false
		for _, ve := range node.Values {
			rv, okR := resolveVal(ve)
			if !okR {
				hasUnevaluable = true
				continue
			}
			if rv == nil {
				hasNull = true
				continue
			}
			if m, cmpOK := evalConstCompare("=", lv, rv); cmpOK && m {
				if node.Not {
					return emptyBoolFalse
				}
				return emptyBoolTrue
			}
		}
		if hasUnevaluable {
			return emptyBoolUnevaluable
		}
		if hasNull {
			return emptyBoolNull
		}
		if node.Not {
			return emptyBoolTrue
		}
		return emptyBoolFalse
	case *BetweenExpr:
		lv, okL := resolveVal(node.Expr)
		lo, ok1 := resolveVal(node.Low)
		hi, ok2 := resolveVal(node.High)
		if !okL || !ok1 || !ok2 {
			return emptyBoolUnevaluable
		}
		if lv == nil || lo == nil || hi == nil {
			return emptyBoolNull
		}
		gte, okA := evalConstCompare(">=", lv, lo)
		lte, okB := evalConstCompare("<=", lv, hi)
		if !okA || !okB {
			return emptyBoolUnevaluable
		}
		inRange := gte && lte
		if node.Not {
			inRange = !inRange
		}
		if inRange {
			return emptyBoolTrue
		}
		return emptyBoolFalse
	case *LiteralExpr:
		if b, ok := node.Value.(bool); ok {
			if b {
				return emptyBoolTrue
			}
			return emptyBoolFalse
		}
	}
	return emptyBoolUnevaluable
}

func evalConstCompare(op string, a, b any) (bool, bool) {
	// SQL three-valued logic: comparisons with NULL evaluate to UNKNOWN (falsy in WHERE/HAVING).
	if a == nil || b == nil {
		return false, true
	}
	// Exact int64 comparison (avoids float64 precision loss for large 64-bit integers).
	ai, okAI := bsonutil.ExactInt64(a)
	bi, okBI := bsonutil.ExactInt64(b)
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

// sqlLikeToRegex converts a SQL LIKE pattern (% and _) into an anchored regex
// without a custom escape character.
func sqlLikeToRegex(pattern string) string {
	re, _ := sqlLikeToRegexWithEscape(pattern, "")
	return re
}

// sqlLikeToRegexWithEscape converts a SQL LIKE pattern into an anchored regular
// expression. All non-wildcard characters (including regex metacharacters and
// non-ASCII runes) are quoted; ESCAPE marks the next character as a literal.
func sqlLikeToRegexWithEscape(pattern, escape string) (string, error) {
	var esc rune
	if escape != "" {
		runes := []rune(escape)
		if len(runes) != 1 {
			return "", fmt.Errorf("LIKE ESCAPE must be exactly one character")
		}
		esc = runes[0]
	}
	var sb strings.Builder
	sb.WriteByte('^')
	runes := []rune(pattern)
	for i := 0; i < len(runes); i++ {
		r := runes[i]
		if esc != 0 && r == esc {
			i++
			if i >= len(runes) {
				return "", fmt.Errorf("LIKE pattern ends with the ESCAPE character %q", string(esc))
			}
			sb.WriteString(regexp.QuoteMeta(string(runes[i])))
			continue
		}
		switch r {
		case '%':
			sb.WriteString(".*")
		case '_':
			sb.WriteByte('.')
		default:
			sb.WriteString(regexp.QuoteMeta(string(r)))
		}
	}
	sb.WriteByte('$')
	return sb.String(), nil
}
