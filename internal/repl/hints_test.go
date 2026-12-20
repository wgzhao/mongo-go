package repl

import (
	"bytes"
	"strings"
	"testing"
)

func TestHintsCommandRecordsOnlyCommandInHistory(t *testing.T) {
	path := t.TempDir() + "/repl-history"
	var out, errOut bytes.Buffer
	sess, eng := newHistoryRunFixture(t, &out)
	opts := RunOptions{
		HistoryPath: path,
		Stdin:       strings.NewReader("\\hints\nquit\n"),
		Stdout:      &out,
		Stderr:      &errOut,
		IsTerminal:  func() bool { return false },
		MakeRaw:     func() error { return nil },
		ExitRaw:     func() error { return nil },
	}
	if err := RunWithOptions(sess, eng, opts); err != nil {
		t.Fatalf("RunWithOptions: %v", err)
	}
	text := out.String()
	if !strings.Contains(text, "Next steps") || !strings.Contains(text, `\connect <uri>`) {
		t.Fatalf("\\hints REPL output missing guide:\n%s", text)
	}
	if strings.Contains(text, "\x1b") {
		t.Fatalf("\\hints output contains ANSI escapes: %q", text)
	}
	raw := readHistoryFileRaw(t, path)
	if raw != "\\hints\nquit\n" {
		t.Fatalf("history = %q, want only executed commands", raw)
	}
	if strings.Contains(raw, "Next steps") || strings.Contains(raw, "SELECT * FROM users") {
		t.Fatalf("hint text leaked into history file: %q", raw)
	}
}
