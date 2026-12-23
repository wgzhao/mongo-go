package sql

import (
	"fmt"
	"math"
	"reflect"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"
)

// CountParams returns the highest 1-based parameter placeholder index referenced
// anywhere in stmt, or 0 if the statement has no parameter placeholders.
func CountParams(stmt Statement) int {
	maxIdx := 0
	walkStmtParams(stmt, func(p *ParamExpr) {
		if p != nil && p.Index > maxIdx {
			maxIdx = p.Index
		}
	})
	return maxIdx
}

// BindParams validates args against the placeholders in stmt and replaces every
// ParamExpr in-place with a typed LiteralExpr (and resolves LimitParam/OffsetParam).
func BindParams(stmt Statement, args []any) error {
	expected := CountParams(stmt)
	if len(args) < expected {
		return fmt.Errorf("not enough arguments for SQL query: expected %d, got %d", expected, len(args))
	}
	if len(args) > expected {
		return fmt.Errorf("too many arguments for SQL query: expected %d, got %d", expected, len(args))
	}
	if expected == 0 {
		return nil
	}

	normalized := make([]any, len(args))
	for i, arg := range args {
		v, err := normalizeParamValue(arg)
		if err != nil {
			return fmt.Errorf("argument %d: %w", i+1, err)
		}
		normalized[i] = v
	}

	return bindStmtParams(stmt, normalized)
}

// ParseAndCompile parses query, binds args (if any), and compiles the statement
// into a MongoDB execution Plan.
func ParseAndCompile(query string, args ...any) (*Plan, error) {
	stmt, err := ParseStmt(query)
	if err != nil {
		return nil, err
	}
	if err := BindParams(stmt, args); err != nil {
		return nil, err
	}
	return CompileStmt(stmt)
}

func normalizeParamValue(v any) (any, error) {
	if v == nil {
		return nil, nil
	}
	switch x := v.(type) {
	case string, bool, float64, int64:
		return x, nil
	case int:
		return int64(x), nil
	case int8:
		return int64(x), nil
	case int16:
		return int64(x), nil
	case int32:
		return int64(x), nil
	case uint:
		if uint64(x) > math.MaxInt64 {
			return nil, fmt.Errorf("uint value %d overflows int64", x)
		}
		return int64(x), nil
	case uint8:
		return int64(x), nil
	case uint16:
		return int64(x), nil
	case uint32:
		return int64(x), nil
	case uint64:
		if x > math.MaxInt64 {
			return nil, fmt.Errorf("uint64 value %d overflows int64", x)
		}
		return int64(x), nil
	case float32:
		return float64(x), nil
	case time.Time:
		return bson.NewDateTimeFromTime(x), nil
	case []byte:
		cp := make([]byte, len(x))
		copy(cp, x)
		return bson.Binary{Data: cp}, nil
	case bson.DateTime, bson.ObjectID, bson.Decimal128, bson.Regex,
		bson.Binary, bson.Timestamp, bson.Undefined, bson.Null,
		bson.D, bson.M, bson.A:
		return x, nil
	case []any:
		out := make(bson.A, len(x))
		for i, elem := range x {
			nv, err := normalizeParamValue(elem)
			if err != nil {
				return nil, err
			}
			out[i] = nv
		}
		return out, nil
	}

	// Dereference pointers (e.g. *string, *int64, *time.Time).
	rv := reflect.ValueOf(v)
	if rv.Kind() == reflect.Ptr {
		if rv.IsNil() {
			return nil, nil
		}
		return normalizeParamValue(rv.Elem().Interface())
	}

	return v, nil
}

func paramToNonNegInt(label string, v any) (int64, error) {
	n, ok := v.(int64)
	if !ok {
		return 0, fmt.Errorf("%s parameter must be a non-negative integer, got %T", label, v)
	}
	if n < 0 {
		return 0, fmt.Errorf("%s parameter must be non-negative, got %d", label, n)
	}
	return n, nil
}

