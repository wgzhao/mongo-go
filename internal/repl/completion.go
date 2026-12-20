package repl

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"
)

const (
	defaultCompletionTTL     = 30 * time.Second
	defaultCompletionTimeout = 200 * time.Millisecond
	maxDisplayedCandidates   = 50

	completionMoreMarkerFormat = "... (+%d more)"
)

var (
	topCommands = []string{
		"show dbs", "show databases", "show collections", "show tables", "show indexes from ",
		"show users", "show roles", "show profile", "show log",
		"use ", "help", "it", "cls", "exit", "quit",
		"db.", "rs.", "sh.",
	}
	sqlTopCommands = []string{
		"SELECT ", "WITH ", "INSERT INTO ", "UPDATE ", "DELETE FROM ", "EXPLAIN ",
	}
	inspectTopCommands = []string{
		"DESCRIBE ", "DESC ",
	}
	showTargets = []string{
		"dbs", "databases", "collections", "tables", "indexes", "users", "roles", "profile", "log",
	}
	formatTargets     = []string{"table", "json", "csv", "tsv", "markdown", "md", "vertical", "v"}
	timingTargets     = []string{"on", "off"}
	limitTargets      = []string{"off", "0", "100", "1000"}
	psetPagerTargets  = []string{"on", "off", "always", "default"}
	sqlClauseKeywords = []string{
		"FROM ", "WHERE ", "GROUP BY ", "ORDER BY ", "HAVING ", "LIMIT ", "OFFSET ",
		"INNER JOIN ", "LEFT JOIN ", "LEFT OUTER JOIN ", "CROSS JOIN ", "JOIN ", "ON ",
		"UNNEST(", "WITH ORDINALITY", "WITH OFFSET",
		"CONFLICT (", "DO NOTHING", "DO UPDATE SET ", "CASE WHEN ",
		"SET ", "VALUES (", "DISTINCT ", "AND ", "OR ", "NOT ",
		"IN (", "BETWEEN ", "LIKE ", "ILIKE ", "IS NULL", "IS NOT NULL", "ASC", "DESC", "AS ",
	}
	sqlContextStarters = map[string]bool{
		"SELECT": true, "WITH": true, "INSERT": true, "UPDATE": true, "DELETE": true, "EXPLAIN": true,
		"FROM": true, "WHERE": true, "JOIN": true, "INNER": true, "LEFT": true,
		"OUTER": true, "CROSS": true, "UNNEST": true, "GROUP": true, "ORDER": true, "HAVING": true,
		"LIMIT": true, "OFFSET": true, "SET": true, "VALUES": true, "ON": true, "AND": true, "OR": true,
	}
	dbMethods = []string{
		"getName()", "getMongo()", "getSiblingDB(", "getCollection(", "getCollectionNames()",
		"getCollectionInfos()", "createCollection(", "createView(", "dropDatabase()",
		"runCommand(", "adminCommand(", "stats()", "version()",
		"serverStatus()", "hostInfo()", "hello()", "currentOp()", "killOp()",
		"getProfilingStatus()", "setProfilingLevel(", "getUsers()", "createUser(", "dropUser(",
	}
	rsMethods    = []string{"status()", "conf()", "hello()", "isMaster()"}
	shMethods    = []string{"status()", "getBalancerState()", "isBalancerRunning()"}
	ejsonMethods = []string{"stringify(", "parse("}
	collMethods  = []string{
		"find(", "findOne(", "insertOne(", "insertMany(", "insert(", "save(",
		"updateOne(", "updateMany(", "update(", "replaceOne(",
		"deleteOne(", "deleteMany(", "remove(", "bulkWrite(",
		"initializeOrderedBulkOp(", "initializeUnorderedBulkOp(",
		"findOneAndUpdate(", "findOneAndReplace(", "findOneAndDelete(",
		"countDocuments(", "count(", "estimatedDocumentCount()", "distinct(", "aggregate(", "mapReduce(",
		"createIndex(", "createIndexes(", "getIndexes()", "dropIndex(", "dropIndexes()",
		"drop()", "stats()", "dataSize()", "storageSize()", "totalIndexSize()",
		"totalSize()", "isCapped()", "validate()", "renameCollection(",
	}
)

