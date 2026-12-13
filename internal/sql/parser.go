package sql

import (
	"fmt"
	"strconv"
	"strings"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"
)

// IsSQLQuery reports whether input looks like a supported SQL statement
// (SELECT, INSERT, UPDATE, DELETE, or EXPLAIN followed by one of them).
func IsSQLQuery(input string) bool {
	s := strings.TrimSpace(input)
	for {
		if strings.HasPrefix(s, "--") {
			if idx := strings.IndexByte(s, '\n'); idx >= 0 {
				s = strings.TrimSpace(s[idx+1:])
				continue
			}
			return false
		}
		if strings.HasPrefix(s, "/*") {
			if idx := strings.Index(s, "*/"); idx >= 0 {
				s = strings.TrimSpace(s[idx+2:])
				continue
			}
			return false
		}
		break
	}
	fields := strings.Fields(s)
	if len(fields) == 0 {
		return false
	}
	isVerb := func(w string) bool {
		switch strings.ToUpper(w) {
		case "SELECT", "INSERT", "UPDATE", "DELETE":
			return true
		}
		return false
	}
	isWithSQL := func(fs []string) bool {
		// Guard against JS `with (obj) { ... }` statements.
		if len(fs) < 3 || !strings.EqualFold(fs[0], "WITH") || strings.HasPrefix(fs[1], "(") || strings.ContainsAny(fs[1], "(=;") {
			return false
		}
		return strings.EqualFold(fs[2], "AS") || strings.EqualFold(fs[1], "RECURSIVE")
	}
	if isWithSQL(fields) {
		return true
	}
	if isVerb(fields[0]) {
		// Guard against JS assignments/calls like `select = 1`, `select()`, `update = 2`.
		if strings.ContainsAny(fields[0], "(=;") {
			return false
		}
		if len(fields) >= 2 && (strings.HasPrefix(fields[1], "=") || strings.HasPrefix(fields[1], "(")) {
			return false
		}
		// Guard against JS expressions like `delete obj.x` vs `DELETE FROM coll`.
		if strings.EqualFold(fields[0], "DELETE") {
			return len(fields) >= 2 && strings.EqualFold(fields[1], "FROM")
		}
		// Guard against JS identifiers like `update(...)` vs `UPDATE coll SET ...`.
		if strings.EqualFold(fields[0], "UPDATE") {
			return len(fields) >= 3
		}
		// Guard against `insert(...)` vs `INSERT INTO coll ...`.
		if strings.EqualFold(fields[0], "INSERT") {
			return len(fields) >= 2 && strings.EqualFold(fields[1], "INTO")
		}
		return true
	}
	if strings.EqualFold(fields[0], "EXPLAIN") && len(fields) >= 2 && (isVerb(fields[1]) || isWithSQL(fields[1:])) {
		return true
	}
	return false
}

// ParseStmt parses a SQL SELECT, WITH ... SELECT, INSERT, UPDATE, or DELETE statement (with optional EXPLAIN).
func ParseStmt(input string) (Statement, error) {
	tokens, err := tokenize(input)
	if err != nil {
		return nil, err
	}
	p := &parser{tokens: tokens}
	explain := p.matchKeyword("EXPLAIN")

	var stmt Statement
	switch {
	case p.isKeyword("WITH"):
		s, err := p.parseWithSelectStmt(explain)
		if err != nil {
			return nil, err
		}
		stmt = s
	case p.isKeyword("SELECT"):
		s, err := p.parseSelectStmt(explain)
		if err != nil {
			return nil, err
		}
		stmt = s
	case p.isKeyword("INSERT"):
		s, err := p.parseInsertStmt(explain)
		if err != nil {
			return nil, err
		}
		stmt = s
	case p.isKeyword("UPDATE"):
		s, err := p.parseUpdateStmt(explain)
		if err != nil {
			return nil, err
		}
		stmt = s
	case p.isKeyword("DELETE"):
		s, err := p.parseDeleteStmt(explain)
		if err != nil {
			return nil, err
		}
		stmt = s
	default:
		return nil, fmt.Errorf("expected SELECT, INSERT, UPDATE, or DELETE, got %q at position %d", p.cur().lit, p.cur().pos)
	}

	for p.cur().kind == tokSemicolon {
		p.advance()
	}
	if p.cur().kind != tokEOF {
		return nil, fmt.Errorf("unexpected token %q at position %d", p.cur().lit, p.cur().pos)
	}
	return stmt, nil
}

// Parse parses a SQL SELECT (or EXPLAIN SELECT) query into a SelectStmt AST.
func Parse(input string) (*SelectStmt, error) {
	stmt, err := ParseStmt(input)
	if err != nil {
		return nil, err
	}
	sel, ok := stmt.(*SelectStmt)
	if !ok {
		return nil, fmt.Errorf("expected SELECT statement")
	}
	return sel, nil
}

type parser struct {
	tokens []token
	pos    int
}

func (p *parser) cur() token {
	if p.pos >= len(p.tokens) {
		return token{kind: tokEOF}
	}
	return p.tokens[p.pos]
}

func (p *parser) peek(offset int) token {
	idx := p.pos + offset
	if idx < 0 || idx >= len(p.tokens) {
		return token{kind: tokEOF}
	}
	return p.tokens[idx]
}

func (p *parser) advance() token {
	tok := p.cur()
	if p.pos < len(p.tokens) {
		p.pos++
	}
	return tok
}

