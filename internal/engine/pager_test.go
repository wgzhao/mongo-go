package engine

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"go.mongodb.org/mongo-driver/v2/bson"

	"github.com/wgzhao/mongo-go/internal/client"
	"github.com/wgzhao/mongo-go/internal/config"
	"github.com/wgzhao/mongo-go/internal/output"
)

func newPagerTestEngine(t *testing.T, env map[string]string, tty bool) (*Engine, *client.Session, *bytes.Buffer, *bytes.Buffer) {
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
	eng := New(sess, output.New(&out, "", false))
	eng.SetErrOut(&errOut)
	lookup := func(key string) (string, bool) {
		v, ok := env[key]
		return v, ok
	}
	eng.SetPager(output.NewPager(lookup, tty))
	t.Cleanup(func() {
		_ = eng.Close()
		_ = sess.Close(context.Background())
	})
	return eng, sess, &out, &errOut
}

func longPrintCommand() string {
	return `for (let i = 0; i < 10; i++) print("line-" + i)`
}

func TestPagerEnvRespectsArgsAndPreservesREPLStateAfterQuit(t *testing.T) {
	eng, _, out, _ := newPagerTestEngine(t, map[string]string{"PAGER": "less -S"}, true)
	eng.SetInteractive(true)

	p := eng.Pager()
	p.SetSize(5, 80)
	var calls []string
	p.SetRunner(func(command string, data []byte, stdout, stderr io.Writer) error {
		calls = append(calls, command)
		// Simulate less displaying output and the user pressing q; no state
		// should be lost when the pager returns.
		_, _ = stdout.Write(data)
		return nil
	})

	if _, err := eng.Eval(`var answer = 41; use shop; \format json; \limit 7`); err != nil {
		t.Fatalf("setup eval: %v", err)
	}
	out.Reset()

	if _, err := eng.Eval(longPrintCommand()); err != nil {
		t.Fatalf("long eval: %v", err)
	}
	if len(calls) != 1 || calls[0] != "less -S" {
		t.Fatalf("pager calls = %#v, want one call with %q", calls, "less -S")
	}
	if !strings.Contains(out.String(), "line-9") {
		t.Fatalf("pager output did not receive long output: %q", out.String())
	}

	out.Reset()
	if _, err := eng.Eval(`print("ANSWER=" + answer + " DB=" + db.getName())`); err != nil {
		t.Fatalf("post-pager eval: %v", err)
	}
	if !strings.Contains(out.String(), "ANSWER=41 DB=shop") {
		t.Fatalf("REPL state lost after pager quit: %q", out.String())
	}
	if eng.sqlFormat != "json" {
		t.Fatalf("format setting lost after pager: %q", eng.sqlFormat)
	}
	if eng.MaxRows() != 7 || !eng.MaxRowsExplicit() {
		t.Fatalf("limit setting lost after pager: rows=%d explicit=%v", eng.MaxRows(), eng.MaxRowsExplicit())
	}
}

func TestPagerPsetCommandForms(t *testing.T) {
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

	// Status view forms.
	if _, err := eng.Eval(`\pset pager`); err != nil {
		t.Fatalf("\\pset pager: %v", err)
	}
	if !strings.Contains(out.String(), "Pager: on (command: less -S)") {
		t.Fatalf("unexpected status: %q", out.String())
	}
	out.Reset()
	if _, err := eng.Eval(`\pset`); err != nil {
		t.Fatalf("\\pset: %v", err)
	}
	if !strings.Contains(out.String(), "Pager: on (command: less -S)") {
		t.Fatalf("unexpected \\pset status: %q", out.String())
	}

	// Off disables paging and outputs directly.
	if _, err := eng.Eval(`\pset pager off`); err != nil {
		t.Fatalf("\\pset pager off: %v", err)
	}
	if !strings.Contains(out.String(), "off") {
		t.Fatalf("off status not reported: %q", out.String())
	}
	out.Reset()
	if _, err := eng.Eval(longPrintCommand()); err != nil {
		t.Fatalf("eval while pager off: %v", err)
	}
	if len(calls) != 0 {
		t.Fatalf("pager called while off: %#v", calls)
	}
	if !strings.Contains(out.String(), "line-0") || !strings.Contains(out.String(), "line-9") {
		t.Fatalf("direct output while pager off missing data: %q", out.String())
	}

	// On re-enables; custom command with arguments is preserved.
	out.Reset()
	if _, err := eng.Eval(`\pset pager on`); err != nil {
		t.Fatalf("\\pset pager on: %v", err)
	}
	if !strings.Contains(out.String(), "on (command: less -S)") {
		t.Fatalf("on status: %q", out.String())
	}
	if _, err := eng.Eval(`\pset pager mypager -X`); err != nil {
		t.Fatalf("\\pset pager command: %v", err)
	}
	if !strings.Contains(out.String(), "command: mypager -X") {
		t.Fatalf("custom command status: %q", out.String())
	}
	calls = nil
	if _, err := eng.Eval(longPrintCommand()); err != nil {
		t.Fatalf("eval custom pager: %v", err)
	}
	if len(calls) != 1 || calls[0] != "mypager -X" {
		t.Fatalf("custom command calls = %#v", calls)
	}

	// always pages even short output.
	if _, err := eng.Eval(`\pset pager always`); err != nil {
		t.Fatalf("\\pset pager always: %v", err)
	}
	calls = nil
	if _, err := eng.Eval(`print("tiny")`); err != nil {
		t.Fatalf("short eval always: %v", err)
	}
	if len(calls) != 1 || calls[0] != "mypager -X" {
		t.Fatalf("always should page short output, calls=%#v", calls)
	}

	// Invalid parameter/command errors are reported.
	if _, err := eng.Eval(`\pset bogus`); err == nil {
		t.Fatal("expected error for unsupported \\pset parameter")
	}
}

