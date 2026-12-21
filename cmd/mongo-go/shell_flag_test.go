package main

import (
	"bytes"
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/wgzhao/mongo-go/internal/client"
	"github.com/wgzhao/mongo-go/internal/config"
	"github.com/wgzhao/mongo-go/internal/engine"
	"github.com/wgzhao/mongo-go/internal/output"
)

func newShellTestSession(t *testing.T, args ...string) (*client.Session, *engine.Engine, *config.Options, *bytes.Buffer, *bytes.Buffer) {
	t.Helper()
	full := append([]string{"--nodb", "--quiet"}, args...)
	opts, _, err := config.Parse(full)
	if err != nil {
		t.Fatalf("config.Parse(%v): %v", full, err)
	}
	sess, err := client.Connect(context.Background(), opts)
	if err != nil {
		t.Fatalf("client.Connect: %v", err)
	}
	var out, errOut bytes.Buffer
	eng := engine.New(sess, output.New(&out, opts.JSON, false))
	eng.SetErrOut(&errOut)
	t.Cleanup(func() {
		_ = eng.Close()
		_ = sess.Close(context.Background())
	})
	return sess, eng, opts, &out, &errOut
}

func noopBanner() {}

func TestShellFlagParsing(t *testing.T) {
	opts, _, err := config.Parse([]string{"--nodb", "--shell", "init.js"})
	if err != nil {
		t.Fatalf("config.Parse: %v", err)
	}
	if !opts.Shell {
		t.Fatal("--shell not set")
	}
	if len(opts.Files) != 1 || opts.Files[0] != "init.js" {
		t.Fatalf("positional init script not in Files: %#v", opts.Files)
	}

	opts, _, err = config.Parse([]string{"--nodb", "--shell", "--eval", "print(1)"})
	if err != nil {
		t.Fatalf("config.Parse eval: %v", err)
	}
	if !opts.Shell || len(opts.Eval) != 1 || opts.Eval[0] != "print(1)" {
		t.Fatalf("unexpected shell/eval parse: shell=%v eval=%#v", opts.Shell, opts.Eval)
	}
}

func TestResolveRunMode(t *testing.T) {
	cases := []struct {
		name          string
		shell         bool
		evalOrFile    bool
		stdinTTY      bool
		wantNonInvert bool
		wantEnterREPL bool
	}{
		{"ordinary_interactive", false, false, true, false, true},
		{"ordinary_script", false, true, true, true, false},
		{"ordinary_pipe", false, false, false, true, false},
		{"shell_no_script_tty", true, false, true, false, true},
		{"shell_script_tty", true, true, true, true, true},
		{"shell_eval_tty", true, true, true, true, true},
		{"shell_no_script_pipe", true, false, false, true, false},
		{"shell_script_pipe", true, true, false, true, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			opts := &config.Options{Shell: tc.shell}
			if tc.evalOrFile {
				opts.Files = []string{"init.js"}
			}
			nonInteractive, enterREPL := resolveRunMode(opts, tc.stdinTTY)
			if nonInteractive != tc.wantNonInvert || enterREPL != tc.wantEnterREPL {
				t.Fatalf("resolveRunMode = (%v,%v), want (%v,%v)", nonInteractive, enterREPL, tc.wantNonInvert, tc.wantEnterREPL)
			}
		})
	}
}

func TestShellInitScriptStatePersistsInREPL(t *testing.T) {
	dir := t.TempDir()
	initPath := filepath.Join(dir, "init.js")
	script := "use shop;\nvar answer = 41;\n\\limit 7;\n\\timing on;\n"
	if err := os.WriteFile(initPath, []byte(script), 0600); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}

	sess, eng, opts, out, errOut := newShellTestSession(t, "--shell", initPath)
	replCalls := 0
	replRun := func(s *client.Session, e *engine.Engine, _ bool) error {
		replCalls++
		if got := s.CurrentDB(); got != "shop" {
			t.Errorf("REPL CurrentDB = %q, want shop", got)
		}
		if got := e.MaxRows(); got != 7 {
			t.Errorf("REPL MaxRows = %d, want 7 (script \\limit must persist)", got)
		}
		if _, err := e.Eval(`print("ANSWER=" + answer)`); err != nil {
			return err
		}
		return nil
	}

	code := runSessionIO(sess, eng, opts, strings.NewReader(""), errOut, true, false, noopBanner, replRun)
	if code != 0 {
		t.Fatalf("runSessionIO code = %d, stderr=%q", code, errOut.String())
	}
	if replCalls != 1 {
		t.Fatalf("REPL calls = %d, want 1", replCalls)
	}
	if !strings.Contains(out.String(), "ANSWER=41") {
		t.Fatalf("REPL did not see script variable; output:\n%s", out.String())
	}
	if !strings.Contains(out.String(), "Time:") {
		t.Fatalf("script \\timing on did not persist into REPL; output:\n%s", out.String())
	}
}