func (p *parser) isKeyword(kw string) bool {
	return p.cur().kind == tokIdent && strings.EqualFold(p.cur().lit, kw)
}

func (p *parser) matchKeyword(kw string) bool {
	if p.isKeyword(kw) {
		p.advance()
		return true
	}
	return false
}

func (p *parser) expectKeyword(kw string) error {
	if !p.matchKeyword(kw) {
		return fmt.Errorf("expected %s, got %q at position %d", kw, p.cur().lit, p.cur().pos)
	}
	return nil
}

var reservedClauseKeywords = map[string]bool{
	"FROM": true, "WHERE": true, "GROUP": true, "HAVING": true,
	"ORDER": true, "LIMIT": true, "OFFSET": true,
	"JOIN": true, "INNER": true, "LEFT": true, "RIGHT": true, "OUTER": true, "CROSS": true, "ON": true,
	"UNNEST": true,
	"AND":    true, "OR": true, "ASC": true, "DESC": true,
	"SET": true, "VALUES": true, "INTO": true,
	"CASE": true, "WHEN": true, "THEN": true, "ELSE": true, "END": true,
}

func (p *parser) parseQueryStmt(explain bool) (*SelectStmt, error) {
	if p.isKeyword("WITH") {
		return p.parseWithSelectStmt(explain)
	}
	return p.parseSelectStmt(explain)
}

func (p *parser) parseWithSelectStmt(explain bool) (*SelectStmt, error) {
	if err := p.expectKeyword("WITH"); err != nil {
		return nil, err
	}
	if p.matchKeyword("RECURSIVE") {
		return nil, fmt.Errorf("WITH RECURSIVE CTEs are not supported")
	}
	var ctes []CTEDef
	for {
		if p.cur().kind != tokIdent {
			return nil, fmt.Errorf("expected CTE name after WITH, got %q at position %d", p.cur().lit, p.cur().pos)
		}
		name := p.advance().lit
		if err := p.expectKeyword("AS"); err != nil {
			return nil, err
		}
		if p.cur().kind != tokLParen {
			return nil, fmt.Errorf("expected '(' after CTE %q AS, got %q", name, p.cur().lit)
		}
		p.advance()
		sub, err := p.parseQueryStmt(false)
		if err != nil {
			return nil, err
		}
		if p.cur().kind != tokRParen {
			return nil, fmt.Errorf("expected ')' after CTE %q query, got %q", name, p.cur().lit)
		}
		p.advance()
		ctes = append(ctes, CTEDef{Name: name, Query: sub})
		if p.cur().kind != tokComma {
			break
		}
		p.advance()
	}
	stmt, err := p.parseSelectStmt(explain)
	if err != nil {
		return nil, err
	}
	stmt.CTEs = ctes
	return stmt, nil
}

func (p *parser) parseSelectStmt(explain bool) (*SelectStmt, error) {
	stmt := &SelectStmt{Explain: explain}
	if err := p.expectKeyword("SELECT"); err != nil {
		return nil, err
	}
	if p.matchKeyword("DISTINCT") {
		stmt.Distinct = true
	}

	cols, err := p.parseSelectList()
	if err != nil {
		return nil, err
	}
	stmt.Columns = cols

	if err := p.expectKeyword("FROM"); err != nil {
		return nil, err
	}
	fromRef, err := p.parseTableRef()
	if err != nil {
		return nil, err
	}
	stmt.From = fromRef

	for {
		join, ok, err := p.parseJoinClause()
		if err != nil {
			return nil, err
		}
		if !ok {
			break
		}
		stmt.Joins = append(stmt.Joins, join)
	}

	if p.matchKeyword("WHERE") {
		whereExpr, err := p.parseExpr()
		if err != nil {
			return nil, err
		}
		stmt.Where = whereExpr
	}

	if p.matchKeyword("GROUP") {
		if err := p.expectKeyword("BY"); err != nil {
			return nil, err
		}
		for {
			expr, err := p.parseArithExpr()
			if err != nil {
				return nil, err
			}
			stmt.GroupBy = append(stmt.GroupBy, expr)
			if p.cur().kind != tokComma {
				break
			}
			p.advance()
		}
	}

	if p.matchKeyword("HAVING") {
		havingExpr, err := p.parseExpr()
		if err != nil {
			return nil, err
		}
		stmt.Having = havingExpr
	}

	if p.matchKeyword("ORDER") {
		if err := p.expectKeyword("BY"); err != nil {
			return nil, err
		}
		for {
			expr, err := p.parseArithExpr()
			if err != nil {
				return nil, err
			}
			desc := false
			if p.matchKeyword("DESC") {
				desc = true
			} else {
				p.matchKeyword("ASC")
			}
			stmt.OrderBy = append(stmt.OrderBy, OrderItem{Expr: expr, Desc: desc})
			if p.cur().kind != tokComma {
				break
			}
			p.advance()
		}
	}

	if p.matchKeyword("LIMIT") {
		n, err := p.parseNonNegInt("LIMIT")
		if err != nil {
			return nil, err
		}
		if p.cur().kind == tokComma {
			p.advance()
			cnt, err := p.parseNonNegInt("LIMIT count")
			if err != nil {
				return nil, err
			}
			stmt.Offset = &n
			stmt.Limit = &cnt
		} else {
			stmt.Limit = &n
		}
	}

	if p.matchKeyword("OFFSET") {
		off, err := p.parseNonNegInt("OFFSET")
		if err != nil {
			return nil, err
		}
		stmt.Offset = &off
	}

	return stmt, nil
}

