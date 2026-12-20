package engine

import (
	"context"
	"errors"
	"io"
	"strings"
	"testing"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"
)

func fastWatchWait(eng *Engine) {
	eng.watchWait = func(ctx context.Context, d time.Duration) bool {
		return ctx.Err() == nil
	}
}

func TestParseWatchArgs(t *testing.T) {
	valid := []struct {
		name        string
		args        []string
		interactive bool
		interval    time.Duration
		seconds     float64
		count       int
		hasCount    bool
	}{
		{"default_interactive", nil, true, 2 * time.Second, 2, 0, false},
		{"decimal_interval", []string{"0.5"}, true, 500 * time.Millisecond, 0.5, 0, false},
		{"interval_and_count", []string{"2", "5"}, true, 2 * time.Second, 2, 5, true},
		{"decimal_and_count", []string{"1.5", "3"}, false, 1500 * time.Millisecond, 1.5, 3, true},
		{"non_interactive_with_count", []string{"0.01", "1"}, false, 10 * time.Millisecond, 0.01, 1, true},
		{"minimum_one_nanosecond", []string{"0.000000001"}, true, time.Nanosecond, 1e-9, 0, false},
	}
	for _, tc := range valid {
		t.Run(tc.name, func(t *testing.T) {
			opts, err := parseWatchArgs(tc.args, tc.interactive)
			if err != nil {
				t.Fatalf("parseWatchArgs(%v, %v) error: %v", tc.args, tc.interactive, err)
			}
			if opts.interval != tc.interval || opts.intervalSeconds != tc.seconds ||
				opts.count != tc.count || opts.hasCount != tc.hasCount {
				t.Fatalf("parseWatchArgs(%v) = %+v, want interval=%v seconds=%v count=%d hasCount=%v",
					tc.args, opts, tc.interval, tc.seconds, tc.count, tc.hasCount)
			}
		})
	}

	invalid := []struct {
		name        string
		args        []string
		interactive bool
		want        []string
	}{
		{"zero_interval", []string{"0", "1"}, true, []string{"invalid \\watch interval", "greater than 0"}},
		{"negative_interval", []string{"-1", "1"}, true, []string{"invalid \\watch interval", "greater than 0"}},
		{"non_numeric_interval", []string{"abc", "1"}, true, []string{"invalid \\watch interval", "number of seconds"}},
		{"nan_interval", []string{"NaN", "1"}, true, []string{"invalid \\watch interval"}},
		{"inf_interval", []string{"Inf", "1"}, true, []string{"invalid \\watch interval"}},
		{"too_small_interval", []string{"1e-12", "1"}, true, []string{"invalid \\watch interval", "too small", "1ns"}},
		{"sub_nanosecond_interval", []string{"0.0000000001"}, true, []string{"invalid \\watch interval", "too small"}},
		{"zero_count", []string{"1", "0"}, true, []string{"invalid \\watch count", "positive integer"}},
		{"negative_count", []string{"1", "-2"}, true, []string{"invalid \\watch count", "positive integer"}},
		{"decimal_count", []string{"1", "2.5"}, true, []string{"invalid \\watch count", "positive integer"}},
		{"non_numeric_count", []string{"1", "x"}, true, []string{"invalid \\watch count", "positive integer"}},
		{"extra_args", []string{"1", "2", "3"}, true, []string{"too many arguments", "usage: \\watch [interval] [count]"}},
		{"non_tty_missing_count", nil, false, []string{"explicit count", "non-interactive", "usage: \\watch [interval] <count>"}},
		{"non_tty_interval_only", []string{"1"}, false, []string{"explicit count", "non-interactive"}},
	}
	for _, tc := range invalid {
		t.Run(tc.name, func(t *testing.T) {
			_, err := parseWatchArgs(tc.args, tc.interactive)
			if err == nil {
				t.Fatalf("parseWatchArgs(%v, %v) expected error", tc.args, tc.interactive)
			}
			for _, want := range tc.want {
				if !strings.Contains(err.Error(), want) {
					t.Fatalf("error %q missing %q", err.Error(), want)
				}
			}
		})
	}
}

