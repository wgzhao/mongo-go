package main

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/wgzhao/mongo-go/internal/client"
	"github.com/wgzhao/mongo-go/internal/config"
	"github.com/wgzhao/mongo-go/internal/engine"
	"github.com/wgzhao/mongo-go/internal/output"
)

func newHintsFixture(t *testing.T, args ...string) (*client.Session, *engine.Engine, *config.Options, *bytes.Buffer, *bytes.Buffer) {
	t.Helper()
	full := append([]string{"--nodb"}, args...)
	opts, _, err := config.Parse(full)
	if err != nil {
		t.Fatalf("config.Parse(%v): %v", full, err)
	}
	sess, err := client.Connect(context.Background(), opts)
	if err != nil {
		t.Fatalf("client.Connect: %v", err)
	}
	var out, errOut bytes.Buffer
	eng := engine.New(sess, output.New(&out, "", false))
	eng.SetErrOut(&errOut)
	t.Cleanup(func() {
		_ = eng.Close()
		_ = sess.Close(context.Background())
	})
	return sess, eng, opts, &out, &errOut
}

func TestFirstRunHintsShownOnceThenHintsCommandRepeats(t *testing.T) {
	statePath := filepath.Join(t.TempDir(), "cfg", "mongo-go", "seen-hints")

	runOnce := func(args []string, stdinTTY bool, repl func(*engine.Engine)) (int, string, string) {
		sess, eng, opts, out, errOut := newHintsFixture(t, args...)
		startup := startupHints{Enabled: true, StatePath: statePath, Out: out}
		code := runSessionIOWithHints(sess, eng, opts, strings.NewReader(""), errOut, stdinTTY, false,
			func() { fmt.Fprintln(out, "BANNER") },
			func(*client.Session, *engine.Engine, bool) error {
				if repl != nil {
					repl(eng)
				}
				return nil
			}, startup)
		return code, out.String(), errOut.String()
	}

	code, first, errText := runOnce(nil, true, nil)
	if code != 0 || errText != "" {
		t.Fatalf("first run code=%d stderr=%q", code, errText)
	}
	for _, want := range []string{
		"BANNER", "Next steps", `\?`, `\connect <uri>`,
		"SELECT * FROM users LIMIT 5;", "EXPLAIN ANALYZE SELECT",
		`\watch`, "Tab", `\e`, `\history`, `\hints`,
	} {
		if !strings.Contains(first, want) {
			t.Fatalf("first-run output missing %q:\n%s", want, first)
		}
	}
	if strings.Count(first, "Next steps") != 1 {
		t.Fatalf("first run should show hints exactly once:\n%s", first)
	}
	if strings.Index(first, "BANNER") > strings.Index(first, "Next steps") {
		t.Fatalf("hints must appear after banner:\n%s", first)
	}
	if strings.Contains(first, "\x1b") {
		t.Fatalf("hints contain ANSI escapes: %q", first)
	}
	info, err := os.Stat(statePath)
	if err != nil {
		t.Fatalf("state file not created: %v", err)
	}
	if got := info.Mode().Perm(); got != 0600 {
		t.Fatalf("state file perms = %04o, want 0600", got)
	}
	dirInfo, err := os.Stat(filepath.Dir(statePath))
	if err != nil {
		t.Fatalf("state dir stat: %v", err)
	}
	if got := dirInfo.Mode().Perm(); got != 0700 {
		t.Fatalf("state dir perms = %04o, want 0700", got)
	}

	// Second startup does not show automatic hints.
	code, second, errText := runOnce(nil, true, nil)
	if code != 0 || errText != "" {
		t.Fatalf("second run code=%d stderr=%q", code, errText)
	}
	if strings.Contains(second, "Next steps") {
		t.Fatalf("second run repeated first-run hints:\n%s", second)
	}

	// \hints can be invoked repeatedly any time.
	code, third, errText := runOnce(nil, true, func(e *engine.Engine) {
		if _, err := e.Eval(`\hints`); err != nil {
			t.Errorf("\\hints: %v", err)
		}
		if _, err := e.Eval(`\hints`); err != nil {
			t.Errorf("\\hints second: %v", err)
		}
	})
	if code != 0 || errText != "" {
		t.Fatalf("third run code=%d stderr=%q", code, errText)
	}
	if strings.Count(third, "Next steps") != 2 {
		t.Fatalf("\\hints should repeat twice, got:\n%s", third)
	}
}