func (p *parser) parseInsertStmt(explain bool) (*InsertStmt, error) {
	stmt := &InsertStmt{Explain: explain}
	if err := p.expectKeyword("INSERT"); err != nil {
		return nil, err
	}
	if err := p.expectKeyword("INTO"); err != nil {
		return nil, err
	}
	if p.cur().kind != tokIdent {
		return nil, fmt.Errorf("expected collection name after INSERT INTO, got %q", p.cur().lit)
	}
	stmt.Collection = p.advance().lit

	if p.cur().kind != tokLParen {
		return nil, fmt.Errorf("expected '(' for column list in INSERT INTO %s, got %q", stmt.Collection, p.cur().lit)
	}
	p.advance()
	for {
		if p.cur().kind != tokIdent {
			return nil, fmt.Errorf("expected column name in INSERT column list, got %q", p.cur().lit)
		}
		stmt.Columns = append(stmt.Columns, p.advance().lit)
		if p.cur().kind != tokComma {
			break
		}
		p.advance()
	}
	if p.cur().kind != tokRParen {
		return nil, fmt.Errorf("expected ')' after INSERT column list, got %q", p.cur().lit)
	}
	p.advance()

	if err := p.expectKeyword("VALUES"); err != nil {
		return nil, err
	}

	for {
		if p.cur().kind != tokLParen {
			return nil, fmt.Errorf("expected '(' for VALUES tuple, got %q", p.cur().lit)
		}
		p.advance()
		var row []Expr
		for {
			val, err := p.parsePrimaryExpr()
			if err != nil {
				return nil, err
			}
			row = append(row, val)
			if p.cur().kind != tokComma {
				break
			}
			p.advance()
		}
		if p.cur().kind != tokRParen {
			return nil, fmt.Errorf("expected ')' after VALUES tuple, got %q", p.cur().lit)
		}
		p.advance()

		if len(row) != len(stmt.Columns) {
			return nil, fmt.Errorf("INSERT column count (%d) does not match value count (%d)", len(stmt.Columns), len(row))
		}
		stmt.Rows = append(stmt.Rows, row)

		if p.cur().kind != tokComma {
			break
		}
		p.advance()
	}

	if p.matchKeyword("ON") {
		if err := p.expectKeyword("CONFLICT"); err != nil {
			return nil, err
		}
		oc := &OnConflictClause{}
		if p.cur().kind == tokLParen {
			p.advance()
			for {
				if p.cur().kind != tokIdent {
					return nil, fmt.Errorf("expected column name in ON CONFLICT target, got %q", p.cur().lit)
				}
				oc.TargetColumns = append(oc.TargetColumns, p.advance().lit)
				if p.cur().kind != tokComma {
					break
				}
				p.advance()
			}
			if p.cur().kind != tokRParen {
				return nil, fmt.Errorf("expected ')' after ON CONFLICT target columns, got %q", p.cur().lit)
			}
			p.advance()
		}
		if err := p.expectKeyword("DO"); err != nil {
			return nil, err
		}
		switch {
		case p.matchKeyword("NOTHING"):
			oc.DoNothing = true
		case p.matchKeyword("UPDATE"):
			if err := p.expectKeyword("SET"); err != nil {
				return nil, err
			}
			for {
				if p.cur().kind != tokIdent {
					return nil, fmt.Errorf("expected field name in ON CONFLICT DO UPDATE SET, got %q", p.cur().lit)
				}
				field := p.advance().lit
				if p.cur().kind != tokEq {
					return nil, fmt.Errorf("expected '=' after field %q in ON CONFLICT DO UPDATE SET, got %q", field, p.cur().lit)
				}
				p.advance()
				val, err := p.parseValueExpr()
				if err != nil {
					return nil, err
				}
				oc.Assignments = append(oc.Assignments, Assignment{Field: field, Value: val})
				if p.cur().kind != tokComma {
					break
				}
				p.advance()
			}
		default:
			return nil, fmt.Errorf("expected NOTHING or UPDATE after ON CONFLICT DO, got %q", p.cur().lit)
		}
		stmt.OnConflict = oc
	}

	return stmt, nil
}

func (p *parser) parseUpdateStmt(explain bool) (*UpdateStmt, error) {
	stmt := &UpdateStmt{Explain: explain}
	if err := p.expectKeyword("UPDATE"); err != nil {
		return nil, err
	}
	if p.cur().kind != tokIdent {
		return nil, fmt.Errorf("expected collection name after UPDATE, got %q", p.cur().lit)
	}
	stmt.Collection = p.advance().lit

	if err := p.expectKeyword("SET"); err != nil {
		return nil, err
	}

	for {
		if p.cur().kind != tokIdent {
			return nil, fmt.Errorf("expected field name in UPDATE SET, got %q", p.cur().lit)
		}
		field := p.advance().lit
		if p.cur().kind != tokEq {
			return nil, fmt.Errorf("expected '=' after field %q in UPDATE SET, got %q", field, p.cur().lit)
		}
		p.advance()
		val, err := p.parseValueExpr()
		if err != nil {
			return nil, err
		}
		stmt.Assignments = append(stmt.Assignments, Assignment{Field: field, Value: val})
		if p.cur().kind != tokComma {
			break
		}
		p.advance()
	}

	if p.matchKeyword("WHERE") {
		whereExpr, err := p.parseExpr()
		if err != nil {
			return nil, err
		}
		stmt.Where = whereExpr
	}

	return stmt, nil
}