func TestWatchQueryClassification(t *testing.T) {
	readOnly := []string{
		"SELECT name FROM users",
		"SELECT name FROM users;",
		"WITH c AS (SELECT * FROM users) SELECT * FROM c",
		"EXPLAIN SELECT name FROM users",
		"EXPLAIN ANALYZE SELECT name FROM users",
		`db.users.find({active: true})`,
		`db.users.find({age: {$gt: 20}}, {_id: 0}).sort({age: -1}).limit(5).toArray()`,
		`db.users.findOne({_id: x})`,
		`db.users.aggregate([{$match: {a: 1}}, {$group: {_id: "$a", n: {$sum: 1}}}])`,
		`db.users.countDocuments({a: 1})`,
		`db.users.count({a: 1})`,
		`db.users.estimatedDocumentCount()`,
		`db.getCollection("users").find({})`,
		`db.getSiblingDB("shop").users.find({})`,
		`db.getSiblingDB("shop").getCollection("users").find({})`,
		`db.getMongo().getDB("shop").users.find({})`,
		`db.users.aggregate(pipeline)`,
	}
	for _, q := range readOnly {
		if !isReadOnlyQueryText(q) {
			t.Errorf("isReadOnlyQueryText(%q) = false, want true", q)
		}
	}

	notReadOnly := []string{
		"INSERT INTO users (a) VALUES (1)",
		"UPDATE users SET a = 1 WHERE _id = 1",
		"DELETE FROM users WHERE _id = 1",
		"EXPLAIN UPDATE users SET a = 1 WHERE _id = 1",
		`db.users.insertOne({a: 1})`,
		`db.users.updateOne({a: 1}, {$set: {b: 2}})`,
		`db.users.deleteMany({})`,
		`db.users.createIndex({a: 1})`,
		`db.users.drop()`,
		`db.createCollection("x")`,
		`db.users.find().forEach(function(d) { print(d) })`,
		`db.users.find().map(function(d) { return d })`,
		`db.users.find;`,
		`db.users.aggregate;`,
	}
	for _, q := range notReadOnly {
		if isReadOnlyQueryText(q) {
			t.Errorf("isReadOnlyQueryText(%q) = true, want false", q)
		}
	}

	nonReadOnlyStatements := []string{
		"INSERT INTO users (a) VALUES (1)",
		"UPDATE users SET a = 1",
		"DELETE FROM users",
		"EXPLAIN DELETE FROM users",
		`db.users.insertOne({})`,
		`db.users.drop()`,
		`db.createCollection("x")`,
		`db.users.createIndex({a: 1})`,
	}
	for _, q := range nonReadOnlyStatements {
		if !isKnownNonReadOnlyStatement(q) {
			t.Errorf("isKnownNonReadOnlyStatement(%q) = false, want true", q)
		}
	}
}