func walkStmtParams(stmt Statement, fn func(*ParamExpr)) {
	switch s := stmt.(type) {
	case *SelectStmt:
		if s == nil {
			return
		}
		for _, cte := range s.CTEs {
			walkStmtParams(cte.Query, fn)
		}
		for _, item := range s.Columns {
			walkExprParams(item.Expr, fn)
		}
		if s.From.Subquery != nil {
			walkStmtParams(s.From.Subquery, fn)
		}
		for _, j := range s.Joins {
			if j.Table.Subquery != nil {
				walkStmtParams(j.Table.Subquery, fn)
			}
			if j.Unnest != nil {
				walkExprParams(j.Unnest.Expr, fn)
			}
		}
		walkExprParams(s.Where, fn)
		for _, g := range s.GroupBy {
			walkExprParams(g, fn)
		}
		walkExprParams(s.Having, fn)
		for _, o := range s.OrderBy {
			walkExprParams(o.Expr, fn)
		}
		if s.LimitParam != nil {
			fn(s.LimitParam)
		}
		if s.OffsetParam != nil {
			fn(s.OffsetParam)
		}
	case *InsertStmt:
		if s == nil {
			return
		}
		for _, row := range s.Rows {
			for _, e := range row {
				walkExprParams(e, fn)
			}
		}
		if s.OnConflict != nil {
			for _, a := range s.OnConflict.Assignments {
				walkExprParams(a.Value, fn)
			}
		}
	case *UpdateStmt:
		if s == nil {
			return
		}
		for _, a := range s.Assignments {
			walkExprParams(a.Value, fn)
		}
		walkExprParams(s.Where, fn)
	case *DeleteStmt:
		if s == nil {
			return
		}
		walkExprParams(s.Where, fn)
	}
}

func walkExprParams(expr Expr, fn func(*ParamExpr)) {
	if expr == nil {
		return
	}
	switch e := expr.(type) {
	case *ParamExpr:
		fn(e)
	case *FuncExpr:
		for _, a := range e.Args {
			walkExprParams(a, fn)
		}
		if len(e.Args) == 0 && e.Arg != nil {
			walkExprParams(e.Arg, fn)
		}
	case *CaseExpr:
		walkExprParams(e.Operand, fn)
		for _, w := range e.Whens {
			walkExprParams(w.Cond, fn)
			walkExprParams(w.Then, fn)
		}
		walkExprParams(e.Else, fn)
	case *ArithExpr:
		walkExprParams(e.Left, fn)
		walkExprParams(e.Right, fn)
	case *BinaryExpr:
		walkExprParams(e.Left, fn)
		walkExprParams(e.Right, fn)
	case *UnaryExpr:
		walkExprParams(e.Expr, fn)
	case *InExpr:
		walkExprParams(e.Expr, fn)
		for _, v := range e.Values {
			walkExprParams(v, fn)
		}
	case *InSubqueryExpr:
		walkExprParams(e.Expr, fn)
		walkStmtParams(e.Subquery, fn)
	case *BetweenExpr:
		walkExprParams(e.Expr, fn)
		walkExprParams(e.Low, fn)
		walkExprParams(e.High, fn)
	case *IsNullExpr:
		walkExprParams(e.Expr, fn)
	}
}

