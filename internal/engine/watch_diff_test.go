package engine

import (
	"bytes"
	"context"
	"errors"
	"io"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"

	"github.com/wgzhao/mongo-go/internal/client"
	"github.com/wgzhao/mongo-go/internal/config"
	"github.com/wgzhao/mongo-go/internal/output"
)

func wd(pairs ...any) bson.D {
	d := make(bson.D, 0, len(pairs)/2)
	for i := 0; i+1 < len(pairs); i += 2 {
		d = append(d, bson.E{Key: pairs[i].(string), Value: pairs[i+1]})
	}
	return d
}

func removeWatchClearScreen(s string) string {
	return strings.ReplaceAll(s, "\033[H\033[2J", "")
}

var watchTestANSIRe = regexp.MustCompile(`\x1b\[[0-9;]*[A-Za-z]`)

func stripWatchANSI(s string) string {
	return watchTestANSIRe.ReplaceAllString(s, "")
}

func newWatchDiffTestEngine(t *testing.T, color bool) (*Engine, *bytes.Buffer, *bytes.Buffer) {
	t.Helper()
	opts, _, err := config.Parse([]string{"--nodb"})
	if err != nil {
		t.Fatalf("config.Parse: %v", err)
	}
	sess, err := client.Connect(context.Background(), opts)
	if err != nil {
		t.Fatalf("client.Connect: %v", err)
	}
	var out, errOut bytes.Buffer
	eng := New(sess, output.New(&out, "", color))
	eng.SetErrOut(&errOut)
	eng.SetInteractive(true)
	eng.SetStdoutTTY(true)
	t.Cleanup(func() {
		_ = eng.Close()
		_ = sess.Close(context.Background())
	})
	return eng, &out, &errOut
}

func installWatchResultSequence(eng *Engine, columns []string, rounds [][]bson.D) {
	round := 0
	clock := time.Date(2026, 2, 3, 4, 5, 6, 0, time.UTC)
	eng.watchNow = func() time.Time {
		clock = clock.Add(time.Second)
		return clock
	}
	eng.watchWait = func(ctx context.Context, d time.Duration) bool {
		round++
		clock = clock.Add(d)
		return ctx.Err() == nil
	}
	eng.watchRunQueryOverride = func(ctx context.Context, query string) (bool, error) {
		idx := round
		if idx >= len(rounds) {
			idx = len(rounds) - 1
		}
		docs := append([]bson.D(nil), rounds[idx]...)
		prev := eng.watchReplaying
		eng.watchReplaying = true
		defer func() { eng.watchReplaying = prev }()
		iter := &sliceDocIterator{docs: docs}
		sc := newSQLCursor(eng, iter, columns, eng.sqlFormat, eng.sqlPageSize, eng.maxRows, nil, nil)
		return false, eng.streamSQLCursor(sc)
	}
	eng.lastQuery = "SELECT _id, name, value FROM items ORDER BY _id"
	eng.lastQueryState = watchRecordReadOnly
}

func TestParseWatchDiffOptions(t *testing.T) {
	valid := []struct {
		name     string
		args     []string
		diff     watchDiffMode
		interval time.Duration
		count    int
		hasCount bool
	}{
		{"default_auto", nil, watchDiffAuto, 2 * time.Second, 0, false},
		{"diff_first", []string{"--diff", "0.5", "2"}, watchDiffForce, 500 * time.Millisecond, 2, true},
		{"diff_middle", []string{"0.5", "--diff-only", "2"}, watchDiffOnly, 500 * time.Millisecond, 2, true},
		{"no_diff_last", []string{"0.5", "2", "--no-diff"}, watchDiffOff, 500 * time.Millisecond, 2, true},
		{"no_diff_middle", []string{"1", "--no-diff", "3"}, watchDiffOff, time.Second, 3, true},
	}
	for _, tc := range valid {
		t.Run(tc.name, func(t *testing.T) {
			opts, err := parseWatchArgs(tc.args, true)
			if err != nil {
				t.Fatalf("parseWatchArgs(%v): %v", tc.args, err)
			}
			if opts.diff != tc.diff || opts.interval != tc.interval || opts.count != tc.count || opts.hasCount != tc.hasCount {
				t.Fatalf("parseWatchArgs(%v) = %+v", tc.args, opts)
			}
		})
	}

	invalid := []struct {
		name string
		args []string
		want []string
	}{
		{"mutually_exclusive", []string{"--diff", "--no-diff", "1", "1"}, []string{"mutually exclusive", "--diff", "--no-diff", watchUsage}},
		{"mutually_exclusive_only_vs_diff", []string{"--diff-only", "--diff"}, []string{"mutually exclusive"}},
		{"duplicate", []string{"--diff", "--diff", "1", "1"}, []string{"duplicate", "--diff", watchUsage}},
		{"duplicate_no_diff", []string{"1", "--no-diff", "--no-diff"}, []string{"duplicate", "--no-diff"}},
		{"duplicate_only", []string{"--diff-only", "1", "--diff-only"}, []string{"duplicate", "--diff-only"}},
		{"unknown_option", []string{"--bogus", "1"}, []string{"unknown", "--bogus", "--diff-only"}},
		{"too_many_positional", []string{"--diff", "1", "2", "3"}, []string{"too many arguments", watchUsage}},
	}
	for _, tc := range invalid {
		t.Run(tc.name, func(t *testing.T) {
			_, err := parseWatchArgs(tc.args, true)
			if err == nil {
				t.Fatalf("parseWatchArgs(%v) expected error", tc.args)
			}
			for _, want := range tc.want {
				if !strings.Contains(err.Error(), want) {
					t.Fatalf("error %q missing %q", err.Error(), want)
				}
			}
		})
	}
}

