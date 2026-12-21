package engine

import (
	"bytes"
	"context"
	"encoding/csv"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"

	"github.com/wgzhao/mongo-go/internal/client"
	"github.com/wgzhao/mongo-go/internal/config"
	"github.com/wgzhao/mongo-go/internal/output"
	"github.com/wgzhao/mongo-go/internal/sql"
)

// mockInspectBackend is an injectable InspectBackend for deterministic tests
// that must not depend on a live MongoDB server or $sample randomness.
type mockInspectBackend struct {
	exists     bool
	checked    bool
	existsErr  error
	sample     InspectSampleResult
	sampleErr  error
	indexes    []bson.D
	indexesErr error

	existsCalls       int
	sampleCalls       int
	sampleLimit       int
	sampleRandom      bool
	sampleDB          string
	sampleColl        string
	sampleHasDeadline bool
	indexCalls        int
	indexHasDeadline  bool
}

func newMockInspectBackend() *mockInspectBackend {
	return &mockInspectBackend{exists: true, checked: true}
}

func (m *mockInspectBackend) CollectionExists(ctx context.Context, dbName, collName string) (bool, bool, error) {
	m.existsCalls++
	return m.exists, m.checked, m.existsErr
}

func (m *mockInspectBackend) SampleDocuments(ctx context.Context, dbName, collName string, limit int, random bool) (InspectSampleResult, error) {
	m.sampleCalls++
	m.sampleLimit = limit
	m.sampleRandom = random
	m.sampleDB = dbName
	m.sampleColl = collName
	if _, ok := ctx.Deadline(); ok {
		m.sampleHasDeadline = true
	}
	return m.sample, m.sampleErr
}

func (m *mockInspectBackend) ListIndexes(ctx context.Context, dbName, collName string) ([]bson.D, error) {
	m.indexCalls++
	if _, ok := ctx.Deadline(); ok {
		m.indexHasDeadline = true
	}
	return m.indexes, m.indexesErr
}

func newInspectTestEngine(t *testing.T) (*Engine, *bytes.Buffer, *bytes.Buffer) {
	t.Helper()
	opts, _, err := config.Parse([]string{"--nodb"})
	if err != nil {
		t.Fatalf("config.Parse: %v", err)
	}
	sess, err := client.Connect(context.Background(), opts)
	if err != nil {
		t.Fatalf("client.Connect: %v", err)
	}
	var outBuf, errBuf bytes.Buffer
	eng := New(sess, output.New(&outBuf, "", false))
	eng.SetErrOut(&errBuf)
	t.Cleanup(func() {
		_ = eng.Close()
		_ = sess.Close(context.Background())
	})
	return eng, &outBuf, &errBuf
}

func fixedProfileDocs() []bson.D {
	oid1, _ := bson.ObjectIDFromHex("656565656565656565656565")
	oid2, _ := bson.ObjectIDFromHex("656565656565656565656566")
	return []bson.D{
		{
			{Key: "_id", Value: oid1},
			{Key: "name", Value: "Alice"},
			{Key: "profile", Value: bson.D{{Key: "city", Value: "Beijing"}}},
			{Key: "tags", Value: bson.A{"go", "mongo"}},
		},
		{
			{Key: "_id", Value: oid2},
			{Key: "name", Value: "Bob"},
			{Key: "profile", Value: bson.D{{Key: "city", Value: "Shanghai"}}},
			{Key: "age", Value: int32(30)},
		},
	}
}

func fixedProfileBackend() *mockInspectBackend {
	m := newMockInspectBackend()
	m.sample = InspectSampleResult{
		Docs:           fixedProfileDocs(),
		TotalDocs:      250,
		RandomSample:   true,
		TotalEstimated: true,
	}
	return m
}

func TestParseDescribeCommand(t *testing.T) {
	valid := []struct {
		input      string
		wantColl   string
		wantLimit  int
		wantRandom bool
	}{
		{"DESCRIBE users", "users", 20, false},
		{"describe users;", "users", 20, false},
		{"DESC users", "users", 20, false},
		{"desc users;", "users", 20, false},
		{"DesC `users`", "users", 20, false},
		{`DESCRIBE "my coll"`, "my coll", 20, false},
		{`\d users`, "users", 20, false},
		{`\d users;`, "users", 20, false},
		{`\d users 50`, "users", 50, false},
		{`\d users LIMIT 25;`, "users", 25, false},
		{`\d users SAMPLE`, "users", 20, true},
		{`\d users SAMPLE 50`, "users", 50, true},
		{"DESCRIBE users LIMIT 500", "users", 500, false},
		{"DESC users LIMIT 10000", "users", 10000, false},
		{"DESCRIBE users SAMPLE", "users", 20, true},
		{"DESC users SAMPLE 20", "users", 20, true},
		{"DESC users SAMPLE 100", "users", 100, true},
		{"DESC desc", "desc", 20, false},
		{"DESCRIBE desc", "desc", 20, false},
		{"-- c\nDESC users", "users", 20, false},
		{"/* c */ DESC users;", "users", 20, false},
		{"-- c\n/* d */ DESCRIBE desc", "desc", 20, false},
		{"  DESC   orders  LIMIT  7  ", "orders", 7, false},
	}
	for _, tc := range valid {
		cmd, matched, err := parseDescribeCommand(tc.input)
		if err != nil || !matched {
			t.Fatalf("parseDescribeCommand(%q) = (%+v, %v, %v), want matched with no error", tc.input, cmd, matched, err)
		}
		if cmd.collection != tc.wantColl || cmd.sampleSize != tc.wantLimit || cmd.random != tc.wantRandom {
			t.Fatalf("parseDescribeCommand(%q) = %+v, want coll=%q limit=%d random=%v", tc.input, cmd, tc.wantColl, tc.wantLimit, tc.wantRandom)
		}
		if !IsDescribeCommand(tc.input) {
			t.Fatalf("IsDescribeCommand(%q) = false, want true", tc.input)
		}
	}

	invalid := []struct {
		input   string
		wantSub string
	}{
		{"DESCRIBE users LIMIT 0", "out of range"},
		{"DESC users LIMIT 99999", "out of range"},
		{"DESCRIBE users SAMPLE 0", "out of range"},
		{"DESCRIBE users SAMPLE 10001", "out of range"},
		{"\\d users 10001", "out of range"},
		{"\\d users -1", "out of range"},
		{"DESCRIBE users LIMIT abc", "expected an integer"},
		{"DESCRIBE users SAMPLE abc", "expected an integer"},
		{"DESC users LIMIT 1.5", "expected an integer"},
		{"DESCRIBE users LIMIT", "LIMIT requires"},
		{"DESCRIBE users SAMPLE 5 extra", `unexpected argument "extra" after SAMPLE`},
		{"DESCRIBE", "usage:"},
		{"\\d", "usage:"},
		{"DESCRIBE users extra", "unexpected argument"},
		{`DESCRIBE "unterminated`, "unterminated"},
	}
	for _, tc := range invalid {
		_, matched, err := parseDescribeCommand(tc.input)
		if !matched || err == nil {
			t.Fatalf("parseDescribeCommand(%q) matched=%v err=%v, want matched error", tc.input, matched, err)
		}
		if !strings.Contains(err.Error(), tc.wantSub) {
			t.Fatalf("parseDescribeCommand(%q) error = %q, want substring %q", tc.input, err.Error(), tc.wantSub)
		}
	}

	notDescribe := []string{
		"SELECT 1; DESC users",
		"SELECT * FROM users ORDER BY a DESC",
		"SELECT * FROM users ORDER BY a DESC, b DESC",
		"SELECT * FROM users ORDER BY a DESC LIMIT 1",
		"ORDER BY a DESC",
		"ORDER BY a DESC LIMIT 1",
		"SELECT * FROM desc",
		"desc = 1",
		"desc()",
		"desc.x",
		"var desc = 1",
		"print(desc)",
		"var desc = 1; desc",
		"db.desc.find()",
		"desc + 1",
		"desc in obj",
		"describe = 1",
		"describe()",
		"\\dt users",
	}
	for _, input := range notDescribe {
		if _, matched, _ := parseDescribeCommand(input); matched {
			t.Fatalf("parseDescribeCommand(%q) matched, want false", input)
		}
		if IsDescribeCommand(input) {
			t.Fatalf("IsDescribeCommand(%q) = true, want false", input)
		}
	}
}

