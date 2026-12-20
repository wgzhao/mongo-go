package repl

import (
	"bytes"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/wgzhao/mongo-go/internal/engine"
)

func envLookup(values map[string]string) func(string) (string, bool) {
	return func(key string) (string, bool) {
		v, ok := values[key]
		return v, ok
	}
}

func TestSelectExternalEditorPriorityAndBlankFallback(t *testing.T) {
	cases := []struct {
		name   string
		values map[string]string
		goos   string
		want   string
	}{
		{"visual_wins", map[string]string{"VISUAL": "code --wait", "EDITOR": "vim -f"}, "darwin", "code --wait"},
		{"editor_when_visual_missing", map[string]string{"EDITOR": "vim -f"}, "linux", "vim -f"},
		{"blank_visual_falls_to_editor", map[string]string{"VISUAL": "   ", "EDITOR": "nano"}, "linux", "nano"},
		{"empty_both_unix_default", map[string]string{"VISUAL": "", "EDITOR": ""}, "darwin", "vi"},
		{"unset_unix_default", map[string]string{}, "linux", "vi"},
		{"whitespace_editor_and_no_visual_windows_default", map[string]string{"VISUAL": "\t", "EDITOR": "  "}, "windows", "notepad"},
		{"windows_case_insensitive", map[string]string{}, "Windows", "notepad"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := SelectExternalEditor(envLookup(tc.values), tc.goos); got != tc.want {
				t.Fatalf("SelectExternalEditor = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestSplitEditorCommandArgsAndQuotes(t *testing.T) {
	cases := []struct {
		in   string
		want []string
	}{
		{"code --wait", []string{"code", "--wait"}},
		{"vim -f", []string{"vim", "-f"}},
		{`"/tmp/my editor/ed" --flag`, []string{"/tmp/my editor/ed", "--flag"}},
		{`code --user-data-dir="/tmp/my dir" --wait`, []string{"code", "--user-data-dir=/tmp/my dir", "--wait"}},
		{`sh -c 'printf "%s\n" "x" > "$1"' sh`, []string{"sh", "-c", `printf "%s\n" "x" > "$1"`, "sh"}},
		{`"C:\Program Files\My Editor\editor.exe" --wait`, []string{`C:\Program Files\My Editor\editor.exe`, "--wait"}},
		{`editor\ with\ space --flag`, []string{"editor with space", "--flag"}},
	}
	for _, tc := range cases {
		got, err := SplitEditorCommand(tc.in)
		if err != nil {
			t.Fatalf("SplitEditorCommand(%q): %v", tc.in, err)
		}
		if len(got) != len(tc.want) {
			t.Fatalf("SplitEditorCommand(%q) = %#v, want %#v", tc.in, got, tc.want)
		}
		for i := range got {
			if got[i] != tc.want[i] {
				t.Fatalf("SplitEditorCommand(%q)[%d] = %q, want %q", tc.in, i, got[i], tc.want[i])
			}
		}
	}
	for _, bad := range []string{`vim "unterminated`, `vim 'unterminated`} {
		if _, err := SplitEditorCommand(bad); err == nil {
			t.Fatalf("SplitEditorCommand(%q) expected error", bad)
		}
	}
}

func TestEditBufferMissingEditorReportsHowToSetEditor(t *testing.T) {
	launched := 0
	opts := &ExternalEditorOptions{
		LookupEnv: envLookup(map[string]string{"VISUAL": "", "EDITOR": "/no/such/mongo-go-editor --wait"}),
		TempDir:   t.TempDir(),
		Run: func(argv []string) (int, error) {
			launched++
			return 0, nil
		},
	}
	if _, err := EditBuffer("", opts); err == nil {
		t.Fatal("EditBuffer with missing editor succeeded")
	} else if !strings.Contains(err.Error(), "EDITOR") || !strings.Contains(err.Error(), "not found") {
		t.Fatalf("missing editor error = %v, want not found + EDITOR hint", err)
	}
	if launched != 0 {
		t.Fatalf("missing editor launched runner %d times", launched)
	}
}

func TestEditBufferTempFilePermissionsPatternAndCleanup(t *testing.T) {
	for _, tc := range []struct {
		name       string
		initial    string
		wantSuffix string
		exitCode   int
	}{
		{"sql_named_and_nonzero_exit_cleans_up", "SELECT name\nFROM users", ".sql", 7},
		{"js_named_and_success_cleans_up", `print("old")`, ".js", 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tempDir := t.TempDir()
			var capturedPath string
			var mode os.FileMode
			var written string
			opts := &ExternalEditorOptions{
				LookupEnv: envLookup(map[string]string{"VISUAL": "", "EDITOR": "fake-editor --wait"}),
				LookPath: func(name string) (string, error) {
					if name != "fake-editor" {
						return "", errors.New("unexpected")
					}
					return "/fake/fake-editor", nil
				},
				TempDir: tempDir,
				Run: func(argv []string) (int, error) {
					if len(argv) != 3 || argv[0] != "fake-editor" || argv[1] != "--wait" {
						t.Fatalf("editor argv = %#v, want [fake-editor --wait <file>]", argv)
					}
					capturedPath = argv[2]
					fi, err := os.Stat(capturedPath)
					if err != nil {
						return 1, err
					}
					mode = fi.Mode().Perm()
					data, err := os.ReadFile(capturedPath)
					if err != nil {
						return 1, err
					}
					written = string(data)
					if tc.exitCode == 0 {
						if err := os.WriteFile(capturedPath, []byte("print(\"new\")\r\n"), 0600); err != nil {
							return 1, err
						}
					}
					return tc.exitCode, nil
				},
			}
			res, err := EditBuffer(tc.initial, opts)
			if err != nil {
				t.Fatalf("EditBuffer: %v", err)
			}
			if capturedPath == "" {
				t.Fatal("editor runner did not receive temp path")
			}
			base := filepath.Base(capturedPath)
			if !strings.HasPrefix(base, "mongo-go-edit-") || !strings.HasSuffix(base, tc.wantSuffix) {
				t.Fatalf("temp filename = %q, want mongo-go-edit-*%s", base, tc.wantSuffix)
			}
			if filepath.Dir(capturedPath) != tempDir {
				t.Fatalf("temp dir = %q, want injected %q", filepath.Dir(capturedPath), tempDir)
			}
			if mode != 0600 {
				t.Fatalf("temp file mode = %o, want 0600", mode)
			}
			if written != tc.initial {
				t.Fatalf("temp content = %q, want initial buffer %q", written, tc.initial)
			}
			if tc.exitCode != 0 {
				if res.ExitStatus != tc.exitCode {
					t.Fatalf("ExitStatus = %d, want %d", res.ExitStatus, tc.exitCode)
				}
				if res.Content != "" || res.Canceled {
					t.Fatalf("nonzero result = %#v, want empty non-canceled", res)
				}
			} else {
				if res.ExitStatus != 0 || res.Canceled || res.Content != "print(\"new\")\n" {
					t.Fatalf("success result = %#v, want normalized content", res)
				}
			}
			if _, statErr := os.Stat(capturedPath); !os.IsNotExist(statErr) {
				t.Fatalf("temp file %s still exists after editor (stat err=%v)", capturedPath, statErr)
			}
		})
	}
}

func TestEditBufferEmptyWhitespaceAndDeletedFileCancel(t *testing.T) {
	cases := []struct {
		name   string
		mutate func(path string) error
	}{
		{"empty", func(path string) error { return os.WriteFile(path, nil, 0600) }},
		{"whitespace", func(path string) error { return os.WriteFile(path, []byte(" \t\r\n  "), 0600) }},
		{"deleted", func(path string) error { return os.Remove(path) }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var tempPath string
			opts := &ExternalEditorOptions{
				LookupEnv: envLookup(map[string]string{"EDITOR": "fake-editor"}),
				LookPath:  func(string) (string, error) { return "/fake/editor", nil },
				TempDir:   t.TempDir(),
				Run: func(argv []string) (int, error) {
					tempPath = argv[len(argv)-1]
					return 0, tc.mutate(tempPath)
				},
			}
			res, err := EditBuffer("print(\"old\")", opts)
			if err != nil {
				t.Fatalf("EditBuffer: %v", err)
			}
			if !res.Canceled || res.ExitStatus != 0 || res.Content != "" {
				t.Fatalf("result = %#v, want canceled", res)
			}
			if _, statErr := os.Stat(tempPath); !os.IsNotExist(statErr) {
				t.Fatalf("temp file still exists after cancel (stat err=%v)", statErr)
			}
		})
	}
}

func TestEditBufferRejectsOversizedFileAndCleansUp(t *testing.T) {
	var tempPath string
	opts := &ExternalEditorOptions{
		LookupEnv: envLookup(map[string]string{"EDITOR": "fake-editor"}),
		LookPath:  func(string) (string, error) { return "/fake/editor", nil },
		TempDir:   t.TempDir(),
		Run: func(argv []string) (int, error) {
			tempPath = argv[len(argv)-1]
			return 0, os.WriteFile(tempPath, bytes.Repeat([]byte("a"), MaxExternalEditorBytes+1), 0600)
		},
	}
	if _, err := EditBuffer("", opts); err == nil {
		t.Fatal("EditBuffer accepted >1 MiB file")
	} else if !strings.Contains(err.Error(), "1 MiB") || !strings.Contains(err.Error(), "1048576") {
		t.Fatalf("oversized error = %v, want 1 MiB/1048576 mention", err)
	}
	if _, statErr := os.Stat(tempPath); !os.IsNotExist(statErr) {
		t.Fatalf("oversized temp file still exists (stat err=%v)", statErr)
	}
}

func TestEditBufferRealEditorScriptEndToEnd(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell script editor test uses POSIX sh")
	}
	tempDir := t.TempDir()
	marker := filepath.Join(t.TempDir(), "marker")
	script := filepath.Join(t.TempDir(), "editor.sh")
	scriptBody := "#!/bin/sh\n" +
		"if [ \"$1\" != \"--wait\" ]; then exit 9; fi\n" +
		"printf '%s\\n' \"$2\" > '" + strings.ReplaceAll(marker, "'", "'\\''") + "'\n" +
		"printf 'TERM=%s\\n' \"$TERM\" >> '" + strings.ReplaceAll(marker, "'", "'\\''") + "'\n" +
		"printf 'print(\"REAL_EDITOR_OK\")\\n' > \"$2\"\n"
	if err := os.WriteFile(script, []byte(scriptBody), 0700); err != nil {
		t.Fatalf("WriteFile editor script: %v", err)
	}
	t.Setenv("VISUAL", "")
	t.Setenv("EDITOR", script+" --wait")
	t.Setenv("TERM", "mongo-go-test-term")

	res, err := EditBuffer(`print("old")`, &ExternalEditorOptions{TempDir: tempDir})
	if err != nil {
		t.Fatalf("EditBuffer real script: %v", err)
	}
	if res.ExitStatus != 0 || res.Canceled || res.Content != "print(\"REAL_EDITOR_OK\")\n" {
		t.Fatalf("real editor result = %#v", res)
	}
	markerData, err := os.ReadFile(marker)
	if err != nil {
		t.Fatalf("read marker: %v", err)
	}
	lines := strings.Split(strings.TrimSpace(string(markerData)), "\n")
	if len(lines) != 2 {
		t.Fatalf("marker content = %q, want temp path + TERM line", string(markerData))
	}
	if filepath.Dir(lines[0]) != tempDir || !strings.HasPrefix(filepath.Base(lines[0]), "mongo-go-edit-") || !strings.HasSuffix(lines[0], ".js") {
		t.Fatalf("editor temp path = %q, want %s/mongo-go-edit-*.js", lines[0], tempDir)
	}
	if lines[1] != "TERM=mongo-go-test-term" {
		t.Fatalf("editor did not inherit TERM: %q", lines[1])
	}
	if _, statErr := os.Stat(lines[0]); !os.IsNotExist(statErr) {
		t.Fatalf("real editor temp file still exists: %v", statErr)
	}
}

func TestEditBufferRealShCQuotedCommand(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("sh -c editor test uses POSIX sh")
	}
	if _, err := exec.LookPath("sh"); err != nil {
		t.Skip("sh not available")
	}
	command := `sh -c 'printf "%s\n" "print(\"SH_C_OK\")" > "$1"' sh`
	opts := &ExternalEditorOptions{
		LookupEnv: envLookup(map[string]string{"EDITOR": command}),
		TempDir:   t.TempDir(),
	}
	res, err := EditBuffer("", opts)
	if err != nil {
		t.Fatalf("EditBuffer sh -c: %v", err)
	}
	if res.ExitStatus != 0 || res.Canceled || res.Content != "print(\"SH_C_OK\")\n" {
		t.Fatalf("sh -c result = %#v", res)
	}
}