func (p *parser) parseDeleteStmt(explain bool) (*DeleteStmt, error) {
	stmt := &DeleteStmt{Explain: explain}
	if err := p.expectKeyword("DELETE"); err != nil {
		return nil, err
	}
	if err := p.expectKeyword("FROM"); err != nil {
		return nil, err
	}
	if p.cur().kind != tokIdent {
		return nil, fmt.Errorf("expected collection name after DELETE FROM, got %q", p.cur().lit)
	}
	stmt.Collection = p.advance().lit

	if p.matchKeyword("WHERE") {
		whereExpr, err := p.parseExpr()
		if err != nil {
			return nil, err
		}
		stmt.Where = whereExpr
	}

	return stmt, nil
}

func (p *parser) parseValueExpr() (Expr, error) {
	return p.parseArithExpr()
}

func (p *parser) parseArithExpr() (Expr, error) {
	left, err := p.parseTermExpr()
	if err != nil {
		return nil, err
	}
	return p.parseAddSubTail(left)
}

func (p *parser) parseAddSubTail(left Expr) (Expr, error) {
	for p.cur().kind == tokPlus || p.cur().kind == tokMinus {
		op := p.advance().lit
		right, err := p.parseTermExpr()
		if err != nil {
			return nil, err
		}
		left = &ArithExpr{Op: op, Left: left, Right: right}
	}
	return left, nil
}

func (p *parser) parseTermExpr() (Expr, error) {
	left, err := p.parsePrimaryExpr()
	if err != nil {
		return nil, err
	}
	return p.parseMulDivTail(left)
}

func (p *parser) parseMulDivTail(left Expr) (Expr, error) {
	for p.cur().kind == tokStar || p.cur().kind == tokSlash || p.cur().kind == tokPercent {
		op := p.advance().lit
		right, err := p.parsePrimaryExpr()
		if err != nil {
			return nil, err
		}
		left = &ArithExpr{Op: op, Left: left, Right: right}
	}
	return left, nil
}

func (p *parser) parseNonNegInt(label string) (int64, error) {
	if p.cur().kind != tokNumber {
		return 0, fmt.Errorf("expected integer for %s, got %q", label, p.cur().lit)
	}
	n, err := strconv.ParseInt(p.advance().lit, 10, 64)
	if err != nil || n < 0 {
		return 0, fmt.Errorf("invalid non-negative integer for %s", label)
	}
	return n, nil
}

func (p *parser) parseSelectList() ([]SelectItem, error) {
	var items []SelectItem
	for {
		var item SelectItem
		if p.cur().kind == tokStar {
			p.advance()
			item.Star = true
		} else {
			expr, err := p.parseArithExpr()
			if err != nil {
				return nil, err
			}
			item.Expr = expr
			if p.matchKeyword("AS") {
				if p.cur().kind != tokIdent {
					return nil, fmt.Errorf("expected alias after AS, got %q", p.cur().lit)
				}
				item.Alias = p.advance().lit
			} else if p.cur().kind == tokIdent && !reservedClauseKeywords[strings.ToUpper(p.cur().lit)] {
				item.Alias = p.advance().lit
			}
		}
		items = append(items, item)
		if p.cur().kind != tokComma {
			break
		}
		p.advance()
	}
	return items, nil
}

func (p *parser) parseTableRef() (TableRef, error) {
	var ref TableRef
	if p.cur().kind == tokLParen {
		p.advance()
		sub, err := p.parseQueryStmt(false)
		if err != nil {
			return TableRef{}, err
		}
		if p.cur().kind != tokRParen {
			return TableRef{}, fmt.Errorf("expected ')' after subquery in FROM/JOIN, got %q", p.cur().lit)
		}
		p.advance()
		ref.Subquery = sub
	} else {
		if p.cur().kind != tokIdent {
			return TableRef{}, fmt.Errorf("expected collection name, got %q at position %d", p.cur().lit, p.cur().pos)
		}
		ref.Name = p.advance().lit
	}
	if p.matchKeyword("AS") {
		if p.cur().kind != tokIdent {
			return TableRef{}, fmt.Errorf("expected table alias after AS, got %q", p.cur().lit)
		}
		ref.Alias = p.advance().lit
	} else if p.cur().kind == tokIdent && !reservedClauseKeywords[strings.ToUpper(p.cur().lit)] {
		ref.Alias = p.advance().lit
	}
	return ref, nil
}

