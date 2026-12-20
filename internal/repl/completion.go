package repl

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode"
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

// sqlKeywordCase formats cand to match the case of matchPrefix: lowercase when
// matchPrefix contains letters and its last letter is lowercase (e.g. "se" ->
// "select "), uppercase otherwise (e.g. "SE" -> "SELECT ", "" -> "SELECT ").
func sqlKeywordCase(cand, matchPrefix string) string {
	var hasLetter, lastLower bool
	for _, r := range matchPrefix {
		if unicode.IsLetter(r) {
			hasLetter = true
			lastLower = unicode.IsLower(r)
		}
	}
	if hasLetter && lastLower {
		return strings.ToLower(cand)
	}
	return strings.ToUpper(cand)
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
		cased := sqlKeywordCase(cand, matchPrefix)
		candRunes := []rune(cased)
		if len(prefixRunes) > len(candRunes) {
			continue
		}
		suffix := string(candRunes[len(prefixRunes):])
		rank := 1
		if strings.HasPrefix(upper, matchPrefix) {
			rank = 0
		}
		items = append(items, completionItem{
			display: cased,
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