type fakeLineEditor struct {
	lines   []string
	idx     int
	prompts []string
	history []string
}

func (f *fakeLineEditor) ReadLine() (string, error) {
	if f.idx >= len(f.lines) {
		return "", io.EOF
	}
	line := f.lines[f.idx]
	f.idx++
	return line, nil
}

func (f *fakeLineEditor) SetPrompt(p string) {
	f.prompts = append(f.prompts, p)
}

func (f *fakeLineEditor) SaveToHistory(line string) error {
	f.history = append(f.history, line)
	return nil
}

func newREPLEditorTestFixture(t *testing.T) (*replLoopConfig, *bytes.Buffer, *bytes.Buffer, *fakeLineEditor) {
	t.Helper()
	var out, errOut bytes.Buffer
	sess, eng := newHistoryRunFixture(t, &out)
	storePath := filepath.Join(t.TempDir(), "repl-history")
	store := NewHistoryStore(storePath, DefaultHistoryLimit, nil)
	eng.SetHistory(store)
	eng.SetErrOut(&errOut)
	cfg := &replLoopConfig{
		session:     sess,
		eng:         eng,
		store:       store,
		stderr:      &errOut,
		interactive: true,
	}
	return cfg, &out, &errOut, &fakeLineEditor{}
}

func fakeEditorOptions(t *testing.T, content string, calls *int, sawInitial *string) *ExternalEditorOptions {
	t.Helper()
	return &ExternalEditorOptions{
		LookupEnv: envLookup(map[string]string{"EDITOR": "fake-editor"}),
		LookPath:  func(string) (string, error) { return "/fake/editor", nil },
		TempDir:   t.TempDir(),
		Run: func(argv []string) (int, error) {
			*calls++
			path := argv[len(argv)-1]
			if sawInitial != nil {
				data, err := os.ReadFile(path)
				if err != nil {
					return 1, err
				}
				*sawInitial = string(data)
			}
			return 0, os.WriteFile(path, []byte(content), 0600)
		},
	}
}