type completionProvider interface {
	DatabaseNames() []string
	CollectionNames() []string
}

// completionSource provides context-aware catalog metadata. Engine implements
// this interface; tests can inject a fake source with an injectable clock/TTL.
type completionSource interface {
	CompletionDatabaseNames(ctx context.Context) ([]string, error)
	CompletionCollectionNames(ctx context.Context, db string) ([]string, error)
	CompletionFields(ctx context.Context, db, coll string) ([]string, error)
}

// completionEnvironment exposes the live session context used for cache keys,
// cache invalidation, and JS variable completion.
type completionEnvironment interface {
	CompletionCurrentDB() string
	CompletionGeneration() uint64
	CompletionRevision() uint64
	CompletionJSVariables() []string
}

type legacyCompletionSource struct {
	provider completionProvider
}

func (l legacyCompletionSource) CompletionDatabaseNames(context.Context) ([]string, error) {
	if l.provider == nil {
		return nil, nil
	}
	return l.provider.DatabaseNames(), nil
}

func (l legacyCompletionSource) CompletionCollectionNames(context.Context, string) ([]string, error) {
	if l.provider == nil {
		return nil, nil
	}
	return l.provider.CollectionNames(), nil
}

func (l legacyCompletionSource) CompletionFields(context.Context, string, string) ([]string, error) {
	return nil, nil
}

type completionCacheContext struct {
	db         string
	generation uint64
	revision   uint64
}

type completionCacheEntry struct {
	values    []string
	fetchedAt time.Time
}

type completionInflight struct {
	done   chan struct{}
	values []string
	ok     bool
}

type completer struct {
	provider completionProvider
	source   completionSource
	env      completionEnvironment

	now     func() time.Time
	ttl     time.Duration
	timeout time.Duration

	mu       sync.Mutex
	cacheCtx completionCacheContext
	entries  map[string]completionCacheEntry
	inflight map[string]*completionInflight
}

func newCompleter(provider completionProvider) *completer {
	return &completer{provider: provider}
}

func (c *completer) nowFn() func() time.Time {
	if c.now != nil {
		return c.now
	}
	return time.Now
}

func (c *completer) ttlValue() time.Duration {
	if c.ttl > 0 {
		return c.ttl
	}
	return defaultCompletionTTL
}

func (c *completer) timeoutValue() time.Duration {
	if c.timeout > 0 {
		return c.timeout
	}
	return defaultCompletionTimeout
}

func (c *completer) sourceFor() completionSource {
	if c.source != nil {
		return c.source
	}
	if s, ok := c.provider.(completionSource); ok {
		return s
	}
	if c.provider != nil {
		return legacyCompletionSource{provider: c.provider}
	}
	return nil
}

func (c *completer) envFor() completionEnvironment {
	if c.env != nil {
		return c.env
	}
	if e, ok := c.provider.(completionEnvironment); ok {
		return e
	}
	if e, ok := c.source.(completionEnvironment); ok {
		return e
	}
	return nil
}

func (c *completer) currentDB() string {
	if env := c.envFor(); env != nil {
		return env.CompletionCurrentDB()
	}
	return ""
}

func (c *completer) cacheContext() completionCacheContext {
	env := c.envFor()
	if env == nil {
		return completionCacheContext{}
	}
	return completionCacheContext{
		db:         env.CompletionCurrentDB(),
		generation: env.CompletionGeneration(),
		revision:   env.CompletionRevision(),
	}
}

func (c *completer) jsVariables() []string {
	if env := c.envFor(); env != nil {
		return env.CompletionJSVariables()
	}
	return nil
}

// invalidate drops all cached metadata and forgets in-flight joins so the next
// Tab press rebuilds from the current catalog. Context changes (use / \connect)
// also trigger this automatically via completionCacheContext.
func (c *completer) invalidate() {
	c.mu.Lock()
	c.entries = nil
	c.inflight = nil
	c.cacheCtx = completionCacheContext{}
	c.mu.Unlock()
}