func TestWatchRejectsMissingAndNonReadOnlyPreviousQuery(t *testing.T) {
	t.Run("fresh_shell", func(t *testing.T) {
		eng, _, _ := newInspectTestEngine(t)
		_, err := eng.Eval(`\watch 1 1`)
		if err == nil || !strings.Contains(err.Error(), "no previous executable read-only query") {
			t.Fatalf("fresh \\watch error = %v", err)
		}
	})

	t.Run("previous_meta_command", func(t *testing.T) {
		eng, _, _ := newInspectTestEngine(t)
		if _, err := eng.Eval(`EXPLAIN SELECT name FROM users`); err != nil {
			t.Fatalf("EXPLAIN: %v", err)
		}
		if _, err := eng.Eval(`\format table`); err != nil {
			t.Fatalf("\\format: %v", err)
		}
		_, err := eng.Eval(`\watch 1 1`)
		if err == nil || !strings.Contains(err.Error(), "no previous executable read-only query") {
			t.Fatalf("\\watch after meta error = %v", err)
		}
	})

	cases := []struct {
		name  string
		setup func(*Engine)
		expr  string
	}{
		{
			name:  "js_insert",
			setup: func(e *Engine) { e.SetSafetyPolicy(SafetyPolicy{Yes: true}) },
			expr:  `db.users.insertOne({a: 1})`,
		},
		{
			name:  "js_ddl_drop",
			setup: func(e *Engine) { e.SetSafetyPolicy(SafetyPolicy{Yes: true}) },
			expr:  `db.users.drop()`,
		},
		{
			name:  "sql_insert",
			setup: func(e *Engine) { e.SetSafetyPolicy(SafetyPolicy{Yes: true}) },
			expr:  `INSERT INTO users (a) VALUES (1)`,
		},
		{
			name:  "sql_update_explain",
			setup: func(e *Engine) { e.SetSafetyPolicy(SafetyPolicy{Yes: true}) },
			expr:  `EXPLAIN UPDATE users SET a = 1 WHERE _id = 1`,
		},
		{
			name:  "aggregate_out",
			setup: func(e *Engine) { e.SetSafetyPolicy(SafetyPolicy{Yes: true}) },
			expr:  `db.users.aggregate([{$out: "bak"}])`,
		},
		{
			name:  "aggregate_merge",
			setup: func(e *Engine) { e.SetSafetyPolicy(SafetyPolicy{Yes: true}) },
			expr:  `db.users.aggregate([{$merge: {into: "bak"}}])`,
		},
		{
			name:  "readonly_blocked_write_still_rejected",
			setup: func(e *Engine) { e.SetSafetyPolicy(SafetyPolicy{ReadOnly: true}) },
			expr:  `db.users.insertOne({a: 1})`,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			eng, _, _ := newInspectTestEngine(t)
			tc.setup(eng)
			// Some non-read-only statements fail offline and others (e.g.
			// EXPLAIN UPDATE) print a plan; both must leave \watch refused.
			_, _ = eng.Eval(tc.expr)
			_, err := eng.Eval(`\watch 1 1`)
			if err == nil || !strings.Contains(err.Error(), `\watch 只重放只读查询`) {
				t.Fatalf("\\watch after %q error = %v, want readonly message", tc.expr, err)
			}
		})
	}

	t.Run("valid_query_after_rejection_works", func(t *testing.T) {
		eng, out, _ := newInspectTestEngine(t)
		fastWatchWait(eng)
		eng.SetSafetyPolicy(SafetyPolicy{Yes: true})
		_, _ = eng.Eval(`db.users.insertOne({a: 1})`)
		if _, err := eng.Eval(`\watch 1 1`); err == nil {
			t.Fatal("expected rejection after write")
		}
		out.Reset()
		if _, err := eng.Eval(`EXPLAIN SELECT a FROM users`); err != nil {
			t.Fatalf("EXPLAIN: %v", err)
		}
		out.Reset()
		if _, err := eng.Eval(`\watch 0.01 1`); err != nil {
			t.Fatalf("\\watch after valid query: %v", err)
		}
		if !strings.Contains(out.String(), "[watch]") || !strings.Contains(out.String(), "db.users.find") {
			t.Fatalf("unexpected watch output: %q", out.String())
		}
	})
}