func TestDescribeRoutingMultiStatementAndSQLRegression(t *testing.T) {
	// Statement-level token detection: split by ';' and match only the statement
	// whose first non-comment token is DESC/DESCRIBE.
	for _, tc := range []struct {
		script   string
		wantDesc []string
	}{
		{"SELECT 1; DESC users", []string{"users"}},
		{"SELECT * FROM users ORDER BY a DESC, b DESC; DESC desc", []string{"desc"}},
		{"-- c\nDESC users", []string{"users"}},
		{"/* c */ DESC users", []string{"users"}},
	} {
		stmts := sql.SplitStatements(tc.script)
		var got []string
		for _, stmt := range stmts {
			if cmd, matched, err := parseDescribeCommand(stmt); matched && err == nil {
				got = append(got, cmd.collection)
			}
		}
		if len(got) != len(tc.wantDesc) {
			t.Fatalf("SplitStatements(%q) describe matches = %v, want %v (stmts=%q)", tc.script, got, tc.wantDesc, stmts)
		}
		for i := range got {
			if got[i] != tc.wantDesc[i] {
				t.Fatalf("SplitStatements(%q) desc[%d] = %q, want %q", tc.script, i, got[i], tc.wantDesc[i])
			}
		}
	}

	split := splitTopLevelStatements("SELECT 1; DESC users")
	if len(split) != 2 || !containsShellCommand(split) {
		t.Fatalf("splitTopLevelStatements(SELECT 1; DESC users) = %q, containsShell=%v", split, containsShellCommand(split))
	}

	// ORDER BY ... DESC SQL semantics stay unchanged (verified via EXPLAIN offline).
	eng, out, _ := newInspectTestEngine(t)
	backend := fixedProfileBackend()
	eng.SetInspectBackend(backend)

	if _, err := eng.Eval("EXPLAIN SELECT a, b FROM users ORDER BY a DESC, b DESC LIMIT 1"); err != nil {
		t.Fatalf("EXPLAIN ORDER BY DESC failed: %v", err)
	}
	explain := out.String()
	if !strings.Contains(explain, `.sort({"a":-1,"b":-1})`) || !strings.Contains(explain, `.limit(1)`) {
		t.Fatalf("ORDER BY DESC semantics changed:\n%s", explain)
	}

	out.Reset()
	if _, err := eng.Eval("EXPLAIN SELECT * FROM users WHERE active = true ORDER BY created DESC LIMIT 1"); err != nil {
		t.Fatalf("EXPLAIN ORDER BY DESC LIMIT 1 failed: %v", err)
	}
	if got := out.String(); !strings.Contains(got, `.sort({"created":-1})`) || !strings.Contains(got, `.limit(1)`) {
		t.Fatalf("unexpected ORDER BY DESC LIMIT 1 explain:\n%s", got)
	}

	out.Reset()
	if _, err := eng.Eval("EXPLAIN SELECT * FROM desc ORDER BY a DESC"); err != nil {
		t.Fatalf("EXPLAIN SELECT FROM desc failed: %v", err)
	}
	if got := out.String(); !strings.Contains(got, "db.desc.find(") || !strings.Contains(got, `"a":-1`) {
		t.Fatalf("unexpected SELECT FROM desc explain:\n%s", got)
	}
	if backend.sampleCalls != 0 {
		t.Fatalf("ORDER BY / SELECT queries must not call describe sampler, got %d calls", backend.sampleCalls)
	}

	// Multi-statement command line with a real SQL statement followed by DESC.
	out.Reset()
	if _, err := eng.Eval("EXPLAIN SELECT name FROM users WHERE age > 20; DESC users"); err != nil {
		t.Fatalf("multi-statement EXPLAIN; DESC failed: %v", err)
	}
	got := out.String()
	if !strings.Contains(got, `db.users.find({"age":{"$gt":20}}`) || !strings.Contains(got, "Sampled 2 of ~250 documents") {
		t.Fatalf("unexpected multi-statement output:\n%s", got)
	}
	if backend.sampleCalls != 1 {
		t.Fatalf("expected exactly 1 describe sample call, got %d", backend.sampleCalls)
	}
}

func TestDescribeRoutingAliasesAndJSGuard(t *testing.T) {
	aliases := []struct {
		cmd      string
		wantColl string
	}{
		{"DESCRIBE users", "users"},
		{"describe users;", "users"},
		{"DESC users", "users"},
		{"desc `users`", "users"},
		{`\d users`, "users"},
		{"-- comment\nDESC users", "users"},
		{"/* c */ DESC users;", "users"},
		{"DESC desc", "desc"},
		{"DESCRIBE desc", "desc"},
		{"\\d desc", "desc"},
	}
	for _, tc := range aliases {
		t.Run(tc.cmd, func(t *testing.T) {
			eng, out, errOut := newInspectTestEngine(t)
			backend := fixedProfileBackend()
			eng.SetInspectBackend(backend)
			if _, err := eng.Eval(tc.cmd); err != nil {
				t.Fatalf("Eval(%q): %v", tc.cmd, err)
			}
			if backend.sampleCalls != 1 {
				t.Fatalf("Eval(%q) sample calls = %d, want 1", tc.cmd, backend.sampleCalls)
			}
			if backend.sampleColl != tc.wantColl {
				t.Fatalf("Eval(%q) sampled collection = %q, want %q", tc.cmd, backend.sampleColl, tc.wantColl)
			}
			if !strings.Contains(out.String(), "profile.city") ||
				!strings.Contains(out.String(), "Sampled 2 of ~250 documents (random sample)") {
				t.Fatalf("unexpected describe output for %q:\n%s", tc.cmd, out.String())
			}
			if errOut.Len() != 0 {
				t.Fatalf("unexpected stderr for %q: %q", tc.cmd, errOut.String())
			}
		})
	}

	// JS expressions must not be intercepted as DESCRIBE.
	eng, out, _ := newInspectTestEngine(t)
	backend := fixedProfileBackend()
	eng.SetInspectBackend(backend)
	if _, err := eng.Eval("desc = 1"); err != nil {
		t.Fatalf("Eval(desc = 1): %v", err)
	}
	if v, err := eng.vm.RunString("desc"); err != nil || v.ToInteger() != 1 {
		t.Fatalf("expected JS variable desc == 1, got value=%v err=%v", v, err)
	}
	if _, err := eng.Eval("var desc = 2"); err != nil {
		t.Fatalf("Eval(var desc = 2): %v", err)
	}
	if _, err := eng.Eval("function desc() { return 7 }; desc()"); err != nil {
		t.Fatalf("Eval(desc()): %v", err)
	}
	// Mixed JS lines with a trailing bare desc identifier must remain JS.
	out.Reset()
	if _, err := eng.Eval("var desc = 1; desc"); err != nil {
		t.Fatalf("Eval(var desc = 1; desc) must stay JS: %v", err)
	}
	if !strings.Contains(out.String(), "1") {
		t.Fatalf("expected JS result 1, got %q", out.String())
	}
	if _, err := eng.Eval("desc = { x: 42 }; desc.x"); err != nil {
		t.Fatalf("Eval(desc.x): %v", err)
	}
	out.Reset()
	if _, err := eng.Eval("print(desc.x)"); err != nil {
		t.Fatalf("Eval(print(desc)): %v", err)
	}
	if !strings.Contains(out.String(), "42") {
		t.Fatalf("expected JS print(desc.x)=42, got %q", out.String())
	}
	if _, err := eng.Eval("db.desc.find()"); err == nil {
		t.Fatal("expected db.desc.find() to fail with not-connected in --nodb, not describe")
	} else if !strings.Contains(err.Error(), "not connected") {
		t.Fatalf("db.desc.find() should execute as JS (not-connected), got: %v", err)
	}
	if backend.sampleCalls != 0 {
		t.Fatalf("JS expressions must not invoke describe sampler, got %d calls", backend.sampleCalls)
	}
}

