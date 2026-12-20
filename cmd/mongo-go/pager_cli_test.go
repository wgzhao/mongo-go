package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/wgzhao/mongo-go/internal/client"
	"github.com/wgzhao/mongo-go/internal/engine"
)

func TestInitScriptMaxRowsBehavior(t *testing.T) {
	t.Run("ordinary_init_script_is_unlimited", func(t *testing.T) {
		dir := t.TempDir()
		initPath := filepath.Join(dir, "init.js")
		if err := os.WriteFile(initPath, []byte("\\limit;\n"), 0600); err != nil {
			t.Fatalf("WriteFile: %v", err)
		}
		sess, eng, opts, out, errOut := newShellTestSession(t, initPath)
		code := runSessionIO(sess, eng, opts, strings.NewReader(""), errOut, true, false, noopBanner,
			func(*client.Session, *engine.Engine, bool) error {
				t.Fatal("ordinary init script must not enter the REPL")
				return nil
			})
		if code != 0 {
			t.Fatalf("code=%d stderr=%q", code, errOut.String())
		}
		if eng.MaxRows() != 0 {
			t.Fatalf("ordinary init script MaxRows = %d, want unlimited (0)", eng.MaxRows())
		}
		if !strings.Contains(out.String(), "SQL default row limit: unlimited (0)") {
			t.Fatalf("init script did not observe unlimited default: %q", out.String())
		}
	})

	t.Run("shell_init_unlimited_then_repl_default_1000", func(t *testing.T) {
		dir := t.TempDir()
		initPath := filepath.Join(dir, "init.js")
		if err := os.WriteFile(initPath, []byte("\\limit;\n"), 0600); err != nil {
			t.Fatalf("WriteFile: %v", err)
		}
		sess, eng, opts, out, errOut := newShellTestSession(t, "--shell", initPath)
		replCalls := 0
		code := runSessionIO(sess, eng, opts, strings.NewReader(""), errOut, true, false, noopBanner,
			func(*client.Session, *engine.Engine, bool) error {
				replCalls++
				return nil
			})
		if code != 0 || replCalls != 1 {
			t.Fatalf("code=%d replCalls=%d stderr=%q", code, replCalls, errOut.String())
		}
		if !strings.Contains(out.String(), "SQL default row limit: unlimited (0)") {
			t.Fatalf("init phase should run with unlimited default, output=%q", out.String())
		}
		if eng.MaxRows() != engine.DefaultInteractiveMaxRows {
			t.Fatalf("REPL MaxRows = %d, want %d", eng.MaxRows(), engine.DefaultInteractiveMaxRows)
		}
	})

	t.Run("script_limit_is_preserved_in_repl", func(t *testing.T) {
		dir := t.TempDir()
		initPath := filepath.Join(dir, "init.js")
		if err := os.WriteFile(initPath, []byte("\\limit 7;\n"), 0600); err != nil {
			t.Fatalf("WriteFile: %v", err)
		}
		sess, eng, opts, _, errOut := newShellTestSession(t, "--shell", initPath)
		replCalls := 0
		code := runSessionIO(sess, eng, opts, strings.NewReader(""), errOut, true, false, noopBanner,
			func(*client.Session, *engine.Engine, bool) error {
				replCalls++
				if got := eng.MaxRows(); got != 7 {
					t.Errorf("REPL MaxRows = %d, want 7 (script \\limit must persist)", got)
				}
				if !eng.MaxRowsExplicit() {
					t.Errorf("REPL MaxRowsExplicit = false, want true")
				}
				return nil
			})
		if code != 0 || replCalls != 1 {
			t.Fatalf("code=%d replCalls=%d stderr=%q", code, replCalls, errOut.String())
		}
		if eng.MaxRows() != 7 {
			t.Fatalf("final MaxRows = %d, want 7", eng.MaxRows())
		}
	})
}

func TestHelpDocsMentionPager(t *testing.T) {
	var out strings.Builder
	eng := newTestNoDBEngine(t, &out)
	defer eng.Close()
	if _, err := eng.Eval(`help()`); err != nil {
		t.Fatalf("help(): %v", err)
	}
	if !strings.Contains(out.String(), `\pset`) || !strings.Contains(out.String(), "\\pset pager") {
		t.Fatalf("help() missing \\pset pager documentation:\n%s", out.String())
	}
	out.Reset()
	if _, err := eng.Eval(`help("pset")`); err != nil {
		t.Fatalf("help(\"pset\"): %v", err)
	}
	for _, want := range []string{"\\pset pager on", "\\pset pager off", "\\pset pager less -S", "PAGER"} {
		if !strings.Contains(out.String(), want) {
			t.Fatalf("help(\"pset\") missing %q:\n%s", want, out.String())
		}
	}
}
