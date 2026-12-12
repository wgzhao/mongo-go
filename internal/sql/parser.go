package sql

import (
	"fmt"
	"strconv"
	"strings"
)

// IsSQLQuery reports whether input looks like a SELECT or EXPLAIN SELECT statement.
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
	first := strings.ToUpper(fields[0])
	if first == "SELECT" {
		return true
	}
	if first == "EXPLAIN" && len(fields) >= 2 && strings.ToUpper(fields[1]) == "SELECT" {
		return true
	}
	return false
}

// Parse parses a SQL SELECT (or EXPLAIN SELECT) query into a SelectStmt AST.
func Parse(input string) (*SelectStmt, error) {
	tokens, err := tokenize(input)
	if err != nil {
		return nil, err
	}
	p := &parser{tokens: tokens}
	stmt, err := p.parseSelectStmt()
	if err != nil {
		return nil, err
	}
	for p.cur().kind == tokSemicolon {
		p.advance()
	}
	if p.cur().kind != tokEOF {
		return nil, fmt.Errorf("unexpected token %q at position %d", p.cur().lit, p.cur().pos)
	}
	return stmt, nil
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
	"JOIN": true, "INNER": true, "LEFT": true, "RIGHT": true, "OUTER": true, "ON": true,
	"AND": true, "OR": true, "ASC": true, "DESC": true,
}

func (p *parser) parseSelectStmt() (*SelectStmt, error) {
	stmt := &SelectStmt{}
	if p.matchKeyword("EXPLAIN") {
		stmt.Explain = true
	}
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
			if p.cur().kind != tokIdent {
				return nil, fmt.Errorf("expected column name in GROUP BY, got %q", p.cur().lit)
			}
			stmt.GroupBy = append(stmt.GroupBy, p.advance().lit)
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
			expr, err := p.parsePrimaryExpr()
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
			expr, err := p.parsePrimaryExpr()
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
	if p.cur().kind != tokIdent {
		return TableRef{}, fmt.Errorf("expected collection name, got %q at position %d", p.cur().lit, p.cur().pos)
	}
	ref := TableRef{Name: p.advance().lit}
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
	var jt JoinType
	switch {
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
		return inner, nil
	}

	left, err := p.parsePrimaryExpr()
	if err != nil {
		return nil, err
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
	right, err := p.parsePrimaryExpr()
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
		var vals []Expr
		for {
			v, err := p.parsePrimaryExpr()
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
		low, err := p.parsePrimaryExpr()
		if err != nil {
			return nil, err
		}
		if err := p.expectKeyword("AND"); err != nil {
			return nil, err
		}
		high, err := p.parsePrimaryExpr()
		if err != nil {
			return nil, err
		}
		return &BetweenExpr{Expr: left, Low: low, High: high, Not: negated}, nil

	case p.matchKeyword("LIKE"):
		right, err := p.parsePrimaryExpr()
		if err != nil {
			return nil, err
		}
		op := "LIKE"
		if negated {
			op = "NOT LIKE"
		}
		return &BinaryExpr{Op: op, Left: left, Right: right}, nil

	case p.matchKeyword("ILIKE"):
		right, err := p.parsePrimaryExpr()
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
			fn := &FuncExpr{Name: fnName}
			if p.cur().kind == tokStar {
				p.advance()
				fn.Star = true
			} else if p.cur().kind != tokRParen {
				if p.matchKeyword("DISTINCT") {
					fn.Distinct = true
				}
				arg, err := p.parsePrimaryExpr()
				if err != nil {
					return nil, err
				}
				fn.Arg = arg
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
