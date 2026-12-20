package sql

import (
	"fmt"
	"strconv"
	"strings"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"

	"github.com/wgzhao/mongo-go/internal/bsonutil"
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

type parser struct {
	tokens   []token
	pos      int
	src      string
	baseLine int
	baseCol  int
	depth    int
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

	if p.cur().kind == tokIdent {
		switch strings.ToUpper(p.cur().lit) {
		case "UNION", "INTERSECT", "EXCEPT", "MINUS":
			return nil, p.errAt(p.cur(), "set operations (UNION/INTERSECT/EXCEPT) are not supported", SQLSupportMatrixHint)
		}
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
		return nil, p.errMsg(fmt.Sprintf("expected collection name after INSERT INTO, got %s", p.got()), "use INSERT INTO <collection> (...) VALUES (...)")
	}
	stmt.Collection = p.advance().lit

	if p.cur().kind != tokLParen {
		return nil, p.errMsg(fmt.Sprintf("expected '(' for column list in INSERT INTO %s, got %s", stmt.Collection, p.got()), "add the target column list: INSERT INTO <collection> (col1, col2) VALUES (...)")
	}
	p.advance()
	for {
		if p.cur().kind != tokIdent {
			return nil, p.errMsg(fmt.Sprintf("expected column name in INSERT column list, got %s", p.got()), "list column names separated by commas")
		}
		stmt.Columns = append(stmt.Columns, p.advance().lit)
		if p.cur().kind != tokComma {
			break
		}
		p.advance()
	}
	if p.cur().kind != tokRParen {
		return nil, p.errMsg(fmt.Sprintf("expected ')' after INSERT column list, got %s", p.got()), "close the column list with ')'")
	}
	p.advance()

	if err := p.expectKeyword("VALUES"); err != nil {
		return nil, err
	}

	for {
		if p.cur().kind != tokLParen {
			return nil, p.errMsg(fmt.Sprintf("expected '(' for VALUES tuple, got %s", p.got()), "write VALUES ('value1', 'value2', ...)")
		}
		p.advance()
		var row []Expr
		for {
			val, err := p.parseValueExpr()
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
			return nil, p.errMsg(fmt.Sprintf("expected ')' after VALUES tuple, got %s", p.got()), "close the VALUES tuple with ')'")
		}
		p.advance()

		if len(row) != len(stmt.Columns) {
			return nil, p.errMsg(fmt.Sprintf("INSERT column count (%d) does not match value count (%d)", len(stmt.Columns), len(row)), "make the number of VALUES match the INSERT column list")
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
					return nil, p.errMsg(fmt.Sprintf("expected column name in ON CONFLICT target, got %s", p.got()), "specify conflict target columns like ON CONFLICT (_id)")
				}
				oc.TargetColumns = append(oc.TargetColumns, p.advance().lit)
				if p.cur().kind != tokComma {
					break
				}
				p.advance()
			}
			if p.cur().kind != tokRParen {
				return nil, p.errMsg(fmt.Sprintf("expected ')' after ON CONFLICT target columns, got %s", p.got()), "close the ON CONFLICT target list with ')'")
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
					return nil, p.errMsg(fmt.Sprintf("expected field name in ON CONFLICT DO UPDATE SET, got %s", p.got()), "add SET <field> = <value> after DO UPDATE")
				}
				field := p.advance().lit
				if p.cur().kind != tokEq {
					return nil, p.errMsg(fmt.Sprintf("expected '=' after field %q in ON CONFLICT DO UPDATE SET, got %s", field, p.got()), "assign the field like field = value")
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
			return nil, p.errMsg(fmt.Sprintf("expected NOTHING or UPDATE after ON CONFLICT DO, got %s", p.got()), "use DO NOTHING or DO UPDATE SET ...")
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
		return nil, p.errMsg(fmt.Sprintf("expected collection name after UPDATE, got %s", p.got()), "use UPDATE <collection> SET <field> = <value> [WHERE ...]")
	}
	stmt.Collection = p.advance().lit

	if err := p.expectKeyword("SET"); err != nil {
		return nil, err
	}

	for {
		if p.cur().kind != tokIdent {
			return nil, p.errMsg(fmt.Sprintf("expected field name in UPDATE SET, got %s", p.got()), "add SET <field> = <value>")
		}
		field := p.advance().lit
		if p.cur().kind != tokEq {
			return nil, p.errMsg(fmt.Sprintf("expected '=' after field %q in UPDATE SET, got %s", field, p.got()), "assign the field like field = value")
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
		return nil, p.errMsg(fmt.Sprintf("expected collection name after DELETE FROM, got %s", p.got()), "use DELETE FROM <collection> WHERE <filter>")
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
		return 0, p.errMsg(fmt.Sprintf("expected integer for %s, got %s", label, p.got()), fmt.Sprintf("provide a non-negative integer after %s", label))
	}
	n, err := strconv.ParseInt(p.advance().lit, 10, 64)
	if err != nil || n < 0 {
		return 0, p.errMsg(fmt.Sprintf("invalid non-negative integer for %s", label), fmt.Sprintf("provide a non-negative integer after %s", label))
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
	if err := p.enterRecursion(); err != nil {
		return nil, err
	}
	defer p.leaveRecursion()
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
		if err := p.enterRecursion(); err != nil {
			return nil, err
		}
		defer p.leaveRecursion()
		inner, err := p.parseNotExpr()
		if err != nil {
			return nil, err
		}
		// Negating a directly negatable predicate is equivalent under SQL
		// three-valued logic and lets the compiler use the indexed/null-safe
		// path (for example NOT (x IN (SELECT ...)) -> x NOT IN (SELECT ...)).
		switch node := inner.(type) {
		case *InExpr:
			node.Not = !node.Not
			return node, nil
		case *InSubqueryExpr:
			node.Not = !node.Not
			return node, nil
		case *BetweenExpr:
			node.Not = !node.Not
			return node, nil
		case *IsNullExpr:
			node.Not = !node.Not
			return node, nil
		case *BinaryExpr:
			switch node.Op {
			case "LIKE":
				node.Op = "NOT LIKE"
				return node, nil
			case "NOT LIKE":
				node.Op = "LIKE"
				return node, nil
			case "ILIKE":
				node.Op = "NOT ILIKE"
				return node, nil
			case "NOT ILIKE":
				node.Op = "ILIKE"
				return node, nil
			}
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
			return nil, p.errMsg(fmt.Sprintf("expected ')', got %s", p.got()), "add a closing ')' or check the preceding expression")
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
			return nil, p.errMsg(fmt.Sprintf("expected '(' after IN, got %s", p.got()), "write IN ('a', 'b') or IN (SELECT ...)")
		}
		p.advance()
		if p.isKeyword("SELECT") || p.isKeyword("WITH") {
			sub, err := p.parseQueryStmt(false)
			if err != nil {
				return nil, err
			}
			if p.cur().kind != tokRParen {
				return nil, p.errMsg(fmt.Sprintf("expected ')' after IN subquery, got %s", p.got()), "close the IN subquery with ')'")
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
			return nil, p.errMsg(fmt.Sprintf("expected ')' after IN list, got %s", p.got()), "close the IN list with ')'")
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
		escape, err := p.parseLikeEscape()
		if err != nil {
			return nil, err
		}
		op := "LIKE"
		if negated {
			op = "NOT LIKE"
		}
		return &BinaryExpr{Op: op, Left: left, Right: right, Escape: escape}, nil

	case p.matchKeyword("ILIKE"):
		right, err := p.parseArithExpr()
		if err != nil {
			return nil, err
		}
		escape, err := p.parseLikeEscape()
		if err != nil {
			return nil, err
		}
		op := "ILIKE"
		if negated {
			op = "NOT ILIKE"
		}
		return &BinaryExpr{Op: op, Left: left, Right: right, Escape: escape}, nil
	}
	return nil, newUnexpectedTokenError(p.src, p.cur(), p.baseLine, p.baseCol, sqlClauseSuggestions, "check the predicate syntax after the comparison")
}

func (p *parser) parseLikeEscape() (string, error) {
	if !p.matchKeyword("ESCAPE") {
		return "", nil
	}
	if p.cur().kind != tokString {
		return "", p.errMsg(fmt.Sprintf("expected a single-character string after ESCAPE, got %s", p.got()), "use LIKE 'pattern' ESCAPE '!' (backslash itself must be written as a doubled backslash inside a SQL string)")
	}
	tok := p.advance()
	if len([]rune(tok.lit)) != 1 {
		return "", p.errAt(tok, "LIKE ESCAPE must be exactly one character", "provide a single-character escape string such as ESCAPE '!' or ESCAPE '\\\\'")
	}
	return tok.lit, nil
}

func (p *parser) parsePrimaryExpr() (Expr, error) {
	if err := p.enterRecursion(); err != nil {
		return nil, err
	}
	defer p.leaveRecursion()
	tok := p.cur()
	switch tok.kind {
	case tokLParen:
		p.advance()
		inner, err := p.parseExpr()
		if err != nil {
			return nil, err
		}
		if p.cur().kind != tokRParen {
			return nil, p.errMsg(fmt.Sprintf("expected ')', got %s", p.got()), "add a closing ')' or check the preceding expression")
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
				return nil, p.errAt(tok, fmt.Sprintf("invalid float %q", tok.lit), "check the numeric literal")
			}
			return &LiteralExpr{Value: f}, nil
		}
		n, err := strconv.ParseInt(tok.lit, 10, 64)
		if err != nil {
			return nil, p.errAt(tok, fmt.Sprintf("invalid integer %q", tok.lit), "check the integer literal")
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
					return nil, p.errMsg("ObjectId() requires a hex string literal", "use ObjectId('656565656565656565656565') or ObjectId()")
				}
				hexStr := p.advance().lit
				if p.cur().kind != tokRParen {
					return nil, p.errMsg(fmt.Sprintf("expected ')' in ObjectId(), got %s", p.got()), "close ObjectId(...) with ')'")
				}
				p.advance()
				oid, err := bson.ObjectIDFromHex(hexStr)
				if err != nil {
					return nil, p.errMsg(fmt.Sprintf("invalid ObjectId %q", hexStr), "ObjectId requires 24 hexadecimal characters")
				}
				return &LiteralExpr{Value: oid}, nil
			}
			if fnName == "ISODATE" {
				if p.cur().kind == tokRParen {
					p.advance()
					return &LiteralExpr{Value: bson.NewDateTimeFromTime(time.Now().UTC())}, nil
				}
				if p.cur().kind != tokString {
					return nil, p.errMsg("ISODate() requires an ISO-8601 string literal", "use ISODate('2026-01-02T03:04:05Z') or ISODate()")
				}
				raw := p.advance().lit
				if p.cur().kind != tokRParen {
					return nil, p.errMsg(fmt.Sprintf("expected ')' in ISODate(), got %s", p.got()), "close ISODate(...) with ')'")
				}
				p.advance()
				t, err := bsonutil.ParseISODate(raw)
				if err != nil {
					return nil, p.errMsg(fmt.Sprintf("invalid ISODate %q", raw), "use an ISO-8601 timestamp like 2026-01-02T03:04:05Z")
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
				return nil, p.errMsg(fmt.Sprintf("expected ')' in function call %s, got %s", fnName, p.got()), "add a closing ')' for the function call")
			}
			p.advance()
			if p.isKeyword("OVER") {
				return nil, p.errAt(p.cur(), fmt.Sprintf("window functions (%s(...) OVER ...) are not supported", fnName),
					"compute the value per row with aggregate/group queries or JS; "+SQLSupportMatrixHint)
			}
			if p.isKeyword("FILTER") || p.isKeyword("WITHIN") {
				return nil, p.errAt(p.cur(), fmt.Sprintf("aggregate modifier %s is not supported", strings.ToUpper(p.cur().lit)),
					"move the condition into CASE WHEN inside the aggregate, or filter rows in WHERE; "+SQLSupportMatrixHint)
			}
			return fn, nil
		}
		p.advance()
		return &IdentExpr{Name: tok.lit}, nil
	default:
		return nil, newUnexpectedTokenError(p.src, tok, p.baseLine, p.baseCol, sqlClauseSuggestions, "expected a literal, field name, function call, or parenthesized expression")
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
		return nil, p.errMsg("CASE expression requires at least one WHEN branch", "use CASE WHEN <condition> THEN <result> ... END")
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