func TestREPLEditEditsMultilineBufferAndSubmitsEditedContent(t *testing.T) {
	cfg, out, errOut, le := newREPLEditorTestFixture(t)
	le.lines = []string{"function f() {", `\e`}
	content := "function f() {\n  return 42;\n}\nprint(\"EDITED_RESULT=\" + f());\n"
	calls := 0
	initial := ""
	cfg.editor = fakeEditorOptions(t, content, &calls, &initial)
	suspend, restore := 0, 0
	cfg.suspendTerminal = func() func() {
		suspend++
		return func() { restore++ }
	}
	if err := runREPLLoop(le, *cfg); err != nil {
		t.Fatalf("runREPLLoop: %v", err)
	}
	if calls != 1 {
		t.Fatalf("editor calls = %d, want 1", calls)
	}
	if initial != "function f() {" {
		t.Fatalf("initial buffer = %q, want accumulated continuation buffer", initial)
	}
	if strings.Contains(errOut.String(), "Error:") {
		t.Fatalf("unexpected error: %q", errOut.String())
	}
	if !strings.Contains(out.String(), "EDITED_RESULT=42") {
		t.Fatalf("edited multiline JS did not execute: %q", out.String())
	}
	if suspend != 1 || restore != 1 {
		t.Fatalf("terminal suspend/restore = %d/%d, want 1/1", suspend, restore)
	}
	histPath := cfg.store.path
	raw := readHistoryFileRaw(t, histPath)
	if strings.Contains(raw, `\e`) {
		t.Fatalf("history recorded \\e command: %q", raw)
	}
	for _, want := range []string{"return 42;", `print("EDITED_RESULT=" + f());`} {
		if !strings.Contains(raw, want) {
			t.Fatalf("history missing edited content %q: %q", want, raw)
		}
	}
	for _, h := range le.history {
		if strings.Contains(h, `\e`) {
			t.Fatalf("readline history recorded \\e: %#v", le.history)
		}
	}
}