func TestPagerDisabledOnNonTTYAndNonInteractive(t *testing.T) {
	t.Run("non_tty_even_when_explicitly_on", func(t *testing.T) {
		eng, _, out, _ := newPagerTestEngine(t, map[string]string{"PAGER": "less -S"}, false)
		eng.SetInteractive(true)
		p := eng.Pager()
		p.SetSize(2, 20)
		called := false
		p.SetRunner(func(string, []byte, io.Writer, io.Writer) error {
			called = true
			return nil
		})
		if _, err := eng.Eval(`\pset pager on`); err != nil {
			t.Fatalf("\\pset pager on: %v", err)
		}
		out.Reset()
		if _, err := eng.Eval(longPrintCommand()); err != nil {
			t.Fatalf("eval: %v", err)
		}
		if called {
			t.Fatal("pager invoked on non-TTY output")
		}
		if !strings.Contains(out.String(), "line-9") {
			t.Fatalf("non-TTY output missing data: %q", out.String())
		}
	})

	t.Run("non_interactive_engine", func(t *testing.T) {
		eng, _, out, _ := newPagerTestEngine(t, map[string]string{"PAGER": "less -S"}, true)
		eng.SetInteractive(false)
		p := eng.Pager()
		p.SetSize(2, 20)
		called := false
		p.SetRunner(func(string, []byte, io.Writer, io.Writer) error {
			called = true
			return nil
		})
		if _, err := eng.Eval(longPrintCommand()); err != nil {
			t.Fatalf("eval: %v", err)
		}
		if called {
			t.Fatal("pager invoked in non-interactive mode")
		}
		if !strings.Contains(out.String(), "line-9") {
			t.Fatalf("non-interactive output missing data: %q", out.String())
		}
	})

	t.Run("empty_env_and_off_disable", func(t *testing.T) {
		for _, tc := range []struct {
			name string
			env  map[string]string
			cmd  string
		}{
			{"empty_pager", map[string]string{"PAGER": ""}, ""},
			{"pset_off", map[string]string{"PAGER": "less -S"}, `\pset pager off`},
		} {
			t.Run(tc.name, func(t *testing.T) {
				eng, _, out, _ := newPagerTestEngine(t, tc.env, true)
				eng.SetInteractive(true)
				p := eng.Pager()
				p.SetSize(2, 20)
				called := false
				p.SetRunner(func(string, []byte, io.Writer, io.Writer) error {
					called = true
					return nil
				})
				if tc.cmd != "" {
					if _, err := eng.Eval(tc.cmd); err != nil {
						t.Fatalf("eval %q: %v", tc.cmd, err)
					}
					out.Reset()
				}
				if _, err := eng.Eval(longPrintCommand()); err != nil {
					t.Fatalf("eval: %v", err)
				}
				if called {
					t.Fatal("pager should be disabled")
				}
				if !strings.Contains(out.String(), "line-9") {
					t.Fatalf("direct output missing data: %q", out.String())
				}
			})
		}
	})
}

