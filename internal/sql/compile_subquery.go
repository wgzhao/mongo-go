package sql

import (
	"fmt"
	"strings"

	"go.mongodb.org/mongo-driver/v2/bson"
)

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

func (c *compiler) checkCorrelatedRefs(outerAliases map[string]bool) error {
	checkIdent := func(name string) error {
		if dot := strings.IndexByte(name, '.'); dot > 0 {
			prefix := name[:dot]
			if !c.baseAliases[prefix] && !c.unnestTableAliases[prefix] {
				if _, isJoin := c.joinAliases[prefix]; !isJoin && outerAliases[prefix] {
					return fmt.Errorf("correlated subquery referencing outer alias %q is not supported; run two queries (fetch inner keys first, then filter with IN (...)) or use a JOIN; %s", prefix, SQLSupportMatrixHint)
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
	case *CaseExpr:
		if containsSubquery(node.Operand) || containsSubquery(node.Else) {
			return true
		}
		for _, w := range node.Whens {
			if containsSubquery(w.Cond) || containsSubquery(w.Then) {
				return true
			}
		}
	}
	return false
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
	case *CaseExpr:
		if err := c.hoistWhereSubqueries(node.Operand, plan); err != nil {
			return err
		}
		for _, w := range node.Whens {
			if err := c.hoistWhereSubqueries(w.Cond, plan); err != nil {
				return err
			}
			if err := c.hoistWhereSubqueries(w.Then, plan); err != nil {
				return err
			}
		}
		return c.hoistWhereSubqueries(node.Else, plan)
	case *InSubqueryExpr:
		sub, err := compileToSubquery(node.Subquery, compileScope{ctes: c.ctes, pendingCTEs: c.pendingCTEs, outerAliases: c.allVisibleAliases()})
		if err != nil {
			return fmt.Errorf("IN subquery: %w", err)
		}
		if sub.HasStar || len(sub.Columns) != 1 {
			return fmt.Errorf("IN subquery must return exactly 1 column; select one column or run two queries and filter the keys in JS/IN (...); %s", SQLSupportMatrixHint)
		}
		lhsExpr, err := c.compileAggExpr(node.Expr, c.resolveField)
		if err != nil {
			return fmt.Errorf("IN subquery LHS: %w", err)
		}
		idx := len(c.subqueryFields)
		tmpField := fmt.Sprintf("__sub_%d", idx)
		letVar := fmt.Sprintf("mgIn%d", idx)
		lookupPipe := clonePipeline(sub.Pipeline)
		subColRef := "$" + sub.Columns[0]
		var matchCond any = bson.D{{Key: "$eq", Value: bson.A{subColRef, "$$" + letVar}}}
		if node.Not {
			// SQL NOT IN is UNKNOWN when the subquery returns any NULL (null or
			// missing field). Pull in NULL rows too so a non-empty lookup makes
			// NOT IN fail for every outer row.
			matchCond = bson.D{{Key: "$or", Value: bson.A{
				bson.D{{Key: "$eq", Value: bson.A{subColRef, "$$" + letVar}}},
				bson.D{{Key: "$eq", Value: bson.A{bson.D{{Key: "$ifNull", Value: bson.A{subColRef, nil}}}, nil}}},
			}}}
		}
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
							matchCond,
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
