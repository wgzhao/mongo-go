package sql

import (
	"fmt"
	"strconv"
	"strings"
)

// ParseStmt parses a SQL SELECT, WITH ... SELECT, INSERT, UPDATE, or DELETE statement (with optional EXPLAIN).
func ParseStmt(input string) (Statement, error) {
	return ParseStmtAt(input, 1, 1)
}

// ParseStmtAt parses a SQL statement whose first rune is at 1-based
// (baseLine, baseCol) in the original source (file, stdin stream, or script).
// Reported syntax errors use absolute line/column coordinates.
func ParseStmtAt(input string, baseLine, baseCol int) (Statement, error) {
	tokens, err := tokenizeAt(input, baseLine, baseCol)
	if err != nil {
		return nil, err
	}
	p := &parser{tokens: tokens, src: input, baseLine: baseLine, baseCol: baseCol}
	explain := p.matchKeyword("EXPLAIN")
	analyze := false
	if explain && p.matchKeyword("ANALYZE") {
		analyze = true
	}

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
		tok := p.cur()
		if tok.kind == tokIdent {
			upper := strings.ToUpper(tok.lit)
			switch upper {
			case "CALL", "EXEC", "EXECUTE":
				return nil, p.errAt(tok, "stored procedures are not supported", SQLSupportMatrixHint)
			case "CREATE", "ALTER", "DROP", "TRUNCATE", "GRANT", "REVOKE", "MERGE", "REPLACE":
				return nil, p.errAt(tok, fmt.Sprintf("%s statements are not supported by the SQL subset", upper), SQLSupportMatrixHint)
			case "BEGIN", "COMMIT", "ROLLBACK", "SAVEPOINT":
				return nil, p.errAt(tok, "transaction control statements are not supported", SQLSupportMatrixHint)
			}
		}
		reason := fmt.Sprintf("expected SELECT, INSERT, UPDATE, or DELETE, got %s", formatTokenForErr(tok))
		hint := "start the statement with SELECT, INSERT, UPDATE, DELETE, or WITH"
		if explain && analyze {
			hint = "EXPLAIN ANALYZE must be followed by SELECT"
		} else if explain {
			hint = "EXPLAIN must be followed by SELECT, INSERT, UPDATE, or DELETE"
		} else if tok.kind == tokIdent {
			if sug := suggestKeyword(tok.lit, sqlStatementStarters); sug != "" {
				hint = fmt.Sprintf("%s → %s", tok.lit, sug)
			}
		}
		return nil, p.errAt(tok, reason, hint)
	}

	if analyze {
		switch s := stmt.(type) {
		case *SelectStmt:
			s.Analyze = true
		case *InsertStmt:
			s.Analyze = true
		case *UpdateStmt:
			s.Analyze = true
		case *DeleteStmt:
			s.Analyze = true
		}
	}

	for p.cur().kind == tokSemicolon {
		p.advance()
	}
	if p.cur().kind != tokEOF {
		tok := p.cur()
		if tok.kind == tokIdent {
			switch strings.ToUpper(tok.lit) {
			case "UNION", "INTERSECT", "EXCEPT", "MINUS":
				return nil, p.errAt(tok, "set operations (UNION/INTERSECT/EXCEPT) are not supported", SQLSupportMatrixHint)
			case "RETURNING":
				return nil, p.errAt(tok, "RETURNING is not supported", SQLSupportMatrixHint)
			}
		}
		return nil, newUnexpectedTokenError(p.src, tok, p.baseLine, p.baseCol, sqlClauseSuggestions,
			"remove the extra token or add a clause keyword (WHERE, ORDER BY, LIMIT, ...)")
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
		return nil, newSyntaxError(input, 0, 1, 1, "expected SELECT statement",
			"use ParseStmt for INSERT, UPDATE, or DELETE statements", false, false)
	}
	return sel, nil
}

const maxParseDepth = 256

