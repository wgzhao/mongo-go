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
	_ = visitStmtParams(stmt, func(p *ParamExpr) (Expr, error) {
		if p.Index > maxIdx {
			maxIdx = p.Index
		}
		return p, nil
	}, nil)
	return maxIdx
}

// BindParams validates args against the placeholders in stmt and replaces every
// ParamExpr in-place with a typed LiteralExpr (and resolves LimitParam/OffsetParam).
//
// Only scalar and safe BSON value types (including arrays of those types) are
// permitted. Document/map types (bson.D, bson.M, map[string]any, structs) are
// rejected to prevent MongoDB query-operator injection (such as {"$ne": null}).
func BindParams(stmt Statement, args []any) error {
	maxIdx := 0
	used := make(map[int]bool)
	_ = visitStmtParams(stmt, func(p *ParamExpr) (Expr, error) {
		if p.Index > maxIdx {
			maxIdx = p.Index
		}
		used[p.Index] = true
		return p, nil
	}, nil)

	for i := 1; i <= maxIdx; i++ {
		if !used[i] {
			return fmt.Errorf("gap in numbered parameter placeholders: $%d is not used", i)
		}
	}
	if len(args) < maxIdx {
		return fmt.Errorf("not enough arguments for SQL query: expected %d, got %d", maxIdx, len(args))
	}
	if len(args) > maxIdx {
		return fmt.Errorf("too many arguments for SQL query: expected %d, got %d", maxIdx, len(args))
	}
	if maxIdx == 0 {
		return nil
	}

	normalized := make([]any, len(args))
	for i, arg := range args {
		v, err := NormalizeParamValue(arg)
		if err != nil {
			return fmt.Errorf("argument %d: %w", i+1, err)
		}
		normalized[i] = v
	}

	return visitStmtParams(stmt,
		func(p *ParamExpr) (Expr, error) {
			return &LiteralExpr{Value: normalized[p.Index-1]}, nil
		},
		func(label string, p *ParamExpr) (int64, error) {
			return paramToNonNegInt(label, normalized[p.Index-1])
		},
	)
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

// NormalizeParamValue validates and normalizes a Go/BSON query parameter value.
// Document/map and unknown types are rejected to prevent MongoDB operator injection.
func NormalizeParamValue(v any) (any, error) {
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
		bson.Binary, bson.Timestamp, bson.Undefined, bson.Null:
		return x, nil
	case bson.A:
		return normalizeSliceParam(x)
	case []any:
		return normalizeSliceParam(x)
	}

	// Dereference pointers to allowed scalar/BSON types (e.g. *string, *int64, *time.Time).
	rv := reflect.ValueOf(v)
	if rv.Kind() == reflect.Ptr {
		if rv.IsNil() {
			return nil, nil
		}
		return NormalizeParamValue(rv.Elem().Interface())
	}

	return nil, fmt.Errorf("unsupported parameter type %T (only scalar, BSON primitive, and array values are allowed)", v)
}