func TestFirstRunHintsSuppressedScenariosDoNotConsumeState(t *testing.T) {
	initPath := filepath.Join(t.TempDir(), "init.js")
	if err := os.WriteFile(initPath, []byte("print(\"INIT\");\n"), 0600); err != nil {
		t.Fatalf("WriteFile init: %v", err)
	}

	cases := []struct {
		name      string
		args      []string
		stdinTTY  bool
		replCalls *int
	}{
		{"quiet", []string{"--quiet"}, true, new(int)},
		{"non_tty", nil, false, new(int)},
		{"script_file", []string{initPath}, true, new(int)},
		{"eval", []string{"--eval", "print(1)"}, true, new(int)},
		{"shell_init_non_tty", []string{"--shell", initPath}, false, new(int)},
		{"normal_script_no_tty", []string{initPath}, false, new(int)},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			statePath := filepath.Join(t.TempDir(), "cfg", "mongo-go", "seen-hints")
			sess, eng, opts, out, errOut := newHintsFixture(t, tc.args...)
			startup := startupHints{Enabled: true, StatePath: statePath, Out: out}
			code := runSessionIOWithHints(sess, eng, opts, strings.NewReader(""), errOut, tc.stdinTTY, false,
				func() { fmt.Fprintln(out, "BANNER") },
				func(*client.Session, *engine.Engine, bool) error {
					*tc.replCalls++
					return nil
				}, startup)
			if code != 0 {
				t.Fatalf("code=%d stderr=%q", code, errOut.String())
			}
			if strings.Contains(out.String(), "Next steps") {
				t.Fatalf("suppressed scenario printed hints:\n%s", out.String())
			}
			if _, err := os.Stat(statePath); !os.IsNotExist(err) {
				t.Fatalf("suppressed scenario consumed first-run state: err=%v", err)
			}
		})
	}
}

func TestShellInitTTYEntersREPLAndShowsFirstRunHints(t *testing.T) {
	initPath := filepath.Join(t.TempDir(), "init.js")
	if err := os.WriteFile(initPath, []byte("print(\"INIT\");\n"), 0600); err != nil {
		t.Fatalf("WriteFile init: %v", err)
	}
	statePath := filepath.Join(t.TempDir(), "cfg", "mongo-go", "seen-hints")
	sess, eng, opts, out, errOut := newHintsFixture(t, "--shell", initPath)
	replCalls := 0
	code := runSessionIOWithHints(sess, eng, opts, strings.NewReader(""), errOut, true, false,
		func() { fmt.Fprintln(out, "BANNER") },
		func(*client.Session, *engine.Engine, bool) error {
			replCalls++
			return nil
		}, startupHints{Enabled: true, StatePath: statePath, Out: out})
	if code != 0 || replCalls != 1 {
		t.Fatalf("code=%d replCalls=%d stderr=%q", code, replCalls, errOut.String())
	}
	text := out.String()
	if strings.Count(text, "Next steps") != 1 {
		t.Fatalf("--shell init + REPL should show hints once:\n%s", text)
	}
	if !(strings.Index(text, "INIT") < strings.Index(text, "BANNER") &&
		strings.Index(text, "BANNER") < strings.Index(text, "Next steps")) {
		t.Fatalf("expected init then banner then hints order:\n%s", text)
	}
	if _, err := os.Stat(statePath); err != nil {
		t.Fatalf("state file not created on --shell REPL entry: %v", err)
	}
}

func TestFirstRunHintsWriteFailureShowsSilently(t *testing.T) {
	dir := t.TempDir()
	blocker := filepath.Join(dir, "blocker")
	if err := os.WriteFile(blocker, []byte("x"), 0600); err != nil {
		t.Fatalf("WriteFile blocker: %v", err)
	}
	statePath := filepath.Join(blocker, "mongo-go", "seen-hints")
	sess, eng, opts, out, errOut := newHintsFixture(t)
	replCalls := 0
	code := runSessionIOWithHints(sess, eng, opts, strings.NewReader(""), errOut, true, false, noopBanner,
		func(*client.Session, *engine.Engine, bool) error {
			replCalls++
			return nil
		}, startupHints{Enabled: true, StatePath: statePath, Out: out})
	if code != 0 || replCalls != 1 {
		t.Fatalf("code=%d replCalls=%d stderr=%q", code, replCalls, errOut.String())
	}
	if !strings.Contains(out.String(), "Next steps") {
		t.Fatalf("write failure should still show hints:\n%s", out.String())
	}
	if errOut.Len() != 0 {
		t.Fatalf("write failure must be silent, stderr=%q", errOut.String())
	}
}