func TestShellInitScriptFailureSkipsREPL(t *testing.T) {
	dir := t.TempDir()
	initPath := filepath.Join(dir, "bad.js")
	if err := os.WriteFile(initPath, []byte("print(\"BEFORE_FAILURE\");\nthrow new Error(\"init boom\");\n"), 0600); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}

	t.Run("file_error_exit1", func(t *testing.T) {
		sess, eng, opts, out, errOut := newShellTestSession(t, "--shell", initPath)
		replCalled := false
		bannerCalled := false
		code := runSessionIO(sess, eng, opts, strings.NewReader(""), errOut, true, false,
			func() { bannerCalled = true },
			func(*client.Session, *engine.Engine, bool) error {
				replCalled = true
				return nil
			})
		if code != 1 {
			t.Fatalf("code = %d, want 1; stderr=%q", code, errOut.String())
		}
		if replCalled {
			t.Fatal("REPL must not run after init script failure")
		}
		if bannerCalled {
			t.Fatal("banner must not print when init script fails before REPL")
		}
		if !strings.Contains(errOut.String(), "Error:") || !strings.Contains(errOut.String(), "init boom") {
			t.Fatalf("stderr missing init error: %q", errOut.String())
		}
		if !strings.Contains(out.String(), "BEFORE_FAILURE") {
			t.Fatalf("script did not execute before failing: %q", out.String())
		}
	})

	t.Run("eval_error_exit1", func(t *testing.T) {
		sess, eng, opts, _, errOut := newShellTestSession(t, "--shell", "--eval", `throw new Error("eval boom")`)
		replCalled := false
		code := runSessionIO(sess, eng, opts, strings.NewReader(""), errOut, true, false, noopBanner,
			func(*client.Session, *engine.Engine, bool) error {
				replCalled = true
				return nil
			})
		if code != 1 || replCalled {
			t.Fatalf("code=%d replCalled=%v, want code 1 and no REPL; stderr=%q", code, replCalled, errOut.String())
		}
		if !strings.Contains(errOut.String(), "eval boom") {
			t.Fatalf("stderr missing eval error: %q", errOut.String())
		}
	})

	t.Run("safety_refusal_exit3", func(t *testing.T) {
		sess, eng, opts, _, errOut := newShellTestSession(t, "--shell", "--readonly", "--eval", `db.users.insertOne({a:1})`)
		replCalled := false
		code := runSessionIO(sess, eng, opts, strings.NewReader(""), errOut, true, false, noopBanner,
			func(*client.Session, *engine.Engine, bool) error {
				replCalled = true
				return nil
			})
		if code != 3 || replCalled {
			t.Fatalf("code=%d replCalled=%v, want code 3 and no REPL; stderr=%q", code, replCalled, errOut.String())
		}
		if !strings.Contains(errOut.String(), "write blocked by --readonly") {
			t.Fatalf("stderr = %q", errOut.String())
		}
	})

	t.Run("quit_in_init_skips_repl", func(t *testing.T) {
		quitPath := filepath.Join(dir, "quit.js")
		if err := os.WriteFile(quitPath, []byte("quit(3);\n"), 0600); err != nil {
			t.Fatalf("WriteFile: %v", err)
		}
		sess, eng, opts, _, errOut := newShellTestSession(t, "--shell", quitPath)
		replCalled := false
		code := runSessionIO(sess, eng, opts, strings.NewReader(""), errOut, true, false, noopBanner,
			func(*client.Session, *engine.Engine, bool) error {
				replCalled = true
				return nil
			})
		if code != 3 || replCalled {
			t.Fatalf("code=%d replCalled=%v, want code 3 and no REPL; stderr=%q", code, replCalled, errOut.String())
		}
	})
}

func TestShellWithEvalEntersREPLWithSameContext(t *testing.T) {
	sess, eng, opts, out, errOut := newShellTestSession(t, "--shell", "--eval", `use invoice; var threshold = 9;`)
	replCalled := false
	code := runSessionIO(sess, eng, opts, strings.NewReader(""), errOut, true, false, noopBanner,
		func(s *client.Session, e *engine.Engine, _ bool) error {
			replCalled = true
			if got := s.CurrentDB(); got != "invoice" {
				t.Errorf("REPL CurrentDB = %q, want invoice", got)
			}
			_, err := e.Eval(`print("THRESHOLD=" + threshold)`)
			return err
		})
	if code != 0 || !replCalled {
		t.Fatalf("code=%d replCalled=%v, stderr=%q", code, replCalled, errOut.String())
	}
	if !strings.Contains(out.String(), "THRESHOLD=9") {
		t.Fatalf("REPL did not see eval context; output:\n%s", out.String())
	}
}

