package sql

import (
	"fmt"
)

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