func TestWatchNonTTYHeaderWaitAndCount(t *testing.T) {
	eng, out, _ := newInspectTestEngine(t)
	fixed := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	eng.watchNow = func() time.Time { return fixed }
	var waits []time.Duration
	eng.watchWait = func(ctx context.Context, d time.Duration) bool {
		waits = append(waits, d)
		return ctx.Err() == nil
	}

	if _, err := eng.Eval("EXPLAIN\nSELECT name\nFROM users"); err != nil {
		t.Fatalf("EXPLAIN: %v", err)
	}
	out.Reset()
	if _, err := eng.Eval(`\watch 0.5 2`); err != nil {
		t.Fatalf("\\watch: %v", err)
	}
	got := out.String()
	if strings.Contains(got, "\x1b[") {
		t.Fatalf("non-TTY watch must not emit clear-screen escapes: %q", got)
	}
	wantHeader := `[watch] interval=0.5s | 2026-01-02T03:04:05Z | EXPLAIN SELECT name FROM users`
	if strings.Count(got, wantHeader) != 2 {
		t.Fatalf("expected 2 headers %q in output:\n%s", wantHeader, got)
	}
	if strings.Count(got, `db.users.find({}, {"_id":0,"name":1})`) != 2 {
		t.Fatalf("expected 2 replayed plan results:\n%s", got)
	}
	if len(waits) != 1 || waits[0] != 500*time.Millisecond {
		t.Fatalf("waits = %v, want one 500ms wait between the two rounds", waits)
	}
	if iHeader, iPlan := strings.Index(got, wantHeader), strings.Index(got, "db.users.find"); iHeader < 0 || iPlan < 0 || iHeader > iPlan {
		t.Fatalf("header must precede each round result:\n%s", got)
	}

	// Default interval is documented as 2 seconds in the header.
	out.Reset()
	if _, err := eng.Eval(`\watch 2 1`); err != nil {
		t.Fatalf("\\watch default: %v", err)
	}
	if !strings.Contains(out.String(), `[watch] interval=2s |`) {
		t.Fatalf("default interval header missing: %q", out.String())
	}
}

func TestWatchTTYClearsScreenEachRound(t *testing.T) {
	eng, out, _ := newInspectTestEngine(t)
	fastWatchWait(eng)
	eng.SetInteractive(true)

	if _, err := eng.Eval(`EXPLAIN SELECT name FROM users`); err != nil {
		t.Fatalf("EXPLAIN: %v", err)
	}
	out.Reset()
	if _, err := eng.Eval(`\watch 0.01 2`); err != nil {
		t.Fatalf("\\watch: %v", err)
	}
	got := out.String()
	if strings.Count(got, "\033[H\033[2J") != 2 {
		t.Fatalf("expected 2 clear-screen sequences in TTY output: %q", got)
	}
	if strings.Count(got, "[watch] interval=0.01s |") != 2 {
		t.Fatalf("expected 2 headers in TTY output: %q", got)
	}
}

func TestWatchStatePreservedAndInterruptDuringWait(t *testing.T) {
	eng, out, _ := newInspectTestEngine(t)
	eng.SetSafetyPolicy(SafetyPolicy{})
	if _, err := eng.Eval(`var marker = 41; use shop; \limit 7; \timing on; EXPLAIN SELECT name FROM users`); err != nil {
		t.Fatalf("setup: %v", err)
	}
	out.Reset()
	rounds := 0
	eng.watchRunQueryOverride = func(ctx context.Context, query string) (bool, error) {
		rounds++
		return false, nil
	}
	eng.watchWait = func(ctx context.Context, d time.Duration) bool {
		eng.InterruptWatch()
		return ctx.Err() == nil
	}
	if _, err := eng.Eval(`\watch 0.01 5`); err != nil {
		t.Fatalf("interrupted watch returned error: %v", err)
	}
	if rounds != 1 {
		t.Fatalf("rounds = %d, want 1 (interrupted during wait)", rounds)
	}
	if eng.MaxRows() != 7 || !eng.timing || eng.session.CurrentDB() != "shop" {
		t.Fatalf("watch interrupt changed state: maxRows=%d timing=%v db=%q", eng.MaxRows(), eng.timing, eng.session.CurrentDB())
	}
	out.Reset()
	if _, err := eng.Eval(`print("MARK=" + marker)`); err != nil {
		t.Fatalf("post-watch print: %v", err)
	}
	if !strings.Contains(out.String(), "MARK=41") {
		t.Fatalf("variable lost after watch interrupt: %q", out.String())
	}
	if eng.InterruptWatch() {
		t.Fatal("InterruptWatch should return false when no watch is active")
	}
}

