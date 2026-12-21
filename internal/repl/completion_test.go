package repl

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"reflect"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type completionFake struct {
	mu          sync.Mutex
	db          string
	generation  uint64
	revision    uint64
	vars        []string
	dbs         []string
	collections map[string][]string
	fields      map[string][]string

	dbCalls    int
	collCalls  int
	fieldCalls int

	delay    time.Duration
	ignoreCt bool
	failDBs  bool
	failColl bool
	failFld  bool
}

func newCompletionFake() *completionFake {
	return &completionFake{
		db:          "app",
		generation:  1,
		revision:    1,
		collections: make(map[string][]string),
		fields:      make(map[string][]string),
	}
}

func copyStrings(in []string) []string {
	return append([]string(nil), in...)
}

func (f *completionFake) wait(ctx context.Context) error {
	f.mu.Lock()
	delay := f.delay
	ignore := f.ignoreCt
	f.mu.Unlock()
	if delay <= 0 {
		return nil
	}
	if ignore {
		time.Sleep(delay)
		return nil
	}
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-timer.C:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (f *completionFake) CompletionDatabaseNames(ctx context.Context) ([]string, error) {
	f.mu.Lock()
	f.dbCalls++
	fail := f.failDBs
	dbs := copyStrings(f.dbs)
	f.mu.Unlock()
	if err := f.wait(ctx); err != nil {
		return nil, err
	}
	if fail {
		return nil, errors.New("catalog failure")
	}
	return dbs, nil
}

func (f *completionFake) CompletionCollectionNames(ctx context.Context, db string) ([]string, error) {
	f.mu.Lock()
	f.collCalls++
	fail := f.failColl
	colls := copyStrings(f.collections[db])
	f.mu.Unlock()
	if err := f.wait(ctx); err != nil {
		return nil, err
	}
	if fail {
		return nil, errors.New("catalog failure")
	}
	return colls, nil
}

func (f *completionFake) CompletionFields(ctx context.Context, db, coll string) ([]string, error) {
	f.mu.Lock()
	f.fieldCalls++
	fail := f.failFld
	fields := copyStrings(f.fields[db+"\x00"+coll])
	f.mu.Unlock()
	if err := f.wait(ctx); err != nil {
		return nil, err
	}
	if fail {
		return nil, errors.New("catalog failure")
	}
	return fields, nil
}

func (f *completionFake) CompletionCurrentDB() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.db
}

func (f *completionFake) CompletionGeneration() uint64 {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.generation
}

func (f *completionFake) CompletionRevision() uint64 {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.revision
}

func (f *completionFake) CompletionJSVariables() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return copyStrings(f.vars)
}

func (f *completionFake) DatabaseNames() []string { return f.dbs }

func (f *completionFake) CollectionNames() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return copyStrings(f.collections[f.db])
}

func (f *completionFake) calls() (dbs, colls, fields int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.dbCalls, f.collCalls, f.fieldCalls
}

func (f *completionFake) resetCalls() {
	f.mu.Lock()
	f.dbCalls, f.collCalls, f.fieldCalls = 0, 0, 0
	f.mu.Unlock()
}

func (f *completionFake) useDB(db string) {
	f.mu.Lock()
	f.db = db
	f.revision++
	f.mu.Unlock()
}

func (f *completionFake) connectSuccess(db string) {
	f.mu.Lock()
	f.db = db
	f.generation++
	f.revision++
	f.mu.Unlock()
}

func (f *completionFake) setFailure(which string, fail bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	switch which {
	case "dbs":
		f.failDBs = fail
	case "colls":
		f.failColl = fail
	case "fields":
		f.failFld = fail
	}
}

func (f *completionFake) setDelay(d time.Duration, ignoreCtx bool) {
	f.mu.Lock()
	f.delay = d
	f.ignoreCt = ignoreCtx
	f.mu.Unlock()
}

type fakeClock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *fakeClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.t
}

func (c *fakeClock) Advance(d time.Duration) {
	c.mu.Lock()
	c.t = c.t.Add(d)
	c.mu.Unlock()
}

func newTestCompleter(source *completionFake, clock *fakeClock) *completer {
	c := &completer{
		provider: source,
		source:   source,
		env:      source,
		ttl:      defaultCompletionTTL,
		timeout:  defaultCompletionTimeout,
	}
	if clock != nil {
		c.now = clock.Now
	}
	return c
}