func TestInspectSyntaxErrorsLineColumnAndHint(t *testing.T) {
	cases := []struct {
		name     string
		input    string
		wantLine int
		wantCol  int
		wantSub  string
		wantHint string
	}{
		{
			name:     "bare_upper_DESC",
			input:    "DESC",
			wantLine: 1, wantCol: 1,
			wantSub: "missing collection name", wantHint: "hint: usage: DESCRIBE <collection> [LIMIT <1-10000>]",
		},
		{
			name:     "bare_lower_desc",
			input:    "desc",
			wantLine: 1, wantCol: 1,
			wantSub: "missing collection name", wantHint: "hint: usage: DESCRIBE <collection> [LIMIT <1-10000>]",
		},
		{
			name:     "bare_mixed_Desc_semicolon",
			input:    "Desc;",
			wantLine: 1, wantCol: 1,
			wantSub: "missing collection name", wantHint: "hint: usage: DESCRIBE <collection> [LIMIT <1-10000>]",
		},
		{
			name:     "bare_DESCRIBE",
			input:    "DESCRIBE",
			wantLine: 1, wantCol: 1,
			wantSub: "missing collection name", wantHint: "hint: usage: DESCRIBE <collection> [LIMIT <1-10000>]",
		},
		{
			name:     "bare_describe_with_trailing_comment",
			input:    "describe /* trailing */",
			wantLine: 1, wantCol: 1,
			wantSub: "missing collection name", wantHint: "hint: usage: DESCRIBE <collection> [LIMIT <1-10000>]",
		},
		{
			name:     "bare_backslash_d",
			input:    "-- header\n  \\d",
			wantLine: 2, wantCol: 3,
			wantSub: "missing collection name", wantHint: "hint: usage: DESCRIBE <collection> [LIMIT <1-10000>]",
		},
		{
			name:     "bare_desc_after_comments",
			input:    "-- header\n  /* block */\n  desc",
			wantLine: 3, wantCol: 3,
			wantSub: "missing collection name", wantHint: "hint: usage: DESCRIBE <collection> [LIMIT <1-10000>]",
		},
		{
			name:     "invalid_limit_zero_after_comment",
			input:    "-- header\n  DESCRIBE users LIMIT 0",
			wantLine: 2, wantCol: 24,
			wantSub: "LIMIT 0 out of range: must be between 1 and 10000", wantHint: "hint: usage: DESCRIBE <collection> [LIMIT <1-10000>]",
		},
		{
			name:     "invalid_limit_99999_block_comment",
			input:    "/* c */ DESC users LIMIT 99999",
			wantLine: 1, wantCol: 26,
			wantSub: "LIMIT 99999 out of range: must be between 1 and 10000", wantHint: "hint: usage: DESCRIBE <collection> [LIMIT <1-10000>]",
		},
		{
			name:     "invalid_limit_non_integer_backslash_d",
			input:    "-- c\n/* b */\n   \\d users xyz",
			wantLine: 3, wantCol: 13,
			wantSub: "expected an integer between 1 and 10000", wantHint: "hint: usage: DESCRIBE <collection> [LIMIT <1-10000>]",
		},
		{
			name:     "unexpected_extra_argument",
			input:    "DESCRIBE users LIMIT 5 extra",
			wantLine: 1, wantCol: 24,
			wantSub: `unexpected argument "extra"`, wantHint: "hint: usage: DESCRIBE <collection> [LIMIT <1-10000>]",
		},
		{
			name:     "show_indexes_missing_collection",
			input:    "-- header\n  SHOW INDEXES FROM",
			wantLine: 2, wantCol: 3,
			wantSub: "missing collection name", wantHint: "hint: usage: SHOW INDEXES [FROM|ON] <collection>",
		},
		{
			name:     "show_indexes_extra_token",
			input:    "SHOW INDEXES FROM users extra",
			wantLine: 1, wantCol: 25,
			wantSub: `unexpected token "extra"`, wantHint: "hint: usage: SHOW INDEXES [FROM|ON] <collection>",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var err error
			if strings.HasPrefix(strings.TrimSpace(strings.TrimLeft(strings.Split(tc.input, "\n")[0], " -/")), "show") ||
				strings.Contains(tc.input, "SHOW INDEXES") {
				_, _, err = parseShowIndexesCommand(tc.input)
			} else {
				_, _, err = parseDescribeCommand(tc.input)
			}
			if err == nil {
				t.Fatalf("expected syntax error for %q", tc.input)
			}
			msg := err.Error()
			wantPrefix := fmt.Sprintf("SQL syntax error at line %d, column %d: ", tc.wantLine, tc.wantCol)
			if !strings.HasPrefix(msg, wantPrefix) {
				t.Fatalf("error for %q = %q, want prefix %q", tc.input, msg, wantPrefix)
			}
			if !strings.Contains(msg, tc.wantSub) {
				t.Fatalf("error for %q = %q, want substring %q", tc.input, msg, tc.wantSub)
			}
			if !strings.Contains(msg, tc.wantHint) {
				t.Fatalf("error for %q = %q, want hint %q", tc.input, msg, tc.wantHint)
			}
		})
	}
}

func TestBareDescribeUsageErrorsAndJSExpressions(t *testing.T) {
	for _, input := range []string{"DESC", "desc", "Desc", "DESCRIBE", "describe", "desc;", "-- c\nDESCRIBE", "/* c */ \\d"} {
		eng, out, _ := newInspectTestEngine(t)
		backend := fixedProfileBackend()
		eng.SetInspectBackend(backend)
		_, err := eng.Eval(input)
		if err == nil {
			t.Fatalf("Eval(%q) expected missing-collection syntax error", input)
		}
		msg := err.Error()
		if !strings.Contains(msg, "SQL syntax error at line ") ||
			!strings.Contains(msg, "missing collection name") ||
			!strings.Contains(msg, "hint: usage: DESCRIBE <collection> [LIMIT <1-10000>]") {
			t.Fatalf("Eval(%q) unexpected error: %v", input, err)
		}
		if strings.Contains(msg, "ReferenceError") || strings.Contains(msg, "is not defined") {
			t.Fatalf("bare DESC/DESCRIBE must not fall through to JS: %v", err)
		}
		if out.Len() != 0 || backend.sampleCalls != 0 {
			t.Fatalf("Eval(%q) should not sample or output: out=%q calls=%d", input, out.String(), backend.sampleCalls)
		}
	}

	// JS forms remain JS (not syntax errors from DESCRIBE routing).
	eng, out, _ := newInspectTestEngine(t)
	backend := fixedProfileBackend()
	eng.SetInspectBackend(backend)
	for _, input := range []string{
		"desc = 1",
		"var desc = 1; desc",
		"var desc = 2; print(desc)",
		"desc = { x: 3 }; desc.x",
		"desc = function() { return 4 }; desc()",
		"db.desc.find()",
	} {
		out.Reset()
		_, err := eng.Eval(input)
		if input == "db.desc.find()" {
			if err == nil || !strings.Contains(err.Error(), "not connected") {
				t.Fatalf("Eval(%q) expected JS not-connected error, got %v", input, err)
			}
		} else if err != nil {
			t.Fatalf("Eval(%q) must execute as JS, got error: %v", input, err)
		}
	}
	if backend.sampleCalls != 0 {
		t.Fatalf("JS expressions must never invoke describe sampler, got %d calls", backend.sampleCalls)
	}
}

func TestParseShowIndexesCommand(t *testing.T) {
	valid := []struct {
		input string
		coll  string
	}{
		{"SHOW INDEXES FROM users", "users"},
		{"show indexes on users;", "users"},
		{"Show Indexes users", "users"},
		{"SHOW INDEX FROM orders", "orders"},
		{"show index on `orders`", "orders"},
		{`SHOW INDEXES FROM "my coll"`, "my coll"},
		{"-- c\nSHOW INDEXES FROM users", "users"},
		{"/* c */ SHOW INDEXES ON users;", "users"},
		{"SHOW INDEXES FROM desc", "desc"},
	}
	for _, tc := range valid {
		coll, matched, err := parseShowIndexesCommand(tc.input)
		if err != nil || !matched || coll != tc.coll {
			t.Fatalf("parseShowIndexesCommand(%q) = (%q, %v, %v), want %q", tc.input, coll, matched, err, tc.coll)
		}
		if !IsShowIndexesCommand(tc.input) {
			t.Fatalf("IsShowIndexesCommand(%q) = false, want true", tc.input)
		}
	}

	invalid := []string{
		"SHOW INDEXES",
		"SHOW INDEXES FROM",
		"SHOW INDEXES ON",
		"SHOW INDEXES FROM users extra",
		`SHOW INDEXES FROM "unterminated`,
	}
	for _, input := range invalid {
		_, matched, err := parseShowIndexesCommand(input)
		if !matched || err == nil {
			t.Fatalf("parseShowIndexesCommand(%q) matched=%v err=%v, want matched error", input, matched, err)
		}
	}

	notShowIndexes := []string{
		"show collections",
		"show dbs",
		"SHOW INDEXESX users",
		"db.users.getIndexes()",
	}
	for _, input := range notShowIndexes {
		if _, matched, _ := parseShowIndexesCommand(input); matched {
			t.Fatalf("parseShowIndexesCommand(%q) matched, want false", input)
		}
	}
}