func TestWatchDiffAutoModeRulesAndAnsi(t *testing.T) {
	columns := []string{"_id", "value"}
	rounds := [][]bson.D{
		{wd("_id", int32(1), "value", int32(10))},
		{
			wd("_id", int32(1), "value", int32(10)),
			wd("_id", int32(2), "value", int32(20)),
		},
	}

	t.Run("auto_tty_color_table", func(t *testing.T) {
		eng, out, _ := newWatchDiffTestEngine(t, true)
		installWatchResultSequence(eng, columns, rounds)
		if _, err := eng.Eval(`\watch 0.01 2`); err != nil {
			t.Fatalf("watch: %v", err)
		}
		got := removeWatchClearScreen(out.String())
		if strings.Contains(got, "\x1b[33m") {
			t.Fatalf("no changed row expected in this sequence: %q", got)
		}
		if !strings.Contains(got, "\x1b[32m") || !strings.Contains(got, "Added 1, Changed 0, Removed 0") {
			t.Fatalf("auto TTY colored diff output missing highlight/summary:\n%q", got)
		}
		parts := strings.Split(got, "[watch] interval=0.01s |")
		if strings.Contains(parts[1], "\x1b[") || strings.Contains(parts[1], "Added ") {
			t.Fatalf("first round must not be highlighted or summarized: %q", parts[1])
		}
	})

	t.Run("auto_tty_color_vertical", func(t *testing.T) {
		eng, out, _ := newWatchDiffTestEngine(t, true)
		eng.sqlFormat = "vertical"
		vrounds := [][]bson.D{
			{wd("_id", int32(1), "value", int32(10))},
			{wd("_id", int32(1), "value", int32(99))},
		}
		installWatchResultSequence(eng, columns, vrounds)
		if _, err := eng.Eval(`\watch 0.01 2`); err != nil {
			t.Fatalf("watch: %v", err)
		}
		got := out.String()
		if !strings.Contains(got, "value: 10") || !strings.Contains(got, "value: 99") {
			t.Fatalf("vertical layout broken:\n%s", got)
		}
		if !strings.Contains(got, "\x1b[33m") || !strings.Contains(got, "Added 0, Changed 1, Removed 0") {
			t.Fatalf("vertical changed field not highlighted:\n%q", got)
		}
		if !strings.Contains(got, "_id: 1") {
			t.Fatalf("vertical changed row missing key/value layout:\n%s", got)
		}
	})

	offCases := []struct {
		name      string
		color     bool
		tty       bool
		format    string
		watchExpr string
	}{
		{"no_color_tty", false, true, "table", ""},
		{"non_tty_color", true, false, "table", ""},
		{"json_format", true, true, "json", ""},
		{"csv_format", true, true, "csv", ""},
		{"tsv_format", true, true, "tsv", ""},
		{"markdown_format", true, true, "markdown", ""},
		{"explicit_no_diff", true, true, "table", `\watch --no-diff 0.01 2`},
	}
	for _, tc := range offCases {
		t.Run(tc.name, func(t *testing.T) {
			eng, out, _ := newWatchDiffTestEngine(t, tc.color)
			eng.SetInteractive(tc.tty)
			eng.SetStdoutTTY(tc.tty)
			eng.sqlFormat = tc.format
			installWatchResultSequence(eng, columns, rounds)
			watchExpr := tc.watchExpr
			if watchExpr == "" {
				watchExpr = `\watch 0.01 2`
			}
			if _, err := eng.Eval(watchExpr); err != nil {
				t.Fatalf("watch: %v", err)
			}
			got := out.String()
			check := got
			if tc.format == "table" {
				// Existing TTY table behavior still clears the screen; only
				// diff color escapes are new here.
				check = removeWatchClearScreen(check)
			}
			if strings.Contains(check, "\x1b[") {
				t.Fatalf("auto-off format must not emit ANSI: %q", got)
			}
			if strings.Contains(got, "Added ") || strings.Contains(got, "Removed:") {
				t.Fatalf("auto-off format emitted diff decorations:\n%s", got)
			}
			if strings.Count(got, "[watch] interval=0.01s |") != 2 {
				t.Fatalf("missing headers:\n%s", got)
			}
		})
	}
}