func (c *completer) get(key string, fetch func(context.Context) ([]string, error)) []string {
	return c.getWithOptions(key, fetch, false)
}

func (c *completer) getWithOptions(key string, fetch func(context.Context) ([]string, error), cacheFailure bool) []string {
	src := c.sourceFor()
	if src == nil || fetch == nil {
		return nil
	}
	now := c.nowFn()()
	ttl := c.ttlValue()
	timeout := c.timeoutValue()
	ctxKey := c.cacheContext()

	c.mu.Lock()
	if c.entries == nil {
		c.entries = make(map[string]completionCacheEntry)
	}
	if c.inflight == nil {
		c.inflight = make(map[string]*completionInflight)
	}
	if c.cacheCtx != ctxKey {
		c.cacheCtx = ctxKey
		c.entries = make(map[string]completionCacheEntry)
		c.inflight = make(map[string]*completionInflight)
	}
	if entry, ok := c.entries[key]; ok {
		age := now.Sub(entry.fetchedAt)
		if age >= 0 && age < ttl {
			values := append([]string(nil), entry.values...)
			c.mu.Unlock()
			return values
		}
	}
	call, ok := c.inflight[key]
	if !ok {
		call = &completionInflight{done: make(chan struct{})}
		c.inflight[key] = call
		fetchCtx, cancel := context.WithTimeout(context.Background(), timeout)
		go func() {
			defer cancel()
			values, err := fetch(fetchCtx)
			if err == nil && fetchCtx.Err() != nil {
				err = fetchCtx.Err()
			}
			nowDone := c.nowFn()()
			c.mu.Lock()
			if (err == nil || cacheFailure) && c.cacheCtx == ctxKey && c.entries != nil {
				cachedValues := values
				if err != nil {
					cachedValues = nil
				}
				c.entries[key] = completionCacheEntry{
					values:    append([]string(nil), cachedValues...),
					fetchedAt: nowDone,
				}
			}
			if err == nil {
				call.values = append([]string(nil), values...)
				call.ok = true
			}
			close(call.done)
			if c.inflight[key] == call {
				delete(c.inflight, key)
			}
			c.mu.Unlock()
		}()
	}
	c.mu.Unlock()

	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case <-call.done:
		if !call.ok {
			return nil
		}
		return append([]string(nil), call.values...)
	case <-timer.C:
		return nil
	}
}

func (c *completer) databaseNames() []string {
	src := c.sourceFor()
	if src == nil {
		return nil
	}
	return sortedNames(c.get("dbs", src.CompletionDatabaseNames))
}

func (c *completer) collectionNames() []string {
	src := c.sourceFor()
	if src == nil {
		return nil
	}
	db := c.currentDB()
	key := "colls:" + db
	return sortedNames(c.get(key, func(ctx context.Context) ([]string, error) {
		return src.CompletionCollectionNames(ctx, db)
	}))
}

func (c *completer) fieldNames(coll string) []string {
	src := c.sourceFor()
	if src == nil || coll == "" {
		return nil
	}
	db := c.currentDB()
	key := "fields:" + db + "\x00" + coll
	// Cache failed/empty field attempts too: each collection may be sampled at
	// most once per cache TTL, and failures degrade to no field candidates
	// without retrying on every Tab press.
	return sortedNames(c.getWithOptions(key, func(ctx context.Context) ([]string, error) {
		return src.CompletionFields(ctx, db, coll)
	}, true))
}

func sortedNames(in []string) []string {
	if len(in) == 0 {
		return nil
	}
	out := append([]string(nil), in...)
	sort.Slice(out, func(i, j int) bool {
		li, lj := strings.ToLower(out[i]), strings.ToLower(out[j])
		if li != lj {
			return li < lj
		}
		return out[i] < out[j]
	})
	return out
}

type completionItem struct {
	display string
	suffix  string
	sortKey string
	rank    int
}