func TestProfileDocumentsBSONSpecialTypes(t *testing.T) {
	oid, _ := bson.ObjectIDFromHex("656565656565656565656565")
	dec, err := bson.ParseDecimal128("12.50")
	if err != nil {
		t.Fatalf("ParseDecimal128: %v", err)
	}
	ts := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	docs := []bson.D{{
		{Key: "_id", Value: oid},
		{Key: "name", Value: "Alice"},
		{Key: "count32", Value: int32(7)},
		{Key: "count64", Value: int64(9000000000)},
		{Key: "ratio", Value: 1.5},
		{Key: "price", Value: dec},
		{Key: "createdAt", Value: bson.NewDateTimeFromTime(ts)},
		{Key: "bin", Value: bson.Binary{Subtype: 0, Data: []byte{0x01, 0x02}}},
		{Key: "stamp", Value: bson.Timestamp{T: 10, I: 2}},
		{Key: "rx", Value: bson.Regex{Pattern: "^a", Options: "i"}},
		{Key: "active", Value: true},
		{Key: "nothing", Value: nil},
		{Key: "obj", Value: bson.D{{Key: "city", Value: "Beijing"}}},
		{Key: "arrStr", Value: bson.A{"a", "b"}},
		{Key: "arrObj", Value: bson.A{bson.D{{Key: "sku", Value: "X"}}}},
		{Key: "arrMixed", Value: bson.A{"a", int32(1)}},
		{Key: "arrEmpty", Value: bson.A{}},
	}}
	profile := ProfileDocuments(docs, SchemaProfileOptions{})
	if profile.SampledDocs != 1 {
		t.Fatalf("SampledDocs = %d, want 1", profile.SampledDocs)
	}
	byPath := make(map[string]FieldProfile, len(profile.Fields))
	for _, f := range profile.Fields {
		byPath[f.Path] = f
		if f.PresencePct != 100.0 {
			t.Fatalf("field %q presence = %v, want 100", f.Path, f.PresencePct)
		}
	}

	wantTypes := map[string]string{
		"_id":       "ObjectId",
		"name":      "String",
		"count32":   "Int",
		"count64":   "Long",
		"ratio":     "Double",
		"price":     "Decimal128",
		"createdAt": "Date",
		"bin":       "Binary",
		"stamp":     "Timestamp",
		"rx":        "Regex",
		"active":    "Boolean",
		"nothing":   "Null",
		"obj":       "Object",
		"arrStr":    "Array<String>",
		"arrObj":    "Array<Object>",
		"arrMixed":  "Array<Mixed>",
		"arrEmpty":  "Array (empty)",
	}
	for path, want := range wantTypes {
		f, ok := byPath[path]
		if !ok {
			t.Fatalf("missing field %q in profile: %+v", path, profile.Fields)
		}
		if got := f.FormatTypes(); got != want {
			t.Fatalf("field %q type = %q, want %q", path, got, want)
		}
		if f.Example == "" {
			t.Fatalf("field %q has empty example", path)
		}
	}
	if byPath["_id"].Example != "656565656565656565656565" {
		t.Fatalf("_id example = %q", byPath["_id"].Example)
	}
	if byPath["createdAt"].Example != "2026-01-02T03:04:05.000Z" {
		t.Fatalf("createdAt example = %q", byPath["createdAt"].Example)
	}
	if !strings.HasPrefix(byPath["arrStr"].Example, `["a", "b"]`) {
		t.Fatalf("arrStr example = %q", byPath["arrStr"].Example)
	}
}

func TestProfileDocumentsNestedPathsAndDepthLimit(t *testing.T) {
	doc := bson.D{
		{Key: "profile", Value: bson.D{
			{Key: "city", Value: "Beijing"},
			{Key: "geo", Value: bson.D{
				{Key: "lat", Value: 39.9},
				{Key: "extra", Value: bson.D{{Key: "deep", Value: 1}}},
			}},
		}},
		{Key: "items", Value: bson.A{
			bson.D{
				{Key: "sku", Value: "A-1"},
				{Key: "meta", Value: bson.D{
					{Key: "x", Value: int32(1)},
					{Key: "deep", Value: bson.D{{Key: "z", Value: 2}}},
				}},
			},
		}},
	}
	profile := ProfileDocuments([]bson.D{doc}, SchemaProfileOptions{})
	paths := make(map[string]bool, len(profile.Fields))
	for _, f := range profile.Fields {
		paths[f.Path] = true
	}
	for _, want := range []string{
		"profile", "profile.city", "profile.geo", "profile.geo.lat", "profile.geo.extra",
		"items", "items.sku", "items.meta", "items.meta.x", "items.meta.deep",
	} {
		if !paths[want] {
			t.Fatalf("missing nested path %q in %+v", want, profile.Fields)
		}
	}
	for _, forbidden := range []string{"profile.geo.extra.deep", "items.meta.deep.z"} {
		if paths[forbidden] {
			t.Fatalf("depth >2 nested path %q must not be expanded: %+v", forbidden, profile.Fields)
		}
	}
}

func TestProfileDocumentsTypeDistributionExampleAndSorting(t *testing.T) {
	docs := []bson.D{
		{
			{Key: "status", Value: "a"},
			{Key: "mixed", Value: "x"},
			{Key: "nilable", Value: nil},
		},
		{
			{Key: "status", Value: "b"},
			{Key: "mixed", Value: int32(1)},
			{Key: "nilable", Value: "ok"},
		},
		{
			{Key: "status", Value: "c"},
			{Key: "mixed", Value: int32(2)},
		},
		{
			{Key: "status", Value: "d"},
			{Key: "mixed", Value: 3.5},
			{Key: "extra", Value: true},
		},
	}
	profile := ProfileDocuments(docs, SchemaProfileOptions{})
	if profile.SampledDocs != 4 {
		t.Fatalf("SampledDocs = %d, want 4", profile.SampledDocs)
	}
	wantOrder := []string{"mixed", "status", "nilable", "extra"}
	if len(profile.Fields) != len(wantOrder) {
		t.Fatalf("fields = %+v, want %d fields", profile.Fields, len(wantOrder))
	}
	for i, want := range wantOrder {
		if profile.Fields[i].Path != want {
			t.Fatalf("field[%d] = %q, want %q (order: %+v)", i, profile.Fields[i].Path, want, profile.Fields)
		}
	}
	byPath := make(map[string]FieldProfile)
	for _, f := range profile.Fields {
		byPath[f.Path] = f
	}
	if got := byPath["mixed"].FormatTypes(); got != "Int (50.0%), Double (25.0%), String (25.0%)" {
		t.Fatalf("mixed type distribution = %q", got)
	}
	if got := byPath["nilable"].FormatTypes(); got != "Null (50.0%), String (50.0%)" {
		t.Fatalf("nilable type distribution = %q", got)
	}
	if byPath["nilable"].Example != "ok" {
		t.Fatalf("nilable example = %q, want non-null example %q", byPath["nilable"].Example, "ok")
	}
	if byPath["nilable"].PresencePct != 50.0 || byPath["extra"].PresencePct != 25.0 {
		t.Fatalf("presence percentages wrong: nilable=%v extra=%v", byPath["nilable"].PresencePct, byPath["extra"].PresencePct)
	}
}