func TestPagerOutExportIsPureDataAndUnpaged(t *testing.T) {
	eng, _, out, _ := newPagerTestEngine(t, map[string]string{"PAGER": "less -S"}, true)
	eng.SetInteractive(true)
	p := eng.Pager()
	p.SetSize(2, 20)
	var calls []string
	p.SetRunner(func(command string, data []byte, stdout, stderr io.Writer) error {
		calls = append(calls, command)
		_, _ = stdout.Write(data)
		return nil
	})

	path := filepath.Join(t.TempDir(), "export.txt")
	if _, err := eng.Eval(`\out ` + path); err != nil {
		t.Fatalf("\\out: %v", err)
	}
	out.Reset()
	if _, err := eng.Eval(longPrintCommand()); err != nil {
		t.Fatalf("export eval: %v", err)
	}
	if len(calls) != 0 {
		t.Fatalf("pager must not run for \\out export: %#v", calls)
	}
	if out.Len() != 0 {
		t.Fatalf("console output leaked during \\out: %q", out.String())
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("ReadFile: %v", err)
	}
	got := string(data)
	want := "line-0\nline-1\nline-2\nline-3\nline-4\nline-5\nline-6\nline-7\nline-8\nline-9\n"
	if got != want {
		t.Fatalf("\\out file not pure data:\n got=%q\nwant=%q", got, want)
	}
	if strings.ContainsAny(got, "\x1b") {
		t.Fatalf("\\out file contains escape/control characters: %q", got)
	}

	if _, err := eng.Eval(`\out`); err != nil {
		t.Fatalf("restore \\out: %v", err)
	}
	out.Reset()
	if _, err := eng.Eval(longPrintCommand()); err != nil {
		t.Fatalf("post-export eval: %v", err)
	}
	if len(calls) != 1 {
		t.Fatalf("pager should resume after \\out closes, calls=%#v", calls)
	}
}

func TestPagerFailureFallsBackDirectWithoutLosingData(t *testing.T) {
	eng, _, out, _ := newPagerTestEngine(t, map[string]string{"PAGER": "missing-pager -S"}, true)
	eng.SetInteractive(true)
	p := eng.Pager()
	p.SetSize(2, 20)
	p.SetRunner(func(string, []byte, io.Writer, io.Writer) error {
		return errors.New("pager start failed")
	})

	if _, err := eng.Eval(longPrintCommand()); err != nil {
		t.Fatalf("eval with failing pager returned error: %v", err)
	}
	for _, line := range []string{"line-0", "line-5", "line-9"} {
		if !strings.Contains(out.String(), line) {
			t.Fatalf("fallback output missing %q: %q", line, out.String())
		}
	}
	// Shell remains usable after fallback.
	out.Reset()
	if _, err := eng.Eval(`print("AFTER_FALLBACK")`); err != nil {
		t.Fatalf("post-fallback eval: %v", err)
	}
	if !strings.Contains(out.String(), "AFTER_FALLBACK") {
		t.Fatalf("shell unusable after pager failure: %q", out.String())
	}
}

func TestPagerHelpTopicsDocumentPsetAndShell(t *testing.T) {
	eng, _, out, _ := newPagerTestEngine(t, nil, false)
	if _, err := eng.Eval(`help("pset")`); err != nil {
		t.Fatalf("help pset: %v", err)
	}
	got := out.String()
	for _, want := range []string{"\\pset pager", "\\pset pager on", "\\pset pager off", "\\pset pager less -S", "PAGER"} {
		if !strings.Contains(got, want) {
			t.Fatalf("help(\"pset\") missing %q:\n%s", want, got)
		}
	}
	out.Reset()
	if _, err := eng.Eval(`help("shell")`); err != nil {
		t.Fatalf("help shell: %v", err)
	}
	got = out.String()
	if !strings.Contains(got, "pset") || !strings.Contains(got, "maxRows=1000") {
		t.Fatalf("help(\"shell\") missing pager/maxRows guidance:\n%s", got)
	}
}