func bindStmtParams(stmt Statement, args []any) error {
	switch s := stmt.(type) {
	case *SelectStmt:
		if s == nil {
			return nil
		}
		for i := range s.CTEs {
			if err := bindStmtParams(s.CTEs[i].Query, args); err != nil {
				return err
			}
		}
		for i := range s.Columns {
			s.Columns[i].Expr = bindExprParams(s.Columns[i].Expr, args)
		}
		if s.From.Subquery != nil {
			if err := bindStmtParams(s.From.Subquery, args); err != nil {
				return err
			}
		}
		for i := range s.Joins {
			if s.Joins[i].Table.Subquery != nil {
				if err := bindStmtParams(s.Joins[i].Table.Subquery, args); err != nil {
					return err
				}
			}
			if s.Joins[i].Unnest != nil {
				s.Joins[i].Unnest.Expr = bindExprParams(s.Joins[i].Unnest.Expr, args)
			}
		}
		s.Where = bindExprParams(s.Where, args)
		for i := range s.GroupBy {
			s.GroupBy[i] = bindExprParams(s.GroupBy[i], args)
		}
		s.Having = bindExprParams(s.Having, args)
		for i := range s.OrderBy {
			s.OrderBy[i].Expr = bindExprParams(s.OrderBy[i].Expr, args)
		}
		if s.LimitParam != nil {
			n, err := paramToNonNegInt("LIMIT", args[s.LimitParam.Index-1])
			if err != nil {
				return err
			}
			s.Limit = &n
			s.LimitParam = nil
		}
		if s.OffsetParam != nil {
			n, err := paramToNonNegInt("OFFSET", args[s.OffsetParam.Index-1])
			if err != nil {
				return err
			}
			s.Offset = &n
			s.OffsetParam = nil
		}
	case *InsertStmt:
		if s == nil {
			return nil
		}
		for i := range s.Rows {
			for j := range s.Rows[i] {
				s.Rows[i][j] = bindExprParams(s.Rows[i][j], args)
			}
		}
		if s.OnConflict != nil {
			for i := range s.OnConflict.Assignments {
				s.OnConflict.Assignments[i].Value = bindExprParams(s.OnConflict.Assignments[i].Value, args)
			}
		}
	case *UpdateStmt:
		if s == nil {
			return nil
		}
		for i := range s.Assignments {
			s.Assignments[i].Value = bindExprParams(s.Assignments[i].Value, args)
		}
		s.Where = bindExprParams(s.Where, args)
	case *DeleteStmt:
		if s == nil {
			return nil
		}
		s.Where = bindExprParams(s.Where, args)
	}
	return nil
}

func bindExprParams(expr Expr, args []any) Expr {
	if expr == nil {
		return nil
	}
	switch e := expr.(type) {
	case *ParamExpr:
		return &LiteralExpr{Value: args[e.Index-1]}
	case *FuncExpr:
		for i := range e.Args {
			e.Args[i] = bindExprParams(e.Args[i], args)
		}
		if len(e.Args) > 0 {
			e.Arg = e.Args[0]
		} else if e.Arg != nil {
			e.Arg = bindExprParams(e.Arg, args)
		}
		return e
	case *CaseExpr:
		e.Operand = bindExprParams(e.Operand, args)
		for i := range e.Whens {
			e.Whens[i].Cond = bindExprParams(e.Whens[i].Cond, args)
			e.Whens[i].Then = bindExprParams(e.Whens[i].Then, args)
		}
		e.Else = bindExprParams(e.Else, args)
		return e
	case *ArithExpr:
		e.Left = bindExprParams(e.Left, args)
		e.Right = bindExprParams(e.Right, args)
		return e
	case *BinaryExpr:
		e.Left = bindExprParams(e.Left, args)
		e.Right = bindExprParams(e.Right, args)
		return e
	case *UnaryExpr:
		e.Expr = bindExprParams(e.Expr, args)
		return e
	case *InExpr:
		e.Expr = bindExprParams(e.Expr, args)
		for i := range e.Values {
			e.Values[i] = bindExprParams(e.Values[i], args)
		}
		return e
	case *InSubqueryExpr:
		e.Expr = bindExprParams(e.Expr, args)
		_ = bindStmtParams(e.Subquery, args)
		return e
	case *BetweenExpr:
		e.Expr = bindExprParams(e.Expr, args)
		e.Low = bindExprParams(e.Low, args)
		e.High = bindExprParams(e.High, args)
		return e
	case *IsNullExpr:
		e.Expr = bindExprParams(e.Expr, args)
		return e
	default:
		return expr
	}
}
