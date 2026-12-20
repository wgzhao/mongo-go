package repl

import (
	"strings"
	"unicode"
	"unicode/utf8"
)

var metaCommands = []string{
	"\\format", "\\sql", "\\timing", "\\limit", "\\out", "\\o", "\\pset",
	"\\watch", "\\connect", "\\history", "\\hints", "\\e", "\\?", "\\d",
}

var helpTopicsWithoutShell = []string{
	"cluster", "connect", "crud", "describe", "find", "format", "index", "pset", "shell", "sql", "watch",
}

func (c *completer) completeMetaCommand(trimmedLeft string) ([][]rune, int) {
	// If the command token is not complete yet (no whitespace), complete names.
	if !strings.ContainsFunc(trimmedLeft, unicode.IsSpace) {
		items := make([]completionItem, 0, len(metaCommands))
		prefixRunes := []rune(trimmedLeft)
		lower := strings.ToLower(trimmedLeft)
		for _, cmd := range metaCommands {
			if !strings.HasPrefix(strings.ToLower(cmd), lower) {
				continue
			}
			cmdRunes := []rune(cmd)
			if len(prefixRunes) > len(cmdRunes) {
				continue
			}
			rank := 1
			if strings.HasPrefix(cmd, trimmedLeft) {
				rank = 0
			}
			items = append(items, completionItem{
				display: cmd,
				suffix:  string(cmdRunes[len(prefixRunes):]),
				sortKey: cmd,
				rank:    rank,
			})
		}
		res, _ := finishItems(items, len(prefixRunes))
		return res, len(prefixRunes)
	}

	cmd, rest := splitMetaCommand(trimmedLeft)
	switch strings.ToLower(cmd) {
	case "\\connect":
		// Never query the current server or guess a new target while completing
		// \connect; the URI may point anywhere and must not open connections.
		return nil, 0
	case "\\format":
		return matchCandidates(formatTargets, rest, true)
	case "\\timing":
		return matchCandidates(timingTargets, rest, true)
	case "\\limit":
		return matchCandidates(limitTargets, rest, true)
	case "\\pset":
		if after, ok := trimKeywordPrefix(rest, "pager"); ok {
			return matchCandidates(psetPagerTargets, after, true)
		}
		return matchCandidates([]string{"pager "}, rest, true)
	case "\\history":
		return matchCandidates([]string{"clear"}, rest, true)
	case "\\watch":
		return completeWatchArgs(rest)
	case "\\?":
		return matchCandidates(helpTopicsWithoutShell, rest, true)
	case "\\d":
		return matchSQLIdentNames(c.collectionNames(), rest)
	}
	return nil, 0
}

var watchDiffTargets = []string{"--diff", "--no-diff", "--diff-only"}

func completeWatchArgs(rest string) ([][]rune, int) {
	idx := strings.LastIndexFunc(rest, unicode.IsSpace)
	prefix := rest
	completed := ""
	if idx >= 0 {
		prefix = rest[idx+1:]
		completed = rest[:idx+1]
	}
	used := make(map[string]bool)
	for _, field := range strings.Fields(completed) {
		used[field] = true
	}
	candidates := make([]string, 0, len(watchDiffTargets))
	for _, target := range watchDiffTargets {
		if used[target] {
			continue
		}
		candidates = append(candidates, target)
	}
	return matchCandidates(candidates, prefix, true)
}

func splitMetaCommand(trimmedLeft string) (cmd, rest string) {
	i := 0
	for i < len(trimmedLeft) {
		r, size := utf8.DecodeRuneInString(trimmedLeft[i:])
		if unicode.IsSpace(r) {
			cmd = trimmedLeft[:i]
			rest = strings.TrimLeftFunc(trimmedLeft[i:], unicode.IsSpace)
			return cmd, rest
		}
		i += size
	}
	return trimmedLeft, ""
}

func (c *completer) completeUse(rest string) ([][]rune, int) {
	names := c.databaseNames()
	if len(names) == 0 {
		return nil, len([]rune(rest))
	}
	items := make([]completionItem, 0, len(names))

	// Quoted database name: complete inside the opening quote and close it.
	if rest != "" && (rest[0] == '"' || rest[0] == '\'') {
		quote := rest[0]
		inner := rest[1:]
		if strings.HasSuffix(inner, string(quote)) {
			return nil, len([]rune(rest))
		}
		innerRunes := []rune(inner)
		for _, name := range names {
			if !strings.HasPrefix(name, inner) || strings.ContainsRune(name, rune(quote)) {
				continue
			}
			items = append(items, completionItem{
				display: string(quote) + name + string(quote),
				suffix:  string([]rune(name)[len(innerRunes):]) + string(quote),
				sortKey: name,
			})
		}
		return finishItems(items, len([]rune(rest)))
	}

	prefixRunes := []rune(rest)
	for _, name := range names {
		if !strings.HasPrefix(name, rest) {
			continue
		}
		if rest == "" {
			encoded := encodeShellArg(name)
			if encoded == "" {
				continue
			}
			items = append(items, completionItem{display: encoded, suffix: encoded, sortKey: name})
			continue
		}
		// Names with quotes/backslashes cannot be safely quoted after an
		// already-typed unquoted prefix; skip them rather than emit invalid text.
		if strings.ContainsAny(name, "\"'\\") {
			continue
		}
		// For names containing spaces, append the remaining raw characters; the
		// shell `use` handler accepts the full remainder as the database name.
		encoded := encodeShellArg(name)
		if encoded == "" {
			continue
		}
		suffixSource := encoded
		if strings.ContainsAny(name, " \t") {
			suffixSource = name
		}
		items = append(items, completionItem{
			display: name,
			suffix:  string([]rune(suffixSource)[len(prefixRunes):]),
			sortKey: name,
		})
	}
	return finishItems(items, len(prefixRunes))
}

