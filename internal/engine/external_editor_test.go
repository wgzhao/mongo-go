package engine

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestExternalEditorShellCommandRecognitionAndTimingSkip(t *testing.T) {
	for _, cmd := range []string{`\e`, `\E`} {
		if !IsShellBackslashCommand(cmd) {
			t.Fatalf("IsShellBackslashCommand(%q) = false, want true", cmd)
		}
	}
	if !isTimingSkippedCommand(`\e`) {
		t.Fatal("isTimingSkippedCommand(\\e) = false, want true")
	}

	eng, out := newHistoryTestEngine(t)
	if _, err := eng.Eval(`print("PRE"); \e`); err == nil {
		t.Fatal("mixed JS + \\e unexpectedly succeeded")
	} else if !strings.Contains(err.Error(), "interactive REPL") {
		t.Fatalf("mixed JS + \\e error = %v, want interactive-REPL error (not JS syntax)", err)
	}
	if !strings.Contains(out.String(), "PRE") {
		t.Fatalf("statement before \\e did not run: %q", out.String())
	}

	script := filepath.Join(t.TempDir(), "mixed.js")
	if err := os.WriteFile(script, []byte("print(\"FILEPRE\"); \\e\n"), 0600); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	out.Reset()
	if err := eng.EvalFile(script); err == nil || !strings.Contains(err.Error(), "interactive REPL") {
		t.Fatalf("EvalFile mixed \\e error = %v, want interactive-REPL error", err)
	}
	if !strings.Contains(out.String(), "FILEPRE") {
		t.Fatalf("mixed file statement before \\e did not run: %q", out.String())
	}

	if _, err := eng.Eval(`\timing on`); err != nil {
		t.Fatalf("\\timing on: %v", err)
	}
	out.Reset()
	if _, err := eng.Eval(`\e`); err == nil || !strings.Contains(err.Error(), "interactive REPL") {
		t.Fatalf("\\e non-interactive error = %v", err)
	} else if !strings.Contains(err.Error(), "EDITOR") {
		t.Fatalf("\\e error should explain EDITOR: %v", err)
	}
	if strings.Contains(out.String(), "Time:") {
		t.Fatalf("\\e printed timing output: %q", out.String())
	}

	if _, err := eng.Eval(`\e file.js`); err == nil || !strings.Contains(err.Error(), "usage: \\e") {
		t.Fatalf("\\e with args error = %v, want usage error", err)
	}
}

func TestExternalEditorHelpAndDocumentation(t *testing.T) {
	eng, out := newHistoryTestEngine(t)
	for _, expr := range []string{`\?`, `help("shell")`, `help()`} {
		out.Reset()
		if _, err := eng.Eval(expr); err != nil {
			t.Fatalf("Eval(%q): %v", expr, err)
		}
		got := out.String()
		for _, want := range []string{
			`\e`, "VISUAL", "EDITOR", "vi", "notepad", "0600", "1 MiB",
			"mongo-go-edit-", "--readonly", "--dry-run", `\out`, "interactive REPL",
		} {
			if !strings.Contains(got, want) {
				t.Fatalf("%s output missing %q:\n%s", expr, want, got)
			}
		}
	}
}