func TestWatchRepeatedKeepsPreviousQuery(t *testing.T) {
	eng, out, _ := newInspectTestEngine(t)
	fastWatchWait(eng)
	if _, err := eng.Eval(`EXPLAIN SELECT a FROM users`); err != nil {
		t.Fatalf("EXPLAIN: %v", err)
	}
	query := eng.lastQuery
	if query != `EXPLAIN SELECT a FROM users` {
		t.Fatalf("lastQuery = %q", query)
	}
	out.Reset()
	if _, err := eng.Eval(`\watch 0.01 1`); err != nil {
		t.Fatalf("first \\watch: %v", err)
	}
	if eng.lastQuery != query {
		t.Fatalf("\\watch overwrote lastQuery: got %q want %q", eng.lastQuery, query)
	}
	out.Reset()
	if _, err := eng.Eval(`\watch 0.02 1`); err != nil {
		t.Fatalf("second \\watch after interval change: %v", err)
	}
	if !strings.Contains(out.String(), `[watch] interval=0.02s |`) || !strings.Contains(out.String(), "SELECT a FROM users") {
		t.Fatalf("second watch did not reuse previous query: %q", out.String())
	}
	if eng.lastQuery != query {
		t.Fatalf("second \\watch overwrote lastQuery: got %q want %q", eng.lastQuery, query)
	}

	// A failing replay iteration must not overwrite the previous query either.
	eng.watchRunQueryOverride = func(ctx context.Context, q string) (bool, error) {
		return false, errors.New("boom")
	}
	if _, err := eng.Eval(`\watch 0.01 1`); err == nil || !strings.Contains(err.Error(), "boom") {
		t.Fatalf("failing replay error = %v", err)
	}
	if eng.lastQuery != query {
		t.Fatalf("failed \\watch overwrote lastQuery: got %q want %q", eng.lastQuery, query)
	}
}

func TestWatchRejectsWhileOutActive(t *testing.T) {
	eng, _, _ := newInspectTestEngine(t)
	fastWatchWait(eng)
	if _, err := eng.Eval(`EXPLAIN SELECT name FROM users`); err != nil {
		t.Fatalf("EXPLAIN: %v", err)
	}
	outPath := t.TempDir() + "/watch-out.txt"
	if _, err := eng.Eval(`\out ` + outPath); err != nil {
		t.Fatalf("\\out: %v", err)
	}
	_, err := eng.Eval(`\watch 1 1`)
	if err == nil {
		t.Fatal("expected \\watch rejection while \\out active")
	}
	for _, want := range []string{`\out`, "close", "关闭"} {
		if !strings.Contains(err.Error(), want) {
			t.Fatalf("\\watch out-active error %q missing %q", err.Error(), want)
		}
	}
	if _, err := eng.Eval(`\out`); err != nil {
		t.Fatalf("close \\out: %v", err)
	}
}

func TestWatchQueryErrorStopsLoop(t *testing.T) {
	eng, out, _ := newInspectTestEngine(t)
	eng.watchWait = func(ctx context.Context, d time.Duration) bool { return ctx.Err() == nil }
	if _, err := eng.Eval(`EXPLAIN SELECT name FROM users`); err != nil {
		t.Fatalf("EXPLAIN: %v", err)
	}
	out.Reset()
	calls := 0
	eng.watchRunQueryOverride = func(ctx context.Context, query string) (bool, error) {
		calls++
		if calls == 2 {
			return false, errors.New("round failed")
		}
		return false, nil
	}
	_, err := eng.Eval(`\watch 0.01 10`)
	if err == nil || !strings.Contains(err.Error(), "round failed") {
		t.Fatalf("watch error = %v, want round failed", err)
	}
	if calls != 2 {
		t.Fatalf("query calls = %d, want 2 (stop after first failure)", calls)
	}
	if strings.Count(out.String(), "[watch]") != 2 {
		t.Fatalf("expected 2 round headers before stop, got %q", out.String())
	}
}