func completeSuffixes(t *testing.T, c *completer, line string) ([]string, int) {
	t.Helper()
	got, length := c.Do([]rune(line), len([]rune(line)))
	return toSortedStrings(got), length
}

func assertContainsAll(t *testing.T, got []string, wants ...string) {
	t.Helper()
	set := make(map[string]bool, len(got))
	for _, g := range got {
		set[g] = true
	}
	for _, want := range wants {
		if !set[want] {
			t.Fatalf("candidates %v missing %q", got, want)
		}
	}
}

func TestCompleterMetaCommandsAndArguments(t *testing.T) {
	f := newCompletionFake()
	c := newTestCompleter(f, nil)

	got, length := completeSuffixes(t, c, `\`)
	if length != 1 {
		t.Fatalf("meta name completion length = %d, want 1", length)
	}
	full := make(map[string]bool)
	for _, suffix := range got {
		full[`\`+suffix] = true
	}
	for _, name := range []string{
		`\connect`, `\watch`, `\history`, `\hints`, `\pset`, `\format`, `\out`, `\limit`, `\timing`, `\e`, `\?`, `\d`, `\sql`,
	} {
		if !full[name] {
			t.Fatalf("meta completion missing %q in %v", name, got)
		}
	}

	got, length = completeSuffixes(t, c, `\c`)
	if length != 2 || !reflect.DeepEqual(got, []string{"onnect"}) {
		t.Fatalf(`\c completion = %v len=%d`, got, length)
	}

	got, length = completeSuffixes(t, c, `\format `)
	if length != 0 {
		t.Fatalf(`\format length = %d`, length)
	}
	assertContainsAll(t, got, "table", "json", "csv", "tsv", "markdown", "vertical")
	got, _ = completeSuffixes(t, c, `\format j`)
	if !reflect.DeepEqual(got, []string{"son"}) {
		t.Fatalf(`\format j = %v`, got)
	}

	got, length = completeSuffixes(t, c, `\pset pager o`)
	if length != 1 {
		t.Fatalf(`\pset pager o length = %d`, length)
	}
	if !reflect.DeepEqual(got, []string{"ff", "n"}) {
		t.Fatalf(`\pset pager o = %v`, got)
	}
	got, _ = completeSuffixes(t, c, `\history c`)
	if !reflect.DeepEqual(got, []string{"lear"}) {
		t.Fatalf(`\history c = %v`, got)
	}
	got, length = completeSuffixes(t, c, `\pset `)
	if length != 0 || !reflect.DeepEqual(got, []string{"pager "}) {
		t.Fatalf(`\pset completion = %v len=%d`, got, length)
	}
	got, _ = completeSuffixes(t, c, `\pset p`)
	if !reflect.DeepEqual(got, []string{"ager "}) {
		t.Fatalf(`\pset p = %v`, got)
	}

	f.resetCalls()
	if got, length := completeSuffixes(t, c, `\connect `); len(got) != 0 || length != 0 {
		t.Fatalf(`\connect completion = %v len=%d`, got, length)
	}
	if got, length := completeSuffixes(t, c, `\connect mongodb://`); len(got) != 0 || length != 0 {
		t.Fatalf(`\connect uri completion = %v len=%d`, got, length)
	}
	if dbs, colls, fields := f.calls(); dbs+colls+fields != 0 {
		t.Fatalf(`\connect completion touched catalog: db=%d coll=%d fields=%d`, dbs, colls, fields)
	}
}