func finishItems(items []completionItem, offset int) ([][]rune, int) {
	if len(items) == 0 {
		return nil, offset
	}
	seen := make(map[string]struct{}, len(items))
	unique := items[:0]
	for _, item := range items {
		key := item.suffix + "\x00" + item.display
		if _, ok := seen[key]; ok {
			continue
		}
		seen[key] = struct{}{}
		unique = append(unique, item)
	}
	items = unique
	sort.SliceStable(items, func(i, j int) bool {
		if items[i].rank != items[j].rank {
			return items[i].rank < items[j].rank
		}
		ki := items[i].sortKey
		if ki == "" {
			ki = items[i].display
		}
		kj := items[j].sortKey
		if kj == "" {
			kj = items[j].display
		}
		li, lj := strings.ToLower(ki), strings.ToLower(kj)
		if li != lj {
			return li < lj
		}
		if ki != kj {
			return ki < kj
		}
		return items[i].suffix < items[j].suffix
	})

	truncated := 0
	if len(items) > maxDisplayedCandidates {
		truncated = len(items) - (maxDisplayedCandidates - 1)
		items = items[:maxDisplayedCandidates-1]
	}
	out := make([][]rune, 0, len(items)+1)
	for _, item := range items {
		out = append(out, []rune(item.suffix))
	}
	if truncated > 0 {
		lcp := string(commonPrefixRunes(out))
		out = append(out, []rune(fmt.Sprintf("%s"+completionMoreMarkerFormat, lcp, truncated)))
	}
	return out, offset
}

func commonPrefixRunes(values [][]rune) []rune {
	if len(values) == 0 {
		return nil
	}
	prefix := append([]rune(nil), values[0]...)
	for _, v := range values[1:] {
		n := len(prefix)
		if len(v) < n {
			n = len(v)
		}
		i := 0
		for i < n && prefix[i] == v[i] {
			i++
		}
		prefix = prefix[:i]
		if len(prefix) == 0 {
			break
		}
	}
	return prefix
}

func matchCandidates(candidates []string, matchPrefix string, caseInsensitive bool) ([][]rune, int) {
	items := make([]completionItem, 0, len(candidates))
	prefixRunes := []rune(matchPrefix)
	lowerPrefix := strings.ToLower(matchPrefix)
	preferLower := matchPrefix != "" && matchPrefix == lowerPrefix && matchPrefix != strings.ToUpper(matchPrefix)
	for _, cand := range candidates {
		if !caseInsensitive {
			if strings.HasPrefix(cand, matchPrefix) {
				suffix := strings.TrimPrefix(cand, matchPrefix)
				items = append(items, completionItem{
					display: cand,
					suffix:  suffix,
					sortKey: cand,
				})
			}
			continue
		}
		if strings.HasPrefix(strings.ToLower(cand), lowerPrefix) {
			candRunes := []rune(cand)
			suffix := string(candRunes[len(prefixRunes):])
			if preferLower {
				suffix = strings.ToLower(suffix)
			}
			rank := 1
			if strings.HasPrefix(cand, matchPrefix) {
				rank = 0
			}
			items = append(items, completionItem{
				display: cand,
				suffix:  suffix,
				sortKey: cand,
				rank:    rank,
			})
		}
	}
	return finishItems(items, len(prefixRunes))
}

func matchSQLKeywords(candidates []string, matchPrefix string) ([][]rune, int) {
	items := make([]completionItem, 0, len(candidates))
	prefixRunes := []rune(matchPrefix)
	lowerPrefix := strings.ToLower(matchPrefix)
	for _, cand := range candidates {
		upper := strings.ToUpper(cand)
		if !strings.HasPrefix(strings.ToLower(cand), lowerPrefix) {
			continue
		}
		candRunes := []rune(upper)
		if len(prefixRunes) > len(candRunes) {
			continue
		}
		suffix := string(candRunes[len(prefixRunes):])
		rank := 1
		if strings.HasPrefix(upper, matchPrefix) {
			rank = 0
		}
		items = append(items, completionItem{
			display: upper,
			suffix:  suffix,
			sortKey: upper,
			rank:    rank,
		})
	}
	return finishItems(items, len(prefixRunes))
}