func TestWatchDiffExplicitOptionErrors(t *testing.T) {
	columns := []string{"_id", "value"}
	rounds := [][]bson.D{{wd("_id", int32(1), "value", int32(1))}}
	t.Run("non_tty_diff", func(t *testing.T) {
		eng, _, _ := newWatchDiffTestEngine(t, true)
		eng.SetInteractive(false)
		eng.SetStdoutTTY(false)
		installWatchResultSequence(eng, columns, rounds)
		_, err := eng.Eval(`\watch --diff 0.01 1`)
		if err == nil {
			t.Fatal("expected non-TTY --diff error")
		}
		for _, want := range []string{"--diff", "interactive TTY", "non-TTY", "--no-diff"} {
			if !strings.Contains(err.Error(), want) {
				t.Fatalf("error %q missing %q", err.Error(), want)
			}
		}
	})
	t.Run("non_tty_diff_only_without_count", func(t *testing.T) {
		eng, _, _ := newWatchDiffTestEngine(t, true)
		eng.SetInteractive(false)
		eng.SetStdoutTTY(false)
		installWatchResultSequence(eng, columns, rounds)
		_, err := eng.Eval(`\watch --diff-only 0.01`)
		if err == nil || !strings.Contains(err.Error(), "--diff-only") || !strings.Contains(err.Error(), "interactive TTY") {
			t.Fatalf("non-TTY --diff-only error = %v", err)
		}
	})
	for _, format := range []string{"json", "csv", "tsv", "markdown"} {
		t.Run("machine_format_"+format, func(t *testing.T) {
			eng, _, _ := newWatchDiffTestEngine(t, true)
			eng.sqlFormat = format
			installWatchResultSequence(eng, columns, rounds)
			_, err := eng.Eval(`\watch --diff 0.01 1`)
			if err == nil {
				t.Fatalf("expected machine format --diff error for %s", format)
			}
			for _, want := range []string{format, "table", "vertical", "--no-diff"} {
				if !strings.Contains(err.Error(), want) {
					t.Fatalf("%s error %q missing %q", format, err.Error(), want)
				}
			}
		})
	}
	t.Run("tty_no_color_explicit_diff_allowed_without_ansi", func(t *testing.T) {
		eng, out, _ := newWatchDiffTestEngine(t, false)
		installWatchResultSequence(eng, columns, [][]bson.D{
			{wd("_id", int32(1), "value", int32(1))},
			{wd("_id", int32(1), "value", int32(2))},
		})
		if _, err := eng.Eval(`\watch --diff 0.01 2`); err != nil {
			t.Fatalf("explicit diff without color: %v", err)
		}
		got := removeWatchClearScreen(out.String())
		if strings.Contains(got, "\x1b[") {
			t.Fatalf("no-color explicit diff emitted ANSI: %q", got)
		}
		if !strings.Contains(got, "Added 0, Changed 1, Removed 0") {
			t.Fatalf("explicit diff summary missing:\n%s", got)
		}
	})
}

func TestWatchDiffByIDAddedChangedRemovedAndNoChanges(t *testing.T) {
	columns := []string{"_id", "name", "value"}
	rounds := [][]bson.D{
		{
			wd("_id", int32(1), "name", "alpha", "value", int32(1)),
			wd("_id", int32(2), "name", "beta", "value", int32(2)),
		},
		{
			wd("_id", int32(1), "name", "alpha", "value", int32(1)),
			wd("_id", int32(2), "name", "beta", "value", int32(20)),
			wd("_id", int32(3), "name", "gamma", "value", int32(3)),
		},
		{
			wd("_id", int32(1), "name", "alpha", "value", int32(1)),
			wd("_id", int32(2), "name", "beta", "value", int32(20)),
			wd("_id", int32(3), "name", "gamma", "value", int32(3)),
		},
	}
	eng, out, _ := newWatchDiffTestEngine(t, true)
	installWatchResultSequence(eng, columns, rounds)
	if _, err := eng.Eval(`\watch --diff 0.01 3`); err != nil {
		t.Fatalf("watch: %v", err)
	}
	got := removeWatchClearScreen(out.String())
	parts := strings.Split(got, "[watch] interval=0.01s |")
	if len(parts) != 4 {
		t.Fatalf("expected 3 rounds, got %d:\n%s", len(parts)-1, got)
	}
	round1 := parts[1]
	if strings.Contains(round1, "\x1b[") || strings.Contains(round1, "Added ") {
		t.Fatalf("first round must establish baseline without highlight/summary: %q", round1)
	}
	for _, want := range []string{"| 1 ", "alpha", "| 2 ", "beta"} {
		if !strings.Contains(round1, want) {
			t.Fatalf("first round missing full row %q: %q", want, round1)
		}
	}
	round2 := parts[2]
	if !strings.Contains(round2, "Added 1, Changed 1, Removed 0") {
		t.Fatalf("round2 summary wrong: %q", round2)
	}
	for _, line := range strings.Split(round2, "\n") {
		plain := stripWatchANSI(line)
		if strings.Contains(plain, "| 1 ") && strings.Contains(plain, "alpha") && strings.Contains(line, "\x1b[") {
			t.Fatalf("unchanged row should not be colored: %q", line)
		}
		if strings.Contains(plain, "| 3 ") && strings.Contains(plain, "gamma") && !strings.Contains(line, "\x1b[32m") {
			t.Fatalf("added row should be green: %q", line)
		}
		if strings.Contains(plain, "| 2 ") && strings.Contains(plain, "beta") && !strings.Contains(line, "\x1b[33m") {
			t.Fatalf("changed row should be yellow: %q", line)
		}
	}
	round3 := parts[3]
	if !strings.Contains(round3, "Added 0, Changed 0, Removed 0") {
		t.Fatalf("round3 unchanged summary wrong: %q", round3)
	}
	if strings.Contains(round3, "Removed:") {
		t.Fatalf("round3 should not list removed rows: %q", round3)
	}
}