func TestCompleterSQLKeywordsCollectionsAndFields(t *testing.T) {
	f := newCompletionFake()
	f.collections["app"] = []string{"orders", "users"}
	f.fields["app\x00users"] = []string{"name", "age", "address.city"}
	c := newTestCompleter(f, nil)

	// SQL keywords match case-insensitively and follow the typed prefix case.
	got, length := completeSuffixes(t, c, "sel")
	if length != 3 || !reflect.DeepEqual(got, []string{"ect "}) {
		t.Fatalf("sel completion = %v len=%d", got, length)
	}
	got, length = completeSuffixes(t, c, "SEL")
	if length != 3 || !reflect.DeepEqual(got, []string{"ECT "}) {
		t.Fatalf("SEL completion = %v len=%d", got, length)
	}
	got, length = completeSuffixes(t, c, "select * from users wh")
	if length != 2 {
		t.Fatalf("clause length = %d", length)
	}
	assertContainsAll(t, got, "ere ")

	got, length = completeSuffixes(t, c, "select * from us")
	if length != 2 || !reflect.DeepEqual(got, []string{"ers"}) {
		t.Fatalf("FROM collection completion = %v len=%d", got, length)
	}
	got, _ = completeSuffixes(t, c, "SELECT * FROM users LEFT JOIN o")
	if !reflect.DeepEqual(got, []string{"rders"}) {
		t.Fatalf("JOIN collection completion = %v", got)
	}

	// Unqualified fields after WHERE when exactly one collection is known.
	got, length = completeSuffixes(t, c, "SELECT * FROM users WHERE ")
	if length != 0 {
		t.Fatalf("WHERE field length = %d", length)
	}
	if !reflect.DeepEqual(got, []string{"address.city", "age", "name"}) {
		t.Fatalf("WHERE field completion = %v", got)
	}
	got, length = completeSuffixes(t, c, "SELECT * FROM users WHERE na")
	if length != 2 || !reflect.DeepEqual(got, []string{"me"}) {
		t.Fatalf("WHERE field prefix completion = %v len=%d", got, length)
	}

	// Qualified field completion through an alias when cursor is mid-line.
	line := "SELECT u.na FROM users u"
	gotRunes, length := c.Do([]rune(line), len([]rune("SELECT u.na")))
	if length != 2 || !reflect.DeepEqual(toSortedStrings(gotRunes), []string{"me"}) {
		t.Fatalf("qualified field completion = %v len=%d", toSortedStrings(gotRunes), length)
	}

	// Multiple collections: unqualified fields are not guessed.
	got, _ = completeSuffixes(t, c, "SELECT * FROM users JOIN orders ON ")
	// ON allows fields only when unambiguous; here two collections are referenced.
	for _, candidate := range got {
		if candidate == "" || candidate == "age" || candidate == "name" {
			t.Fatalf("ambiguous JOIN completed a field candidate: %v", got)
		}
	}

	// Multiline continuation preserves existing text and completes current FROM token.
	line = "SELECT *\n  FROM us"
	lineRunes := []rune(line)
	beforeLine := append([]rune(nil), lineRunes...)
	lineRunes = lineRunes[:len(lineRunes)]
	gotRunes, length = c.Do(lineRunes, len(lineRunes))
	if !reflect.DeepEqual(lineRunes, beforeLine) {
		t.Fatalf("completer mutated input line")
	}
	if length != 2 || !reflect.DeepEqual(toSortedStrings(gotRunes), []string{"ers"}) {
		t.Fatalf("multiline completion = %v len=%d", toSortedStrings(gotRunes), length)
	}
}

func TestCompleterSQLShowsUppercaseKeywordsAndQuoting(t *testing.T) {
	f := newCompletionFake()
	f.collections["app"] = []string{"users", "my coll", "my-coll", "Weird`Name"}
	f.fields["app\x00users"] = []string{"first name", "plain"}
	c := newTestCompleter(f, nil)

	for _, tc := range []struct {
		line string
		want []string
	}{
		{"SELECT * FROM users ORD", []string{"ER BY "}},
		{"SELECT * FROM orders, un", []string{"nest("}},
		{"SELECT cas", []string{"e when "}},
		{"INSERT INTO users (_id) VALUES (1) ON con", []string{"flict ("}},
		{"Se", []string{"lect "}},
	} {
		got, _ := completeSuffixes(t, c, tc.line)
		assertContainsAll(t, got, tc.want...)
	}

	// Special collection names are quoted as a whole at an empty identifier.
	got, length := completeSuffixes(t, c, "SELECT * FROM ")
	if length != 0 {
		t.Fatalf("empty collection offset = %d", length)
	}
	assertContainsAll(t, got, "users", "`my coll`", "`my-coll`", "\"Weird`Name\"")

	// Quoted prefix completion appends the rest plus closing quote.
	got, length = completeSuffixes(t, c, "SELECT * FROM `my")
	if length != len("`my") {
		t.Fatalf("quoted collection offset = %d", length)
	}
	if !reflect.DeepEqual(got, []string{" coll`", "-coll`"}) {
		t.Fatalf("quoted collection completion = %v", got)
	}

	// Special field names are quoted; plain names are not.
	got, _ = completeSuffixes(t, c, "SELECT * FROM users WHERE ")
	assertContainsAll(t, got, "`first name`", "plain")
}

