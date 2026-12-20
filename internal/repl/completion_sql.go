package repl

import (
	"strings"
	"unicode"
	"unicode/utf8"
)

func (c *completer) completeSQL(trimmedLeft, fullLine string) ([][]rune, int, bool) {
	prefix := trimmedLeft
	if prefix == "" {
		return nil, 0, false
	}
	lastRune, _ := utf8.DecodeLastRuneInString(prefix)
	endsWithSpace := unicode.IsSpace(lastRune)

	leftTokens := tokenizeSQL(prefix)
	if len(leftTokens) == 0 {
		return nil, 0, false
	}
	firstUpper := strings.ToUpper(leftTokens[0].value)
	if !sqlContextStarters[firstUpper] {
		return nil, 0, false
	}
	// A single incomplete token at the start ("SEL"): handled by top-level verb matching.
	if len(leftTokens) == 1 && !endsWithSpace && !leftTokens[0].quoted {
		return nil, 0, false
	}

	var curWord, prevToken string
	var curToken sqlToken
	hasCur := false
	if endsWithSpace {
		prevToken = leftTokens[len(leftTokens)-1].upperValue()
	} else {
		curToken = leftTokens[len(leftTokens)-1]
		curWord = curToken.raw
		hasCur = true
		if len(leftTokens) >= 2 {
			prevToken = leftTokens[len(leftTokens)-2].upperValue()
		}
	}

	fullTokens := tokenizeSQL(currentStatementPrefix(fullLine))
	refs, aliases := extractSQLCollections(fullTokens)

	switch prevToken {
	case "FROM", "JOIN", "INTO", "UPDATE":
		if endsWithSpace || hasCur {
			return completeSQLCollection(c.collectionNames(), curWord)
		}
	case "EXPLAIN":
		res, length := matchSQLKeywords([]string{"ANALYZE ", "SELECT ", "WITH "}, curWord)
		return res, length, true
	case "ANALYZE":
		res, length := matchSQLKeywords([]string{"SELECT ", "WITH "}, curWord)
		return res, length, true
	case "INSERT":
		res, length := matchSQLKeywords([]string{"INTO "}, curWord)
		return res, length, true
	case "DELETE":
		res, length := matchSQLKeywords([]string{"FROM "}, curWord)
		return res, length, true
	case "GROUP", "ORDER":
		res, length := matchSQLKeywords([]string{"BY "}, curWord)
		return res, length, true
	case "LEFT":
		res, length := matchSQLKeywords([]string{"JOIN ", "OUTER JOIN "}, curWord)
		return res, length, true
	case "INNER", "OUTER", "CROSS":
		res, length := matchSQLKeywords([]string{"JOIN "}, curWord)
		return res, length, true
	}

	// Qualified field completion: "users.na" or alias "u.na".
	if hasCur {
		if qualifier, fieldPrefix, ok := splitQualifiedIdent(curToken); ok {
			if coll := resolveSQLCollection(qualifier, refs, aliases); coll != "" {
				fields := c.fieldNames(coll)
				items := c.sqlIdentItems(fields, fieldPrefix)
				res, length := finishItems(items, len([]rune(fieldPrefix)))
				if len(res) > 0 {
					return res, length, true
				}
				return nil, 0, true
			}
		}
	}

	// Field completion when exactly one collection is referenced and the cursor
	// is in a field-expression position.
	allowFields := len(refs) == 1 && sqlFieldPosition(prevToken, endsWithSpace, hasCur)
	if allowFields {
		fieldItems := c.sqlIdentItems(c.fieldNames(refs[0]), curWord)
		if len(fieldItems) > 0 {
			offset := len([]rune(curWord))
			if endsWithSpace {
				offset = 0
			}
			res, length := finishItems(fieldItems, offset)
			return res, length, true
		}
	}
	if hasCur || endsWithSpace {
		keywordItems, _ := sqlKeywordItems(sqlClauseKeywords, curWord)
		if len(keywordItems) > 0 {
			offset := len([]rune(curWord))
			if endsWithSpace {
				offset = 0
			}
			res, length := finishItems(keywordItems, offset)
			return res, length, true
		}
	}
	return nil, 0, true
}

func sqlFieldPosition(prevToken string, endsWithSpace, hasCur bool) bool {
	if prevToken == "FROM" || prevToken == "JOIN" || prevToken == "INTO" || prevToken == "UPDATE" {
		return false
	}
	switch prevToken {
	case "SELECT", "WHERE", "AND", "OR", "ON", "HAVING", "SET", "BY", "DISTINCT", "CASE", "WHEN", "THEN", "ELSE", "NOT":
		return true
	}
	return hasCur && !endsWithSpace
}