func TestWatchNoOverlapSequenceAndWaitDurations(t *testing.T) {
	eng, _, _ := newInspectTestEngine(t)
	if _, err := eng.Eval(`EXPLAIN SELECT name FROM users`); err != nil {
		t.Fatalf("EXPLAIN: %v", err)
	}
	var events []string
	eng.watchRunQueryOverride = func(ctx context.Context, query string) (bool, error) {
		events = append(events, "run")
		return false, nil
	}
	eng.watchWait = func(ctx context.Context, d time.Duration) bool {
		events = append(events, "wait:"+d.String())
		return ctx.Err() == nil
	}
	if _, err := eng.Eval(`\watch 0.25 3`); err != nil {
		t.Fatalf("\\watch: %v", err)
	}
	want := []string{"run", "wait:250ms", "run", "wait:250ms", "run"}
	if strings.Join(events, ",") != strings.Join(want, ",") {
		t.Fatalf("events = %v, want %v", events, want)
	}
}

func TestWatchPagerInteraction(t *testing.T) {
	t.Run("q_skips_round_and_loop_continues", func(t *testing.T) {
		eng, _, out, _ := newPagerTestEngine(t, map[string]string{"PAGER": "less -S"}, true)
		eng.SetInteractive(true)
		fastWatchWait(eng)
		p := eng.Pager()
		var calls int
		var payloads [][]byte
		p.SetRunner(func(command string, data []byte, stdout, stderr io.Writer) error {
			calls++
			payloads = append(payloads, append([]byte(nil), data...))
			// Simulate pressing q in the pager: pager exits normally without
			// displaying anything; only this round's display is skipped.
			return nil
		})
		if _, err := eng.Eval(`EXPLAIN SELECT name FROM users`); err != nil {
			t.Fatalf("EXPLAIN: %v", err)
		}
		p.EnableAlways()
		calls = 0
		payloads = nil
		out.Reset()
		if _, err := eng.Eval(`\watch 0.01 3`); err != nil {
			t.Fatalf("\\watch: %v", err)
		}
		if calls != 3 {
			t.Fatalf("pager calls = %d, want 3 (one per round despite q)", calls)
		}
		for i, data := range payloads {
			s := string(data)
			if !strings.Contains(s, "[watch] interval=0.01s |") || !strings.Contains(s, "db.users.find") {
				t.Fatalf("round %d pager payload missing header/result: %q", i+1, s)
			}
		}
	})

	t.Run("pager_setting_changes_between_rounds", func(t *testing.T) {
		eng, _, out, _ := newPagerTestEngine(t, map[string]string{"PAGER": "less -S"}, true)
		eng.SetInteractive(true)
		fastWatchWait(eng)
		p := eng.Pager()
		calls := 0
		p.SetRunner(func(command string, data []byte, stdout, stderr io.Writer) error {
			calls++
			p.Disable()
			return nil
		})
		if _, err := eng.Eval(`EXPLAIN SELECT name FROM users`); err != nil {
			t.Fatalf("EXPLAIN: %v", err)
		}
		p.EnableAlways()
		calls = 0
		out.Reset()
		if _, err := eng.Eval(`\watch 0.01 2`); err != nil {
			t.Fatalf("\\watch: %v", err)
		}
		if calls != 1 {
			t.Fatalf("pager calls = %d, want 1 (second round paged off)", calls)
		}
		if !strings.Contains(out.String(), "db.users.find") {
			t.Fatalf("second round should print directly after pager disabled: %q", out.String())
		}
	})

	t.Run("pset_pager_off_prints_directly", func(t *testing.T) {
		eng, _, out, _ := newPagerTestEngine(t, map[string]string{"PAGER": "less -S"}, true)
		eng.SetInteractive(true)
		fastWatchWait(eng)
		p := eng.Pager()
		p.EnableAlways()
		calls := 0
		p.SetRunner(func(command string, data []byte, stdout, stderr io.Writer) error {
			calls++
			return nil
		})
		if _, err := eng.Eval(`\pset pager off`); err != nil {
			t.Fatalf("\\pset pager off: %v", err)
		}
		if _, err := eng.Eval(`EXPLAIN SELECT name FROM users`); err != nil {
			t.Fatalf("EXPLAIN: %v", err)
		}
		out.Reset()
		if _, err := eng.Eval(`\watch 0.01 2`); err != nil {
			t.Fatalf("\\watch: %v", err)
		}
		if calls != 0 {
			t.Fatalf("pager calls while off = %d, want 0", calls)
		}
		if strings.Count(out.String(), "db.users.find") != 2 {
			t.Fatalf("expected 2 direct results while pager off: %q", out.String())
		}
	})

	t.Run("non_tty_never_pages", func(t *testing.T) {
		eng, _, out, _ := newPagerTestEngine(t, map[string]string{"PAGER": "less -S"}, true)
		eng.SetInteractive(false)
		fastWatchWait(eng)
		p := eng.Pager()
		p.EnableAlways()
		calls := 0
		p.SetRunner(func(command string, data []byte, stdout, stderr io.Writer) error {
			calls++
			return nil
		})
		if _, err := eng.Eval(`\pset pager on`); err != nil {
			t.Fatalf("\\pset pager on: %v", err)
		}
		if _, err := eng.Eval(`EXPLAIN SELECT name FROM users`); err != nil {
			t.Fatalf("EXPLAIN: %v", err)
		}
		out.Reset()
		if _, err := eng.Eval(`\watch 0.01 2`); err != nil {
			t.Fatalf("\\watch: %v", err)
		}
		if calls != 0 {
			t.Fatalf("pager calls in non-TTY = %d, want 0", calls)
		}
		if strings.Contains(out.String(), "\x1b[") {
			t.Fatalf("non-TTY watch emitted escape sequences: %q", out.String())
		}
	})

	t.Run("ctrl_c_during_pager_exits_loop", func(t *testing.T) {
		eng, _, out, _ := newPagerTestEngine(t, map[string]string{"PAGER": "less -S"}, true)
		eng.SetInteractive(true)
		fastWatchWait(eng)
		p := eng.Pager()
		calls := 0
		var payloads [][]byte
		p.SetRunner(func(command string, data []byte, stdout, stderr io.Writer) error {
			calls++
			payloads = append(payloads, append([]byte(nil), data...))
			eng.InterruptWatch()
			return nil
		})
		if _, err := eng.Eval(`EXPLAIN SELECT name FROM users`); err != nil {
			t.Fatalf("EXPLAIN: %v", err)
		}
		p.EnableAlways()
		calls = 0
		payloads = nil
		out.Reset()
		if _, err := eng.Eval(`\watch 0.01 5`); err != nil {
			t.Fatalf("\\watch: %v", err)
		}
		if calls != 1 {
			t.Fatalf("pager calls = %d, want 1 (Ctrl-C ended loop)", calls)
		}
		if len(payloads) != 1 || !strings.Contains(string(payloads[0]), "[watch]") {
			t.Fatalf("expected exactly one round after Ctrl-C, payloads=%q", payloads)
		}
	})
}

