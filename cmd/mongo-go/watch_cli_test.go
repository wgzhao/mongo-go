package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode"

	"github.com/wgzhao/mongo-go/internal/client"
	"github.com/wgzhao/mongo-go/internal/engine"
)

func TestWatchCLIParameterErrorsNonZero(t *testing.T) {
	cases := []struct {
		name string
		eval string
		want []string
	}{
		{
			name: "zero_interval",
			eval: `EXPLAIN SELECT name FROM users; \watch 0 1`,
			want: []string{"Error:", `invalid \watch interval "0"`, "greater than 0"},
		},
		{
			name: "negative_interval",
			eval: `EXPLAIN SELECT name FROM users; \watch -0.5 1`,
			want: []string{"Error:", `invalid \watch interval "-0.5"`},
		},
		{
			name: "non_numeric_interval",
			eval: `EXPLAIN SELECT name FROM users; \watch soon 1`,
			want: []string{"Error:", `invalid \watch interval "soon"`, "number of seconds"},
		},
		{
			name: "zero_count",
			eval: `EXPLAIN SELECT name FROM users; \watch 1 0`,
			want: []string{"Error:", `invalid \watch count "0"`, "positive integer"},
		},
		{
			name: "negative_count",
			eval: `EXPLAIN SELECT name FROM users; \watch 1 -1`,
			want: []string{"Error:", `invalid \watch count "-1"`},
		},
		{
			name: "decimal_count",
			eval: `EXPLAIN SELECT name FROM users; \watch 1 2.5`,
			want: []string{"Error:", `invalid \watch count "2.5"`},
		},
		{
			name: "extra_args",
			eval: `EXPLAIN SELECT name FROM users; \watch 1 2 3`,
			want: []string{"Error:", "too many arguments", "usage: \\watch [interval] [count]"},
		},
		{
			name: "fresh_shell",
			eval: `\watch 1 1`,
			want: []string{"Error:", "no previous executable read-only query"},
		},
		{
			name: "previous_meta_command",
			eval: `EXPLAIN SELECT name FROM users; \format table; \watch 1 1`,
			want: []string{"Error:", "no previous executable read-only query"},
		},
		{
			name: "non_tty_missing_count",
			eval: `EXPLAIN SELECT name FROM users; \watch 0.01`,
			want: []string{"Error:", "explicit count", "non-interactive"},
		},
		{
			name: "previous_explain_write_rejected",
			eval: `EXPLAIN UPDATE users SET a = 1 WHERE _id = 1; \watch 0.01 1`,
			want: []string{"Error:", `\watch 只重放只读查询`},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, eng, _, _, errOut := newShellTestSession(t)
			code, done := evalExprsTo(eng, []string{tc.eval}, errOut)
			if !done || code == 0 {
				t.Fatalf("eval = (code %d, done %v), want non-zero stop; stderr=%q", code, done, errOut.String())
			}
			for _, want := range tc.want {
				if !strings.Contains(errOut.String(), want) {
					t.Fatalf("stderr = %q, missing %q", errOut.String(), want)
				}
			}
		})
	}
}