func (p *parser) parseJoinClause() (JoinClause, bool, error) {
	// Comma-separated UNNEST: FROM orders o, UNNEST(o.items) AS item
	if p.cur().kind == tokComma && p.peek(1).kind == tokIdent && strings.EqualFold(p.peek(1).lit, "UNNEST") {
		p.advance() // consume ','
		u, err := p.parseUnnestClause(false)
		if err != nil {
			return JoinClause{}, false, err
		}
		return JoinClause{Type: JoinInner, Unnest: u}, true, nil
	}

	var jt JoinType
	allowUnnestON := true
	switch {
	case p.matchKeyword("CROSS"):
		if err := p.expectKeyword("JOIN"); err != nil {
			return JoinClause{}, false, err
		}
		if !p.isKeyword("UNNEST") {
			return JoinClause{}, false, fmt.Errorf("CROSS JOIN currently only supports UNNEST(...), got %q", p.cur().lit)
		}
		jt = JoinInner
		allowUnnestON = false
	case p.matchKeyword("INNER"):
		if err := p.expectKeyword("JOIN"); err != nil {
			return JoinClause{}, false, err
		}
		jt = JoinInner
	case p.matchKeyword("LEFT"):
		p.matchKeyword("OUTER")
		if err := p.expectKeyword("JOIN"); err != nil {
			return JoinClause{}, false, err
		}
		jt = JoinLeft
	case p.matchKeyword("JOIN"):
		jt = JoinInner
	default:
		return JoinClause{}, false, nil
	}

	if p.isKeyword("UNNEST") {
		u, err := p.parseUnnestClause(allowUnnestON)
		if err != nil {
			return JoinClause{}, false, err
		}
		return JoinClause{Type: jt, Unnest: u}, true, nil
	}

	tbl, err := p.parseTableRef()
	if err != nil {
		return JoinClause{}, false, err
	}
	if err := p.expectKeyword("ON"); err != nil {
		return JoinClause{}, false, err
	}
	if p.cur().kind != tokIdent {
		return JoinClause{}, false, fmt.Errorf("expected field name in JOIN ON, got %q", p.cur().lit)
	}
	left := p.advance().lit
	if p.cur().kind != tokEq {
		return JoinClause{}, false, fmt.Errorf("expected '=' in JOIN ON, got %q", p.cur().lit)
	}
	p.advance()
	if p.cur().kind != tokIdent {
		return JoinClause{}, false, fmt.Errorf("expected field name in JOIN ON, got %q", p.cur().lit)
	}
	right := p.advance().lit

	return JoinClause{
		Type:       jt,
		Table:      tbl,
		LeftField:  left,
		RightField: right,
	}, true, nil
}

func (p *parser) parseUnnestClause(allowON bool) (*UnnestClause, error) {
	if err := p.expectKeyword("UNNEST"); err != nil {
		return nil, err
	}
	if p.cur().kind != tokLParen {
		return nil, fmt.Errorf("expected '(' after UNNEST, got %q", p.cur().lit)
	}
	p.advance()
	expr, err := p.parseArithExpr()
	if err != nil {
		return nil, err
	}
	if p.cur().kind != tokRParen {
		return nil, fmt.Errorf("expected ')' after UNNEST expression, got %q", p.cur().lit)
	}
	p.advance()

	u := &UnnestClause{Expr: expr}
	withOrdinality := false
	if p.isKeyword("WITH") && p.peek(1).kind == tokIdent && strings.EqualFold(p.peek(1).lit, "ORDINALITY") {
		p.advance()
		p.advance()
		withOrdinality = true
		u.OrdinalityOneBased = true
	}

	var alias string
	if p.matchKeyword("AS") {
		if p.cur().kind != tokIdent {
			return nil, fmt.Errorf("expected alias after AS in UNNEST, got %q", p.cur().lit)
		}
		alias = p.advance().lit
	} else if p.cur().kind == tokIdent && !reservedClauseKeywords[strings.ToUpper(p.cur().lit)] && !strings.EqualFold(p.cur().lit, "WITH") {
		alias = p.advance().lit
	}

	if alias != "" && p.cur().kind == tokLParen {
		p.advance()
		if p.cur().kind != tokIdent {
			return nil, fmt.Errorf("expected element alias inside UNNEST AS %s(...), got %q", alias, p.cur().lit)
		}
		u.TableAlias = alias
		u.Alias = p.advance().lit
		if p.cur().kind == tokComma {
			p.advance()
			if p.cur().kind != tokIdent {
				return nil, fmt.Errorf("expected ordinality alias inside UNNEST AS %s(...), got %q", alias, p.cur().lit)
			}
			u.OrdinalityAlias = p.advance().lit
			u.OrdinalityOneBased = true
		}
		if p.cur().kind != tokRParen {
			return nil, fmt.Errorf("expected ')' after UNNEST column aliases, got %q", p.cur().lit)
		}
		p.advance()
	} else {
		u.Alias = alias
	}

	if p.isKeyword("WITH") && p.peek(1).kind == tokIdent && strings.EqualFold(p.peek(1).lit, "OFFSET") {
		p.advance()
		p.advance()
		u.OrdinalityOneBased = false
		if p.matchKeyword("AS") {
			if p.cur().kind != tokIdent {
				return nil, fmt.Errorf("expected alias after WITH OFFSET AS, got %q", p.cur().lit)
			}
			u.OrdinalityAlias = p.advance().lit
		} else if p.cur().kind == tokIdent && !reservedClauseKeywords[strings.ToUpper(p.cur().lit)] {
			u.OrdinalityAlias = p.advance().lit
		} else {
			u.OrdinalityAlias = "offset"
		}
	}

	if u.Alias == "" {
		if id, ok := expr.(*IdentExpr); ok {
			parts := strings.Split(id.Name, ".")
			u.Alias = parts[len(parts)-1]
		} else {
			return nil, fmt.Errorf("UNNEST(expression) requires an explicit alias (e.g. AS item)")
		}
	}
	if withOrdinality && u.OrdinalityAlias == "" {
		u.OrdinalityAlias = "ordinality"
	}

	if allowON && p.matchKeyword("ON") {
		onExpr, err := p.parseExpr()
		if err != nil {
			return nil, err
		}
		if !isTrivialTrueExpr(onExpr) {
			return nil, fmt.Errorf("UNNEST JOIN ON only supports ON true / ON 1 = 1; move filter predicates to WHERE")
		}
	}

	return u, nil
}

