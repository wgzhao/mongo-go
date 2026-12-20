package sql

import (
	"fmt"
	"strings"

	"go.mongodb.org/mongo-driver/v2/bson"
)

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

	plan.FilterFields = filterIndexFields(plan.Filter)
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

	// 0.5. Predicate pushdown: split top-level AND conjuncts and push base-only
	// WHERE predicates before $lookup / $unwind / WHERE IN (SELECT ...) stages
	// so MongoDB can leverage driving-collection indexes and limit fan-out.
	postWhere := c.stmt.Where
	if c.stmt.Where != nil && (len(c.stmt.Joins) > 0 || containsSubquery(c.stmt.Where)) {
		pushed, remaining := c.partitionWhereForPushdown(c.stmt.Where)
		if pushed != nil {
			pushedFilter, err := c.compileFilter(pushed, c.resolveField)
			if err != nil {
				return nil, err
			}
			if len(pushedFilter) > 0 {
				plan.Pipeline = append(plan.Pipeline, bson.D{{Key: "$match", Value: pushedFilter}})
			}
		}
		postWhere = remaining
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

	// 2. Hoist remaining WHERE IN (SELECT ...) subqueries into $lookup stages, then emit $match
	if postWhere != nil {
		if err := c.hoistWhereSubqueries(postWhere, plan); err != nil {
			return nil, err
		}
		filter, err := c.compileFilter(postWhere, c.resolveField)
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

	plan.FilterFields = filterIndexFields(plan.baseFilterDoc())
	plan.Warnings = c.warnings
	return plan, nil
}

func splitAndConjuncts(e Expr) []Expr {
	if b, ok := e.(*BinaryExpr); ok && b.Op == "AND" {
		return append(splitAndConjuncts(b.Left), splitAndConjuncts(b.Right)...)
	}
	return []Expr{e}
}

func combineAndConjuncts(exprs []Expr) Expr {
	if len(exprs) == 0 {
		return nil
	}
	res := exprs[0]
	for _, e := range exprs[1:] {
		res = &BinaryExpr{Op: "AND", Left: res, Right: e}
	}
	return res
}

func (c *compiler) collectPostJoinFields() map[string]bool {
	blocked := make(map[string]bool)
	for _, j := range c.stmt.Joins {
		if j.Unnest != nil {
			if j.Unnest.Alias != "" {
				blocked[j.Unnest.Alias] = true
			}
			if j.Unnest.OrdinalityAlias != "" {
				blocked[j.Unnest.OrdinalityAlias] = true
			}
			continue
		}
		if eff := j.Table.EffectiveName(); eff != "" {
			blocked[eff] = true
		}
	}
	return blocked
}

func (c *compiler) partitionWhereForPushdown(where Expr) (pushed, remaining Expr) {
	blocked := c.collectPostJoinFields()
	var pushedList, remList []Expr
	for _, conj := range splitAndConjuncts(where) {
		if c.isBaseOnlyExpr(conj, blocked) {
			pushedList = append(pushedList, conj)
		} else {
			remList = append(remList, conj)
		}
	}
	return combineAndConjuncts(pushedList), combineAndConjuncts(remList)
}

func (c *compiler) isBaseOnlyIdent(name string, blocked map[string]bool) bool {
	if dot := strings.IndexByte(name, '.'); dot > 0 {
		prefix := name[:dot]
		if c.unnestTableAliases[prefix] {
			return false
		}
		if _, isJoin := c.joinAliases[prefix]; isJoin {
			return false
		}
	}
	resolved := c.resolveField(name)
	return !hasPathOverlap(resolved, blocked)
}

func (c *compiler) isBaseOnlyExpr(e Expr, blocked map[string]bool) bool {
	if e == nil {
		return true
	}
	switch node := e.(type) {
	case *LiteralExpr:
		return true
	case *IdentExpr:
		return c.isBaseOnlyIdent(node.Name, blocked)
	case *FuncExpr:
		if isAggregateFunc(node.Name) {
			return false
		}
		for _, a := range funcArgs(node) {
			if !c.isBaseOnlyExpr(a, blocked) {
				return false
			}
		}
		return true
	case *CaseExpr:
		if !c.isBaseOnlyExpr(node.Operand, blocked) {
			return false
		}
		for _, w := range node.Whens {
			if !c.isBaseOnlyExpr(w.Cond, blocked) || !c.isBaseOnlyExpr(w.Then, blocked) {
				return false
			}
		}
		return c.isBaseOnlyExpr(node.Else, blocked)
	case *ArithExpr:
		return c.isBaseOnlyExpr(node.Left, blocked) && c.isBaseOnlyExpr(node.Right, blocked)
	case *BinaryExpr:
		return c.isBaseOnlyExpr(node.Left, blocked) && c.isBaseOnlyExpr(node.Right, blocked)
	case *UnaryExpr:
		return c.isBaseOnlyExpr(node.Expr, blocked)
	case *InExpr:
		if !c.isBaseOnlyExpr(node.Expr, blocked) {
			return false
		}
		for _, v := range node.Values {
			if !c.isBaseOnlyExpr(v, blocked) {
				return false
			}
		}
		return true
	case *InSubqueryExpr:
		return false
	case *BetweenExpr:
		return c.isBaseOnlyExpr(node.Expr, blocked) &&
			c.isBaseOnlyExpr(node.Low, blocked) &&
			c.isBaseOnlyExpr(node.High, blocked)
	case *IsNullExpr:
		return c.isBaseOnlyExpr(node.Expr, blocked)
	default:
		return false
	}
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
	var sumNullSpecs []*aggSpec
	for _, spec := range aggList {
		acc, err := c.buildAccumulator(spec.fn)
		if err != nil {
			return err
		}
		groupStage = append(groupStage, bson.E{Key: spec.field, Value: acc})
		if spec.distinct {
			distinctSpecs = append(distinctSpecs, spec)
		} else if spec.fn.Name == "SUM" {
			// SQL SUM returns NULL when every input value is NULL/missing,
			// whereas MongoDB $sum returns 0; track non-null inputs and patch
			// the result after $group.
			cntAcc, err := c.buildNonNullCountAccumulator(spec.fn)
			if err != nil {
				return err
			}
			groupStage = append(groupStage, bson.E{Key: sumNonNullKey(spec.field), Value: cntAcc})
			sumNullSpecs = append(sumNullSpecs, spec)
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

	if len(sumNullSpecs) > 0 {
		addFields := bson.D{}
		for _, spec := range sumNullSpecs {
			addFields = append(addFields, bson.E{
				Key: spec.field,
				Value: bson.D{{Key: "$cond", Value: bson.A{
					bson.D{{Key: "$eq", Value: bson.A{"$" + sumNonNullKey(spec.field), int32(0)}}},
					nil,
					"$" + spec.field,
				}}},
			})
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
	var emptyVals map[string]any
	resolveEmpty := func(name string) string {
		if mapped, ok := aliasToGroupField[name]; ok {
			return mapped
		}
		if path, ok := groupKeyPath[exprKey(&IdentExpr{Name: name}, c.resolveField)]; ok {
			return path
		}
		return name
	}
	if synthesizeEmpty {
		emptyVals = make(map[string]any, len(aggList))
		for _, spec := range aggList {
			if spec.fn.Name == "COUNT" {
				emptyVals[spec.field] = int32(0)
			} else {
				emptyVals[spec.field] = nil
			}
		}
		if c.stmt.Having != nil {
			synthesizeEmpty = c.evalEmptyHaving(c.stmt.Having, resolveEmpty, aggBySig, emptyVals)
		}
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
			if val, ok := c.evalEmptyAggExpr(col.Expr, resolveEmpty, aggBySig, emptyVals); ok {
				emptyVal = val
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

func sumNonNullKey(field string) string {
	return "__nonnull_" + field
}

func (c *compiler) buildNonNullCountAccumulator(fn *FuncExpr) (bson.D, error) {
	args := funcArgs(fn)
	if len(args) != 1 {
		return nil, fmt.Errorf("%s() requires 1 argument", fn.Name)
	}
	val, err := c.compileAggExpr(args[0], c.resolveField)
	if err != nil {
		return nil, err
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
		return nil, fmt.Errorf("unsupported aggregate function %q; %s", fn.Name, SQLSupportMatrixHint)
	}
}