func TestProfileDocumentsBoundsAndPathologicalDocs(t *testing.T) {
	// Empty sample.
	empty := ProfileDocuments(nil, SchemaProfileOptions{})
	if empty.SampledDocs != 0 || len(empty.Fields) != 0 {
		t.Fatalf("empty profile = %+v", empty)
	}

	// Deeply nested document (>10 levels): bounded to 2 nested levels.
	var deep any = "leaf"
	for i := 12; i >= 1; i-- {
		deep = bson.D{{Key: fmt.Sprintf("l%d", i), Value: deep}}
	}
	deepProfile := ProfileDocuments([]bson.D{{{Key: "root", Value: deep}}}, SchemaProfileOptions{})
	if len(deepProfile.Fields) != 3 {
		t.Fatalf("deep nested profile should keep 3 fields (root, root.l1, root.l1.l2), got %+v", deepProfile.Fields)
	}
	for _, f := range deepProfile.Fields {
		if strings.Count(f.Path, ".") > 2 {
			t.Fatalf("path %q exceeds 2 nested levels", f.Path)
		}
	}

	// Huge document with 600 fields: bounded by MaxFieldsPerDoc.
	hugeDoc := make(bson.D, 0, 600)
	for i := 0; i < 600; i++ {
		hugeDoc = append(hugeDoc, bson.E{Key: fmt.Sprintf("k%04d", i), Value: i})
	}
	hugeProfile := ProfileDocuments([]bson.D{hugeDoc}, SchemaProfileOptions{})
	if len(hugeProfile.Fields) > DefaultProfileMaxFieldsPerDoc {
		t.Fatalf("huge doc profile fields = %d, want <= %d", len(hugeProfile.Fields), DefaultProfileMaxFieldsPerDoc)
	}
	if len(hugeProfile.Fields) == 0 {
		t.Fatal("expected some fields for huge doc")
	}

	// Huge array (only first MaxArrayElements are inspected) and bounded example.
	hugeArr := make(bson.A, 0, 10000)
	for i := 0; i < 100; i++ {
		hugeArr = append(hugeArr, int32(i))
	}
	for i := 0; i < 9900; i++ {
		hugeArr = append(hugeArr, fmt.Sprintf("tail-%d", i))
	}
	arrProfile := ProfileDocuments([]bson.D{{{Key: "arr", Value: hugeArr}}}, SchemaProfileOptions{})
	if len(arrProfile.Fields) != 1 {
		t.Fatalf("array profile fields = %+v", arrProfile.Fields)
	}
	if got := arrProfile.Fields[0].FormatTypes(); got != "Array<Int>" {
		t.Fatalf("huge array classification = %q, want Array<Int> (bounded inspect)", got)
	}
	if n := utf8.RuneCountInString(arrProfile.Fields[0].Example); n > DefaultProfileMaxExampleLen {
		t.Fatalf("array example length = %d runes, want <= %d: %q", n, DefaultProfileMaxExampleLen, arrProfile.Fields[0].Example)
	}

	// Very long string with control characters and huge binary are truncated cleanly.
	longStr := strings.Repeat("长", 200) + "\n" + strings.Repeat("x", 5000)
	longBytes := bytes.Repeat([]byte{0xab}, 1024*1024)
	bigDoc := bson.D{
		{Key: "text", Value: longStr},
		{Key: "blob", Value: bson.Binary{Subtype: 0, Data: longBytes}},
	}
	bigProfile := ProfileDocuments([]bson.D{bigDoc}, SchemaProfileOptions{})
	for _, f := range bigProfile.Fields {
		if n := utf8.RuneCountInString(f.Example); n > DefaultProfileMaxExampleLen {
			t.Fatalf("field %q example length %d > %d: %q", f.Path, n, DefaultProfileMaxExampleLen, f.Example)
		}
		if strings.ContainsAny(f.Example, "\r\n\t") {
			t.Fatalf("field %q example contains raw control newline/tab: %q", f.Path, f.Example)
		}
	}
	bigByPath := make(map[string]FieldProfile, len(bigProfile.Fields))
	for _, f := range bigProfile.Fields {
		bigByPath[f.Path] = f
	}
	if ex := bigByPath["text"].Example; !strings.HasSuffix(ex, "...") {
		t.Fatalf("long string example not truncated: %q", ex)
	}
	if ex := bigByPath["blob"].Example; !strings.Contains(ex, "bytes") {
		t.Fatalf("large binary example should summarize size, got %q", ex)
	}

	// Total distinct fields bound can be overridden.
	wide := make(bson.D, 0, 20)
	for i := 0; i < 20; i++ {
		wide = append(wide, bson.E{Key: fmt.Sprintf("f%02d", i), Value: i})
	}
	limited := ProfileDocuments([]bson.D{wide}, SchemaProfileOptions{MaxTotalFields: 5})
	if len(limited.Fields) != 5 {
		t.Fatalf("MaxTotalFields=5 profile fields = %d, want 5", len(limited.Fields))
	}
}

func TestFormatExampleValueTruncation(t *testing.T) {
	long := strings.Repeat("abcdefghij", 20)
	got := formatExampleValue(long, DefaultProfileMaxExampleLen)
	if utf8.RuneCountInString(got) != DefaultProfileMaxExampleLen || !strings.HasSuffix(got, "...") {
		t.Fatalf("truncate length mismatch: len=%d val=%q", utf8.RuneCountInString(got), got)
	}
	multibyte := strings.Repeat("😀", 100)
	gotMB := formatExampleValue(multibyte, 80)
	if utf8.RuneCountInString(gotMB) > 80 || !strings.HasSuffix(gotMB, "...") {
		t.Fatalf("multibyte truncate invalid: len=%d", utf8.RuneCountInString(gotMB))
	}
	gotObj := formatExampleValue(bson.D{
		{Key: "a", Value: strings.Repeat("v", 200)},
		{Key: "b", Value: bson.A{1, 2, 3}},
	}, 80)
	if utf8.RuneCountInString(gotObj) > 80 {
		t.Fatalf("object example length = %d > 80: %q", utf8.RuneCountInString(gotObj), gotObj)
	}

	// Huge float64/float32 examples must also be truncated to maxLen (80 runes).
	for _, tc := range []struct {
		name string
		val  any
	}{
		{"float64_max", 1.2345678901234567e+308},
		{"float32_max", float32(3.4028235e+38)},
		{"float64_neg", -1.2345678901234567e+308},
		{"float64_pos_inf", math.Inf(1)},
		{"float64_neg_inf", math.Inf(-1)},
		{"float64_nan", math.NaN()},
		{"float64_small", 1.5},
	} {
		got := formatExampleValue(tc.val, DefaultProfileMaxExampleLen)
		if n := utf8.RuneCountInString(got); n > DefaultProfileMaxExampleLen {
			t.Fatalf("%s example length = %d > %d: %q", tc.name, n, DefaultProfileMaxExampleLen, got)
		}
		switch tc.name {
		case "float64_pos_inf":
			if got != "Infinity" {
				t.Fatalf("+Inf example = %q, want Infinity", got)
			}
		case "float64_neg_inf":
			if got != "-Infinity" {
				t.Fatalf("-Inf example = %q, want -Infinity", got)
			}
		case "float64_nan":
			if got != "NaN" {
				t.Fatalf("NaN example = %q, want NaN", got)
			}
		case "float64_small":
			if got != "1.5" {
				t.Fatalf("1.5 example = %q, want 1.5", got)
			}
		case "float64_max", "float64_neg":
			if !strings.HasSuffix(got, "...") {
				t.Fatalf("%s example should be truncated with ellipsis: %q", tc.name, got)
			}
		}
	}
}