func TestWatchDiffContentHashNoID(t *testing.T) {
	columns := []string{"name", "value"}
	rounds := [][]bson.D{
		{wd("name", "alpha", "value", int32(1))},
		{wd("name", "alpha", "value", int32(2))},
		{wd("name", "alpha", "value", int32(2))},
	}
	eng, out, _ := newWatchDiffTestEngine(t, true)
	installWatchResultSequence(eng, columns, rounds)
	if _, err := eng.Eval(`\watch --diff-only 0.01 3`); err != nil {
		t.Fatalf("watch: %v", err)
	}
	got := removeWatchClearScreen(out.String())
	parts := strings.Split(got, "[watch] interval=0.01s |")
	if len(parts) != 4 {
		t.Fatalf("expected 3 rounds:\n%s", got)
	}
	if !strings.Contains(parts[1], "name") || !strings.Contains(parts[1], "alpha") {
		t.Fatalf("first round must show full result even with --diff-only: %q", parts[1])
	}
	round2 := parts[2]
	if !strings.Contains(round2, "Added 1, Changed 0, Removed 1") {
		t.Fatalf("content hash change summary wrong: %q", round2)
	}
	if !strings.Contains(round2, "Removed:") || !strings.Contains(round2, "name=alpha, value=1") {
		t.Fatalf("removed full-row identifier missing: %q", round2)
	}
	if !strings.Contains(round2, "\x1b[32m") {
		t.Fatalf("new content-hash row should be green: %q", round2)
	}
	round3 := parts[3]
	if !strings.Contains(round3, "No changes.") {
		t.Fatalf("unchanged --diff-only round must print No changes.: %q", round3)
	}
}

func TestWatchDiffOnlyFiltersUnchangedAndRemovedSummaryCap(t *testing.T) {
	columns := []string{"_id", "value"}
	t.Run("only_added_and_changed", func(t *testing.T) {
		rounds := [][]bson.D{
			{
				wd("_id", int32(1), "value", int32(1)),
				wd("_id", int32(2), "value", int32(2)),
			},
			{
				wd("_id", int32(1), "value", int32(1)),
				wd("_id", int32(2), "value", int32(22)),
				wd("_id", int32(3), "value", int32(3)),
			},
		}
		eng, out, _ := newWatchDiffTestEngine(t, true)
		installWatchResultSequence(eng, columns, rounds)
		if _, err := eng.Eval(`\watch --diff-only 0.01 2`); err != nil {
			t.Fatalf("watch: %v", err)
		}
		got := removeWatchClearScreen(out.String())
		parts := strings.Split(got, "[watch] interval=0.01s |")
		round2 := parts[2]
		plain2 := stripWatchANSI(round2)
		if strings.Contains(plain2, "| 1 ") {
			t.Fatalf("--diff-only must not display unchanged row: %q", round2)
		}
		if !strings.Contains(plain2, "| 2 ") || !strings.Contains(plain2, "22") ||
			!strings.Contains(plain2, "| 3 ") {
			t.Fatalf("--diff-only missing added/changed rows: %q", round2)
		}
		if !strings.Contains(round2, "Added 1, Changed 1, Removed 0") {
			t.Fatalf("--diff-only summary wrong: %q", round2)
		}
	})

	t.Run("removed_cap_10", func(t *testing.T) {
		var r1 []bson.D
		for i := 1; i <= 12; i++ {
			r1 = append(r1, wd("_id", int32(i), "value", int32(i)))
		}
		r2 := []bson.D{wd("_id", int32(1), "value", int32(1))}
		eng, out, _ := newWatchDiffTestEngine(t, true)
		installWatchResultSequence(eng, columns, [][]bson.D{r1, r2})
		if _, err := eng.Eval(`\watch --diff 0.01 2`); err != nil {
			t.Fatalf("watch: %v", err)
		}
		got := out.String()
		if !strings.Contains(got, "Added 0, Changed 0, Removed 11") {
			t.Fatalf("removed summary wrong:\n%s", got)
		}
		if !strings.Contains(got, "... and 1 more") {
			t.Fatalf("removed list truncation marker missing:\n%s", got)
		}
		removedBlock := got[strings.Index(got, "Removed:"):]
		for i := 2; i <= 11; i++ {
			if !strings.Contains(removedBlock, "_id="+strconv.Itoa(i)) {
				t.Fatalf("removed list missing id %d:\n%s", i, removedBlock)
			}
		}
		if strings.Contains(removedBlock, "_id=12") {
			t.Fatalf("removed list should cap at 10 entries:\n%s", removedBlock)
		}
	})

	t.Run("removed_only_diff_only", func(t *testing.T) {
		rounds := [][]bson.D{
			{
				wd("_id", int32(1), "value", int32(1)),
				wd("_id", int32(2), "value", int32(2)),
			},
			{wd("_id", int32(1), "value", int32(1))},
		}
		eng, out, _ := newWatchDiffTestEngine(t, true)
		installWatchResultSequence(eng, columns, rounds)
		if _, err := eng.Eval(`\watch --diff-only 0.01 2`); err != nil {
			t.Fatalf("watch: %v", err)
		}
		got := removeWatchClearScreen(out.String())
		parts := strings.Split(got, "[watch] interval=0.01s |")
		round2 := parts[2]
		if strings.Contains(round2, "No changes.") {
			t.Fatalf("removal is a change; must not print No changes.: %q", round2)
		}
		if !strings.Contains(round2, "Added 0, Changed 0, Removed 1") || !strings.Contains(round2, "_id=2") {
			t.Fatalf("removal-only --diff-only wrong: %q", round2)
		}
		if strings.Contains(stripWatchANSI(round2), "| 1 ") {
			t.Fatalf("--diff-only should not show unchanged row in removal-only round: %q", round2)
		}
	})
}