func TestCompleterJSContextsAndVariables(t *testing.T) {
	f := newCompletionFake()
	f.dbs = []string{"admin", "app", "my db"}
	f.collections["app"] = []string{"users", "my coll", "quote\"name"}
	f.vars = []string{"alpha", "betaValue"}
	c := newTestCompleter(f, nil)

	got, length := completeSuffixes(t, c, "db.")
	if length != 0 {
		t.Fatalf("db. length = %d", length)
	}
	assertContainsAll(t, got, "users", `getCollection("my coll")`, `getCollection("quote\"name")`, "getName()")

	got, _ = completeSuffixes(t, c, "db.users.fi")
	assertContainsAll(t, got, "nd(", "ndOne(")

	got, _ = completeSuffixes(t, c, "use ")
	assertContainsAll(t, got, "admin", "app", `"my db"`)
	got, length = completeSuffixes(t, c, "use my")
	if length != 2 || !reflect.DeepEqual(got, []string{" db"}) {
		t.Fatalf("use my completion = %v len=%d", got, length)
	}
	got, length = completeSuffixes(t, c, `use "my`)
	if length != 3 || !reflect.DeepEqual(got, []string{` db"`}) {
		t.Fatalf("quoted use completion = %v len=%d", got, length)
	}

	got, _ = completeSuffixes(t, c, "show ")
	assertContainsAll(t, got, "dbs", "collections")

	got, length = completeSuffixes(t, c, "al")
	if length != 2 || !reflect.DeepEqual(got, []string{"pha"}) {
		t.Fatalf("variable completion = %v len=%d", got, length)
	}
	got, _ = completeSuffixes(t, c, "print(betaV")
	if !reflect.DeepEqual(got, []string{"alue"}) {
		t.Fatalf("expression variable completion = %v", got)
	}

	// Meta commands switch to their own context and do not complete JS names.
	got, _ = completeSuffixes(t, c, `\format j`)
	if !reflect.DeepEqual(got, []string{"son"}) {
		t.Fatalf("meta context after JS completion = %v", got)
	}
}

func TestCompleterCommonPrefixSortingAndLimit(t *testing.T) {
	f := newCompletionFake()
	cols := []string{"orders", "order_items", "user_logs", "users"}
	for i := 0; i < 60; i++ {
		cols = append(cols, "zz"+string(rune('a'+i/26))+string(rune('a'+i%26)))
	}
	f.collections["app"] = cols
	c := newTestCompleter(f, nil)

	got, _ := completeSuffixes(t, c, "SELECT * FROM o")
	if !reflect.DeepEqual(got, []string{"rder_items", "rders"}) {
		t.Fatalf("ordering = %v, want alphabetical suffix order", got)
	}
	if lcp := string(commonPrefixRunes([][]rune{[]rune("rder_items"), []rune("rders")})); lcp != "rder" {
		t.Fatalf("common prefix = %q, want rder", lcp)
	}

	// Unique candidate produces one suffix that completes the whole token.
	f.collections["app"] = []string{"unique_coll"}
	c.invalidate()
	got, length := completeSuffixes(t, c, "SELECT * FROM uniq")
	if length != 4 || !reflect.DeepEqual(got, []string{"ue_coll"}) {
		t.Fatalf("unique completion = %v len=%d", got, length)
	}

	// Too many candidates are capped with a remaining-count marker.
	many := make([]string, 0, 60)
	f.collections["app"] = nil
	for i := 0; i < 60; i++ {
		many = append(many, "coll"+twoDigits(i))
	}
	f.collections["app"] = many
	c.invalidate()
	gotRunes, _ := c.Do([]rune("SELECT * FROM "), len("SELECT * FROM "))
	got = toSortedStrings(gotRunes)
	if len(got) != maxDisplayedCandidates {
		t.Fatalf("displayed candidates = %d, want cap %d", len(got), maxDisplayedCandidates)
	}
	foundMarker := false
	for _, g := range got {
		if strings.Contains(g, "more)") {
			foundMarker = true
			if !strings.Contains(g, "11 more") {
				t.Fatalf("marker missing remaining count: %q", g)
			}
		}
	}
	if !foundMarker {
		t.Fatalf("candidate cap missing remaining marker: %v", got)
	}
}