func normalizeSliceParam(elems []any) (bson.A, error) {
	out := make(bson.A, len(elems))
	for i, elem := range elems {
		nv, err := NormalizeParamValue(elem)
		if err != nil {
			return nil, fmt.Errorf("array element %d: %w", i, err)
		}
		out[i] = nv
	}
	return out, nil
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

type paramExprFn func(*ParamExpr) (Expr, error)
type paramIntFn func(label string, p *ParamExpr) (int64, error)

// visitStmtParams walks every parameter placeholder in stmt once.
// When intFn is non-nil, LimitParam and OffsetParam are resolved into Limit/Offset
// and cleared; when intFn is nil, they are passed to exprFn for read-only inspection.
func visitStmtParams(stmt Statement, exprFn paramExprFn, intFn paramIntFn) error {
	switch s := stmt.(type) {
	case *SelectStmt:
		if s == nil {
			return nil
		}
		for i := range s.CTEs {
			if err := visitStmtParams(s.CTEs[i].Query, exprFn, intFn); err != nil {
				return err
			}
		}
		for i := range s.Columns {
			e, err := visitExprParams(s.Columns[i].Expr, exprFn, intFn)
			if err != nil {
				return err
			}
			s.Columns[i].Expr = e
		}
		if s.From.Subquery != nil {
			if err := visitStmtParams(s.From.Subquery, exprFn, intFn); err != nil {
				return err
			}
		}
		for i := range s.Joins {
			if s.Joins[i].Table.Subquery != nil {
				if err := visitStmtParams(s.Joins[i].Table.Subquery, exprFn, intFn); err != nil {
					return err
				}
			}
			if s.Joins[i].Unnest != nil {
				e, err := visitExprParams(s.Joins[i].Unnest.Expr, exprFn, intFn)
				if err != nil {
					return err
				}
				s.Joins[i].Unnest.Expr = e
			}
		}
		var err error
		if s.Where, err = visitExprParams(s.Where, exprFn, intFn); err != nil {
			return err
		}
		for i := range s.GroupBy {
			if s.GroupBy[i], err = visitExprParams(s.GroupBy[i], exprFn, intFn); err != nil {
				return err
			}
		}
		if s.Having, err = visitExprParams(s.Having, exprFn, intFn); err != nil {
			return err
		}
		for i := range s.OrderBy {
			if s.OrderBy[i].Expr, err = visitExprParams(s.OrderBy[i].Expr, exprFn, intFn); err != nil {
				return err
			}
		}
		if s.LimitParam != nil {
			if intFn != nil {
				n, err := intFn("LIMIT", s.LimitParam)
				if err != nil {
					return err
				}
				s.Limit = &n
				s.LimitParam = nil
			} else if _, err := exprFn(s.LimitParam); err != nil {
				return err
			}
		}
		if s.OffsetParam != nil {
			if intFn != nil {
				n, err := intFn("OFFSET", s.OffsetParam)
				if err != nil {
					return err
				}
				s.Offset = &n
				s.OffsetParam = nil
			} else if _, err := exprFn(s.OffsetParam); err != nil {
				return err
			}
		}
	case *InsertStmt:
		if s == nil {
			return nil
		}
		for i := range s.Rows {
			for j := range s.Rows[i] {
				e, err := visitExprParams(s.Rows[i][j], exprFn, intFn)
				if err != nil {
					return err
				}
				s.Rows[i][j] = e
			}
		}
		if s.OnConflict != nil {
			for i := range s.OnConflict.Assignments {
				e, err := visitExprParams(s.OnConflict.Assignments[i].Value, exprFn, intFn)
				if err != nil {
					return err
				}
				s.OnConflict.Assignments[i].Value = e
			}
		}
	case *UpdateStmt:
		if s == nil {
			return nil
		}
		for i := range s.Assignments {
			e, err := visitExprParams(s.Assignments[i].Value, exprFn, intFn)
			if err != nil {
				return err
			}
			s.Assignments[i].Value = e
		}
		var err error
		if s.Where, err = visitExprParams(s.Where, exprFn, intFn); err != nil {
			return err
		}
	case *DeleteStmt:
		if s == nil {
			return nil
		}
		var err error
		if s.Where, err = visitExprParams(s.Where, exprFn, intFn); err != nil {
			return err
		}
	}
	return nil
}

func visitExprParams(expr Expr, exprFn paramExprFn, intFn paramIntFn) (Expr, error) {
	if expr == nil {
		return nil, nil
	}
	var err error
	switch e := expr.(type) {
	case *ParamExpr:
		return exprFn(e)
	case *FuncExpr:
		for i := range e.Args {
			if e.Args[i], err = visitExprParams(e.Args[i], exprFn, intFn); err != nil {
				return nil, err
			}
		}
		if len(e.Args) > 0 {
			e.Arg = e.Args[0]
		} else if e.Arg != nil {
			if e.Arg, err = visitExprParams(e.Arg, exprFn, intFn); err != nil {
				return nil, err
			}
		}
		return e, nil
	case *CaseExpr:
		if e.Operand, err = visitExprParams(e.Operand, exprFn, intFn); err != nil {
			return nil, err
		}
		for i := range e.Whens {
			if e.Whens[i].Cond, err = visitExprParams(e.Whens[i].Cond, exprFn, intFn); err != nil {
				return nil, err
			}
			if e.Whens[i].Then, err = visitExprParams(e.Whens[i].Then, exprFn, intFn); err != nil {
				return nil, err
			}
		}
		if e.Else, err = visitExprParams(e.Else, exprFn, intFn); err != nil {
			return nil, err
		}
		return e, nil
	case *ArithExpr:
		if e.Left, err = visitExprParams(e.Left, exprFn, intFn); err != nil {
			return nil, err
		}
		if e.Right, err = visitExprParams(e.Right, exprFn, intFn); err != nil {
			return nil, err
		}
		return e, nil
	case *BinaryExpr:
		if e.Left, err = visitExprParams(e.Left, exprFn, intFn); err != nil {
			return nil, err
		}
		if e.Right, err = visitExprParams(e.Right, exprFn, intFn); err != nil {
			return nil, err
		}
		return e, nil
	case *UnaryExpr:
		if e.Expr, err = visitExprParams(e.Expr, exprFn, intFn); err != nil {
			return nil, err
		}
		return e, nil
	case *InExpr:
		if e.Expr, err = visitExprParams(e.Expr, exprFn, intFn); err != nil {
			return nil, err
		}
		for i := range e.Values {
			if e.Values[i], err = visitExprParams(e.Values[i], exprFn, intFn); err != nil {
				return nil, err
			}
		}
		return e, nil
	case *InSubqueryExpr:
		if e.Expr, err = visitExprParams(e.Expr, exprFn, intFn); err != nil {
			return nil, err
		}
		if err := visitStmtParams(e.Subquery, exprFn, intFn); err != nil {
			return nil, err
		}
		return e, nil
	case *BetweenExpr:
		if e.Expr, err = visitExprParams(e.Expr, exprFn, intFn); err != nil {
			return nil, err
		}
		if e.Low, err = visitExprParams(e.Low, exprFn, intFn); err != nil {
			return nil, err
		}
		if e.High, err = visitExprParams(e.High, exprFn, intFn); err != nil {
			return nil, err
		}
		return e, nil
	case *IsNullExpr:
		if e.Expr, err = visitExprParams(e.Expr, exprFn, intFn); err != nil {
			return nil, err
		}
		return e, nil
	default:
		return expr, nil
	}
}