func TestREPLEditIncompleteJSKeepsContinuationAndCompletesLater(t *testing.T) {
	cfg, out, errOut, le := newREPLEditorTestFixture(t)
	le.lines = []string{`\e`, `  return 9;`, `}`, `print("DONE=" + f());`}
	calls := 0
	cfg.editor = fakeEditorOptions(t, "function f() {", &calls, nil)
	if err := runREPLLoop(le, *cfg); err != nil {
		t.Fatalf("runREPLLoop: %v", err)
	}
	if calls != 1 {
		t.Fatalf("editor calls = %d, want 1", calls)
	}
	if strings.Contains(errOut.String(), "Error:") {
		t.Fatalf("incomplete edited JS should continue, not error: %q", errOut.String())
	}
	if !strings.Contains(out.String(), "DONE=9") {
		t.Fatalf("completion of edited JS did not execute: %q", out.String())
	}
	continuationPrompts := 0
	for _, p := range le.prompts {
		if p == "... " {
			continuationPrompts++
		}
	}
	if continuationPrompts < 2 {
		t.Fatalf("prompts = %#v, want continuation prompt while edited JS is incomplete", le.prompts)
	}
	raw := readHistoryFileRaw(t, cfg.store.path)
	if strings.Contains(raw, `\e`) || !strings.Contains(raw, "function f() {") {
		t.Fatalf("history after incomplete edited JS = %q", raw)
	}
}