type paramStyle uint8

const (
	paramStyleNone paramStyle = iota
	paramStylePositional
	paramStyleNumbered
)

type parser struct {
	tokens       []token
	pos          int
	src          string
	baseLine     int
	baseCol      int
	depth        int
	nextParamIdx int
	paramStyle   paramStyle
}

func (p *parser) enterRecursion() error {
	p.depth++
	if p.depth > maxParseDepth {
		return p.errMsg(fmt.Sprintf("query nesting depth exceeds limit of %d", maxParseDepth), "simplify deeply nested expressions or subqueries")
	}
	return nil
}

func (p *parser) leaveRecursion() {
	p.depth--
}

func (p *parser) errAt(tok token, reason, hint string) error {
	return newSyntaxError(p.src, tok.pos, p.baseLine, p.baseCol, reason, hint, tok.kind == tokEOF, false)
}

func (p *parser) errMsg(reason, hint string) error {
	return p.errAt(p.cur(), reason, hint)
}

func (p *parser) got() string {
	return formatTokenForErr(p.cur())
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

// isKeywordTypo reports whether an identifier looks like a one-edit typo of a
// SQL keyword/clause keyword. Implicit table/column aliases must not swallow
// such tokens so the parser can report a did-you-mean error at the typo itself.
func (p *parser) isKeywordTypo(lit string) bool {
	if len([]rune(lit)) < 3 {
		return false
	}
	up := strings.ToUpper(lit)
	for _, kw := range sqlClauseSuggestions {
		if kw == up {
			return false
		}
		if damerauLevenshtein(up, kw) <= 1 {
			return true
		}
	}
	for _, kw := range sqlStatementStarters {
		if kw == up {
			return false
		}
		if damerauLevenshtein(up, kw) <= 1 {
			return true
		}
	}
	return false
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
		return newExpectKeywordError(p.src, p.cur(), kw, p.baseLine, p.baseCol)
	}
	return nil
}