func TestWatchCLINonTTYCountAndReplay(t *testing.T) {
	const setup = "EXPLAIN SELECT name FROM users"
	const watch = `\watch 0.01 2`

	t.Run("eval", func(t *testing.T) {
		_, eng, _, out, errOut := newShellTestSession(t)
		code, done := evalExprsTo(eng, []string{setup + "; " + watch}, errOut)
		if code != 0 || done {
			t.Fatalf("--eval = (code %d, done %v), stderr=%q", code, done, errOut.String())
		}
		got := out.String()
		if strings.Contains(got, "\x1b[") {
			t.Fatalf("non-TTY --eval watch emitted escapes: %q", got)
		}
		if strings.Count(got, `[watch] interval=0.01s |`) != 2 {
			t.Fatalf("expected two non-TTY headers, got:\n%s", got)
		}
		if strings.Count(got, `db.users.find({}, {"_id":0,"name":1})`) != 3 {
			// one initial EXPLAIN + two watch rounds
			t.Fatalf("expected initial + 2 replayed plans, got:\n%s", got)
		}
		if errOut.Len() != 0 {
			t.Fatalf("unexpected stderr: %q", errOut.String())
		}
	})

	t.Run("script_file", func(t *testing.T) {
		dir := t.TempDir()
		path := filepath.Join(dir, "watch.js")
		if err := os.WriteFile(path, []byte("EXPLAIN SELECT name FROM users;\n\\watch 0.01 1\n"), 0600); err != nil {
			t.Fatalf("WriteFile: %v", err)
		}
		_, eng, _, out, errOut := newShellTestSession(t)
		code, exited := evalFilesTo(eng, []string{path}, errOut)
		if code != 0 || exited {
			t.Fatalf("script = (code %d, exited %v), stderr=%q", code, exited, errOut.String())
		}
		if strings.Count(out.String(), "[watch] interval=0.01s |") != 1 {
			t.Fatalf("script watch output missing header:\n%s", out.String())
		}
	})

	t.Run("script_missing_count_nonzero", func(t *testing.T) {
		dir := t.TempDir()
		path := filepath.Join(dir, "watch-missing-count.js")
		if err := os.WriteFile(path, []byte("EXPLAIN SELECT name FROM users;\n\\watch 0.01\n"), 0600); err != nil {
			t.Fatalf("WriteFile: %v", err)
		}
		_, eng, _, _, errOut := newShellTestSession(t)
		code, exited := evalFilesTo(eng, []string{path}, errOut)
		if !exited || code == 0 {
			t.Fatalf("script missing count = (code %d, exited %v), stderr=%q", code, exited, errOut.String())
		}
		if !strings.Contains(errOut.String(), "explicit count") {
			t.Fatalf("stderr = %q, want explicit count error", errOut.String())
		}
	})

	t.Run("stdin", func(t *testing.T) {
		_, eng, _, out, errOut := newShellTestSession(t)
		input := setup + "\n" + watch + "\n"
		code := evalStdinTo(strings.NewReader(input), eng, errOut)
		if code != 0 {
			t.Fatalf("stdin code = %d, stderr=%q", code, errOut.String())
		}
		if strings.Count(out.String(), "[watch] interval=0.01s |") != 2 {
			t.Fatalf("stdin watch output missing headers:\n%s", out.String())
		}
	})

	t.Run("shell_init_requires_count_and_does_not_enter_repl", func(t *testing.T) {
		sess, eng, opts, _, errOut := newShellTestSession(t, "--shell", "--eval", setup+"; \\watch 0.01")
		replCalled := false
		code := runSessionIO(sess, eng, opts, strings.NewReader(""), errOut, true, false, noopBanner,
			func(*client.Session, *engine.Engine, bool) error {
				replCalled = true
				return nil
			})
		if code == 0 || replCalled {
			t.Fatalf("--shell init missing count = code %d replCalled=%v stderr=%q", code, replCalled, errOut.String())
		}
		if !strings.Contains(errOut.String(), "explicit count") {
			t.Fatalf("stderr = %q, want explicit count error", errOut.String())
		}
	})

	t.Run("readonly_dryrun_yes_allow_readonly_watch", func(t *testing.T) {
		for _, flag := range []string{"--readonly", "--dry-run", "--yes"} {
			t.Run(flag, func(t *testing.T) {
				sess, eng, opts, out, errOut := newShellTestSession(t, flag, "--eval", setup+`; \watch 0.01 1`)
				code := runSessionIO(sess, eng, opts, strings.NewReader(""), errOut, false, false, noopBanner,
					func(*client.Session, *engine.Engine, bool) error {
						t.Fatal("non-interactive --eval must not enter REPL")
						return nil
					})
				if code != 0 {
					t.Fatalf("%s watch code = %d, stderr=%q", flag, code, errOut.String())
				}
				if strings.Count(out.String(), "[watch] interval=0.01s |") != 1 {
					t.Fatalf("%s watch output missing header:\n%s", flag, out.String())
				}
				if errOut.Len() != 0 {
					t.Fatalf("%s unexpected stderr: %q", flag, errOut.String())
				}
			})
		}
	})

	t.Run("shell_init_with_count_succeeds_and_repl_starts_fresh", func(t *testing.T) {
		sess, eng, opts, out, errOut := newShellTestSession(t, "--shell", "--eval", setup+"; \\watch 0.01 1")
		replCalled := false
		code := runSessionIO(sess, eng, opts, strings.NewReader(""), errOut, true, true, noopBanner,
			func(_ *client.Session, e *engine.Engine, _ bool) error {
				replCalled = true
				// Entering the REPL clears the init previous-query record, so
				// the first \watch must be refused until a fresh read-only query runs.
				if _, err := e.Eval(`\watch 0.01 1`); err == nil || !strings.Contains(err.Error(), "no previous executable read-only query") {
					return fmt.Errorf("REPL \\watch should refuse init query, got %v", err)
				}
				if _, err := e.Eval(setup); err != nil {
					return err
				}
				_, err := e.Eval(`\watch 0.01 1`)
				return err
			})
		if code != 0 || !replCalled {
			t.Fatalf("--shell init with count = code %d replCalled=%v stderr=%q", code, replCalled, errOut.String())
		}
		if strings.Count(out.String(), "[watch] interval=0.01s |") < 2 {
			t.Fatalf("expected init + fresh REPL watch headers, got:\n%s", out.String())
		}
		if errOut.Len() != 0 {
			t.Fatalf("unexpected stderr: %q", errOut.String())
		}
	})
}