func twoDigits(n int) string {
	return string([]byte{byte('0' + n/10), byte('0' + n%10)})
}

func TestCompleterFieldSamplingOncePerCachePeriod(t *testing.T) {
	clock := &fakeClock{t: time.Unix(1700000000, 0)}
	f := newCompletionFake()
	f.collections["app"] = []string{"users"}
	f.fields["app\x00users"] = []string{"name"}
	f.setFailure("fields", true)
	c := newTestCompleter(f, clock)

	completeSuffixes(t, c, "SELECT * FROM users WHERE ")
	if _, _, fields := f.calls(); fields != 1 {
		t.Fatalf("field attempts = %d after first call, want 1", fields)
	}
	completeSuffixes(t, c, "SELECT * FROM users WHERE ")
	if _, _, fields := f.calls(); fields != 1 {
		t.Fatalf("failed field lookup retried within TTL: calls = %d", fields)
	}
	clock.Advance(29 * time.Second)
	completeSuffixes(t, c, "SELECT * FROM users WHERE ")
	if _, _, fields := f.calls(); fields != 1 {
		t.Fatalf("failed field lookup retried before TTL: calls = %d", fields)
	}
	clock.Advance(2 * time.Second)
	completeSuffixes(t, c, "SELECT * FROM users WHERE ")
	if _, _, fields := f.calls(); fields != 2 {
		t.Fatalf("field lookup did not retry after cache period: calls = %d", fields)
	}
}

func TestCompleterEmptyLineAndNoMutation(t *testing.T) {
	f := newCompletionFake()
	f.collections["app"] = []string{"users"}
	c := newTestCompleter(f, nil)
	for _, line := range []string{"", "   ", "\t"} {
		if got, length := c.Do([]rune(line), len([]rune(line))); len(got) != 0 || length != 0 {
			t.Fatalf("Do(%q) = %v len=%d, want no action", line, got, length)
		}
	}
	line := []rune("SELECT * FROM us")
	original := append([]rune(nil), line...)
	c.Do(line, len(line))
	if !reflect.DeepEqual(line, original) {
		t.Fatalf("Do mutated line content: %q", string(line))
	}
}

func TestCompleterCacheTTLAndInvalidation(t *testing.T) {
	clock := &fakeClock{t: time.Unix(1700000000, 0)}
	f := newCompletionFake()
	f.collections["app"] = []string{"orders"}
	f.collections["shop"] = []string{"items"}
	f.collections["other"] = []string{"events"}
	c := newTestCompleter(f, clock)

	got, _ := completeSuffixes(t, c, "SELECT * FROM ")
	if !reflect.DeepEqual(got, []string{"orders"}) {
		t.Fatalf("initial collections = %v", got)
	}
	if _, colls, _ := f.calls(); colls != 1 {
		t.Fatalf("collection calls = %d, want 1", colls)
	}
	clock.Advance(29 * time.Second)
	completeSuffixes(t, c, "SELECT * FROM ")
	if _, colls, _ := f.calls(); colls != 1 {
		t.Fatalf("cache miss within TTL: calls = %d", colls)
	}
	clock.Advance(2 * time.Second)
	completeSuffixes(t, c, "SELECT * FROM ")
	if _, colls, _ := f.calls(); colls != 2 {
		t.Fatalf("TTL expiry did not refetch: calls = %d", colls)
	}

	// Successful use invalidates and rebuilds for the new database.
	f.useDB("shop")
	got, _ = completeSuffixes(t, c, "SELECT * FROM ")
	if !reflect.DeepEqual(got, []string{"items"}) {
		t.Fatalf("after use collections = %v", got)
	}
	if _, colls, _ := f.calls(); colls != 3 {
		t.Fatalf("use did not invalidate cache: calls = %d", colls)
	}

	// A failed connect leaves the old cache in place even if the source data
	// changes without a revision bump (failed connects never call Adopt).
	f.mu.Lock()
	f.collections["shop"] = []string{"mutated_unused"}
	f.mu.Unlock()
	got, _ = completeSuffixes(t, c, "SELECT * FROM ")
	if !reflect.DeepEqual(got, []string{"items"}) {
		t.Fatalf("failed connect cache was not preserved: %v", got)
	}
	if _, colls, _ := f.calls(); colls != 3 {
		t.Fatalf("cached lookup after failed connect refetched: calls = %d", colls)
	}

	// A successful connect invalidates and rebuilds for the new connection/db.
	f.connectSuccess("other")
	got, _ = completeSuffixes(t, c, "SELECT * FROM ")
	if !reflect.DeepEqual(got, []string{"events"}) {
		t.Fatalf("after connect collections = %v", got)
	}
	if _, colls, _ := f.calls(); colls != 4 {
		t.Fatalf("connect success did not invalidate cache: calls = %d", colls)
	}

	// Switching back to a previously cached database still rebuilds after use.
	f.useDB("app")
	got, _ = completeSuffixes(t, c, "SELECT * FROM ")
	if !reflect.DeepEqual(got, []string{"orders"}) {
		t.Fatalf("after switching back collections = %v", got)
	}
	if _, colls, _ := f.calls(); colls != 5 {
		t.Fatalf("switching back reused stale cache: calls = %d", colls)
	}
}