func TestClassifyFullScanResultEstimateLowTruncation(t *testing.T) {
	makeDocs := func(n int) []bson.D {
		docs := make([]bson.D, 0, n)
		for i := 0; i < n; i++ {
			docs = append(docs, bson.D{{Key: "n", Value: int32(i)}})
		}
		return docs
	}

	// Exhausted before limit: exact total known, true full scan, no "~".
	full := classifyFullScanResult(makeDocs(5), 10, 3)
	if len(full.Docs) != 5 || full.TotalDocs != 5 || full.TotalEstimated || full.PartialScan || full.RandomSample {
		t.Fatalf("exhausted full scan result = %+v, want exact total 5 full scan", full)
	}
	exactAtLimit := classifyFullScanResult(makeDocs(10), 10, 2)
	if len(exactAtLimit.Docs) != 10 || exactAtLimit.TotalDocs != 10 || exactAtLimit.TotalEstimated || exactAtLimit.PartialScan {
		t.Fatalf("exactly N docs exhausted result = %+v, want exact full scan", exactAtLimit)
	}

	// Estimate too low: N+1 docs fetched -> only first N profiled, partial scan, ~M >= N.
	partial := classifyFullScanResult(makeDocs(11), 10, 3)
	if len(partial.Docs) != 10 {
		t.Fatalf("partial scan docs = %d, want 10", len(partial.Docs))
	}
	if !partial.PartialScan || !partial.TotalEstimated || partial.RandomSample {
		t.Fatalf("partial scan flags = %+v, want PartialScan+TotalEstimated only", partial)
	}
	if partial.TotalDocs < 10 {
		t.Fatalf("partial scan ~M = %d must be >= N (10)", partial.TotalDocs)
	}

	// Summary wording for partial scan must not claim (full scan) or random sample.
	eng, out, _ := newInspectTestEngine(t)
	m := newMockInspectBackend()
	m.sample = partial
	eng.SetInspectBackend(m)
	if _, err := eng.Eval("DESCRIBE users LIMIT 10"); err != nil {
		t.Fatalf("DESCRIBE partial scan: %v", err)
	}
	got := out.String()
	if strings.Contains(got, "(full scan)") {
		t.Fatalf("estimate-low truncated result must never be labeled full scan:\n%s", got)
	}
	if !strings.Contains(got, "Sampled 10 of ~11 documents (partial scan)") {
		t.Fatalf("unexpected partial scan summary:\n%s", got)
	}

	// Estimate-based random sample summary shows ~M.
	if !strings.Contains(got, "partial scan") {
		t.Fatal("expected partial scan marker")
	}
	eng2, out2, _ := newInspectTestEngine(t)
	eng2.SetInspectBackend(fixedProfileBackend())
	if _, err := eng2.Eval("DESCRIBE users"); err != nil {
		t.Fatalf("DESCRIBE random sample: %v", err)
	}
	if !strings.Contains(out2.String(), "Sampled 2 of ~250 documents (random sample)") ||
		strings.Contains(out2.String(), "of 250 documents") {
		t.Fatalf("estimate total must be rendered with ~M:\n%s", out2.String())
	}
}

func TestBuildSamplePipelineAndBackendDeadline(t *testing.T) {
	pipeline := buildSamplePipeline(DefaultDescribeSampleSize)
	if len(pipeline) != 1 {
		t.Fatalf("pipeline = %#v, want single $sample stage", pipeline)
	}
	stage, ok := pipeline[0].(bson.D)
	if !ok || len(stage) != 1 || stage[0].Key != "$sample" {
		t.Fatalf("pipeline[0] = %#v, want $sample", pipeline[0])
	}
	sizeDoc, ok := stage[0].Value.(bson.D)
	if !ok || len(sizeDoc) != 1 || sizeDoc[0].Key != "size" || sizeDoc[0].Value != DefaultDescribeSampleSize {
		t.Fatalf("$sample stage = %#v, want {size: %d}", stage[0].Value, DefaultDescribeSampleSize)
	}

	// withDescribeSampleTimeout caps long contexts to DefaultDescribeMaxTime and preserves shorter deadlines.
	longCtx, longCancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer longCancel()
	cappedCtx, cappedCancel := withDescribeSampleTimeout(longCtx)
	defer cappedCancel()
	if dl, ok := cappedCtx.Deadline(); !ok || time.Until(dl) > DefaultDescribeMaxTime+100*time.Millisecond {
		t.Fatalf("expected timeout capped to %v, got remaining %v", DefaultDescribeMaxTime, time.Until(dl))
	}
	shortCtx, shortCancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer shortCancel()
	keptCtx, keptCancel := withDescribeSampleTimeout(shortCtx)
	defer keptCancel()
	if dl, ok := keptCtx.Deadline(); !ok || time.Until(dl) > 300*time.Millisecond {
		t.Fatalf("expected shorter parent deadline preserved, got remaining %v", time.Until(dl))
	}

	eng, out, _ := newInspectTestEngine(t)
	backend := fixedProfileBackend()
	eng.SetInspectBackend(backend)
	if _, err := eng.Eval("DESCRIBE users"); err != nil {
		t.Fatalf("DESCRIBE users: %v", err)
	}
	if !backend.sampleHasDeadline {
		t.Fatal("describe sampler context must carry a deadline from OpContext")
	}
	if backend.sampleLimit != DefaultDescribeSampleSize || backend.sampleRandom || backend.sampleDB != "test" || backend.sampleColl != "users" {
		t.Fatalf("unexpected sampler args: limit=%d random=%v db=%q coll=%q", backend.sampleLimit, backend.sampleRandom, backend.sampleDB, backend.sampleColl)
	}

	// Verify LatestSample renders "(latest sample)".
	out.Reset()
	latestBackend := newMockInspectBackend()
	latestBackend.sample = InspectSampleResult{
		Docs:           fixedProfileDocs(),
		TotalDocs:      250,
		LatestSample:   true,
		TotalEstimated: true,
	}
	eng.SetInspectBackend(latestBackend)
	if _, err := eng.Eval("DESCRIBE users"); err != nil {
		t.Fatalf("DESCRIBE users (latest sample): %v", err)
	}
	if !strings.Contains(out.String(), "Sampled 2 of ~250 documents (latest sample)") {
		t.Fatalf("expected latest sample summary, got:\n%s", out.String())
	}

	// Explicit LIMIT / \d n / SAMPLE [n] propagate limit and random mode to the sampler.
	for _, tc := range []struct {
		cmd        string
		want       int
		wantRandom bool
	}{
		{"DESC users LIMIT 25", 25, false},
		{"\\d users 10", 10, false},
		{"DESCRIBE users SAMPLE", DefaultDescribeSampleSize, true},
		{"DESCRIBE users SAMPLE 5", 5, true},
		{"\\d users SAMPLE 15", 15, true},
		{"\\d users LIMIT 10000", 10000, false},
	} {
		m := fixedProfileBackend()
		eng.SetInspectBackend(m)
		if _, err := eng.Eval(tc.cmd); err != nil {
			t.Fatalf("Eval(%q): %v", tc.cmd, err)
		}
		if m.sampleLimit != tc.want || m.sampleRandom != tc.wantRandom {
			t.Fatalf("Eval(%q) sampler = (limit=%d, random=%v), want (limit=%d, random=%v)", tc.cmd, m.sampleLimit, m.sampleRandom, tc.want, tc.wantRandom)
		}
	}

	// Invalid limits must fail before sampling.
	for _, cmd := range []string{
		"DESCRIBE users LIMIT 0",
		"DESC users LIMIT 99999",
		"\\d users 0",
		"\\d users LIMIT abc",
	} {
		m := fixedProfileBackend()
		eng.SetInspectBackend(m)
		if _, err := eng.Eval(cmd); err == nil {
			t.Fatalf("Eval(%q) expected range/integer error", cmd)
		}
		if m.sampleCalls != 0 {
			t.Fatalf("Eval(%q) must not sample on invalid limit, calls=%d", cmd, m.sampleCalls)
		}
	}
}