func TestWatchCLIReadOnlyRestrictionsAndOut(t *testing.T) {
	t.Run("write_previous_rejected_readonly_message", func(t *testing.T) {
		_, eng, _, _, errOut := newShellTestSession(t)
		eng.SetSafetyPolicy(engine.SafetyPolicy{ReadOnly: true})
		// The write is refused by --readonly; a subsequent \watch in the same
		// engine still reports the read-only replay restriction.
		if _, err := eng.Eval(`db.users.insertOne({a: 1})`); err == nil {
			t.Fatal("expected readonly refusal for write")
		}
		_, err := eng.Eval(`\watch 1 1`)
		if err == nil || !strings.Contains(err.Error(), `\watch 只重放只读查询`) {
			t.Fatalf("\\watch after readonly write error = %v", err)
		}
		_ = errOut
	})

	t.Run("aggregate_out_previous_rejected", func(t *testing.T) {
		_, eng, _, _, errOut := newShellTestSession(t)
		eng.SetSafetyPolicy(engine.SafetyPolicy{DryRun: true})
		if _, err := eng.Eval(`db.users.aggregate([{$out: "bak"}])`); err != nil {
			t.Fatalf("dry-run aggregate $out error: %v", err)
		}
		_, err := eng.Eval(`\watch 0.01 1`)
		if err == nil || !strings.Contains(err.Error(), `\watch 只重放只读查询`) {
			t.Fatalf("\\watch after aggregate $out error = %v", err)
		}
		_ = errOut
	})

	t.Run("out_active_rejected", func(t *testing.T) {
		_, eng, _, _, errOut := newShellTestSession(t)
		outPath := filepath.Join(t.TempDir(), "out.txt")
		eval := `EXPLAIN SELECT name FROM users; \out ` + outPath + `; \watch 0.01 1`
		code, done := evalExprsTo(eng, []string{eval}, errOut)
		if !done || code == 0 {
			t.Fatalf("out-active watch = (code %d, done %v), stderr=%q", code, done, errOut.String())
		}
		for _, want := range []string{`\out`, "close", "关闭"} {
			if !strings.Contains(errOut.String(), want) {
				t.Fatalf("stderr = %q, missing %q", errOut.String(), want)
			}
		}
	})
}