func splitQualifiedIdent(tok sqlToken) (qualifier, fieldPrefix string, ok bool) {
	if tok.kind != sqlTokenIdent || tok.quoted {
		return "", "", false
	}
	idx := strings.LastIndex(tok.raw, ".")
	if idx <= 0 || idx == len(tok.raw)-1 {
		if idx == len(tok.raw)-1 && idx > 0 {
			return tok.raw[:idx], "", true
		}
		return "", "", false
	}
	return tok.raw[:idx], tok.raw[idx+1:], true
}

func resolveSQLCollection(qualifier string, refs []string, aliases map[string]string) string {
	if coll, ok := aliases[strings.ToLower(qualifier)]; ok {
		return coll
	}
	for _, ref := range refs {
		if strings.EqualFold(ref, qualifier) {
			return ref
		}
	}
	return ""
}

type sqlToken struct {
	kind   int
	raw    string
	value  string
	quoted bool
}

const (
	sqlTokenIdent = iota
	sqlTokenString
	sqlTokenPunct
)

func (t sqlToken) upperValue() string {
	if t.kind != sqlTokenIdent {
		return ""
	}
	return strings.ToUpper(t.value)
}

func tokenizeSQL(s string) []sqlToken {
	var tokens []sqlToken
	rs := []rune(s)
	i := 0
	for i < len(rs) {
		r := rs[i]
		if unicode.IsSpace(r) {
			i++
			continue
		}
		if r == '-' && i+1 < len(rs) && rs[i+1] == '-' {
			break
		}
		if r == '/' && i+1 < len(rs) && rs[i+1] == '*' {
			i += 2
			for i+1 < len(rs) && !(rs[i] == '*' && rs[i+1] == '/') {
				i++
			}
			if i+1 < len(rs) {
				i += 2
			} else {
				i = len(rs)
			}
			continue
		}
		if r == '\'' {
			start := i
			i++
			for i < len(rs) {
				if rs[i] == '\\' && i+1 < len(rs) {
					i += 2
					continue
				}
				if rs[i] == '\'' {
					i++
					break
				}
				i++
			}
			raw := string(rs[start:i])
			tokens = append(tokens, sqlToken{kind: sqlTokenString, raw: raw, value: raw})
			continue
		}
		if r == '`' || r == '"' {
			quote := r
			start := i
			i++
			var val strings.Builder
			for i < len(rs) && rs[i] != quote {
				val.WriteRune(rs[i])
				i++
			}
			if i < len(rs) {
				i++
			}
			tokens = append(tokens, sqlToken{
				kind:   sqlTokenIdent,
				raw:    string(rs[start:i]),
				value:  val.String(),
				quoted: true,
			})
			continue
		}
		if isSQLIdentRune(r) {
			start := i
			for i < len(rs) && isSQLIdentRune(rs[i]) {
				i++
			}
			raw := string(rs[start:i])
			tokens = append(tokens, sqlToken{kind: sqlTokenIdent, raw: raw, value: raw})
			continue
		}
		tokens = append(tokens, sqlToken{kind: sqlTokenPunct, raw: string(r), value: string(r)})
		i++
	}
	return tokens
}

func isSQLIdentRune(r rune) bool {
	return r == '_' || r == '$' || r == '.' || unicode.IsLetter(r) || unicode.IsDigit(r)
}

func extractSQLCollections(tokens []sqlToken) ([]string, map[string]string) {
	refs := make([]string, 0, 2)
	seen := make(map[string]struct{})
	aliases := make(map[string]string)
	for i := 0; i < len(tokens); i++ {
		tok := tokens[i]
		if tok.kind != sqlTokenIdent || tok.quoted {
			continue
		}
		upper := strings.ToUpper(tok.value)
		if upper != "FROM" && upper != "JOIN" && upper != "INTO" && upper != "UPDATE" {
			continue
		}
		if i+1 >= len(tokens) {
			continue
		}
		collTok := tokens[i+1]
		if collTok.kind != sqlTokenIdent {
			continue
		}
		coll := collTok.value
		if coll == "" {
			continue
		}
		if _, ok := seen[coll]; !ok {
			seen[coll] = struct{}{}
			refs = append(refs, coll)
		}
		aliases[strings.ToLower(coll)] = coll
		k := i + 2
		if k < len(tokens) && tokens[k].kind == sqlTokenIdent && strings.EqualFold(tokens[k].value, "AS") {
			k++
		}
		if k < len(tokens) && tokens[k].kind == sqlTokenIdent && !isSQLReservedWord(tokens[k].upperValue()) {
			aliases[strings.ToLower(tokens[k].value)] = coll
		}
	}
	return refs, aliases
}

func isSQLReservedWord(upper string) bool {
	switch upper {
	case "WHERE", "GROUP", "ORDER", "HAVING", "LIMIT", "OFFSET", "JOIN", "INNER", "LEFT", "RIGHT", "FULL", "OUTER", "CROSS", "ON", "USING", "SET", "VALUES", "UNION", "INTERSECT", "EXCEPT", "AND", "OR", "NOT", "AS", "SELECT", "FROM", "INTO", "UPDATE", "DELETE", "INSERT", "WITH", "EXPLAIN", "ANALYZE":
		return true
	}
	return false
}