func TestREPLEditIncompleteSQLKeepsContinuationAndCompletesLater(t *testing.T) {
	cfg, out, errOut, le := newREPLEditorTestFixture(t)
	le.lines = []string{`\e`, `WHERE age > 25;`}
	calls := 0
	cfg.editor = fakeEditorOptions(t, "EXPLAIN SELECT name\nFROM users", &calls, nil)
	if err := runREPLLoop(le, *cfg); err != nil {
		t.Fatalf("runREPLLoop: %v", err)
	}
	if calls != 1 {
		t.Fatalf("editor calls = %d, want 1", calls)
	}
	if strings.Contains(errOut.String(), "Error:") {
		t.Fatalf("incomplete edited SQL should continue, not error: %q", errOut.String())
	}
	if !strings.Contains(out.String(), `db.users.find({"age":{"$gt":25}}`) {
		t.Fatalf("completion of edited SQL did not execute: %q", out.String())
	}
	if len(le.prompts) < 2 || le.prompts[1] != "... " {
		t.Fatalf("prompts = %#v, want continuation prompt after incomplete edited SQL", le.prompts)
	}
}

func TestREPLEditNonzeroExitPreservesBufferAndCleansUp(t *testing.T) {
	cfg, out, errOut, le := newREPLEditorTestFixture(t)
	le.lines = []string{"function g() {", `\e`, `\e`}
	calls := 0
	var initials []string
	cfg.editor = &ExternalEditorOptions{
		LookupEnv: envLookup(map[string]string{"EDITOR": "fake-editor"}),
		LookPath:  func(string) (string, error) { return "/fake/editor", nil },
		TempDir:   t.TempDir(),
		Run: func(argv []string) (int, error) {
			calls++
			path := argv[len(argv)-1]
			data, err := os.ReadFile(path)
			if err != nil {
				return 1, err
			}
			initials = append(initials, string(data))
			if calls == 1 {
				return 7, nil
			}
			return 0, os.WriteFile(path, []byte("function g() {\n  return 7;\n}\nprint(\"G=\" + g());\n"), 0600)
		},
	}
	suspend, restore := 0, 0
	cfg.suspendTerminal = func() func() {
		suspend++
		return func() { restore++ }
	}
	if err := runREPLLoop(le, *cfg); err != nil {
		t.Fatalf("runREPLLoop: %v", err)
	}
	if calls != 2 {
		t.Fatalf("editor calls = %d, want 2", calls)
	}
	if len(initials) != 2 || initials[0] != "function g() {" || initials[1] != "function g() {" {
		t.Fatalf("initial buffers = %#v, want original buffer preserved across non-zero exit", initials)
	}
	if strings.Count(errOut.String(), "Editor exited with status 7; nothing executed.") != 1 {
		t.Fatalf("stderr = %q, want non-zero status note", errOut.String())
	}
	if !strings.Contains(out.String(), "G=7") {
		t.Fatalf("second edit not executed: %q", out.String())
	}
	if suspend != 2 || restore != 2 {
		t.Fatalf("terminal suspend/restore = %d/%d, want 2/2", suspend, restore)
	}
	if raw := readHistoryFileRaw(t, cfg.store.path); strings.Contains(raw, `\e`) {
		t.Fatalf("history recorded \\e: %q", raw)
	}
}