func isTrivialTrueExpr(e Expr) bool {
	switch node := e.(type) {
	case *LiteralExpr:
		b, ok := node.Value.(bool)
		return ok && b
	case *BinaryExpr:
		l, okL := node.Left.(*LiteralExpr)
		r, okR := node.Right.(*LiteralExpr)
		if okL && okR {
			m, ok := evalConstCompare(node.Op, l.Value, r.Value)
			return ok && m
		}
	}
	return false
}

func (p *parser) parseExpr() (Expr, error) {
	return p.parseOrExpr()
}

func (p *parser) parseOrExpr() (Expr, error) {
	left, err := p.parseAndExpr()
	if err != nil {
		return nil, err
	}
	for p.matchKeyword("OR") {
		right, err := p.parseAndExpr()
		if err != nil {
			return nil, err
		}
		left = &BinaryExpr{Op: "OR", Left: left, Right: right}
	}
	return left, nil
}

func (p *parser) parseAndExpr() (Expr, error) {
	left, err := p.parseNotExpr()
	if err != nil {
		return nil, err
	}
	for p.matchKeyword("AND") {
		right, err := p.parseNotExpr()
		if err != nil {
			return nil, err
		}
		left = &BinaryExpr{Op: "AND", Left: left, Right: right}
	}
	return left, nil
}

func (p *parser) parseNotExpr() (Expr, error) {
	if p.matchKeyword("NOT") {
		inner, err := p.parseNotExpr()
		if err != nil {
			return nil, err
		}
		return &UnaryExpr{Op: "NOT", Expr: inner}, nil
	}
	return p.parseComparisonExpr()
}

func (p *parser) parseComparisonExpr() (Expr, error) {
	var left Expr
	var err error
	if p.cur().kind == tokLParen {
		p.advance()
		inner, err := p.parseExpr()
		if err != nil {
			return nil, err
		}
		if p.cur().kind != tokRParen {
			return nil, fmt.Errorf("expected ')', got %q at position %d", p.cur().lit, p.cur().pos)
		}
		p.advance()
		// Allow parenthesized arithmetic expressions like (a + b) * 2 > 10.
		left, err = p.parseMulDivTail(inner)
		if err != nil {
			return nil, err
		}
		left, err = p.parseAddSubTail(left)
		if err != nil {
			return nil, err
		}
	} else {
		left, err = p.parseArithExpr()
		if err != nil {
			return nil, err
		}
	}

	if p.matchKeyword("IS") {
		not := p.matchKeyword("NOT")
		if err := p.expectKeyword("NULL"); err != nil {
			return nil, err
		}
		return &IsNullExpr{Expr: left, Not: not}, nil
	}

	if p.isKeyword("NOT") {
		next := p.peek(1)
		if next.kind == tokIdent {
			upper := strings.ToUpper(next.lit)
			if upper == "IN" || upper == "BETWEEN" || upper == "LIKE" || upper == "ILIKE" {
				p.advance()
				return p.parsePostfixPredicate(left, true)
			}
		}
	}
	if p.isKeyword("IN") || p.isKeyword("BETWEEN") || p.isKeyword("LIKE") || p.isKeyword("ILIKE") {
		return p.parsePostfixPredicate(left, false)
	}

	var op string
	switch p.cur().kind {
	case tokEq:
		op = "="
	case tokNeq:
		op = "!="
	case tokLt:
		op = "<"
	case tokLte:
		op = "<="
	case tokGt:
		op = ">"
	case tokGte:
		op = ">="
	default:
		return left, nil
	}
	p.advance()
	right, err := p.parseArithExpr()
	if err != nil {
		return nil, err
	}
	return &BinaryExpr{Op: op, Left: left, Right: right}, nil
}

func (p *parser) parsePostfixPredicate(left Expr, negated bool) (Expr, error) {
	switch {
	case p.matchKeyword("IN"):
		if p.cur().kind != tokLParen {
			return nil, fmt.Errorf("expected '(' after IN, got %q", p.cur().lit)
		}
		p.advance()
		if p.isKeyword("SELECT") || p.isKeyword("WITH") {
			sub, err := p.parseQueryStmt(false)
			if err != nil {
				return nil, err
			}
			if p.cur().kind != tokRParen {
				return nil, fmt.Errorf("expected ')' after IN subquery, got %q", p.cur().lit)
			}
			p.advance()
			return &InSubqueryExpr{Expr: left, Subquery: sub, Not: negated}, nil
		}
		var vals []Expr
		for {
			v, err := p.parseArithExpr()
			if err != nil {
				return nil, err
			}
			vals = append(vals, v)
			if p.cur().kind != tokComma {
				break
			}
			p.advance()
		}
		if p.cur().kind != tokRParen {
			return nil, fmt.Errorf("expected ')' after IN list, got %q", p.cur().lit)
		}
		p.advance()
		return &InExpr{Expr: left, Values: vals, Not: negated}, nil

	case p.matchKeyword("BETWEEN"):
		low, err := p.parseArithExpr()
		if err != nil {
			return nil, err
		}
		if err := p.expectKeyword("AND"); err != nil {
			return nil, err
		}
		high, err := p.parseArithExpr()
		if err != nil {
			return nil, err
		}
		return &BetweenExpr{Expr: left, Low: low, High: high, Not: negated}, nil

	case p.matchKeyword("LIKE"):
		right, err := p.parseArithExpr()
		if err != nil {
			return nil, err
		}
		op := "LIKE"
		if negated {
			op = "NOT LIKE"
		}
		return &BinaryExpr{Op: op, Left: left, Right: right}, nil

	case p.matchKeyword("ILIKE"):
		right, err := p.parseArithExpr()
		if err != nil {
			return nil, err
		}
		op := "ILIKE"
		if negated {
			op = "NOT ILIKE"
		}
		return &BinaryExpr{Op: op, Left: left, Right: right}, nil
	}
	return nil, fmt.Errorf("unexpected token %q", p.cur().lit)
}