func TestDescribeEmptyMissingAndErrorHandling(t *testing.T) {
	t.Run("not_found", func(t *testing.T) {
		eng, out, errOut := newInspectTestEngine(t)
		m := fixedProfileBackend()
		m.exists = false
		eng.SetInspectBackend(m)
		_, err := eng.Eval("DESCRIBE missing")
		if err == nil || err.Error() != `Collection "test.missing" not found.` {
			t.Fatalf("err = %v, want exact not-found message", err)
		}
		if m.sampleCalls != 0 {
			t.Fatalf("missing collection must not be sampled, calls=%d", m.sampleCalls)
		}
		if out.Len() != 0 || errOut.Len() != 0 {
			t.Fatalf("engine should return error without writing output: out=%q err=%q", out.String(), errOut.String())
		}
	})

	t.Run("namespace_not_found_from_backend", func(t *testing.T) {
		eng, _, _ := newInspectTestEngine(t)
		m := fixedProfileBackend()
		m.sampleErr = mongo.CommandError{Code: 26, Name: "NamespaceNotFound", Message: "ns not found"}
		eng.SetInspectBackend(m)
		_, err := eng.Eval("DESC users")
		if err == nil || err.Error() != `Collection "test.users" not found.` {
			t.Fatalf("err = %v, want namespace-not-found friendly message", err)
		}
	})

	t.Run("empty_collection_table", func(t *testing.T) {
		eng, out, errOut := newInspectTestEngine(t)
		m := newMockInspectBackend()
		m.sample = InspectSampleResult{Docs: nil, TotalDocs: 0}
		eng.SetInspectBackend(m)
		if _, err := eng.Eval("DESCRIBE empty"); err != nil {
			t.Fatalf("DESCRIBE empty: %v", err)
		}
		want := `Collection "test.empty" is empty (0 documents).`
		if strings.TrimSpace(out.String()) != want {
			t.Fatalf("stdout = %q, want %q", out.String(), want)
		}
		if errOut.Len() != 0 {
			t.Fatalf("stderr should be empty, got %q", errOut.String())
		}
	})

	t.Run("empty_collection_structured", func(t *testing.T) {
		eng, out, errOut := newInspectTestEngine(t)
		m := newMockInspectBackend()
		m.sample = InspectSampleResult{Docs: nil, TotalDocs: 0}
		eng.SetInspectBackend(m)
		if _, err := eng.Eval(`\format json`); err != nil {
			t.Fatalf("format json: %v", err)
		}
		out.Reset()
		if _, err := eng.Eval("DESC empty"); err != nil {
			t.Fatalf("DESC empty json: %v", err)
		}
		want := `Collection "test.empty" is empty (0 documents).`
		if strings.TrimSpace(out.String()) != "[]" {
			t.Fatalf("structured stdout = %q, want []", out.String())
		}
		if !strings.Contains(errOut.String(), want) {
			t.Fatalf("structured stderr = %q, want %q", errOut.String(), want)
		}
	})

	t.Run("backend_error_sanitizes_credentials", func(t *testing.T) {
		eng, _, _ := newInspectTestEngine(t)
		m := fixedProfileBackend()
		m.sampleErr = fmt.Errorf("server selection failed for mongodb://alice:s3cr3tPass@db.example.com:27017/app?authSource=admin: unauthorized")
		eng.SetInspectBackend(m)
		_, err := eng.Eval("DESCRIBE users")
		if err == nil {
			t.Fatal("expected error from sampler")
		}
		msg := err.Error()
		if strings.Contains(msg, "s3cr3tPass") {
			t.Fatalf("error leaked credentials: %q", msg)
		}
		if !strings.Contains(msg, "alice:***@") || !strings.Contains(msg, `describe "users" failed:`) {
			t.Fatalf("expected sanitized, clear error, got %q", msg)
		}
	})

	t.Run("unauthorized_error_clear", func(t *testing.T) {
		eng, _, _ := newInspectTestEngine(t)
		m := fixedProfileBackend()
		m.sampleErr = mongo.CommandError{Code: 13, Message: "not authorized on test to execute command { aggregate: \"users\" }"}
		eng.SetInspectBackend(m)
		_, err := eng.Eval("DESC users")
		if err == nil || !strings.Contains(err.Error(), "not authorized") || !strings.Contains(err.Error(), `describe "users" failed:`) {
			t.Fatalf("expected clear unauthorized error, got %v", err)
		}
	})
}

func TestDescribeFormatsAndStdoutStderrContract(t *testing.T) {
	displayFormats := map[string]bool{"table": true, "markdown": true, "vertical": true}
	formats := []string{"table", "json", "csv", "tsv", "markdown", "vertical"}

	for _, format := range formats {
		t.Run(format, func(t *testing.T) {
			eng, out, errOut := newInspectTestEngine(t)
			m := fixedProfileBackend()
			eng.SetInspectBackend(m)
			if _, err := eng.Eval(`\format ` + format); err != nil {
				t.Fatalf("format %s: %v", format, err)
			}
			out.Reset()
			errOut.Reset()

			if _, err := eng.Eval("DESCRIBE users"); err != nil {
				t.Fatalf("DESCRIBE users in %s: %v", format, err)
			}
			stdout := out.String()
			stderr := errOut.String()
			sampleNote := "Sampled 2 of ~250 documents (random sample)"
			const moreMarker = "... 0 more fields"

			switch format {
			case "table":
				if !strings.Contains(stdout, "field") || !strings.Contains(stdout, "_id") ||
					!strings.Contains(stdout, sampleNote) || strings.Contains(stdout, moreMarker) {
					t.Fatalf("unexpected table output:\n%s", stdout)
				}
				if strings.Contains(stderr, sampleNote) {
					t.Fatalf("table terminal output should keep sample note in stdout, stderr=%q", stderr)
				}
			case "markdown":
				if !strings.Contains(stdout, "| field | types | presence | example |") ||
					!strings.Contains(stdout, sampleNote) {
					t.Fatalf("unexpected markdown output:\n%s", stdout)
				}
				if strings.Contains(stderr, sampleNote) {
					t.Fatalf("markdown terminal output should keep sample note in stdout, stderr=%q", stderr)
				}
			case "vertical":
				if !strings.Contains(stdout, "field") || !strings.Contains(stdout, sampleNote) {
					t.Fatalf("unexpected vertical output:\n%s", stdout)
				}
				if strings.Contains(stderr, sampleNote) {
					t.Fatalf("vertical terminal output should keep sample note in stdout, stderr=%q", stderr)
				}
			case "json":
				if strings.Contains(stdout, "Sampled") {
					t.Fatalf("json stdout must not contain sampling metadata:\n%s", stdout)
				}
				var rows []map[string]any
				if err := json.Unmarshal([]byte(stdout), &rows); err != nil {
					t.Fatalf("json stdout is not valid JSON pure data: %v\n%s", err, stdout)
				}
				if len(rows) != 6 || rows[0]["field"] != "_id" {
					t.Fatalf("unexpected json rows: %+v", rows)
				}
				if !strings.Contains(stderr, sampleNote) {
					t.Fatalf("json stderr missing sample note: %q", stderr)
				}
			case "csv":
				if strings.Contains(stdout, "Sampled") {
					t.Fatalf("csv stdout must not contain sampling metadata:\n%s", stdout)
				}
				recs, err := csv.NewReader(strings.NewReader(stdout)).ReadAll()
				if err != nil {
					t.Fatalf("csv parse: %v\n%s", err, stdout)
				}
				if len(recs) != 7 || strings.Join(recs[0], ",") != "field,types,presence,example" || recs[1][0] != "_id" {
					t.Fatalf("unexpected csv rows: %+v", recs)
				}
				if !strings.Contains(stderr, sampleNote) {
					t.Fatalf("csv stderr missing sample note: %q", stderr)
				}
			case "tsv":
				if strings.Contains(stdout, "Sampled") {
					t.Fatalf("tsv stdout must not contain sampling metadata:\n%s", stdout)
				}
				lines := strings.Split(strings.TrimSpace(stdout), "\n")
				if len(lines) != 7 || lines[0] != "field\ttypes\tpresence\texample" || !strings.HasPrefix(lines[1], "_id\t") {
					t.Fatalf("unexpected tsv output:\n%s", stdout)
				}
				if !strings.Contains(stderr, sampleNote) {
					t.Fatalf("tsv stderr missing sample note: %q", stderr)
				}
			}
			if !displayFormats[format] && !strings.Contains(stderr, sampleNote) {
				t.Fatalf("%s stderr missing sample note: %q", format, stderr)
			}
		})
	}
}