func TestWatchDiffSizeLimitFallbackWarnsOnce(t *testing.T) {
	columns := []string{"_id", "value"}
	var docs []bson.D
	for i := 0; i < watchBaselineMaxRows+1; i++ {
		docs = append(docs, wd("_id", int32(i), "value", int32(i)))
	}
	eng, out, _ := newWatchDiffTestEngine(t, true)
	installWatchResultSequence(eng, columns, [][]bson.D{docs, docs})
	if _, err := eng.Eval(`\watch --diff 0.01 2`); err != nil {
		t.Fatalf("watch: %v", err)
	}
	got := out.String()
	if n := strings.Count(got, watchDiffDisabledMessage); n != 1 {
		t.Fatalf("%q emitted %d times, want once:\n%s", watchDiffDisabledMessage, n, got)
	}
	if strings.Contains(got, "Added ") {
		t.Fatalf("oversized watch must not emit diff summary:\n%s", got)
	}
	if strings.Count(got, "[watch] interval=0.01s |") != 2 {
		t.Fatalf("headers missing:\n%s", got)
	}
	if !strings.Contains(got, "10000") || !strings.Contains(got, "10001") {
		t.Fatalf("fallback output missing rows:\n%s", got)
	}
}

func TestWatchDiffPagerSkipStillUpdatesBaseline(t *testing.T) {
	columns := []string{"_id", "value"}
	rounds := [][]bson.D{
		{
			wd("_id", int32(1), "value", int32(1)),
			wd("_id", int32(2), "value", int32(2)),
		},
		{wd("_id", int32(2), "value", int32(22))},
	}
	eng, _, _ := newWatchDiffTestEngine(t, true)
	installWatchResultSequence(eng, columns, rounds)
	eng.SetPager(output.NewPager(func(key string) (string, bool) {
		if key == "PAGER" {
			return "less -S", true
		}
		return "", false
	}, true))
	p := eng.Pager()
	p.EnableAlways()
	var payloads [][]byte
	p.SetRunner(func(command string, data []byte, stdout, stderr io.Writer) error {
		payloads = append(payloads, append([]byte(nil), data...))
		// Simulate pressing q on every round: display is skipped, but the loop
		// and baseline must still advance.
		return nil
	})
	if _, err := eng.Eval(`\watch --diff 0.01 2`); err != nil {
		t.Fatalf("watch: %v", err)
	}
	if len(payloads) != 2 {
		t.Fatalf("pager payloads = %d, want 2", len(payloads))
	}
	second := string(payloads[1])
	if !strings.Contains(second, "Added 0, Changed 1, Removed 1") {
		t.Fatalf("second round should diff against skipped round 1 baseline: %q", second)
	}
	if !strings.Contains(second, "\x1b[33m") || !strings.Contains(second, "_id=1") {
		t.Fatalf("second round missing changed highlight/removed id: %q", second)
	}
}