func TestCompleterTimeoutAndFailureDegradeSilently(t *testing.T) {
	f := newCompletionFake()
	f.collections["app"] = []string{"users"}
	f.fields["app\x00users"] = []string{"name"}
	f.setDelay(400*time.Millisecond, true)
	c := newTestCompleter(f, nil)
	c.timeout = 25 * time.Millisecond

	start := time.Now()
	got, _ := completeSuffixes(t, c, "db.")
	elapsed := time.Since(start)
	if elapsed > 200*time.Millisecond {
		t.Fatalf("timeout completion took %v, want bounded by short timeout", elapsed)
	}
	// Static db methods remain available even though collection lookup timed out.
	assertContainsAll(t, got, "getName()", "getCollection(")
	for _, candidate := range got {
		if candidate == "users" {
			t.Fatalf("timed-out lookup returned stale collection: %v", got)
		}
	}

	// Static meta commands still work while catalog source is slow/failing.
	start = time.Now()
	got, _ = completeSuffixes(t, c, `\format j`)
	if time.Since(start) > 100*time.Millisecond || !reflect.DeepEqual(got, []string{"son"}) {
		t.Fatalf("static meta completion degraded: %v", got)
	}

	// Explicit source errors also degrade silently to static candidates.
	f.setDelay(0, false)
	f.setFailure("colls", true)
	f.setFailure("fields", true)
	c.invalidate()
	got, _ = completeSuffixes(t, c, "SELECT * FROM users WHERE ")
	for _, candidate := range got {
		if candidate == "me" || candidate == "" {
			t.Fatalf("failed field query returned candidate %v", got)
		}
	}
	got, _ = completeSuffixes(t, c, "db.")
	assertContainsAll(t, got, "getName()")
}

func TestCompleterSingleflightConcurrentLookup(t *testing.T) {
	f := newCompletionFake()
	f.collections["app"] = []string{"users", "orders"}
	f.setDelay(40*time.Millisecond, false)
	c := newTestCompleter(f, nil)
	c.timeout = 200 * time.Millisecond

	var wg sync.WaitGroup
	var failed atomic.Bool
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			got, _ := c.Do([]rune("SELECT * FROM "), len("SELECT * FROM "))
			txt := strings.Join(toSortedStrings(got), ",")
			if txt != "orders,users" {
				failed.Store(true)
			}
		}()
	}
	wg.Wait()
	if failed.Load() {
		t.Fatalf("concurrent completion returned unexpected candidates")
	}
	if _, colls, _ := f.calls(); colls != 1 {
		t.Fatalf("concurrent lookups called source %d times, want 1", colls)
	}
}

type countingCompletionProvider struct {
	calls atomic.Int64
}

func (p *countingCompletionProvider) DatabaseNames() []string {
	p.calls.Add(1)
	return []string{"app"}
}

func (p *countingCompletionProvider) CollectionNames() []string {
	p.calls.Add(1)
	return []string{"users"}
}