var reservedClauseKeywords = map[string]bool{
	"FROM": true, "WHERE": true, "GROUP": true, "HAVING": true,
	"ORDER": true, "LIMIT": true, "OFFSET": true,
	"JOIN": true, "INNER": true, "LEFT": true, "RIGHT": true, "OUTER": true, "CROSS": true, "ON": true,
	"UNNEST": true,
	"FULL":   true, "UNION": true, "INTERSECT": true, "EXCEPT": true,
	"AND": true, "OR": true, "ASC": true, "DESC": true,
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
	if err := p.enterRecursion(); err != nil {
		return nil, err
	}
	defer p.leaveRecursion()
	if err := p.expectKeyword("WITH"); err != nil {
		return nil, err
	}
	if p.matchKeyword("RECURSIVE") {
		return nil, p.errMsg("WITH RECURSIVE CTEs are not supported", "remove RECURSIVE or rewrite the query with a non-recursive CTE/subquery; "+SQLSupportMatrixHint)
	}
	var ctes []CTEDef
	for {
		if p.cur().kind != tokIdent {
			return nil, p.errMsg(fmt.Sprintf("expected CTE name after WITH, got %s", p.got()), "add a CTE name like WITH name AS (SELECT ...)")
		}
		name := p.advance().lit
		if err := p.expectKeyword("AS"); err != nil {
			return nil, err
		}
		if p.cur().kind != tokLParen {
			return nil, p.errMsg(fmt.Sprintf("expected '(' after CTE %q AS, got %s", name, p.got()), "wrap the CTE query in parentheses")
		}
		p.advance()
		sub, err := p.parseQueryStmt(false)
		if err != nil {
			return nil, err
		}
		if p.cur().kind != tokRParen {
			return nil, p.errMsg(fmt.Sprintf("expected ')' after CTE %q query, got %s", name, p.got()), "add a closing ')' for the CTE query")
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
	if err := p.enterRecursion(); err != nil {
		return nil, err
	}
	defer p.leaveRecursion()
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

	hasTableJoin := false
	for {
		join, ok, err := p.parseJoinClause()
		if err != nil {
			return nil, err
		}
		if !ok {
			break
		}
		if join.Unnest == nil {
			hasTableJoin = true
		}
		stmt.Joins = append(stmt.Joins, join)
	}
	if hasTableJoin && strings.Contains(stmt.From.Name, ".") {
		return nil, p.errAt(token{kind: tokIdent, lit: stmt.From.Name, pos: stmt.From.Pos},
			"cross-database or database-qualified JOIN is not supported",
			"use unqualified collection names from the current database in JOIN queries; "+SQLSupportMatrixHint)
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
		n, param, err := p.parseNonNegIntOrParam("LIMIT")
		if err != nil {
			return nil, err
		}
		if p.cur().kind == tokComma {
			p.advance()
			cnt, cntParam, err := p.parseNonNegIntOrParam("LIMIT count")
			if err != nil {
				return nil, err
			}
			stmt.Offset = n
			stmt.OffsetParam = param
			stmt.Limit = cnt
			stmt.LimitParam = cntParam
		} else {
			stmt.Limit = n
			stmt.LimitParam = param
		}
	}

	if p.matchKeyword("OFFSET") {
		off, param, err := p.parseNonNegIntOrParam("OFFSET")
		if err != nil {
			return nil, err
		}
		stmt.Offset = off
		stmt.OffsetParam = param
	}

	if p.cur().kind == tokIdent {
		switch strings.ToUpper(p.cur().lit) {
		case "UNION", "INTERSECT", "EXCEPT", "MINUS":
			return nil, p.errAt(p.cur(), "set operations (UNION/INTERSECT/EXCEPT) are not supported", SQLSupportMatrixHint)
		}
	}

	return stmt, nil
}

func (p *parser) parseNonNegIntOrParam(label string) (*int64, *ParamExpr, error) {
	if p.cur().kind == tokParam {
		param, err := p.parseParam()
		if err != nil {
			return nil, nil, err
		}
		return nil, param, nil
	}
	if p.cur().kind != tokNumber {
		return nil, nil, p.errMsg(fmt.Sprintf("expected integer or parameter for %s, got %s", label, p.got()), fmt.Sprintf("provide a non-negative integer or parameter placeholder after %s", label))
	}
	n, err := strconv.ParseInt(p.advance().lit, 10, 64)
	if err != nil || n < 0 {
		return nil, nil, p.errMsg(fmt.Sprintf("invalid non-negative integer for %s", label), fmt.Sprintf("provide a non-negative integer after %s", label))
	}
	return &n, nil, nil
}

func (p *parser) parseParam() (*ParamExpr, error) {
	tok := p.advance()
	if tok.lit == "?" {
		if p.paramStyle == paramStyleNumbered {
			return nil, p.errAt(tok, "cannot mix positional (?) and numbered ($N) parameter placeholders", "use either '?' or '$1, $2, ...' consistently in the same statement")
		}
		p.paramStyle = paramStylePositional
		p.nextParamIdx++
		return &ParamExpr{Index: p.nextParamIdx, Raw: "?"}, nil
	}
	if p.paramStyle == paramStylePositional {
		return nil, p.errAt(tok, "cannot mix positional (?) and numbered ($N) parameter placeholders", "use either '?' or '$1, $2, ...' consistently in the same statement")
	}
	p.paramStyle = paramStyleNumbered
	idx, err := strconv.Atoi(tok.lit[1:])
	if err != nil || idx < 1 {
		return nil, p.errAt(tok, fmt.Sprintf("invalid parameter placeholder %s", tok.lit), "numbered parameters start at $1")
	}
	return &ParamExpr{Index: idx, Raw: tok.lit}, nil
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
					return nil, p.errMsg(fmt.Sprintf("expected alias after AS, got %s", p.got()), "add an identifier after AS")
				}
				item.Alias = p.advance().lit
			} else if p.cur().kind == tokIdent && !reservedClauseKeywords[strings.ToUpper(p.cur().lit)] && !p.isKeywordTypo(p.cur().lit) {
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
		ref.Pos = p.cur().pos
		p.advance()
		sub, err := p.parseQueryStmt(false)
		if err != nil {
			return TableRef{}, err
		}
		if p.cur().kind != tokRParen {
			return TableRef{}, p.errMsg(fmt.Sprintf("expected ')' after subquery in FROM/JOIN, got %s", p.got()), "close the subquery with ')'")
		}
		p.advance()
		ref.Subquery = sub
	} else {
		if p.cur().kind != tokIdent {
			return TableRef{}, p.errMsg(fmt.Sprintf("expected collection name, got %s", p.got()), "specify a collection name after FROM/JOIN, or a parenthesized subquery")
		}
		ref.Pos = p.cur().pos
		ref.Name = p.advance().lit
		if p.cur().kind == tokLParen {
			return TableRef{}, p.errAt(p.cur(), fmt.Sprintf("table-valued function %s(...) is not supported", ref.Name), SQLSupportMatrixHint)
		}
	}
	if p.matchKeyword("AS") {
		if p.cur().kind != tokIdent {
			return TableRef{}, p.errMsg(fmt.Sprintf("expected table alias after AS, got %s", p.got()), "add an identifier alias after AS")
		}
		ref.Alias = p.advance().lit
	} else if p.cur().kind == tokIdent && !reservedClauseKeywords[strings.ToUpper(p.cur().lit)] && !p.isKeywordTypo(p.cur().lit) {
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
	case p.isKeyword("RIGHT") || p.isKeyword("FULL"):
		tok := p.cur()
		return JoinClause{}, false, p.errAt(tok, fmt.Sprintf("%s OUTER JOIN is not supported", strings.ToUpper(tok.lit)),
			"rewrite with INNER JOIN or LEFT JOIN, or precompute the result in JS; "+SQLSupportMatrixHint)
	case p.matchKeyword("CROSS"):
		if err := p.expectKeyword("JOIN"); err != nil {
			return JoinClause{}, false, err
		}
		if !p.isKeyword("UNNEST") {
			return JoinClause{}, false, p.errMsg(fmt.Sprintf("CROSS JOIN currently only supports UNNEST(...), got %s", p.got()), "use INNER JOIN or LEFT JOIN ... ON, or CROSS JOIN UNNEST(<array>) AS <alias>; "+SQLSupportMatrixHint)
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
	if tbl.Name != "" && strings.Contains(tbl.Name, ".") {
		return JoinClause{}, false, p.errAt(token{kind: tokIdent, lit: tbl.Name, pos: tbl.Pos},
			"cross-database or database-qualified JOIN is not supported",
			"use unqualified collection names from the current database in JOIN queries; "+SQLSupportMatrixHint)
	}
	if err := p.expectKeyword("ON"); err != nil {
		return JoinClause{}, false, err
	}
	if p.cur().kind != tokIdent {
		return JoinClause{}, false, p.errAt(p.cur(), "JOIN ON only supports equality between two fields; non-equi JOIN is not supported",
			"use JOIN ... ON <left_field> = <right_field>; "+SQLSupportMatrixHint)
	}
	left := p.advance().lit
	if p.cur().kind != tokEq {
		return JoinClause{}, false, p.errAt(p.cur(), "JOIN ON only supports equality between two fields; non-equi JOIN is not supported",
			"use JOIN ... ON <left_field> = <right_field>, or precompute the comparison in JS; "+SQLSupportMatrixHint)
	}
	p.advance()
	if p.cur().kind != tokIdent {
		return JoinClause{}, false, p.errAt(p.cur(), "JOIN ON only supports equality between two fields; non-equi JOIN is not supported",
			"use JOIN ... ON <left_field> = <right_field>; "+SQLSupportMatrixHint)
	}
	right := p.advance().lit
	if !isJoinOnTerminator(p.cur()) {
		return JoinClause{}, false, p.errAt(p.cur(), "complex JOIN ON conditions are not supported; JOIN ON only supports a single equality condition",
			"use one <left_field> = <right_field> condition and move other filters to WHERE; "+SQLSupportMatrixHint)
	}

	return JoinClause{
		Type:       jt,
		Table:      tbl,
		LeftField:  left,
		RightField: right,
	}, true, nil
}

func isJoinOnTerminator(tok token) bool {
	if tok.kind == tokEOF || tok.kind == tokSemicolon || tok.kind == tokComma || tok.kind == tokRParen {
		return true
	}
	if tok.kind != tokIdent {
		return false
	}
	switch strings.ToUpper(tok.lit) {
	case "WHERE", "GROUP", "HAVING", "ORDER", "LIMIT", "OFFSET", "JOIN", "INNER", "LEFT", "RIGHT", "FULL", "CROSS", "OUTER", "UNNEST", "UNION", "INTERSECT", "EXCEPT":
		return true
	}
	return false
}

func (p *parser) parseUnnestClause(allowON bool) (*UnnestClause, error) {
	if err := p.expectKeyword("UNNEST"); err != nil {
		return nil, err
	}
	if p.cur().kind != tokLParen {
		return nil, p.errMsg(fmt.Sprintf("expected '(' after UNNEST, got %s", p.got()), "write UNNEST(<array_expression>) AS <alias>")
	}
	p.advance()
	expr, err := p.parseArithExpr()
	if err != nil {
		return nil, err
	}
	if p.cur().kind != tokRParen {
		return nil, p.errMsg(fmt.Sprintf("expected ')' after UNNEST expression, got %s", p.got()), "close the UNNEST expression with ')'")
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
			return nil, p.errMsg(fmt.Sprintf("expected alias after AS in UNNEST, got %s", p.got()), "add an alias like AS item")
		}
		alias = p.advance().lit
	} else if p.cur().kind == tokIdent && !reservedClauseKeywords[strings.ToUpper(p.cur().lit)] && !p.isKeywordTypo(p.cur().lit) && !strings.EqualFold(p.cur().lit, "WITH") {
		alias = p.advance().lit
	}

	if alias != "" && p.cur().kind == tokLParen {
		p.advance()
		if p.cur().kind != tokIdent {
			return nil, p.errMsg(fmt.Sprintf("expected element alias inside UNNEST AS %s(...), got %s", alias, p.got()), "add the element alias inside the parentheses")
		}
		u.TableAlias = alias
		u.Alias = p.advance().lit
		if p.cur().kind == tokComma {
			p.advance()
			if p.cur().kind != tokIdent {
				return nil, p.errMsg(fmt.Sprintf("expected ordinality alias inside UNNEST AS %s(...), got %s", alias, p.got()), "add the ordinality alias after the comma")
			}
			u.OrdinalityAlias = p.advance().lit
			u.OrdinalityOneBased = true
		}
		if p.cur().kind != tokRParen {
			return nil, p.errMsg(fmt.Sprintf("expected ')' after UNNEST column aliases, got %s", p.got()), "close the alias list with ')'")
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
				return nil, p.errMsg(fmt.Sprintf("expected alias after WITH OFFSET AS, got %s", p.got()), "add an identifier alias after AS")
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
			return nil, p.errMsg("UNNEST(expression) requires an explicit alias (e.g. AS item)", "add AS <alias> after UNNEST(...)")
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
			return nil, p.errMsg("UNNEST JOIN ON only supports ON true / ON 1 = 1; move filter predicates to WHERE", "use ON true and put filters in the WHERE clause")
		}
	}

	return u, nil
}