func TestWatchDiffStateResetOnNewRunFailureInterruptAndConnect(t *testing.T) {
	columns := []string{"_id", "value"}
	docs := func(v int32) []bson.D {
		return []bson.D{wd("_id", int32(1), "value", v)}
	}
	assertFresh := func(t *testing.T, got string) {
		t.Helper()
		got = removeWatchClearScreen(got)
		if strings.Contains(got, "Added ") || strings.Contains(got, "\x1b[") {
			t.Fatalf("expected fresh unhighlighted baseline, got: %q", got)
		}
	}

	t.Run("new_watch_starts_fresh_baseline", func(t *testing.T) {
		eng, out, _ := newWatchDiffTestEngine(t, true)
		installWatchResultSequence(eng, columns, [][]bson.D{docs(1), docs(2), docs(2)})
		if _, err := eng.Eval(`\watch --diff 0.01 2`); err != nil {
			t.Fatalf("first watch: %v", err)
		}
		out.Reset()
		if _, err := eng.Eval(`\watch --diff 0.01 1`); err != nil {
			t.Fatalf("second watch: %v", err)
		}
		assertFresh(t, out.String())
	})

	t.Run("failure_ends_loop_and_clears_baseline", func(t *testing.T) {
		eng, out, _ := newWatchDiffTestEngine(t, true)
		calls := 0
		eng.watchWait = func(ctx context.Context, d time.Duration) bool { return ctx.Err() == nil }
		eng.watchNow = func() time.Time { return time.Date(2026, 2, 3, 4, 5, 6, 0, time.UTC) }
		eng.watchRunQueryOverride = func(ctx context.Context, query string) (bool, error) {
			calls++
			if calls == 2 {
				return false, errors.New("round failed")
			}
			prev := eng.watchReplaying
			eng.watchReplaying = true
			defer func() { eng.watchReplaying = prev }()
			sc := newSQLCursor(eng, &sliceDocIterator{docs: docs(1)}, columns, eng.sqlFormat, eng.sqlPageSize, eng.maxRows, nil, nil)
			return false, eng.streamSQLCursor(sc)
		}
		eng.lastQuery = "SELECT _id, value FROM items"
		eng.lastQueryState = watchRecordReadOnly
		_, err := eng.Eval(`\watch --diff 0.01 5`)
		if err == nil || !strings.Contains(err.Error(), "round failed") {
			t.Fatalf("watch error = %v", err)
		}
		out.Reset()
		if _, err := eng.Eval(`\watch --diff 0.01 1`); err != nil {
			t.Fatalf("watch after failure: %v", err)
		}
		assertFresh(t, out.String())
	})

	t.Run("ctrl_c_clears_baseline", func(t *testing.T) {
		eng, out, _ := newWatchDiffTestEngine(t, true)
		installWatchResultSequence(eng, columns, [][]bson.D{docs(1), docs(2), docs(2)})
		eng.watchWait = func(ctx context.Context, d time.Duration) bool {
			eng.InterruptWatch()
			return ctx.Err() == nil
		}
		if _, err := eng.Eval(`\watch --diff 0.01 5`); err != nil {
			t.Fatalf("interrupted watch: %v", err)
		}
		out.Reset()
		if _, err := eng.Eval(`\watch --diff 0.01 1`); err != nil {
			t.Fatalf("watch after Ctrl-C: %v", err)
		}
		assertFresh(t, out.String())
	})

	t.Run("connect_clears_previous_query_and_baseline", func(t *testing.T) {
		eng, out, _ := newWatchDiffTestEngine(t, true)
		installWatchResultSequence(eng, columns, [][]bson.D{docs(1), docs(2)})
		if _, err := eng.Eval(`\watch --diff 0.01 2`); err != nil {
			t.Fatalf("first watch: %v", err)
		}
		eng.SetConnector(func(ctx context.Context, opts *config.Options) (*client.Session, error) {
			return fakeConnectedSession(t, opts), nil
		})
		if _, err := eng.Eval(`\connect mongodb://localhost:27017/test`); err != nil {
			t.Fatalf("\\connect: %v", err)
		}
		if eng.lastQuery != "" || eng.lastQueryState != watchRecordNone {
			t.Fatalf("\\connect did not clear previous query: %q %v", eng.lastQuery, eng.lastQueryState)
		}
		out.Reset()
		eng.lastQuery = "SELECT _id, value FROM items"
		eng.lastQueryState = watchRecordReadOnly
		if _, err := eng.Eval(`\watch --diff 0.01 1`); err != nil {
			t.Fatalf("watch after \\connect: %v", err)
		}
		assertFresh(t, out.String())
	})
}