func TestDescribeMaxFieldsTruncationAndMetadataRouting(t *testing.T) {
	wideDoc := make(bson.D, 0, 205)
	for i := 0; i < 205; i++ {
		wideDoc = append(wideDoc, bson.E{Key: fmt.Sprintf("f%03d", i), Value: i})
	}
	newWideBackend := func() *mockInspectBackend {
		m := newMockInspectBackend()
		m.sample = InspectSampleResult{Docs: []bson.D{wideDoc}, TotalDocs: 1, RandomSample: false}
		return m
	}

	t.Run("table_shows_200_and_more_fields_footer", func(t *testing.T) {
		eng, out, errOut := newInspectTestEngine(t)
		eng.SetInspectBackend(newWideBackend())
		if _, err := eng.Eval("DESCRIBE wide"); err != nil {
			t.Fatalf("DESCRIBE wide: %v", err)
		}
		stdout := out.String()
		if !strings.Contains(stdout, "f000") || !strings.Contains(stdout, "f199") || strings.Contains(stdout, "f200") {
			t.Fatalf("expected first 200 fields only in table output")
		}
		if !strings.Contains(stdout, "... 5 more fields") || !strings.Contains(stdout, "Sampled 1 of 1 documents (full scan)") {
			t.Fatalf("missing truncation/sample metadata in stdout:\n%s", stdout)
		}
		if strings.Contains(errOut.String(), "more fields") {
			t.Fatalf("terminal table output should not duplicate metadata to stderr: %q", errOut.String())
		}
	})

	t.Run("json_routes_more_fields_and_sample_note_to_stderr", func(t *testing.T) {
		eng, out, errOut := newInspectTestEngine(t)
		eng.SetInspectBackend(newWideBackend())
		_, _ = eng.Eval(`\format json`)
		out.Reset()
		errOut.Reset()
		if _, err := eng.Eval("DESC wide"); err != nil {
			t.Fatalf("DESC wide json: %v", err)
		}
		if strings.Contains(out.String(), "more fields") || strings.Contains(out.String(), "Sampled") {
			t.Fatalf("json stdout must be pure data:\n%s", out.String())
		}
		var rows []map[string]any
		if err := json.Unmarshal([]byte(out.String()), &rows); err != nil {
			t.Fatalf("json parse: %v", err)
		}
		if len(rows) != DefaultProfileMaxDisplayFields {
			t.Fatalf("json row count = %d, want %d", len(rows), DefaultProfileMaxDisplayFields)
		}
		stderr := errOut.String()
		if !strings.Contains(stderr, "... 5 more fields") || !strings.Contains(stderr, "Sampled 1 of 1 documents (full scan)") {
			t.Fatalf("stderr missing truncation/sample metadata: %q", stderr)
		}
	})
}

func TestDescribeOutRedirectKeepsExportedFilePureData(t *testing.T) {
	formats := []string{"table", "json", "csv", "tsv", "markdown", "vertical"}
	for _, format := range formats {
		t.Run(format, func(t *testing.T) {
			eng, out, errOut := newInspectTestEngine(t)
			eng.SetInspectBackend(fixedProfileBackend())
			if _, err := eng.Eval(`\format ` + format); err != nil {
				t.Fatalf("format %s: %v", format, err)
			}
			out.Reset()
			errOut.Reset()

			filePath := filepath.Join(t.TempDir(), "describe."+format)
			if _, err := eng.Eval(`\out ` + filePath); err != nil {
				t.Fatalf("out open: %v", err)
			}
			out.Reset()
			errOut.Reset()

			if _, err := eng.Eval("DESCRIBE users"); err != nil {
				t.Fatalf("DESCRIBE with out: %v", err)
			}
			// While \out is active, base console output should stay clean of query data,
			// and all sampling metadata must go to stderr.
			if strings.Contains(out.String(), "_id") || strings.Contains(out.String(), "Sampled") {
				t.Fatalf("console out leaked data/metadata during \\out: %q", out.String())
			}
			if !strings.Contains(errOut.String(), "Sampled 2 of ~250 documents (random sample)") {
				t.Fatalf("stderr missing sampling note during \\out: %q", errOut.String())
			}
			if strings.Contains(errOut.String(), moreFieldsPrefix) {
				t.Fatalf("unexpected more-fields marker in stderr: %q", errOut.String())
			}
			if _, err := eng.Eval(`\out`); err != nil {
				t.Fatalf("out close: %v", err)
			}

			data, err := os.ReadFile(filePath)
			if err != nil {
				t.Fatalf("ReadFile: %v", err)
			}
			fileOut := string(data)
			if strings.Contains(fileOut, "Sampled") || strings.Contains(fileOut, "full scan") || strings.Contains(fileOut, "random sample") {
				t.Fatalf("%s \\out file contains sampling metadata:\n%s", format, fileOut)
			}
			if strings.Contains(fileOut, "(6 fields;") {
				t.Fatalf("%s \\out file contains terminal footer:\n%s", format, fileOut)
			}
			switch format {
			case "json":
				if err := json.Unmarshal([]byte(fileOut), &[]map[string]any{}); err != nil {
					t.Fatalf("json out file is not pure JSON: %v\n%s", err, fileOut)
				}
			case "csv":
				recs, err := csv.NewReader(strings.NewReader(fileOut)).ReadAll()
				if err != nil || len(recs) != 7 || strings.Join(recs[0], ",") != "field,types,presence,example" {
					t.Fatalf("csv out file not pure data: err=%v recs=%+v", err, recs)
				}
			case "tsv":
				lines := strings.Split(strings.TrimSpace(fileOut), "\n")
				if len(lines) != 7 || lines[0] != "field\ttypes\tpresence\texample" {
					t.Fatalf("tsv out file not pure data:\n%s", fileOut)
				}
			case "table", "markdown", "vertical":
				if !strings.Contains(fileOut, "_id") {
					t.Fatalf("%s out file missing field data:\n%s", format, fileOut)
				}
			}
		})
	}
}

const moreFieldsPrefix = "more fields"

func TestDescribeAndShowIndexesPreserveItCursor(t *testing.T) {
	eng, out, errOut := newInspectTestEngine(t)
	backend := fixedProfileBackend()
	backend.indexes = []bson.D{
		{
			{Key: "v", Value: int32(2)},
			{Key: "key", Value: bson.D{{Key: "_id", Value: int32(1)}}},
			{Key: "name", Value: "_id_"},
		},
	}
	eng.SetInspectBackend(backend)
	eng.SetInteractive(true)
	eng.SetSQLPageSize(2)

	iter := &sliceDocIterator{docs: makeTestDocs(4)}
	sc := newSQLCursor(eng, iter, []string{"_id", "label"}, "table", 2, 0, nil, nil)
	if err := eng.streamSQLCursor(sc); err != nil {
		t.Fatalf("streamSQLCursor page 1: %v", err)
	}
	if eng.lastSQLCursor != sc || iter.closed {
		t.Fatalf("expected open SQL cursor after page 1 (cur=%v closed=%v)", eng.lastSQLCursor, iter.closed)
	}
	jsCursor := newFindCursor(eng, "test", "js_coll", nil, nil)
	eng.lastCursor = jsCursor

	out.Reset()
	if _, err := eng.Eval("DESCRIBE users"); err != nil {
		t.Fatalf("DESCRIBE users: %v", err)
	}
	if eng.lastSQLCursor != sc || eng.lastCursor != jsCursor || iter.closed {
		t.Fatalf("DESCRIBE must not disturb existing it cursors")
	}

	out.Reset()
	if _, err := eng.Eval("SHOW INDEXES FROM users"); err != nil {
		t.Fatalf("SHOW INDEXES users: %v", err)
	}
	if eng.lastSQLCursor != sc || eng.lastCursor != jsCursor || iter.closed {
		t.Fatalf("SHOW INDEXES must not disturb existing it cursors")
	}

	out.Reset()
	if _, err := eng.Eval("it"); err != nil {
		t.Fatalf("it page 2: %v", err)
	}
	page2 := out.String()
	if !strings.Contains(page2, "item-3") || !strings.Contains(page2, "item-4") {
		t.Fatalf("it pagination broken after DESCRIBE/SHOW INDEXES:\n%s", page2)
	}
	if !iter.closed || eng.lastSQLCursor != nil {
		t.Fatalf("expected it cursor to finish cleanly (closed=%v cur=%v)", iter.closed, eng.lastSQLCursor)
	}
	if errOut.Len() != 0 {
		t.Fatalf("unexpected stderr: %q", errOut.String())
	}
}

func TestDescribeResponsiveInInteractiveAndNonInteractiveModes(t *testing.T) {
	for _, interactive := range []bool{false, true} {
		t.Run(fmt.Sprintf("interactive=%v", interactive), func(t *testing.T) {
			eng, out, _ := newInspectTestEngine(t)
			eng.SetInspectBackend(fixedProfileBackend())
			eng.SetInteractive(interactive)
			eng.SetMaxRows(1) // DESCRIBE must not be row-truncated by SQL SELECT maxRows.
			if _, err := eng.Eval("DESCRIBE users"); err != nil {
				t.Fatalf("DESCRIBE users: %v", err)
			}
			got := out.String()
			if !strings.Contains(got, "profile.city") || !strings.Contains(got, "Sampled 2 of ~250 documents (random sample)") {
				t.Fatalf("unexpected output (interactive=%v):\n%s", interactive, got)
			}
			if strings.Contains(got, "Type \"it\" for more") || strings.Contains(got, "truncated") {
				t.Fatalf("DESCRIBE should render all fields without pagination/truncation:\n%s", got)
			}
		})
	}
}