func (p *parser) parsePrimaryExpr() (Expr, error) {
	tok := p.cur()
	switch tok.kind {
	case tokLParen:
		p.advance()
		inner, err := p.parseExpr()
		if err != nil {
			return nil, err
		}
		if p.cur().kind != tokRParen {
			return nil, fmt.Errorf("expected ')', got %q at position %d", p.cur().lit, p.cur().pos)
		}
		p.advance()
		return inner, nil
	case tokString:
		p.advance()
		return &LiteralExpr{Value: tok.lit}, nil
	case tokNumber:
		p.advance()
		if strings.Contains(tok.lit, ".") {
			f, err := strconv.ParseFloat(tok.lit, 64)
			if err != nil {
				return nil, fmt.Errorf("invalid float %q: %w", tok.lit, err)
			}
			return &LiteralExpr{Value: f}, nil
		}
		n, err := strconv.ParseInt(tok.lit, 10, 64)
		if err != nil {
			return nil, fmt.Errorf("invalid integer %q: %w", tok.lit, err)
		}
		return &LiteralExpr{Value: n}, nil
	case tokIdent:
		upper := strings.ToUpper(tok.lit)
		if upper == "CASE" {
			return p.parseCaseExpr()
		}
		if upper == "TRUE" {
			p.advance()
			return &LiteralExpr{Value: true}, nil
		}
		if upper == "FALSE" {
			p.advance()
			return &LiteralExpr{Value: false}, nil
		}
		if upper == "NULL" {
			p.advance()
			return &LiteralExpr{Value: nil}, nil
		}
		if p.peek(1).kind == tokLParen {
			fnName := strings.ToUpper(p.advance().lit)
			p.advance() // consume '('

			// BSON helper literal constructors: ObjectId(...) and ISODate(...)
			if fnName == "OBJECTID" {
				if p.cur().kind == tokRParen {
					p.advance()
					return &LiteralExpr{Value: bson.NewObjectID()}, nil
				}
				if p.cur().kind != tokString {
					return nil, fmt.Errorf("ObjectId() requires a hex string literal")
				}
				hexStr := p.advance().lit
				if p.cur().kind != tokRParen {
					return nil, fmt.Errorf("expected ')' in ObjectId(), got %q", p.cur().lit)
				}
				p.advance()
				oid, err := bson.ObjectIDFromHex(hexStr)
				if err != nil {
					return nil, fmt.Errorf("invalid ObjectId %q: %w", hexStr, err)
				}
				return &LiteralExpr{Value: oid}, nil
			}
			if fnName == "ISODATE" {
				if p.cur().kind == tokRParen {
					p.advance()
					return &LiteralExpr{Value: bson.NewDateTimeFromTime(time.Now().UTC())}, nil
				}
				if p.cur().kind != tokString {
					return nil, fmt.Errorf("ISODate() requires an ISO-8601 string literal")
				}
				raw := p.advance().lit
				if p.cur().kind != tokRParen {
					return nil, fmt.Errorf("expected ')' in ISODate(), got %q", p.cur().lit)
				}
				p.advance()
				t, err := parseISODate(raw)
				if err != nil {
					return nil, fmt.Errorf("invalid ISODate %q: %w", raw, err)
				}
				return &LiteralExpr{Value: bson.NewDateTimeFromTime(t)}, nil
			}

			fn := &FuncExpr{Name: fnName}
			if p.cur().kind == tokStar {
				p.advance()
				fn.Star = true
			} else if p.cur().kind != tokRParen {
				if p.matchKeyword("DISTINCT") {
					fn.Distinct = true
				}
				for {
					arg, err := p.parseArithExpr()
					if err != nil {
						return nil, err
					}
					fn.Args = append(fn.Args, arg)
					if p.cur().kind != tokComma {
						break
					}
					p.advance()
				}
				if len(fn.Args) > 0 {
					fn.Arg = fn.Args[0]
				}
			}
			if p.cur().kind != tokRParen {
				return nil, fmt.Errorf("expected ')' in function call %s, got %q", fnName, p.cur().lit)
			}
			p.advance()
			return fn, nil
		}
		p.advance()
		return &IdentExpr{Name: tok.lit}, nil
	default:
		return nil, fmt.Errorf("unexpected token %q at position %d", tok.lit, tok.pos)
	}
}