func TestWatchDiffTimingLimitAndVerticalFieldHighlight(t *testing.T) {
	t.Run("timing_each_round", func(t *testing.T) {
		eng, out, _ := newWatchDiffTestEngine(t, true)
		eng.timing = true
		eng.watchWait = func(ctx context.Context, d time.Duration) bool { return ctx.Err() == nil }
		now := time.Date(2026, 2, 3, 4, 5, 6, 0, time.UTC)
		eng.watchNow = func() time.Time {
			now = now.Add(time.Second)
			return now
		}
		if _, err := eng.Eval(`EXPLAIN SELECT name FROM users`); err != nil {
			t.Fatalf("EXPLAIN: %v", err)
		}
		out.Reset()
		if _, err := eng.Eval(`\watch --diff 0.01 2`); err != nil {
			t.Fatalf("watch: %v", err)
		}
		got := removeWatchClearScreen(out.String())
		if n := strings.Count(got, "Time: "); n != 2 {
			t.Fatalf("Time lines = %d, want 2:\n%s", n, got)
		}
		if !strings.Contains(got, "Added 0, Changed 0, Removed 0") {
			t.Fatalf("timing test expected diff summary:\n%s", got)
		}
		if strings.LastIndex(got, "Time: ") < strings.Index(got, "Added 0, Changed 0, Removed 0") {
			t.Fatalf("round timing should follow diff output:\n%s", got)
		}
	})

	t.Run("limit_truncation_participates", func(t *testing.T) {
		columns := []string{"_id", "value"}
		rounds := [][]bson.D{
			{
				wd("_id", int32(1), "value", int32(1)),
				wd("_id", int32(2), "value", int32(2)),
			},
			{
				wd("_id", int32(1), "value", int32(1)),
				wd("_id", int32(2), "value", int32(2)),
				wd("_id", int32(3), "value", int32(3)),
			},
		}
		eng, out, _ := newWatchDiffTestEngine(t, true)
		eng.SetMaxRows(2)
		installWatchResultSequence(eng, columns, rounds)
		if _, err := eng.Eval(`\watch --diff 0.01 2`); err != nil {
			t.Fatalf("watch: %v", err)
		}
		got := out.String()
		if strings.Contains(got, "| 3 | 3 |") || !strings.Contains(got, "Added 0, Changed 0, Removed 0") {
			t.Fatalf("truncated result should participate in diff:\n%s", got)
		}
	})

	t.Run("vertical_changed_field_only_highlighted", func(t *testing.T) {
		columns := []string{"_id", "name", "value"}
		rounds := [][]bson.D{
			{wd("_id", int32(1), "name", "alpha", "value", int32(1))},
			{wd("_id", int32(1), "name", "alpha", "value", int32(2))},
		}
		eng, out, _ := newWatchDiffTestEngine(t, true)
		eng.sqlFormat = "vertical"
		installWatchResultSequence(eng, columns, rounds)
		if _, err := eng.Eval(`\watch --diff 0.01 2`); err != nil {
			t.Fatalf("watch vertical: %v", err)
		}
		got := out.String()
		parts := strings.Split(got, "[watch] interval=0.01s |")
		round2 := parts[2]
		var nameLine, valueLine string
		for _, line := range strings.Split(round2, "\n") {
			if strings.Contains(line, "name: alpha") {
				nameLine = line
			}
			if strings.Contains(line, "value: 2") {
				valueLine = line
			}
		}
		if nameLine == "" || valueLine == "" {
			t.Fatalf("vertical diff missing field lines: %q", round2)
		}
		if strings.Contains(nameLine, "\x1b[33m") {
			t.Fatalf("unchanged vertical field should not be yellow: %q", nameLine)
		}
		if !strings.Contains(valueLine, "\x1b[33m") {
			t.Fatalf("changed vertical field should be yellow: %q", valueLine)
		}
	})
}

func TestWatchPlainNonTTYOutputByteIdenticalAndNoDiffEqual(t *testing.T) {
	columns := []string{"_id", "value"}
	rounds := [][]bson.D{
		{wd("_id", int32(1), "value", int32(1))},
		{
			wd("_id", int32(1), "value", int32(2)),
			wd("_id", int32(2), "value", int32(3)),
		},
	}
	run := func(expr string) string {
		eng, out, _ := newWatchDiffTestEngine(t, false)
		eng.SetInteractive(false)
		eng.SetStdoutTTY(false)
		installWatchResultSequence(eng, columns, rounds)
		// Freeze timestamps so both runs are comparable byte-for-byte.
		fixed := time.Date(2026, 2, 3, 4, 5, 6, 0, time.UTC)
		eng.watchNow = func() time.Time { return fixed }
		if _, err := eng.Eval(expr); err != nil {
			t.Fatalf("Eval(%q): %v", expr, err)
		}
		return out.String()
	}
	plain := run(`\watch 0.01 2`)
	noDiff := run(`\watch --no-diff 0.01 2`)
	if plain != noDiff {
		t.Fatalf("--no-diff output changed non-TTY plain bytes:\nplain:\n%q\nno-diff:\n%q", plain, noDiff)
	}
	header := `[watch] interval=0.01s | 2026-02-03T04:05:06Z | SELECT _id, name, value FROM items ORDER BY _id`
	want := header + "\n" + output.FormatTable(rounds[0], columns) + "\n" +
		header + "\n" + output.FormatTable(rounds[1], columns) + "\n"
	if plain != want {
		t.Fatalf("plain non-TTY watch output differs from legacy format:\ngot:\n%q\nwant:\n%q", plain, want)
	}
	if strings.Contains(plain, "\x1b[") || strings.Contains(plain, "Added ") || strings.Contains(plain, "Removed:") {
		t.Fatalf("plain non-TTY output contains extra content: %q", plain)
	}
}