func TestREPLEditRunnerErrorRestoresTerminalAndPreservesBuffer(t *testing.T) {
	cfg, _, errOut, le := newREPLEditorTestFixture(t)
	le.lines = []string{"db.users.find({", `\e`}
	restores := 0
	cfg.suspendTerminal = func() func() { return func() { restores++ } }
	calls := 0
	cfg.editor = &ExternalEditorOptions{
		LookupEnv: envLookup(map[string]string{"EDITOR": "fake-editor"}),
		LookPath:  func(string) (string, error) { return "/fake/editor", nil },
		TempDir:   t.TempDir(),
		Run: func([]string) (int, error) {
			calls++
			return 1, errors.New("boom")
		},
	}
	if err := runREPLLoop(le, *cfg); err != nil {
		t.Fatalf("runREPLLoop: %v", err)
	}
	if calls != 1 || restores < 1 {
		t.Fatalf("calls=%d restores=%d, want editor called and terminal restored", calls, restores)
	}
	if !strings.Contains(errOut.String(), "failed to start external editor") {
		t.Fatalf("stderr = %q, want editor start error", errOut.String())
	}
}

func TestREPLEditUsageWithArgumentsDoesNotLaunchEditor(t *testing.T) {
	cfg, _, errOut, le := newREPLEditorTestFixture(t)
	le.lines = []string{`\e file.js`}
	calls := 0
	cfg.editor = fakeEditorOptions(t, `print("nope")`, &calls, nil)
	if err := runREPLLoop(le, *cfg); err != nil {
		t.Fatalf("runREPLLoop: %v", err)
	}
	if calls != 0 {
		t.Fatalf("\\e with arguments launched editor %d times", calls)
	}
	if !strings.Contains(errOut.String(), "usage: \\e") {
		t.Fatalf("stderr = %q, want usage error", errOut.String())
	}
	if raw := readHistoryFileRaw(t, cfg.store.path); strings.Contains(raw, `\e`) {
		t.Fatalf("\\e usage error recorded in history: %q", raw)
	}
}

func TestREPLEditCancelDoesNotExecuteOrChangePreviousQuery(t *testing.T) {
	cfg, out, _, le := newREPLEditorTestFixture(t)
	le.lines = []string{"EXPLAIN SELECT name FROM users", `\e`, `\e`, `\watch 0.01 1`}
	calls := 0
	cfg.editor = &ExternalEditorOptions{
		LookupEnv: envLookup(map[string]string{"EDITOR": "fake-editor"}),
		LookPath:  func(string) (string, error) { return "/fake/editor", nil },
		TempDir:   t.TempDir(),
		Run: func(argv []string) (int, error) {
			calls++
			path := argv[len(argv)-1]
			if calls == 1 {
				return 0, os.WriteFile(path, []byte(" \t\r\n"), 0600)
			}
			return 0, os.Remove(path)
		},
	}
	if err := runREPLLoop(le, *cfg); err != nil {
		t.Fatalf("runREPLLoop: %v", err)
	}
	if calls != 2 {
		t.Fatalf("editor calls = %d, want 2", calls)
	}
	got := out.String()
	if !strings.Contains(got, "[watch]") || !strings.Contains(got, "EXPLAIN SELECT name FROM users") {
		t.Fatalf("cancel changed previous query record; watch output = %q", got)
	}
	if raw := readHistoryFileRaw(t, cfg.store.path); strings.Contains(raw, `\e`) {
		t.Fatalf("cancel recorded \\e in history: %q", raw)
	}
}

func TestREPLEditMultiLineSQLAndJSExecution(t *testing.T) {
	cfg, out, errOut, le := newREPLEditorTestFixture(t)
	le.lines = []string{`\e`}
	content := "EXPLAIN SELECT name\nFROM users\nWHERE age > 25;\nprint(\"JS_AFTER_SQL\");\n"
	calls := 0
	cfg.editor = fakeEditorOptions(t, content, &calls, nil)
	if err := runREPLLoop(le, *cfg); err != nil {
		t.Fatalf("runREPLLoop: %v", err)
	}
	if strings.Contains(errOut.String(), "Error:") {
		t.Fatalf("unexpected error: %q", errOut.String())
	}
	got := out.String()
	if !strings.Contains(got, `db.users.find({"age":{"$gt":25}}`) {
		t.Fatalf("multi-line SQL not executed:\n%s", got)
	}
	if !strings.Contains(got, "JS_AFTER_SQL") {
		t.Fatalf("JS after SQL not executed:\n%s", got)
	}
}