func TestWatchHelpAndDocs(t *testing.T) {
	var out strings.Builder
	eng := newTestNoDBEngine(t, &out)
	defer eng.Close()

	if _, err := eng.Eval(`help()`); err != nil {
		t.Fatalf("help(): %v", err)
	}
	for _, want := range []string{`\watch [interval] [count]`, `\watch 只重放只读查询`, `\?`} {
		if !strings.Contains(out.String(), want) {
			t.Fatalf("help() missing %q:\n%s", want, out.String())
		}
	}

	out.Reset()
	if _, err := eng.Eval(`\?`); err != nil {
		t.Fatalf(`\?: %v`, err)
	}
	if !strings.Contains(out.String(), `\watch [interval] [count]`) {
		t.Fatalf("\\? output missing watch help:\n%s", out.String())
	}

	out.Reset()
	if _, err := eng.Eval(`\? watch`); err != nil {
		t.Fatalf(`\? watch: %v`, err)
	}
	if !strings.Contains(out.String(), "Help: watch") || !strings.Contains(out.String(), `\watch 只重放只读查询`) {
		t.Fatalf("\\? watch output wrong:\n%s", out.String())
	}

	out.Reset()
	if _, err := eng.Eval(`help("shell")`); err != nil {
		t.Fatalf(`help("shell"): %v`, err)
	}
	flat := strings.Join(strings.Fields(out.String()), " ")
	for _, want := range []string{
		`\watch [interval] [count]`, "default 2", "decimals", "count is a positive integer",
		`\watch 只重放只读查询`, "explicit count", `\out`, "PAGER", "pager", "[watch]", "JSON",
		"Ctrl-C", "\\limit", "\\timing",
	} {
		if !strings.Contains(flat, want) {
			t.Fatalf("help(\"shell\") missing %q", want)
		}
	}

	root := filepath.Join("..", "..")
	docs := map[string][]string{
		"README.md": {
			`\watch`, "docs/guides/en/watch.md",
		},
		"README_zh.md": {
			`\watch`, "docs/guides/zh/watch.md",
		},
		"docs/guides/en/watch.md": {
			`\watch`, "default `2`", "0.5", "positive integer", "explicit `count`",
			`\watch 只重放只读查询`, "`\\format`", "`\\limit`", "`\\timing`", "`\\out`", "pager", "[watch]", "JSON",
		},
		"docs/guides/zh/watch.md": {
			`\watch`, "默认 `2`", "0.5", "正整数", "显式", "`count`",
			`\watch 只重放只读查询`, "`\\format`", "`\\limit`", "`\\timing`", "`\\out`", "分页", "[watch]", "JSON",
		},
		"CHANGELOG.md": {
			`\watch [interval] [count]`, "default `2`", "explicit `count`", `\watch 只重放只读查询`,
			`\format`, `\limit`, `\timing`, `\out`, "pager", "JSON", "[watch]",
		},
		"docs/mongosh-compat.md": {
			`\watch [interval] [count]`, "只读", "`count`", "`\\out`",
		},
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
		// Documentation must stay free of raw control characters (other than
		// newline, carriage return, and tab).
		for i, r := range text {
			if r == '\n' || r == '\r' || r == '\t' {
				continue
			}
			if unicode.IsControl(r) {
				t.Fatalf("%s contains control character %U at byte %d", name, r, i)
			}
		}
	}

	// Help output itself should not leak raw control characters (ANSI escapes
	// are not used in plain help text).
	out.Reset()
	if _, err := eng.Eval(`help("watch")`); err != nil {
		t.Fatalf(`help("watch"): %v`, err)
	}
	for _, r := range out.String() {
		if r == '\n' || r == '\r' || r == '\t' {
			continue
		}
		if unicode.IsControl(r) {
			t.Fatalf("help(\"watch\") contains raw control character %U", r)
		}
	}
}