func TestWatchDiffExplainAnalyzeBaselineAndDiffOnly(t *testing.T) {
	raw := func(nReturned int32) bson.D {
		return bson.D{
			{Key: "queryPlanner", Value: bson.D{
				{Key: "winningPlan", Value: bson.D{{Key: "stage", Value: "COLLSCAN"}}},
			}},
			{Key: "executionStats", Value: bson.D{
				{Key: "executionSuccess", Value: true},
				{Key: "nReturned", Value: nReturned},
				{Key: "executionTimeMillis", Value: int32(7)},
				{Key: "totalKeysExamined", Value: int32(0)},
				{Key: "totalDocsExamined", Value: int32(120)},
				{Key: "executionStages", Value: bson.D{{Key: "stage", Value: "COLLSCAN"}}},
			}},
		}
	}
	const explainQuery = `EXPLAIN ANALYZE SELECT name FROM users WHERE age = 30`

	t.Run("diff_first_baseline_then_content_change", func(t *testing.T) {
		eng, out, _ := newWatchDiffTestEngine(t, true)
		round := 0
		eng.watchNow = func() time.Time { return time.Date(2026, 2, 3, 4, 5, 6, 0, time.UTC) }
		eng.watchWait = func(ctx context.Context, d time.Duration) bool {
			round++
			return ctx.Err() == nil
		}
		eng.explainAnalyzeFn = func(ctx context.Context, cmd bson.D) (bson.D, error) {
			if round == 0 {
				return raw(2), nil
			}
			return raw(3), nil
		}
		if _, err := eng.Eval(explainQuery); err != nil {
			t.Fatalf("initial EXPLAIN ANALYZE: %v", err)
		}
		out.Reset()
		if _, err := eng.Eval(`\watch --diff 0.01 2`); err != nil {
			t.Fatalf("watch --diff EXPLAIN ANALYZE: %v", err)
		}
		got := removeWatchClearScreen(out.String())
		parts := strings.Split(got, "[watch] interval=0.01s |")
		if len(parts) != 3 {
			t.Fatalf("expected 2 rounds, got %d:\n%s", len(parts)-1, got)
		}
		if strings.Contains(parts[1], "\x1b[") || strings.Contains(parts[1], "Added ") {
			t.Fatalf("first watch round must be an unhighlighted baseline: %q", parts[1])
		}
		if !strings.Contains(parts[1], "nReturned") || !strings.Contains(parts[1], "COLLSCAN") {
			t.Fatalf("first round missing EXPLAIN ANALYZE table row: %q", parts[1])
		}
		round2 := parts[2]
		if !strings.Contains(round2, "Added 1, Changed 0, Removed 1") {
			t.Fatalf("second round did not diff EXPLAIN ANALYZE output: %q", round2)
		}
		if !strings.Contains(round2, "\x1b[32m") || !strings.Contains(stripWatchANSI(round2), "| 3") {
			t.Fatalf("second round missing new highlighted EXPLAIN ANALYZE row: %q", round2)
		}
		if !strings.Contains(round2, "Removed:") || !strings.Contains(round2, "nReturned=2") {
			t.Fatalf("second round missing removed previous EXPLAIN ANALYZE row: %q", round2)
		}
		if n := strings.Count(got, "| executionTimeMillis"); n != 2 {
			t.Fatalf("expected one table per round (no duplicate direct output), got %d:\n%s", n, got)
		}
	})

	t.Run("diff_only_no_changes_and_change", func(t *testing.T) {
		eng, out, _ := newWatchDiffTestEngine(t, true)
		round := 0
		eng.watchNow = func() time.Time { return time.Date(2026, 2, 3, 4, 5, 6, 0, time.UTC) }
		eng.watchWait = func(ctx context.Context, d time.Duration) bool {
			round++
			return ctx.Err() == nil
		}
		eng.explainAnalyzeFn = func(ctx context.Context, cmd bson.D) (bson.D, error) {
			if round <= 1 {
				return raw(2), nil
			}
			return raw(3), nil
		}
		if _, err := eng.Eval(explainQuery); err != nil {
			t.Fatalf("initial EXPLAIN ANALYZE: %v", err)
		}
		out.Reset()
		if _, err := eng.Eval(`\watch --diff-only 0.01 3`); err != nil {
			t.Fatalf("watch --diff-only EXPLAIN ANALYZE: %v", err)
		}
		got := removeWatchClearScreen(out.String())
		parts := strings.Split(got, "[watch] interval=0.01s |")
		if len(parts) != 4 {
			t.Fatalf("expected 3 rounds, got %d:\n%s", len(parts)-1, got)
		}
		if !strings.Contains(parts[1], "nReturned") || strings.Contains(parts[1], "No changes.") {
			t.Fatalf("first --diff-only round must show full baseline: %q", parts[1])
		}
		if !strings.Contains(parts[2], "No changes.") {
			t.Fatalf("unchanged EXPLAIN ANALYZE --diff-only round must print No changes.: %q", parts[2])
		}
		if !strings.Contains(parts[3], "Added 1, Changed 0, Removed 1") ||
			!strings.Contains(parts[3], "\x1b[32m") {
			t.Fatalf("changed EXPLAIN ANALYZE --diff-only round wrong: %q", parts[3])
		}
	})
}
