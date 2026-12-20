package engine

import (
	"bytes"
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/wgzhao/mongo-go/internal/client"
	"github.com/wgzhao/mongo-go/internal/config"
	"github.com/wgzhao/mongo-go/internal/output"
)

type fakeHistoryProvider struct {
	entries  []string
	cleared  bool
	clearErr error
	lastN    int
}

func (f *fakeHistoryProvider) Recent(n int) []string {
	f.lastN = n
	if n <= 0 || len(f.entries) == 0 {
		return nil
	}
	start := len(f.entries) - n
	if start < 0 {
		start = 0
	}
	return append([]string(nil), f.entries[start:]...)
}

func (f *fakeHistoryProvider) Clear() error {
	f.cleared = true
	if f.clearErr != nil {
		return f.clearErr
	}
	f.entries = nil
	return nil
}

func newHistoryTestEngine(t *testing.T) (*Engine, *bytes.Buffer) {
	t.Helper()
	opts, _, err := config.Parse([]string{"--nodb"})
	if err != nil {
		t.Fatalf("config.Parse: %v", err)
	}
	sess, err := client.Connect(context.Background(), opts)
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	var out bytes.Buffer
	eng := New(sess, output.New(&out, "", false))
	t.Cleanup(func() {
		_ = eng.Close()
		_ = sess.Close(context.Background())
	})
	return eng, &out
}

func TestHistoryCommandRecentDefaultAndLimit(t *testing.T) {
	eng, out := newHistoryTestEngine(t)
	entries := make([]string, 0, 25)
	for i := 0; i < 25; i++ {
		entries = append(entries, "cmd-"+string(rune('a'+i)))
	}
	provider := &fakeHistoryProvider{entries: entries}
	eng.SetHistory(provider)

	if _, err := eng.Eval(`\history`); err != nil {
		t.Fatalf("\\history: %v", err)
	}
	if provider.lastN != 20 {
		t.Fatalf("default \\history requested %d entries, want 20", provider.lastN)
	}
	if !strings.Contains(out.String(), "cmd-f") || !strings.Contains(out.String(), "cmd-y") {
		t.Fatalf("default \\history output missing recent entries: %q", out.String())
	}
	if strings.Contains(out.String(), "cmd-e") {
		t.Fatalf("default \\history included entry older than 20: %q", out.String())
	}

	out.Reset()
	if _, err := eng.Eval(`\history 3`); err != nil {
		t.Fatalf("\\history 3: %v", err)
	}
	if provider.lastN != 3 {
		t.Fatalf("\\history 3 requested %d entries", provider.lastN)
	}
	if !strings.Contains(out.String(), "cmd-w") || !strings.Contains(out.String(), "cmd-y") || strings.Contains(out.String(), "cmd-v") {
		t.Fatalf("\\history 3 output wrong: %q", out.String())
	}
}

func TestHistoryCommandRedactsCredentialsAndClear(t *testing.T) {
	eng, out := newHistoryTestEngine(t)
	provider := &fakeHistoryProvider{entries: []string{
		`\connect mongodb://alice:SuperSecret@db1/shop`,
		`\connect mongodb://bob:QuerySecret@db2/app?password=AnotherSecret`,
		`db.auth("carol","AuthSecret")`,
		`mongo-go --password FlagSecret`,
	}}
	eng.SetHistory(provider)
	if _, err := eng.Eval(`\history 10`); err != nil {
		t.Fatalf("\\history: %v", err)
	}
	got := out.String()
	for _, secret := range []string{"SuperSecret", "QuerySecret", "AnotherSecret", "AuthSecret", "FlagSecret"} {
		if strings.Contains(got, secret) {
			t.Fatalf("\\history output leaked %q: %q", secret, got)
		}
	}
	if strings.Count(got, "***") < 4 {
		t.Fatalf("\\history output missing redaction masks: %q", got)
	}

	out.Reset()
	if _, err := eng.Eval(`\history clear`); err != nil {
		t.Fatalf("\\history clear: %v", err)
	}
	if !provider.cleared {
		t.Fatal("\\history clear did not call provider Clear")
	}
	if !strings.Contains(out.String(), "History cleared.") {
		t.Fatalf("\\history clear confirmation missing: %q", out.String())
	}
	out.Reset()
	if _, err := eng.Eval(`\history`); err != nil {
		t.Fatalf("\\history after clear: %v", err)
	}
	if !strings.Contains(out.String(), "History is empty.") {
		t.Fatalf("empty history message missing: %q", out.String())
	}

	// Invalid arguments report usage errors.
	for _, expr := range []string{`\history 0`, `\history -2`, `\history abc`, `\history 1 2`, `\history clear extra`} {
		if _, err := eng.Eval(expr); err == nil || !strings.Contains(err.Error(), "usage:") {
			t.Fatalf("Eval(%q) error = %v, want usage error", expr, err)
		}
	}
}

