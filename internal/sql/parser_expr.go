package sql

import (
	"fmt"
	"strconv"
	"strings"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"

	"github.com/wgzhao/mongo-go/internal/bsonutil"
)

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
	case tokParam:
		return p.parseParam()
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