func TestFirstRunHintsNoDBAndNoRepeatOnRuntimeCommands(t *testing.T) {
	statePath := filepath.Join(t.TempDir(), "cfg", "mongo-go", "seen-hints")
	sess, eng, opts, out, errOut := newHintsFixture(t)
	code := runSessionIOWithHints(sess, eng, opts, strings.NewReader(""), errOut, true, false, noopBanner,
		func(*client.Session, *engine.Engine, bool) error {
			for _, expr := range []string{
				`\connect`,
				`use other`,
				`EXPLAIN SELECT * FROM users LIMIT 5;`,
				`\watch 0.01 1`,
			} {
				if _, err := eng.Eval(expr); err != nil {
					return err
				}
			}
			return nil
		}, startupHints{Enabled: true, StatePath: statePath, Out: out})
	if code != 0 {
		t.Fatalf("code=%d stderr=%q", code, errOut.String())
	}
	text := out.String()
	if !strings.Contains(text, `\connect <uri>`) {
		t.Fatalf("--nodb first-run hints missing \\connect <uri>:\n%s", text)
	}
	if strings.Count(text, "Next steps") != 1 {
		t.Fatalf("runtime commands repeated hints:\n%s", text)
	}
}

func TestFirstRunHintsRespectReadonlyDryRunAndNoColor(t *testing.T) {
	for _, args := range [][]string{
		{"--readonly", "--no-color"},
		{"--dry-run", "--no-color"},
	} {
		statePath := filepath.Join(t.TempDir(), "cfg", "mongo-go", "seen-hints")
		sess, eng, opts, out, errOut := newHintsFixture(t, args...)
		code := runSessionIOWithHints(sess, eng, opts, strings.NewReader(""), errOut, true, false, noopBanner,
			func(*client.Session, *engine.Engine, bool) error { return nil },
			startupHints{Enabled: true, StatePath: statePath, Out: out})
		if code != 0 {
			t.Fatalf("args=%v code=%d stderr=%q", args, code, errOut.String())
		}
		text := out.String()
		if !strings.Contains(text, "Next steps") {
			t.Fatalf("args=%v did not show hints:\n%s", args, text)
		}
		if strings.Contains(text, "\x1b") {
			t.Fatalf("args=%v hints contain ANSI escapes: %q", args, text)
		}
	}
}

func TestFirstRunHintsDocumentationAndControlChars(t *testing.T) {
	root := filepath.Join("..", "..")
	docs := map[string][]string{
		"README.md":    {"First-run hints", "\\hints", "--quiet", "seen-hints"},
		"README_zh.md": {"首次连接提示", "\\hints", "--quiet", "seen-hints"},
		"CHANGELOG.md": {"First-run hints", "\\hints", "--quiet"},
	}
	for name, wants := range docs {
		b, err := os.ReadFile(filepath.Join(root, name))
		if err != nil {
			t.Fatalf("read %s: %v", name, err)
		}
		text := string(b)
		for _, want := range wants {
			if !strings.Contains(text, want) {
				t.Fatalf("%s missing %q", name, want)
			}
		}
		checkNoControlChars(t, name, text)
	}

	helpText, helpErr, code := runHistoryProcess(t, "", os.Environ(), "--help")
	if code != 0 {
		t.Fatalf("--help code=%d stderr=%q", code, helpErr)
	}
	helpText += helpErr
	for _, want := range []string{"First-run hints", "\\hints", "--quiet", "seen-hints", "os.UserConfigDir"} {
		if !strings.Contains(helpText, want) {
			t.Fatalf("--help missing %q", want)
		}
	}
	checkNoControlChars(t, "--help", helpText)
}