func completeSQLCollection(names []string, curWord string) ([][]rune, int, bool) {
	items := sqlIdentItemsFor(names, curWord)
	res, length := finishItems(items, len([]rune(curWord)))
	return res, length, true
}

func (c *completer) sqlIdentItems(names []string, prefix string) []completionItem {
	return sqlIdentItemsFor(names, prefix)
}

func sqlIdentItemsFor(names []string, prefix string) []completionItem {
	quoted := false
	var quote rune
	rawPrefix := prefix
	runes := []rune(prefix)
	if len(runes) > 0 && (runes[0] == '`' || runes[0] == '"') {
		quoted = true
		quote = runes[0]
		rawPrefix = string(runes[1:])
		// If already closed, don't complete inside.
		if strings.HasSuffix(rawPrefix, string(quote)) {
			return nil
		}
	}
	prefixRunes := []rune(rawPrefix)
	items := make([]completionItem, 0, len(names))
	for _, name := range names {
		if quoted {
			if !strings.HasPrefix(name, rawPrefix) || strings.ContainsRune(name, quote) {
				continue
			}
			suffix := string([]rune(name)[len(prefixRunes):]) + string(quote)
			items = append(items, completionItem{
				display: string(quote) + name + string(quote),
				suffix:  suffix,
				sortKey: name,
			})
			continue
		}
		if rawPrefix == "" {
			encoded := encodeSQLIdent(name)
			if encoded == "" {
				continue
			}
			items = append(items, completionItem{display: encoded, suffix: encoded, sortKey: name})
			continue
		}
		if !strings.HasPrefix(name, rawPrefix) {
			continue
		}
		if needsSQLQuoting(name) {
			continue
		}
		items = append(items, completionItem{
			display: name,
			suffix:  string([]rune(name)[len(prefixRunes):]),
			sortKey: name,
		})
	}
	return items
}

func matchSQLIdentNames(names []string, prefix string) ([][]rune, int) {
	items := sqlIdentItemsFor(names, prefix)
	return finishItems(items, len([]rune(prefix)))
}

func needsSQLQuoting(name string) bool {
	if name == "" {
		return true
	}
	parts := strings.Split(name, ".")
	for _, part := range parts {
		if part == "" {
			return true
		}
		for i, r := range part {
			if i == 0 {
				if !(r == '_' || r == '$' || unicode.IsLetter(r)) {
					return true
				}
				continue
			}
			if !(r == '_' || r == '$' || unicode.IsLetter(r) || unicode.IsDigit(r)) {
				return true
			}
		}
	}
	return false
}

func encodeSQLIdent(name string) string {
	if !needsSQLQuoting(name) {
		return name
	}
	if !strings.Contains(name, "`") {
		return "`" + name + "`"
	}
	if !strings.Contains(name, `"`) {
		return `"` + name + `"`
	}
	return ""
}

func sqlKeywordItems(candidates []string, matchPrefix string) ([]completionItem, int) {
	items := make([]completionItem, 0, len(candidates))
	prefixRunes := []rune(matchPrefix)
	lowerPrefix := strings.ToLower(matchPrefix)
	for _, cand := range candidates {
		upper := strings.ToUpper(cand)
		if !strings.HasPrefix(strings.ToLower(cand), lowerPrefix) {
			continue
		}
		cased := sqlKeywordCase(cand, matchPrefix)
		candRunes := []rune(cased)
		if len(prefixRunes) > len(candRunes) {
			continue
		}
		rank := 1
		if strings.HasPrefix(upper, matchPrefix) {
			rank = 0
		}
		items = append(items, completionItem{
			display: cased,
			suffix:  string(candRunes[len(prefixRunes):]),
			sortKey: upper,
			rank:    rank,
		})
	}
	return items, len(prefixRunes)
}

func currentStatementPrefix(s string) string {
	var inSingle, inDouble, escaped bool
	lastSemi := -1
	for i, r := range s {
		if escaped {
			escaped = false
			continue
		}
		if r == '\\' && (inSingle || inDouble) {
			escaped = true
			continue
		}
		switch r {
		case '\'':
			if !inDouble {
				inSingle = !inSingle
			}
		case '"':
			if !inSingle {
				inDouble = !inDouble
			}
		case ';':
			if !inSingle && !inDouble {
				lastSemi = i
			}
		}
	}
	if lastSemi >= 0 {
		return s[lastSemi+1:]
	}
	return s
}

func trimKeywordPrefix(s, kw string) (string, bool) {
	if len(s) <= len(kw) {
		return "", false
	}
	if !strings.EqualFold(s[:len(kw)], kw) {
		return "", false
	}
	rest := s[len(kw):]
	r, size := utf8.DecodeRuneInString(rest)
	if size == 0 || !unicode.IsSpace(r) {
		return "", false
	}
	return strings.TrimLeftFunc(rest, unicode.IsSpace), true
}