func TestWatchFormatLimitEachRoundAndTiming(t *testing.T) {
	t.Run("format_and_limit_change_between_rounds", func(t *testing.T) {
		eng, out, _ := newInspectTestEngine(t)
		eng.SetInteractive(true)
		eng.sqlFormat = "table"
		eng.maxRows = 2
		if _, err := eng.Eval(`EXPLAIN SELECT name FROM users`); err != nil {
			t.Fatalf("EXPLAIN: %v", err)
		}
		docs := makeTestDocs(3)
		eng.watchRunQueryOverride = func(ctx context.Context, query string) (bool, error) {
			prev := eng.watchReplaying
			eng.watchReplaying = true
			defer func() { eng.watchReplaying = prev }()
			iter := &sliceDocIterator{docs: append([]bson.D(nil), docs...)}
			sc := newSQLCursor(eng, iter, []string{"_id", "label"}, eng.sqlFormat, eng.sqlPageSize, eng.maxRows, nil, nil)
			return false, eng.streamSQLCursor(sc)
		}
		eng.watchWait = func(ctx context.Context, d time.Duration) bool {
			eng.sqlFormat = "json"
			eng.maxRows = 1
			return ctx.Err() == nil
		}
		out.Reset()
		if _, err := eng.Eval(`\watch 0.01 2`); err != nil {
			t.Fatalf("\\watch: %v", err)
		}
		got := out.String()
		if !strings.Contains(got, "item-1") || !strings.Contains(got, "item-2") || strings.Contains(got, "item-3") ||
			!strings.Contains(got, "| _id | label") {
			t.Fatalf("round 1 table/limit output wrong:\n%s", got)
		}
		if !strings.Contains(got, `"label": "item-1"`) || strings.Contains(got, `"label": "item-2"`) {
			t.Fatalf("round 2 json/limit output wrong:\n%s", got)
		}
		if strings.Count(got, `"label"`) != 1 {
			t.Fatalf("round 2 json should contain exactly 1 row:\n%s", got)
		}
	})

	t.Run("timing_prints_each_round", func(t *testing.T) {
		eng, out, _ := newInspectTestEngine(t)
		fastWatchWait(eng)
		if _, err := eng.Eval(`\timing on; EXPLAIN SELECT name FROM users`); err != nil {
			t.Fatalf("setup: %v", err)
		}
		out.Reset()
		if _, err := eng.Eval(`\watch 0.01 2`); err != nil {
			t.Fatalf("\\watch: %v", err)
		}
		if n := strings.Count(out.String(), "Time: "); n != 2 {
			t.Fatalf("Time lines = %d, want 2 per-round timing output:\n%s", n, out.String())
		}
	})
}

