package engine

import (
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"unicode"
)

func TestHintsTextMentionsOnlyExistingCapabilities(t *testing.T) {
	metaRE := regexp.MustCompile(`\\[A-Za-z?]+`)
	for _, connected := range []bool{false, true} {
		text := HintsText(connected)
		for _, want := range []string{
			"Next steps", `\?`, "SELECT * FROM users LIMIT 5;",
			"EXPLAIN ANALYZE SELECT", `\watch`, "Tab", `\e`, `\history`, `\hints`,
		} {
			if !strings.Contains(text, want) {
				t.Fatalf("HintsText(connected=%v) missing %q:\n%s", connected, want, text)
			}
		}
		if !connected && !strings.Contains(text, `\connect <uri>`) {
			t.Fatalf("--nodb hints missing \\connect <uri>:\n%s", text)
		}
		for _, forbidden := range []string{"\x1b", "mongodb://", "localhost", "password", "27017"} {
			if strings.Contains(strings.ToLower(text), forbidden) {
				t.Fatalf("HintsText(connected=%v) contains %q:\n%s", connected, forbidden, text)
			}
		}
		if lines := strings.Count(text, "\n"); lines > 5 {
			t.Fatalf("HintsText(connected=%v) has %d lines, want <= 5:\n%s", connected, lines, text)
		}
		for _, r := range text {
			if r == '\n' || r == '\t' {
				continue
			}
			if unicode.IsControl(r) {
				t.Fatalf("HintsText(connected=%v) contains control character %U", connected, r)
			}
		}
		commands := metaRE.FindAllString(text, -1)
		if len(commands) == 0 {
			t.Fatal("no meta commands found in hints text")
		}
		for _, cmd := range commands {
			if !IsShellBackslashCommand(cmd) {
				t.Fatalf("hints mention %q but IsShellBackslashCommand is false", cmd)
			}
			if !isTimingSkippedCommand(cmd) {
				t.Fatalf("hints mention %q but isTimingSkippedCommand is false", cmd)
			}
		}
	}

	// The SQL examples in the hints must parse/compile in this build.
	eng, out, _ := newInspectTestEngine(t)
	if _, err := eng.Eval("EXPLAIN SELECT * FROM users LIMIT 5;"); err != nil {
		t.Fatalf("hint SQL example failed to compile: %v", err)
	}
	if !strings.Contains(out.String(), `db.users.find(`) {
		t.Fatalf("EXPLAIN hint SQL output unexpected: %q", out.String())
	}
	out.Reset()
	// EXPLAIN ANALYZE SELECT is accepted by the parser; --nodb reports that it
	// requires a connection rather than an unsupported-syntax error.
	if _, err := eng.Eval("EXPLAIN ANALYZE SELECT * FROM users LIMIT 5;"); err == nil {
		t.Fatal("expected EXPLAIN ANALYZE under --nodb to report connection error")
	} else if strings.Contains(strings.ToLower(err.Error()), "syntax") || strings.Contains(err.Error(), "不支持") {
		t.Fatalf("EXPLAIN ANALYZE hint syntax not recognized: %v", err)
	}
}

func TestHintsCommandListedAndRepeatable(t *testing.T) {
	eng, out, _ := newInspectTestEngine(t)
	if !IsShellBackslashCommand(`\hints`) || !IsShellBackslashCommand(`\HINTS`) {
		t.Fatal("IsShellBackslashCommand must recognize \\hints case-insensitively")
	}
	if !isTimingSkippedCommand(`\hints`) || !isTimingSkippedCommand(`\hints extra`) {
		t.Fatal("isTimingSkippedCommand must skip \\hints")
	}
	for i := 0; i < 2; i++ {
		out.Reset()
		if _, err := eng.Eval(`\hints`); err != nil {
			t.Fatalf("\\hints iteration %d: %v", i, err)
		}
		got := out.String()
		if !strings.Contains(got, "Next steps") || !strings.Contains(got, `\connect <uri>`) {
			t.Fatalf("\\hints output missing guide content:\n%s", got)
		}
	}
	if _, err := eng.Eval(`\hints extra`); err == nil || !strings.Contains(err.Error(), "usage: \\hints") {
		t.Fatalf("\\hints extra error = %v, want usage error", err)
	}
	for _, expr := range []string{`\?`, `help("shell")`} {
		out.Reset()
		if _, err := eng.Eval(expr); err != nil {
			t.Fatalf("Eval(%q): %v", expr, err)
		}
		if !strings.Contains(out.String(), `\hints`) {
			t.Fatalf("%s output missing \\hints:\n%s", expr, out.String())
		}
		if expr == `help("shell")` && !strings.Contains(out.String(), `meta-command names (\connect, \watch, \history, \hints,`) {
			t.Fatalf("help(\"shell\") meta-command coverage list missing \\hints:\n%s", out.String())
		}
	}
}

func TestHintsBypassesOutAndPager(t *testing.T) {
	t.Run("out_active", func(t *testing.T) {
		eng, out, _ := newInspectTestEngine(t)
		exportPath := filepath.Join(t.TempDir(), "export.txt")
		if _, err := eng.Eval(`\out ` + exportPath); err != nil {
			t.Fatalf("\\out: %v", err)
		}
		out.Reset()
		if _, err := eng.Eval(`\hints`); err != nil {
			t.Fatalf("\\hints with \\out: %v", err)
		}
		if !strings.Contains(out.String(), "Next steps") {
			t.Fatalf("\\hints did not print to console while \\out active: %q", out.String())
		}
		if _, err := eng.Eval(`\out`); err != nil {
			t.Fatalf("close \\out: %v", err)
		}
		data, err := os.ReadFile(exportPath)
		if err != nil {
			t.Fatalf("ReadFile export: %v", err)
		}
		if strings.Contains(string(data), "Next steps") || strings.Contains(string(data), `\hints`) {
			t.Fatalf("\\hints wrote to active \\out file: %q", string(data))
		}
	})

	t.Run("pager_never_called", func(t *testing.T) {
		eng, _, out, _ := newPagerTestEngine(t, map[string]string{"PAGER": "less -S"}, true)
		eng.SetInteractive(true)
		p := eng.Pager()
		p.SetSize(5, 80)
		var calls []string
		p.SetRunner(func(command string, data []byte, stdout, stderr io.Writer) error {
			calls = append(calls, command)
			_, _ = stdout.Write(data)
			return nil
		})
		if _, err := eng.Eval(`\hints`); err != nil {
			t.Fatalf("\\hints with pager: %v", err)
		}
		if len(calls) != 0 {
			t.Fatalf("\\hints invoked pager: %#v", calls)
		}
		if !strings.Contains(out.String(), "Next steps") {
			t.Fatalf("\\hints output missing with pager: %q", out.String())
		}
	})
}