func matchNames(candidates []string, matchPrefix string) ([][]rune, int) {
	items := make([]completionItem, 0, len(candidates))
	prefixRunes := []rune(matchPrefix)
	for _, cand := range candidates {
		if !strings.HasPrefix(cand, matchPrefix) {
			continue
		}
		items = append(items, completionItem{
			display: cand,
			suffix:  string([]rune(cand)[len(prefixRunes):]),
			sortKey: cand,
		})
	}
	return finishItems(items, len(prefixRunes))
}

func (c *completer) Do(line []rune, pos int) ([][]rune, int) {
	if pos > len(line) {
		pos = len(line)
	}
	if pos < 0 {
		pos = 0
	}
	fullLine := string(line)
	prefix := currentStatementPrefix(string(line[:pos]))
	if strings.TrimSpace(prefix) == "" {
		return nil, 0
	}
	trimmedLeft := strings.TrimLeftFunc(prefix, unicode.IsSpace)
	if strings.HasPrefix(trimmedLeft, "--") || strings.HasPrefix(trimmedLeft, "//") {
		return nil, 0
	}

	if strings.HasPrefix(trimmedLeft, "\\") {
		return c.completeMetaCommand(trimmedLeft)
	}

	// Case-insensitive "use <db>"
	if rest, ok := trimKeywordPrefix(trimmedLeft, "use"); ok {
		return c.completeUse(rest)
	}

	// Case-insensitive "show <target>" (including "show indexes [from|on] <coll>")
	if rest, ok := trimKeywordPrefix(trimmedLeft, "show"); ok {
		return c.completeShow(rest)
	}

	// Case-insensitive "DESCRIBE <coll> [LIMIT n]", "DESC <coll> [LIMIT n]"
	if results, length, handled := c.completeDescribe(trimmedLeft); handled {
		return results, length
	}

	if strings.HasPrefix(trimmedLeft, "db.getMongo().") {
		return matchCandidates([]string{"getDB(", "getDBNames()", "toString()"}, strings.TrimPrefix(trimmedLeft, "db.getMongo()."), false)
	}
	if strings.HasPrefix(trimmedLeft, "ObjectId.") {
		return matchCandidates([]string{"isValid("}, strings.TrimPrefix(trimmedLeft, "ObjectId."), false)
	}
	if strings.HasPrefix(trimmedLeft, "EJSON.") {
		return matchCandidates(ejsonMethods, strings.TrimPrefix(trimmedLeft, "EJSON."), false)
	}
	if strings.HasPrefix(trimmedLeft, "rs.") {
		return matchCandidates(rsMethods, strings.TrimPrefix(trimmedLeft, "rs."), false)
	}
	if strings.HasPrefix(trimmedLeft, "sh.") {
		return matchCandidates(shMethods, strings.TrimPrefix(trimmedLeft, "sh."), false)
	}
	if strings.HasPrefix(trimmedLeft, "db.") {
		return c.completeJSDB(trimmedLeft)
	}

	// SQL context completion (collections after FROM/JOIN/INTO/UPDATE and SQL clauses)
	if results, length, handled := c.completeSQL(trimmedLeft, fullLine); handled {
		return results, length
	}

	return c.completeTopLevel(trimmedLeft)
}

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
			candRunes := []rune(upper)
			if len(prefixRunes) > len(candRunes) {
				continue
			}
			rank := 1
			if strings.HasPrefix(upper, trimmedLeft) {
				rank = 0
			}
			items = append(items, completionItem{
				display: upper,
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
			candRunes := []rune(upper)
			if len(prefixRunes) > len(candRunes) {
				continue
			}
			rank := 1
			if strings.HasPrefix(upper, trimmedLeft) {
				rank = 0
			}
			items = append(items, completionItem{
				display: upper,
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
		candRunes := []rune(upper)
		if len(prefixRunes) > len(candRunes) {
			continue
		}
		rank := 1
		if strings.HasPrefix(upper, matchPrefix) {
			rank = 0
		}
		items = append(items, completionItem{
			display: upper,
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