func encodeShellArg(name string) string {
	if strings.ContainsAny(name, " \t\"'\\") {
		if strings.ContainsAny(name, "\"\\") {
			return ""
		}
		return `"` + name + `"`
	}
	return name
}

func (c *completer) completeShow(rest string) ([][]rune, int) {
	showTargetsLocal := []string{"dbs", "databases", "collections", "tables", "indexes", "users", "roles", "profile", "log"}
	if after, ok := trimKeywordPrefix(rest, "indexes"); ok {
		return c.completeShowIndexes(after)
	}
	if after, ok := trimKeywordPrefix(rest, "index"); ok {
		return c.completeShowIndexes(after)
	}
	return matchCandidates(showTargetsLocal, rest, true)
}

func (c *completer) completeShowIndexes(afterShow string) ([][]rune, int) {
	if collPart, ok := trimKeywordPrefix(afterShow, "from"); ok {
		return matchSQLIdentNames(c.collectionNames(), collPart)
	}
	if collPart, ok := trimKeywordPrefix(afterShow, "on"); ok {
		return matchSQLIdentNames(c.collectionNames(), collPart)
	}
	prefixRunes := []rune(afterShow)
	items := make([]completionItem, 0, 2+4)
	for _, kw := range []string{"FROM ", "ON "} {
		if strings.HasPrefix(strings.ToLower(kw), strings.ToLower(afterShow)) {
			kwRunes := []rune(kw)
			if len(prefixRunes) <= len(kwRunes) {
				items = append(items, completionItem{
					display: kw,
					suffix:  string(kwRunes[len(prefixRunes):]),
					sortKey: kw,
				})
			}
		}
	}
	items = append(items, sqlIdentItemsFor(c.collectionNames(), afterShow)...)
	return finishItems(items, len(prefixRunes))
}

func (c *completer) completeDescribe(trimmedLeft string) ([][]rune, int, bool) {
	var (
		rest    string
		matched bool
	)
	for _, kw := range []string{"describe", "desc"} {
		if r, ok := trimKeywordPrefix(trimmedLeft, kw); ok {
			rest = r
			matched = true
			break
		}
	}
	if !matched {
		return nil, 0, false
	}
	if rest != "" {
		r, _ := utf8.DecodeRuneInString(rest)
		if !(r == '_' || r == '`' || r == '"' || unicode.IsLetter(r) || unicode.IsDigit(r)) {
			return nil, 0, false
		}
	}
	lastRune, _ := utf8.DecodeLastRuneInString(trimmedLeft)
	endsWithSpace := unicode.IsSpace(lastRune)
	fields := strings.Fields(rest)

	if len(fields) == 0 || (len(fields) == 1 && !endsWithSpace) {
		curWord := ""
		if len(fields) == 1 {
			curWord = fields[0]
		}
		res, length := matchSQLIdentNames(c.collectionNames(), curWord)
		return res, length, true
	}
	if (len(fields) == 1 && endsWithSpace) || (len(fields) == 2 && !endsWithSpace) {
		curWord := ""
		if len(fields) == 2 {
			curWord = fields[1]
		}
		res, length := matchSQLKeywords([]string{"LIMIT "}, curWord)
		return res, length, true
	}
	return nil, 0, true
}

func (c *completer) completeJSDB(trimmedLeft string) ([][]rune, int) {
	rest := strings.TrimPrefix(trimmedLeft, "db.")
	if rest == "" || !strings.Contains(rest, ".") {
		items := make([]completionItem, 0, len(dbMethods)+8)
		prefixRunes := []rune(rest)
		for _, method := range dbMethods {
			if !strings.HasPrefix(method, rest) {
				continue
			}
			items = append(items, completionItem{
				display: method,
				suffix:  string([]rune(method)[len(prefixRunes):]),
				sortKey: method,
			})
		}
		for _, coll := range c.collectionNames() {
			if rest == "" {
				encoded := encodeJSCollectionAccessor(coll)
				if encoded == "" {
					continue
				}
				items = append(items, completionItem{display: encoded, suffix: encoded, sortKey: coll})
				continue
			}
			if isJSIdentifier(coll) {
				if strings.HasPrefix(coll, rest) {
					items = append(items, completionItem{
						display: coll,
						suffix:  string([]rune(coll)[len(prefixRunes):]),
						sortKey: coll,
					})
				}
				continue
			}
			encoded := encodeJSCollectionAccessor(coll)
			if encoded != "" && strings.HasPrefix(encoded, rest) {
				items = append(items, completionItem{
					display: encoded,
					suffix:  string([]rune(encoded)[len(prefixRunes):]),
					sortKey: coll,
				})
			}
		}
		return finishItems(items, len(prefixRunes))
	}
	idx := strings.LastIndex(rest, ".")
	if idx < 0 {
		return nil, 0
	}
	return matchCandidates(collMethods, rest[idx+1:], false)
}