func TestCompleterEvalFileAndLoadVariables(t *testing.T) {
	var out bytes.Buffer
	sess, eng := newHistoryRunFixture(t, &out)
	defer sess.Close(context.Background())
	eng.SetTrackJSVars(true)
	dir := t.TempDir()
	file1 := dir + "/init.js"
	if err := os.WriteFile(file1, []byte("let alpha = 1; const beta = 2; var gamma = 3; function delta() {}"), 0600); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	if err := eng.EvalFile(file1); err != nil {
		t.Fatalf("EvalFile: %v", err)
	}
	c := newCompleter(eng)
	got, length := completeSuffixes(t, c, "al")
	if length != 2 || !reflect.DeepEqual(got, []string{"pha"}) {
		t.Fatalf("EvalFile variable completion = %v len=%d", got, length)
	}
	got, _ = completeSuffixes(t, c, "be")
	if !reflect.DeepEqual(got, []string{"ta"}) {
		t.Fatalf("EvalFile const completion = %v", got)
	}

	file2 := dir + "/loaded.js"
	if err := os.WriteFile(file2, []byte("let loadedAlpha = 7; const loadedBeta = 8;"), 0600); err != nil {
		t.Fatalf("WriteFile loaded: %v", err)
	}
	if _, err := eng.Eval(fmt.Sprintf("load(%q)", file2)); err != nil {
		t.Fatalf("load: %v", err)
	}
	got, _ = completeSuffixes(t, c, "loadedA")
	if !reflect.DeepEqual(got, []string{"lpha"}) {
		t.Fatalf("load() variable completion = %v", got)
	}
	got, _ = completeSuffixes(t, c, "loadedB")
	if !reflect.DeepEqual(got, []string{"eta"}) {
		t.Fatalf("load() const completion = %v", got)
	}
}

func TestCompletionWiringIsInteractiveOnly(t *testing.T) {
	if replIsInteractive(RunOptions{IsTerminal: func() bool { return false }}) {
		t.Fatalf("non-TTY RunOptions reported interactive")
	}
	if !replIsInteractive(RunOptions{IsTerminal: func() bool { return true }}) {
		t.Fatalf("TTY RunOptions did not report interactive")
	}
}

func TestNonInteractiveREPLDoesNotTriggerCompletion(t *testing.T) {
	var out, errOut bytes.Buffer
	sess, eng := newHistoryRunFixture(t, &out)
	provider := &countingCompletionProvider{}
	opts := RunOptions{
		HistoryPath:        t.TempDir() + "/history",
		Stdin:              strings.NewReader("print(1)\t\nquit\n"),
		Stdout:             &out,
		Stderr:             &errOut,
		IsTerminal:         func() bool { return false },
		MakeRaw:            func() error { return nil },
		ExitRaw:            func() error { return nil },
		completionProvider: provider,
	}
	if err := RunWithOptions(sess, eng, opts); err != nil {
		t.Fatalf("RunWithOptions: %v", err)
	}
	if calls := provider.calls.Load(); calls != 0 {
		t.Fatalf("non-TTY REPL triggered completion %d times", calls)
	}
}

func sortedCopy(in []string) []string {
	out := append([]string(nil), in...)
	sort.Strings(out)
	return out
}

func TestCompleterWatchDiffOptions(t *testing.T) {
	f := newCompletionFake()
	c := newTestCompleter(f, nil)

	got, length := completeSuffixes(t, c, `\watch `)
	if length != 0 {
		t.Fatalf(`\watch length = %d`, length)
	}
	assertContainsAll(t, got, "--diff", "--no-diff", "--diff-only")

	got, length = completeSuffixes(t, c, `\watch --d`)
	if length != 3 {
		t.Fatalf(`\watch --d length = %d`, length)
	}
	if !reflect.DeepEqual(got, []string{"iff", "iff-only"}) {
		t.Fatalf(`\watch --d = %v`, got)
	}

	got, length = completeSuffixes(t, c, `\watch 0.5 --no`)
	if length != 4 {
		t.Fatalf(`\watch 0.5 --no length = %d`, length)
	}
	if !reflect.DeepEqual(got, []string{"-diff"}) {
		t.Fatalf(`\watch 0.5 --no = %v`, got)
	}

	got, _ = completeSuffixes(t, c, `\watch --diff `)
	if !reflect.DeepEqual(got, []string{"--diff-only", "--no-diff"}) {
		t.Fatalf(`\watch --diff trailing space = %v`, got)
	}
}