func TestShellWithoutScriptMatchesOrdinaryInteractive(t *testing.T) {
	for _, tc := range []struct {
		name  string
		shell bool
	}{
		{"shell_flag", true},
		{"ordinary", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			args := []string{}
			if tc.shell {
				args = append(args, "--shell")
			}
			sess, eng, opts, out, errOut := newShellTestSession(t, args...)
			replCalls := 0
			code := runSessionIO(sess, eng, opts, strings.NewReader(""), errOut, true, false, noopBanner,
				func(s *client.Session, e *engine.Engine, _ bool) error {
					replCalls++
					if got := s.CurrentDB(); got != "test" {
						t.Errorf("CurrentDB = %q, want test", got)
					}
					if got := e.MaxRows(); got != engine.DefaultInteractiveMaxRows {
						t.Errorf("MaxRows = %d, want %d", got, engine.DefaultInteractiveMaxRows)
					}
					return nil
				})
			if code != 0 || replCalls != 1 {
				t.Fatalf("code=%d replCalls=%d, want 0 and 1; stderr=%q", code, replCalls, errOut.String())
			}
			if out.Len() != 0 {
				t.Fatalf("--shell without scripts should have no output side effects before REPL: %q", out.String())
			}
		})
	}
}

func TestShellNonTTYDoesNotHang(t *testing.T) {
	t.Run("no_script_reads_stdin_and_exits", func(t *testing.T) {
		sess, eng, opts, out, errOut := newShellTestSession(t, "--shell")
		replCalled := false
		done := make(chan int, 1)
		go func() {
			done <- runSessionIO(sess, eng, opts, strings.NewReader("print('STDIN_OK')\n"), errOut, false, false, noopBanner,
				func(*client.Session, *engine.Engine, bool) error {
					replCalled = true
					return nil
				})
		}()
		select {
		case code := <-done:
			if code != 0 {
				t.Fatalf("code = %d, stderr=%q", code, errOut.String())
			}
		case <-time.After(2 * time.Second):
			t.Fatal("--shell with non-TTY stdin hung waiting for input")
		}
		if replCalled {
			t.Fatal("REPL must not run on non-TTY stdin")
		}
		if !strings.Contains(out.String(), "STDIN_OK") {
			t.Fatalf("stdin was not evaluated; output=%q", out.String())
		}
	})

	t.Run("script_runs_then_exits_without_waiting_for_open_stdin", func(t *testing.T) {
		dir := t.TempDir()
		initPath := filepath.Join(dir, "init.js")
		if err := os.WriteFile(initPath, []byte("print('INIT_OK');\n"), 0600); err != nil {
			t.Fatalf("WriteFile: %v", err)
		}
		sess, eng, opts, out, errOut := newShellTestSession(t, "--shell", initPath)
		pr, pw := io.Pipe()
		defer pw.Close()
		replCalled := false
		done := make(chan int, 1)
		go func() {
			done <- runSessionIO(sess, eng, opts, pr, errOut, false, false, noopBanner,
				func(*client.Session, *engine.Engine, bool) error {
					replCalled = true
					return nil
				})
		}()
		select {
		case code := <-done:
			if code != 0 {
				t.Fatalf("code = %d, stderr=%q", code, errOut.String())
			}
		case <-time.After(2 * time.Second):
			t.Fatal("--shell with script and non-TTY stdin hung")
		}
		if replCalled {
			t.Fatal("REPL must not run on non-TTY stdin")
		}
		if !strings.Contains(out.String(), "INIT_OK") {
			t.Fatalf("init script did not run; output=%q", out.String())
		}
	})
}

func TestShellInitScriptVariablesAvailableForCompletion(t *testing.T) {
	dir := t.TempDir()
	initPath := filepath.Join(dir, "init.js")
	if err := os.WriteFile(initPath, []byte("let alpha = 1; const beta = 2; var gamma = 3; function delta() {}"), 0600); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	sess, eng, opts, _, errOut := newShellTestSession(t, "--shell", initPath)
	var vars []string
	code := runSessionIO(sess, eng, opts, strings.NewReader(""), errOut, true, false, noopBanner,
		func(_ *client.Session, e *engine.Engine, _ bool) error {
			vars = e.CompletionJSVariables()
			return nil
		})
	if code != 0 {
		t.Fatalf("runSessionIO code = %d, stderr=%q", code, errOut.String())
	}
	set := make(map[string]bool, len(vars))
	for _, v := range vars {
		set[v] = true
	}
	for _, want := range []string{"alpha", "beta", "gamma", "delta"} {
		if !set[want] {
			t.Fatalf("--shell init.js CompletionJSVariables() = %v missing %q", vars, want)
		}
	}
}