func TestPagerCaptureAcrossFormats(t *testing.T) {
	eng, _, out, _ := newPagerTestEngine(t, map[string]string{"PAGER": "less -S"}, true)
	eng.SetInteractive(true)
	p := eng.Pager()
	var calls []string
	p.SetRunner(func(command string, data []byte, stdout, stderr io.Writer) error {
		calls = append(calls, command)
		_, _ = stdout.Write(data)
		return nil
	})

	shortDocs := []bson.D{{{Key: "a", Value: 1}}}
	longDocs := make([]bson.D, 0, 10)
	for i := 0; i < 10; i++ {
		longDocs = append(longDocs, bson.D{{Key: "a", Value: i}})
	}

	for _, format := range []string{"json", "csv", "tsv", "markdown", "vertical", "table"} {
		t.Run(format, func(t *testing.T) {
			eng.sqlFormat = format

			// Short output should not launch a pager in any format.
			p.SetSize(20, 80)
			calls = nil
			out.Reset()
			scope := eng.beginPagerCapture()
			if err := eng.renderStaticTable(shortDocs, []string{"a"}, "", nil); err != nil {
				t.Fatalf("short render: %v", err)
			}
			scope.finish(eng)
			if len(calls) != 0 {
				t.Fatalf("short %s output should not page, calls=%#v", format, calls)
			}
			if out.Len() == 0 {
				t.Fatalf("short %s output was swallowed", format)
			}

			// Long output should be captured and sent to the pager.
			p.SetSize(3, 80)
			calls = nil
			out.Reset()
			scope = eng.beginPagerCapture()
			if err := eng.renderStaticTable(longDocs, []string{"a"}, "", nil); err != nil {
				t.Fatalf("long render: %v", err)
			}
			scope.finish(eng)
			if len(calls) != 1 || calls[0] != "less -S" {
				t.Fatalf("long %s output calls = %#v, want pager", format, calls)
			}
			if !strings.Contains(out.String(), "9") {
				t.Fatalf("long %s pager output missing data: %q", format, out.String())
			}
		})
	}
}

func TestPagerDefaultCommandWithColorOutputUsesRendererFlag(t *testing.T) {
	opts, _, err := config.Parse([]string{"--nodb"})
	if err != nil {
		t.Fatalf("config.Parse: %v", err)
	}
	sess, err := client.Connect(context.Background(), opts)
	if err != nil {
		t.Fatalf("client.Connect: %v", err)
	}
	var out, errOut bytes.Buffer
	eng := New(sess, output.New(&out, "", true))
	t.Cleanup(func() {
		_ = eng.Close()
		_ = sess.Close(context.Background())
	})
	eng.SetErrOut(&errOut)
	eng.SetPager(output.NewPager(func(string) (string, bool) { return "", false }, true))
	eng.SetInteractive(true)
	p := eng.Pager()
	p.SetSize(2, 80)
	var gotCmd string
	var gotData []byte
	p.SetRunner(func(command string, data []byte, stdout, stderr io.Writer) error {
		gotCmd = command
		gotData = append([]byte(nil), data...)
		_, _ = stdout.Write(data)
		return nil
	})

	if _, err := eng.Eval(`for (let i = 0; i < 5; i++) printjson({a: i, b: "color-value"})`); err != nil {
		t.Fatalf("colored eval: %v", err)
	}
	if gotCmd != output.DefaultPagerCommand {
		t.Fatalf("default pager command = %q, want %q", gotCmd, output.DefaultPagerCommand)
	}
	args, err := output.SplitPagerCommand(gotCmd)
	if err != nil || len(args) == 0 || args[0] != "less" {
		t.Fatalf("default pager command = %q (args=%v err=%v), want less", gotCmd, args, err)
	}
	hasColorFlag := false
	for _, arg := range args[1:] {
		if strings.HasPrefix(arg, "-") && strings.ContainsRune(arg, 'R') {
			hasColorFlag = true
		}
	}
	if !hasColorFlag {
		t.Fatalf("default pager command %q must preserve ANSI colors (-R)", gotCmd)
	}
	if !strings.Contains(string(gotData), "\x1b[") {
		t.Fatalf("expected ANSI color escapes in paged colored output, got %q", string(gotData))
	}
}

func TestPagerPsetDefaultRestoresDisabledFromEmptyPager(t *testing.T) {
	eng, _, out, _ := newPagerTestEngine(t, map[string]string{"PAGER": ""}, true)
	eng.SetInteractive(true)
	p := eng.Pager()
	p.SetSize(2, 20)
	called := false
	p.SetRunner(func(string, []byte, io.Writer, io.Writer) error {
		called = true
		return nil
	})
	if _, err := eng.Eval(`\pset pager on`); err != nil {
		t.Fatalf("pset pager on: %v", err)
	}
	out.Reset()
	if _, err := eng.Eval(`\pset pager default`); err != nil {
		t.Fatalf("pset pager default: %v", err)
	}
	if !strings.Contains(out.String(), "off (command: "+output.DefaultPagerCommand+")") {
		t.Fatalf("default status after PAGER=\"\" = %q", out.String())
	}
	out.Reset()
	if _, err := eng.Eval(longPrintCommand()); err != nil {
		t.Fatalf("eval after default: %v", err)
	}
	if called {
		t.Fatal("pager should stay disabled after pset pager default when PAGER was empty")
	}
	if !strings.Contains(out.String(), "line-9") {
		t.Fatalf("direct output missing data: %q", out.String())
	}
}