func TestREPLEditUpdatesPreviousQueryForWatch(t *testing.T) {
	cfg, out, _, le := newREPLEditorTestFixture(t)
	le.lines = []string{`\e`, `\watch 0.01 1`}
	calls := 0
	cfg.editor = fakeEditorOptions(t, "EXPLAIN SELECT name\nFROM users;", &calls, nil)
	if err := runREPLLoop(le, *cfg); err != nil {
		t.Fatalf("runREPLLoop: %v", err)
	}
	got := out.String()
	if !strings.Contains(got, "[watch]") || !strings.Contains(got, "EXPLAIN SELECT name FROM users") {
		t.Fatalf("edited read-only query not recorded for \\watch:\n%s", got)
	}
}

func TestREPLEditHonorsReadonly(t *testing.T) {
	cfg, out, errOut, le := newREPLEditorTestFixture(t)
	cfg.eng.SetSafetyPolicy(engine.SafetyPolicy{ReadOnly: true, IsREPL: true})
	le.lines = []string{`\e`, `print("STILL_ALIVE")`}
	calls := 0
	cfg.editor = fakeEditorOptions(t, `db.users.insertOne({a: 1})`, &calls, nil)
	if err := runREPLLoop(le, *cfg); err != nil {
		t.Fatalf("runREPLLoop: %v", err)
	}
	if calls != 1 {
		t.Fatalf("editor calls = %d, want 1", calls)
	}
	if !strings.Contains(errOut.String(), "--readonly") {
		t.Fatalf("edited write was not blocked by --readonly: stderr=%q", errOut.String())
	}
	if strings.Contains(out.String(), "acknowledged") {
		t.Fatalf("edited write leaked result under --readonly: %q", out.String())
	}
	if !strings.Contains(out.String(), "STILL_ALIVE") {
		t.Fatalf("REPL did not continue after blocked edited write: %q", out.String())
	}
}

func TestREPLEditHonorsDryRun(t *testing.T) {
	cfg, out, errOut, le := newREPLEditorTestFixture(t)
	cfg.eng.SetSafetyPolicy(engine.SafetyPolicy{DryRun: true, IsREPL: true})
	le.lines = []string{`\e`}
	calls := 0
	cfg.editor = fakeEditorOptions(t, `db.users.insertOne({a: 1})`, &calls, nil)
	if err := runREPLLoop(le, *cfg); err != nil {
		t.Fatalf("runREPLLoop: %v", err)
	}
	if calls != 1 {
		t.Fatalf("editor calls = %d, want 1", calls)
	}
	if !strings.Contains(errOut.String(), "[dry-run] NOT EXECUTED") {
		t.Fatalf("edited write was not previewed under --dry-run: stderr=%q", errOut.String())
	}
	if strings.Contains(out.String(), "acknowledged") {
		t.Fatalf("edited write executed under --dry-run: %q", out.String())
	}
}

func TestREPLEditHonorsOutRedirect(t *testing.T) {
	cfg, out, _, le := newREPLEditorTestFixture(t)
	outFile := filepath.Join(t.TempDir(), "out.txt")
	le.lines = []string{`\out ` + outFile, `\e`, `\out`}
	calls := 0
	cfg.editor = fakeEditorOptions(t, `print("OUT_EDIT")`, &calls, nil)
	if err := runREPLLoop(le, *cfg); err != nil {
		t.Fatalf("runREPLLoop: %v", err)
	}
	if calls != 1 {
		t.Fatalf("editor calls = %d, want 1", calls)
	}
	data, err := os.ReadFile(outFile)
	if err != nil {
		t.Fatalf("read \\out file: %v", err)
	}
	if !strings.Contains(string(data), "OUT_EDIT") {
		t.Fatalf("\\out file = %q, want edited output", string(data))
	}
	if strings.Contains(out.String(), "OUT_EDIT") {
		t.Fatalf("\\out console leaked edited output: %q", out.String())
	}
}