func TestHistoryCommandNilProviderAndPager(t *testing.T) {
	eng, out := newHistoryTestEngine(t)
	if _, err := eng.Eval(`\history`); err != nil {
		t.Fatalf("\\history without provider: %v", err)
	}
	if !strings.Contains(out.String(), "History is empty.") {
		t.Fatalf("nil provider output = %q", out.String())
	}
	if _, err := eng.Eval(`\history clear`); err != nil {
		t.Fatalf("\\history clear without provider: %v", err)
	}

	// \history output goes through the pager when paging is enabled.
	peng, _, pout, _ := newPagerTestEngine(t, map[string]string{"PAGER": "less -S"}, true)
	peng.SetInteractive(true)
	p := peng.Pager()
	p.SetSize(5, 80)
	var calls []string
	p.SetRunner(func(command string, data []byte, stdout, stderr io.Writer) error {
		calls = append(calls, command)
		_, _ = stdout.Write(data)
		return nil
	})
	entries := make([]string, 0, 30)
	for i := 0; i < 30; i++ {
		entries = append(entries, "entry-"+string(rune('a'+i)))
	}
	peng.SetHistory(&fakeHistoryProvider{entries: entries})
	if _, err := peng.Eval(`\pset pager always`); err != nil {
		t.Fatalf("pset pager always: %v", err)
	}
	pout.Reset()
	calls = nil
	if _, err := peng.Eval(`\history`); err != nil {
		t.Fatalf("paged \\history: %v", err)
	}
	if len(calls) != 1 || calls[0] != "less -S" {
		t.Fatalf("pager calls = %#v, want one less -S call", calls)
	}
	if !strings.Contains(pout.String(), "entry-k") || !strings.Contains(pout.String(), "entry-") {
		t.Fatalf("paged history output missing entries: %q", pout.String())
	}
}

func TestHistoryHelpAndDocsInEngine(t *testing.T) {
	eng, out := newHistoryTestEngine(t)
	for _, expr := range []string{`\?`, `help("shell")`, `help()`} {
		out.Reset()
		if _, err := eng.Eval(expr); err != nil {
			t.Fatalf("Eval(%q): %v", expr, err)
		}
		got := out.String()
		wants := []string{`\history`}
		if expr == `help("shell")` {
			wants = append(wants, "MONGO_GO_HISTORY", "--no-history", "***")
		}
		for _, want := range wants {
			if !strings.Contains(got, want) {
				t.Fatalf("%s output missing %q:\n%s", expr, want, got)
			}
		}
	}
}

func TestHistoryMixedStatementsAndTimingSkipped(t *testing.T) {
	if !IsShellBackslashCommand(`\history`) || !IsShellBackslashCommand(`\HISTORY`) {
		t.Fatal("IsShellBackslashCommand must recognize \\history case-insensitively")
	}
	if !isTimingSkippedCommand(`\history`) || !isTimingSkippedCommand(`\history 5`) || !isTimingSkippedCommand(`\history clear`) {
		t.Fatal("isTimingSkippedCommand must skip \\history")
	}

	eng, out := newHistoryTestEngine(t)
	eng.SetHistory(&fakeHistoryProvider{entries: []string{"db.users.find()"}})

	// Mixed JS + shell meta-command must split and execute instead of being
	// parsed as one JS expression (which caused a SyntaxError).
	if _, err := eng.Eval(`print("PRE"); \history 1`); err != nil {
		t.Fatalf("mixed JS + \\history: %v", err)
	}
	got := out.String()
	if !strings.Contains(got, "PRE") || !strings.Contains(got, "db.users.find()") {
		t.Fatalf("mixed JS + \\history output = %q", got)
	}

	// Mixed .js file should work through EvalFile as well.
	script := filepath.Join(t.TempDir(), "mixed.js")
	if err := os.WriteFile(script, []byte("print(\"FILEPRE\"); \\history 1\n"), 0600); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	out.Reset()
	if err := eng.EvalFile(script); err != nil {
		t.Fatalf("EvalFile mixed .js: %v", err)
	}
	if got := out.String(); !strings.Contains(got, "FILEPRE") || !strings.Contains(got, "db.users.find()") {
		t.Fatalf("mixed .js output = %q", got)
	}

	// Timing enabled must skip \history.
	out.Reset()
	if _, err := eng.Eval(`\timing on`); err != nil {
		t.Fatalf("\\timing on: %v", err)
	}
	out.Reset()
	if _, err := eng.Eval(`\history 1`); err != nil {
		t.Fatalf("\\history with timing: %v", err)
	}
	if strings.Contains(out.String(), "Time:") {
		t.Fatalf("\\history printed timing output: %q", out.String())
	}
	out.Reset()
	if _, err := eng.Eval(`print("timed")`); err != nil {
		t.Fatalf("timed print: %v", err)
	}
	if !strings.Contains(out.String(), "Time:") {
		t.Fatalf("normal JS command missing timing output: %q", out.String())
	}
}