func TestWatchStdoutRedirectTreatedAsNonTTY(t *testing.T) {
	t.Run("explicit_stdout_not_tty", func(t *testing.T) {
		eng, out, _ := newInspectTestEngine(t)
		fastWatchWait(eng)
		eng.SetInteractive(true)
		eng.SetStdoutTTY(false)

		if _, err := eng.Eval(`EXPLAIN SELECT name FROM users`); err != nil {
			t.Fatalf("EXPLAIN: %v", err)
		}
		if _, err := eng.Eval(`\watch 0.01`); err == nil || !strings.Contains(err.Error(), "explicit count") {
			t.Fatalf("stdin TTY + redirected stdout must require explicit count, error=%v", err)
		}
		out.Reset()
		if _, err := eng.Eval(`\watch 0.01 2`); err != nil {
			t.Fatalf("\\watch with count: %v", err)
		}
		got := out.String()
		if strings.Contains(got, "\x1b[") {
			t.Fatalf("stdin TTY + redirected stdout must not emit clear-screen escapes: %q", got)
		}
		if strings.Count(got, "[watch] interval=0.01s |") != 2 {
			t.Fatalf("expected two non-TTY headers: %q", got)
		}
	})

	t.Run("pager_stdout_not_tty", func(t *testing.T) {
		eng, _, out, _ := newPagerTestEngine(t, map[string]string{"PAGER": "less -S"}, false)
		fastWatchWait(eng)
		eng.SetInteractive(true)

		if _, err := eng.Eval(`EXPLAIN SELECT name FROM users`); err != nil {
			t.Fatalf("EXPLAIN: %v", err)
		}
		if _, err := eng.Eval(`\watch 0.01`); err == nil || !strings.Contains(err.Error(), "explicit count") {
			t.Fatalf("configured non-TTY stdout pager must require explicit count, error=%v", err)
		}
		out.Reset()
		if _, err := eng.Eval(`\watch 0.01 1`); err != nil {
			t.Fatalf("\\watch with count: %v", err)
		}
		got := out.String()
		if strings.Contains(got, "\x1b[") {
			t.Fatalf("configured non-TTY stdout must not emit clear-screen escapes: %q", got)
		}
		if !strings.Contains(got, "[watch] interval=0.01s |") {
			t.Fatalf("missing header: %q", got)
		}
	})
}

func TestWatchRejectsFunctionInJSFilter(t *testing.T) {
	eng, out, _ := newInspectTestEngine(t)
	_, err := eng.Eval(`db.users.find({ _id: function() {} })`)
	if err == nil || !strings.Contains(err.Error(), "function") {
		t.Fatalf("function filter error = %v, want explicit function error", err)
	}
	if out.Len() != 0 {
		t.Fatalf("function filter must not print results, got %q", out.String())
	}
}