func (p *parser) parseCaseExpr() (*CaseExpr, error) {
	if err := p.expectKeyword("CASE"); err != nil {
		return nil, err
	}
	ce := &CaseExpr{}
	if !p.isKeyword("WHEN") {
		operand, err := p.parseArithExpr()
		if err != nil {
			return nil, err
		}
		ce.Operand = operand
	}
	for p.matchKeyword("WHEN") {
		var cond Expr
		var err error
		if ce.Operand != nil {
			cond, err = p.parseArithExpr()
		} else {
			cond, err = p.parseExpr()
		}
		if err != nil {
			return nil, err
		}
		if err := p.expectKeyword("THEN"); err != nil {
			return nil, err
		}
		thenExpr, err := p.parseArithExpr()
		if err != nil {
			return nil, err
		}
		ce.Whens = append(ce.Whens, CaseWhen{Cond: cond, Then: thenExpr})
	}
	if len(ce.Whens) == 0 {
		return nil, fmt.Errorf("CASE expression requires at least one WHEN branch")
	}
	if p.matchKeyword("ELSE") {
		elseExpr, err := p.parseArithExpr()
		if err != nil {
			return nil, err
		}
		ce.Else = elseExpr
	}
	if err := p.expectKeyword("END"); err != nil {
		return nil, err
	}
	return ce, nil
}

func parseISODate(s string) (time.Time, error) {
	for _, layout := range []string{
		time.RFC3339Nano,
		time.RFC3339,
		"2006-01-02T15:04:05",
		"2006-01-02 15:04:05",
		"2006-01-02",
	} {
		if t, err := time.Parse(layout, s); err == nil {
			return t.UTC(), nil
		}
	}
	return time.Time{}, fmt.Errorf("unrecognized ISO-8601 date format")
}

// IsIncompleteSQL reports whether a SQL buffer needs more lines before execution.
func IsIncompleteSQL(input string) bool {
	if !IsSQLQuery(input) {
		return false
	}
	tokens, err := tokenize(input)
	if err != nil {
		return strings.Contains(err.Error(), "unterminated")
	}
	// Find last non-EOF token.
	lastIdx := len(tokens) - 2
	if lastIdx >= 0 && tokens[lastIdx].kind == tokSemicolon {
		return false
	}
	// Once a SQL statement spans multiple lines, wait for a terminating semicolon.
	if strings.Contains(input, "\n") {
		return true
	}
	if _, err := ParseStmt(input); err != nil {
		return strings.Contains(err.Error(), `got ""`)
	}
	return false
}

// IsContinuationLine reports whether a line begins with a SQL clause keyword
// that continues a preceding SQL statement (e.g. FROM, WHERE, ORDER BY).
func IsContinuationLine(line string) bool {
	s := stripLeadingSQLComments(line)
	if s == "" {
		return false
	}
	fields := strings.Fields(s)
	if len(fields) == 0 {
		return false
	}
	return reservedClauseKeywords[strings.ToUpper(fields[0])]
}

// IsSQLCommentOrBlank reports whether a line contains only whitespace and/or SQL comments.
func IsSQLCommentOrBlank(line string) bool {
	return stripLeadingSQLComments(line) == ""
}

func stripLeadingSQLComments(input string) string {
	s := strings.TrimSpace(input)
	for {
		if strings.HasPrefix(s, "--") {
			if idx := strings.IndexByte(s, '\n'); idx >= 0 {
				s = strings.TrimSpace(s[idx+1:])
				continue
			}
			return ""
		}
		if strings.HasPrefix(s, "/*") {
			if idx := strings.Index(s, "*/"); idx >= 0 {
				s = strings.TrimSpace(s[idx+2:])
				continue
			}
			return ""
		}
		break
	}
	return s
}

// SplitStatements splits a SQL script into individual semicolon-delimited statements,
// ignoring semicolons inside quotes, comments, or parentheses.
func SplitStatements(src string) []string {
	var (
		stmts          []string
		start          int
		paren          int
		inSingle       bool
		inDouble       bool
		inBacktick     bool
		inLineComment  bool
		inBlockComment bool
		escaped        bool
	)
	for i := 0; i < len(src); i++ {
		c := src[i]
		var next byte
		if i+1 < len(src) {
			next = src[i+1]
		}
		if inLineComment {
			if c == '\n' {
				inLineComment = false
			}
			continue
		}
		if inBlockComment {
			if c == '*' && next == '/' {
				inBlockComment = false
				i++
			}
			continue
		}
		if escaped {
			escaped = false
			continue
		}
		if c == '\\' && inSingle {
			escaped = true
			continue
		}
		if inSingle {
			if c == '\'' {
				if next == '\'' {
					i++
				} else {
					inSingle = false
				}
			}
			continue
		}
		if inDouble {
			if c == '"' {
				inDouble = false
			}
			continue
		}
		if inBacktick {
			if c == '`' {
				inBacktick = false
			}
			continue
		}
		if c == '-' && next == '-' {
			inLineComment = true
			i++
			continue
		}
		if c == '/' && next == '*' {
			inBlockComment = true
			i++
			continue
		}
		switch c {
		case '\'':
			inSingle = true
		case '"':
			inDouble = true
		case '`':
			inBacktick = true
		case '(':
			paren++
		case ')':
			if paren > 0 {
				paren--
			}
		case ';':
			if paren == 0 {
				if part := strings.TrimSpace(src[start:i]); stripLeadingSQLComments(part) != "" {
					stmts = append(stmts, part)
				}
				start = i + 1
			}
		}
	}
	if tail := strings.TrimSpace(src[start:]); stripLeadingSQLComments(tail) != "" {
		stmts = append(stmts, tail)
	}
	return stmts
}