func TestREPLEditHistoryRedactsCredentials(t *testing.T) {
	cfg, _, _, le := newREPLEditorTestFixture(t)
	le.lines = []string{`\e`}
	calls := 0
	cfg.editor = fakeEditorOptions(t, `db.auth("alice","TopSecret")`, &calls, nil)
	if err := runREPLLoop(le, *cfg); err != nil {
		t.Fatalf("runREPLLoop: %v", err)
	}
	raw := readHistoryFileRaw(t, cfg.store.path)
	if strings.Contains(raw, "TopSecret") {
		t.Fatalf("edited content leaked secret into history: %q", raw)
	}
	if !strings.Contains(raw, `***`) {
		t.Fatalf("edited content not recorded redacted in history: %q", raw)
	}
	for _, h := range le.history {
		if strings.Contains(h, "TopSecret") {
			t.Fatalf("readline history leaked secret: %#v", le.history)
		}
	}
}

func TestREPLEditRejectedInNonInteractiveMode(t *testing.T) {
	cfg, _, errOut, le := newREPLEditorTestFixture(t)
	cfg.interactive = false
	le.lines = []string{`\e`}
	calls := 0
	cfg.editor = fakeEditorOptions(t, `print("nope")`, &calls, nil)
	if err := runREPLLoop(le, *cfg); err != nil {
		t.Fatalf("runREPLLoop: %v", err)
	}
	if calls != 0 {
		t.Fatalf("non-interactive \\e launched editor %d times", calls)
	}
	if !strings.Contains(errOut.String(), "interactive REPL") {
		t.Fatalf("stderr = %q, want interactive-only error", errOut.String())
	}
}

func TestREPLEditRealEditorScriptEndToEnd(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell script editor test uses POSIX sh")
	}
	cfg, out, errOut, le := newREPLEditorTestFixture(t)
	le.lines = []string{`\e`, `quit`}
	tempDir := t.TempDir()
	marker := filepath.Join(t.TempDir(), "marker")
	script := filepath.Join(t.TempDir(), "editor.sh")
	scriptBody := "#!/bin/sh\n" +
		"if [ \"$1\" != \"--wait\" ]; then exit 9; fi\n" +
		"printf '%s\\n' \"$2\" > '" + strings.ReplaceAll(marker, "'", "'\\''") + "'\n" +
		"printf 'TERM=%s\\n' \"$TERM\" >> '" + strings.ReplaceAll(marker, "'", "'\\''") + "'\n" +
		"printf 'print(\"REAL_REPL_EDIT\")\\n' > \"$2\"\n"
	if err := os.WriteFile(script, []byte(scriptBody), 0700); err != nil {
		t.Fatalf("WriteFile editor script: %v", err)
	}
	t.Setenv("VISUAL", "")
	t.Setenv("EDITOR", script+" --wait")
	t.Setenv("TERM", "repl-test-term")
	cfg.editor = &ExternalEditorOptions{TempDir: tempDir}
	if err := runREPLLoop(le, *cfg); err != nil {
		t.Fatalf("runREPLLoop: %v", err)
	}
	if strings.Contains(errOut.String(), "Error:") {
		t.Fatalf("unexpected error: %q", errOut.String())
	}
	if !strings.Contains(out.String(), "REAL_REPL_EDIT") {
		t.Fatalf("real editor content not executed: %q", out.String())
	}
	raw := readHistoryFileRaw(t, cfg.store.path)
	if !strings.Contains(raw, `print("REAL_REPL_EDIT")`) || strings.Contains(raw, `\e`) {
		t.Fatalf("history after real editor = %q", raw)
	}
	markerData, err := os.ReadFile(marker)
	if err != nil {
		t.Fatalf("read marker: %v", err)
	}
	lines := strings.Split(strings.TrimSpace(string(markerData)), "\n")
	if len(lines) != 2 {
		t.Fatalf("marker = %q", string(markerData))
	}
	if filepath.Dir(lines[0]) != tempDir || !strings.HasPrefix(filepath.Base(lines[0]), "mongo-go-edit-") {
		t.Fatalf("real REPL editor temp path = %q", lines[0])
	}
	if lines[1] != "TERM=repl-test-term" {
		t.Fatalf("TERM not inherited: %q", lines[1])
	}
	if _, statErr := os.Stat(lines[0]); !os.IsNotExist(statErr) {
		t.Fatalf("real REPL editor temp file still exists: %v", statErr)
	}
}