func isJSIdentifier(s string) bool {
	if s == "" {
		return false
	}
	for i, r := range s {
		if i == 0 {
			if !(r == '_' || r == '$' || unicode.IsLetter(r)) {
				return false
			}
			continue
		}
		if !(r == '_' || r == '$' || unicode.IsLetter(r) || unicode.IsDigit(r)) {
			return false
		}
	}
	return true
}

func encodeJSCollectionAccessor(name string) string {
	if isJSIdentifier(name) && !jsReservedNames[name] {
		return name
	}
	var b strings.Builder
	b.WriteString(`getCollection("`)
	for _, r := range name {
		switch r {
		case '\\':
			b.WriteString(`\\`)
		case '"':
			b.WriteString(`\"`)
		case '\n':
			b.WriteString(`\n`)
		case '\r':
			b.WriteString(`\r`)
		case '\t':
			b.WriteString(`\t`)
		default:
			b.WriteRune(r)
		}
	}
	b.WriteString(`")`)
	return b.String()
}

var jsReservedNames = map[string]bool{}

func (c *completer) completeTopLevel(trimmedLeft string) ([][]rune, int) {
	word := trailingIdentifier(trimmedLeft)
	if !strings.ContainsFunc(trimmedLeft, unicode.IsSpace) && word == trimmedLeft {
		prefixRunes := []rune(trimmedLeft)
		items := make([]completionItem, 0, len(topCommands)+len(sqlTopCommands)+len(inspectTopCommands))
		for _, cand := range topCommands {
			if strings.HasPrefix(cand, trimmedLeft) {
				items = append(items, completionItem{
					display: cand,
					suffix:  string([]rune(cand)[len(prefixRunes):]),
					sortKey: cand,
				})
			}
		}
		for _, cand := range sqlTopCommands {
			upper := strings.ToUpper(cand)
			if !strings.HasPrefix(strings.ToLower(cand), strings.ToLower(trimmedLeft)) {
				continue
			}
			cased := sqlKeywordCase(cand, trimmedLeft)
			candRunes := []rune(cased)
			if len(prefixRunes) > len(candRunes) {
				continue
			}
			rank := 1
			if strings.HasPrefix(upper, trimmedLeft) {
				rank = 0
			}
			items = append(items, completionItem{
				display: cased,
				suffix:  string(candRunes[len(prefixRunes):]),
				sortKey: upper,
				rank:    rank,
			})
		}
		for _, cand := range inspectTopCommands {
			upper := strings.ToUpper(cand)
			if !strings.HasPrefix(strings.ToLower(cand), strings.ToLower(trimmedLeft)) {
				continue
			}
			cased := sqlKeywordCase(cand, trimmedLeft)
			candRunes := []rune(cased)
			if len(prefixRunes) > len(candRunes) {
				continue
			}
			rank := 1
			if strings.HasPrefix(upper, trimmedLeft) {
				rank = 0
			}
			items = append(items, completionItem{
				display: cased,
				suffix:  string(candRunes[len(prefixRunes):]),
				sortKey: upper,
				rank:    rank,
			})
		}
		for _, v := range c.jsVariables() {
			if strings.HasPrefix(v, trimmedLeft) {
				items = append(items, completionItem{
					display: v,
					suffix:  string([]rune(v)[len(prefixRunes):]),
					sortKey: v,
				})
			}
		}
		return finishItems(items, len(prefixRunes))
	}

	if word == "" {
		return nil, 0
	}
	prefixRunes := []rune(word)
	items := make([]completionItem, 0, 4)
	for _, v := range c.jsVariables() {
		if strings.HasPrefix(v, word) {
			items = append(items, completionItem{
				display: v,
				suffix:  string([]rune(v)[len(prefixRunes):]),
				sortKey: v,
			})
		}
	}
	return finishItems(items, len(prefixRunes))
}

func trailingIdentifier(s string) string {
	i := len(s)
	for i > 0 {
		r, size := utf8.DecodeLastRuneInString(s[:i])
		if r == '_' || r == '$' || unicode.IsLetter(r) || unicode.IsDigit(r) {
			i -= size
			continue
		}
		break
	}
	return s[i:]
}
