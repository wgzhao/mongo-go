package main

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
	"github.com/wgzhao/mongo-go/internal/engine"
	"github.com/wgzhao/mongo-go/internal/output"
)

func newCLIEngine(t *testing.T, extraArgs []string, out, errOut io.Writer) *engine.Engine {
	t.Helper()
	args := append([]string{"--nodb"}, extraArgs...)
	opts, _, err := config.Parse(args)
	if err != nil {
		t.Fatalf("config.Parse(%v): %v", args, err)
	}
	sess, err := client.Connect(context.Background(), opts)
	if err != nil {
		t.Fatalf("client.Connect: %v", err)
	}
	eng := engine.New(sess, output.New(out, opts.JSON, false))
	eng.SetErrOut(errOut)
	eng.SetSafetyPolicy(engine.SafetyPolicy{
		ReadOnly: opts.ReadOnly,
		DryRun:   opts.DryRun,
		Yes:      opts.Yes,
	})
	t.Cleanup(func() { _ = eng.Close() })
	return eng
}

func TestWriteGuardCLIEvalExitCodesAndStreams(t *testing.T) {
	t.Run("readonly_write_exit3", func(t *testing.T) {
		var out, errOut bytes.Buffer
		eng := newCLIEngine(t, []string{"--readonly"}, &out, &errOut)
		code, done := evalExprsTo(eng, []string{`db.users.insertOne({a:1})`}, &errOut)
		if code != 3 || !done {
			t.Fatalf("got code=%d done=%v, want (3,true); stderr=%q", code, done, errOut.String())
		}
		if out.Len() != 0 {
			t.Fatalf("stdout should be empty, got %q", out.String())
		}
		if !strings.Contains(errOut.String(), "Error: write blocked by --readonly") {
			t.Fatalf("stderr = %q", errOut.String())
		}
		if strings.Contains(errOut.String(), "GoError") || strings.Contains(errOut.String(), "github.com/") {
			t.Fatalf("stderr contains raw goja error: %q", errOut.String())
		}
	})

	t.Run("readonly_unknown_command_exit3", func(t *testing.T) {
		var out, errOut bytes.Buffer
		eng := newCLIEngine(t, []string{"--readonly"}, &out, &errOut)
		code, done := evalExprsTo(eng, []string{`db.runCommand({mystery: 1})`}, &errOut)
		if code != 3 || !done {
			t.Fatalf("got code=%d done=%v, want (3,true)", code, done)
		}
		if !strings.Contains(errOut.String(), "write blocked by --readonly") {
			t.Fatalf("stderr = %q", errOut.String())
		}
	})

	t.Run("readonly_beats_yes_and_dryrun", func(t *testing.T) {
		var out, errOut bytes.Buffer
		eng := newCLIEngine(t, []string{"--readonly", "--dry-run", "--yes"}, &out, &errOut)
		code, done := evalExprsTo(eng, []string{`db.users.insertOne({a:1})`}, &errOut)
		if code != 3 || !done {
			t.Fatalf("got code=%d done=%v, want (3,true)", code, done)
		}
		es := errOut.String()
		if !strings.Contains(es, "write blocked by --readonly") {
			t.Fatalf("stderr = %q", es)
		}
		if strings.Contains(es, "[dry-run]") || strings.Contains(es, "DRY-RUN:") {
			t.Fatalf("--readonly must not print dry-run previews: %q", es)
		}
		if eng.DryRunPreviewed() {
			t.Fatal("dry-run must not be marked previewed under --readonly")
		}
	})

	t.Run("dryrun_write_preview_exit4", func(t *testing.T) {
		var out, errOut bytes.Buffer
		eng := newCLIEngine(t, []string{"--dry-run"}, &out, &errOut)
		code, done := evalExprsTo(eng, []string{`db.users.insertOne({a:1})`}, &errOut)
		if code != 0 || done {
			t.Fatalf("got code=%d done=%v, want (0,false); stderr=%q", code, done, errOut.String())
		}
		if got := eng.FinalExitCode(); got != 4 {
			t.Fatalf("FinalExitCode = %d, want 4", got)
		}
		es := errOut.String()
		if !strings.Contains(es, "[dry-run] NOT EXECUTED: db.test.users.insertOne(") || !strings.Contains(es, "DRY-RUN: nothing executed") {
			t.Fatalf("stderr = %q", es)
		}
		if out.Len() != 0 {
			t.Fatalf("stdout should be empty, got %q", out.String())
		}
	})

	t.Run("dryrun_with_yes_still_previews", func(t *testing.T) {
		var out, errOut bytes.Buffer
		eng := newCLIEngine(t, []string{"--dry-run", "--yes"}, &out, &errOut)
		code, done := evalExprsTo(eng, []string{`db.users.deleteMany({})`}, &errOut)
		if code != 0 || done {
			t.Fatalf("got code=%d done=%v, want (0,false); stderr=%q", code, done, errOut.String())
		}
		if got := eng.FinalExitCode(); got != 4 {
			t.Fatalf("FinalExitCode = %d, want 4", got)
		}
		if !strings.Contains(errOut.String(), "[dry-run] NOT EXECUTED:") {
			t.Fatalf("stderr = %q", errOut.String())
		}
		if strings.Contains(errOut.String(), "not connected") {
			t.Fatalf("dry-run must not attempt execution: %q", errOut.String())
		}
	})

	t.Run("dryrun_read_only_exit0", func(t *testing.T) {
		var out, errOut bytes.Buffer
		eng := newCLIEngine(t, []string{"--dry-run"}, &out, &errOut)
		code, done := evalExprsTo(eng, []string{`EXPLAIN SELECT * FROM users`}, &errOut)
		if code != 0 || done {
			t.Fatalf("got code=%d done=%v, want (0,false); stderr=%q", code, done, errOut.String())
		}
		if got := eng.FinalExitCode(); got != 0 {
			t.Fatalf("FinalExitCode = %d, want 0", got)
		}
		if errOut.Len() != 0 {
			t.Fatalf("stderr should be empty, got %q", errOut.String())
		}
		if !strings.Contains(out.String(), "db.users.find(") {
			t.Fatalf("stdout = %q", out.String())
		}
	})

	t.Run("dryrun_mixed_read_write_exit4_stdout_pure", func(t *testing.T) {
		var out, errOut bytes.Buffer
		eng := newCLIEngine(t, []string{"--dry-run"}, &out, &errOut)
		code, done := evalExprsTo(eng, []string{
			`db.users.insertOne({a:1})`,
			`EXPLAIN SELECT * FROM users WHERE age > 1`,
		}, &errOut)
		if code != 0 || done {
			t.Fatalf("got code=%d done=%v, want (0,false); stderr=%q", code, done, errOut.String())
		}
		if got := eng.FinalExitCode(); got != 4 {
			t.Fatalf("FinalExitCode = %d, want 4", got)
		}
		if !strings.Contains(out.String(), `db.users.find({"age":{"$gt":1}}`) {
			t.Fatalf("stdout missing read output: %q", out.String())
		}
		if strings.Contains(out.String(), "[dry-run]") || strings.Contains(out.String(), "DRY-RUN") {
			t.Fatalf("dry-run text leaked to stdout: %q", out.String())
		}
		if !strings.Contains(errOut.String(), "[dry-run] NOT EXECUTED:") {
			t.Fatalf("stderr missing preview: %q", errOut.String())
		}
	})

	t.Run("dryrun_unknown_command_exit3", func(t *testing.T) {
		var out, errOut bytes.Buffer
		eng := newCLIEngine(t, []string{"--dry-run"}, &out, &errOut)
		code, done := evalExprsTo(eng, []string{`db.runCommand({mystery: 1})`}, &errOut)
		if code != 3 || !done {
			t.Fatalf("got code=%d done=%v, want (3,true); stderr=%q", code, done, errOut.String())
		}
		if !strings.Contains(errOut.String(), "command not allowed under --dry-run") {
			t.Fatalf("stderr = %q", errOut.String())
		}
		if out.Len() != 0 {
			t.Fatalf("stdout should be empty, got %q", out.String())
		}
	})

	t.Run("non_repl_destructive_without_yes_exit3", func(t *testing.T) {
		for _, expr := range []string{`db.users.drop()`, `DELETE FROM users`, `UPDATE users SET age = 1`} {
			var out, errOut bytes.Buffer
			eng := newCLIEngine(t, nil, &out, &errOut)
			code, done := evalExprsTo(eng, []string{expr}, &errOut)
			if code != 3 || !done {
				t.Fatalf("%q: got code=%d done=%v, want (3,true); stderr=%q", expr, code, done, errOut.String())
			}
			if !strings.Contains(errOut.String(), "--yes") || !strings.Contains(errOut.String(), "--dry-run") {
				t.Fatalf("%q: stderr = %q", expr, errOut.String())
			}
			if out.Len() != 0 {
				t.Fatalf("%q: stdout should be empty, got %q", expr, out.String())
			}
		}
	})

	t.Run("non_repl_destructive_with_yes_proceeds", func(t *testing.T) {
		var out, errOut bytes.Buffer
		eng := newCLIEngine(t, []string{"--yes"}, &out, &errOut)
		code, done := evalExprsTo(eng, []string{`db.users.drop()`}, &errOut)
		if code != 1 || !done {
			t.Fatalf("got code=%d done=%v, want runtime error (1,true); stderr=%q", code, done, errOut.String())
		}
		if !strings.Contains(errOut.String(), "not connected") {
			t.Fatalf("expected guard to allow execution then hit --nodb error, stderr=%q", errOut.String())
		}
	})

	t.Run("short_yes_flag", func(t *testing.T) {
		var out, errOut bytes.Buffer
		eng := newCLIEngine(t, []string{"-y"}, &out, &errOut)
		code, done := evalExprsTo(eng, []string{`DELETE FROM users`}, &errOut)
		if code != 1 || !done {
			t.Fatalf("-y: got code=%d done=%v, want (1,true); stderr=%q", code, done, errOut.String())
		}
	})

	t.Run("multi_eval_aborts_on_refusal", func(t *testing.T) {
		var out, errOut bytes.Buffer
		eng := newCLIEngine(t, []string{"--readonly"}, &out, &errOut)
		code, done := evalExprsTo(eng, []string{`print("BEFORE")`, `db.users.insertOne({a:1})`, `print("AFTER")`}, &errOut)
		if code != 3 || !done {
			t.Fatalf("got code=%d done=%v, want (3,true)", code, done)
		}
		if strings.Contains(out.String(), "AFTER") {
			t.Fatalf("execution must abort at refusal, stdout=%q", out.String())
		}
		if !strings.Contains(out.String(), "BEFORE") {
			t.Fatalf("earlier statements should not be rolled back, stdout=%q", out.String())
		}
	})
}

func TestWriteGuardCLIStdinAndFiles(t *testing.T) {
	t.Run("stdin_non_repl_readonly", func(t *testing.T) {
		var out, errOut bytes.Buffer
		eng := newCLIEngine(t, []string{"--readonly"}, &out, &errOut)
		input := "db.users.insertOne({a:1})\nprint(\"AFTER\")\n"
		if code := evalStdinTo(strings.NewReader(input), eng, &errOut); code != 3 {
			t.Fatalf("stdin readonly exit = %d, want 3; stderr=%q", code, errOut.String())
		}
		if out.Len() != 0 {
			t.Fatalf("stdout=%q, want empty (aborted)", out.String())
		}
		if !strings.Contains(errOut.String(), "write blocked by --readonly") {
			t.Fatalf("stderr=%q", errOut.String())
		}
	})

	t.Run("stdin_non_repl_destructive_without_yes", func(t *testing.T) {
		var out, errOut bytes.Buffer
		eng := newCLIEngine(t, nil, &out, &errOut)
		input := "db.users.drop()\nprint(\"AFTER\")\n"
		if code := evalStdinTo(strings.NewReader(input), eng, &errOut); code != 3 {
			t.Fatalf("stdin destructive exit = %d, want 3; stderr=%q", code, errOut.String())
		}
		if strings.Contains(out.String(), "AFTER") {
			t.Fatalf("stdout=%q, want aborted before AFTER", out.String())
		}
		if !strings.Contains(errOut.String(), "--yes") {
			t.Fatalf("stderr=%q", errOut.String())
		}
	})

	t.Run("stdin_dryrun_preview_exit4", func(t *testing.T) {
		var out, errOut bytes.Buffer
		eng := newCLIEngine(t, []string{"--dry-run"}, &out, &errOut)
		input := "db.users.insertOne({a:1})\nprint(\"AFTER\")\n"
		if code := evalStdinTo(strings.NewReader(input), eng, &errOut); code != 4 {
			t.Fatalf("stdin dry-run exit = %d, want 4; stderr=%q", code, errOut.String())
		}
		if !strings.Contains(out.String(), "AFTER") {
			t.Fatalf("stdin dry-run should continue after preview, stdout=%q", out.String())
		}
		if !strings.Contains(errOut.String(), "[dry-run] NOT EXECUTED:") || !strings.Contains(errOut.String(), "DRY-RUN: nothing executed") {
			t.Fatalf("stderr=%q", errOut.String())
		}
	})

	t.Run("file_dryrun_js_and_sql", func(t *testing.T) {
		dir := t.TempDir()
		jsPath := filepath.Join(dir, "w.js")
		if err := os.WriteFile(jsPath, []byte("db.users.insertOne({a:1});\n"), 0600); err != nil {
			t.Fatal(err)
		}
		sqlPath := filepath.Join(dir, "w.sql")
		if err := os.WriteFile(sqlPath, []byte("UPDATE users SET age = 1;\n"), 0600); err != nil {
			t.Fatal(err)
		}
		for _, path := range []string{jsPath, sqlPath} {
			var out, errOut bytes.Buffer
			eng := newCLIEngine(t, []string{"--dry-run"}, &out, &errOut)
			code, done := evalFilesTo(eng, []string{path}, &errOut)
			if done || code != 4 {
				t.Fatalf("%s: evalFilesTo = (%d,%v), want (4,false); stderr=%q", path, code, done, errOut.String())
			}
			if !strings.Contains(errOut.String(), "[dry-run] NOT EXECUTED:") {
				t.Fatalf("%s: stderr=%q", path, errOut.String())
			}
			if out.Len() != 0 {
				t.Fatalf("%s: stdout=%q, want empty", path, out.String())
			}
		}
	})

	t.Run("file_readonly_refusal_exit3", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "w.js")
		if err := os.WriteFile(path, []byte("db.users.insertOne({a:1});\n"), 0600); err != nil {
			t.Fatal(err)
		}
		var out, errOut bytes.Buffer
		eng := newCLIEngine(t, []string{"--readonly"}, &out, &errOut)
		code, done := evalFilesTo(eng, []string{path}, &errOut)
		if code != 3 || !done {
			t.Fatalf("evalFilesTo = (%d,%v), want (3,true); stderr=%q", code, done, errOut.String())
		}
		if !strings.Contains(errOut.String(), "write blocked by --readonly") {
			t.Fatalf("stderr=%q", errOut.String())
		}
	})
}

func TestWriteGuardCLIMapReduceOutForms(t *testing.T) {
	writeExprs := []string{
		`db.runCommand({mapReduce:"c", map:"", reduce:"", out:"inline"})`,
		`db.c.mapReduce("function(){emit(1,1)}", "function(k,v){return 1}", {out:"inline"})`,
		`db.runCommand({mapReduce:"c", map:"", reduce:"", out:{inline:0}})`,
		`db.c.mapReduce("function(){emit(1,1)}", "function(k,v){return 1}", {out:{inline:0}})`,
	}
	for _, expr := range writeExprs {
		t.Run("readonly:"+expr, func(t *testing.T) {
			var out, errOut bytes.Buffer
			eng := newCLIEngine(t, []string{"--readonly"}, &out, &errOut)
			code, done := evalExprsTo(eng, []string{expr}, &errOut)
			if code != 3 || !done {
				t.Fatalf("got (%d,%v), want (3,true); stderr=%q", code, done, errOut.String())
			}
			if !strings.Contains(errOut.String(), "write blocked by --readonly") {
				t.Fatalf("stderr=%q", errOut.String())
			}
			if out.Len() != 0 {
				t.Fatalf("stdout=%q, want empty", out.String())
			}
		})
		t.Run("dryrun:"+expr, func(t *testing.T) {
			var out, errOut bytes.Buffer
			eng := newCLIEngine(t, []string{"--dry-run"}, &out, &errOut)
			code, done := evalExprsTo(eng, []string{expr}, &errOut)
			if code != 0 || done {
				t.Fatalf("got (%d,%v), want (0,false); stderr=%q", code, done, errOut.String())
			}
			if got := eng.FinalExitCode(); got != 4 {
				t.Fatalf("FinalExitCode = %d, want 4; stderr=%q", got, errOut.String())
			}
			if !strings.Contains(errOut.String(), "[dry-run] NOT EXECUTED:") {
				t.Fatalf("stderr=%q", errOut.String())
			}
		})
	}

	// Document form {inline: 1} is read-only and passes the guard in both modes.
	readExprs := []string{
		`db.runCommand({mapReduce:"c", map:"", reduce:"", out:{inline:1}})`,
		`db.c.mapReduce("function(){emit(1,1)}", "function(k,v){return 1}", {out:{inline:1}})`,
	}
	for _, expr := range readExprs {
		for _, flag := range []string{"--readonly", "--dry-run"} {
			var out, errOut bytes.Buffer
			eng := newCLIEngine(t, []string{flag}, &out, &errOut)
			code, done := evalExprsTo(eng, []string{expr}, &errOut)
			// Passed the guard; in --nodb mode the read then fails at connection check.
			if code != 1 || !done {
				t.Fatalf("%s %q: got (%d,%v), want not-connected (1,true); stderr=%q", flag, expr, code, done, errOut.String())
			}
			if !strings.Contains(errOut.String(), "not connected") {
				t.Fatalf("%s %q: stderr=%q", flag, expr, errOut.String())
			}
			if strings.Contains(errOut.String(), "write blocked by --readonly") || strings.Contains(errOut.String(), "[dry-run] NOT EXECUTED:") {
				t.Fatalf("%s %q: inline read must not be blocked/previewed; stderr=%q", flag, expr, errOut.String())
			}
		}
	}
}

func TestWriteGuardCLITryCatchExitCodes(t *testing.T) {
	cases := []struct {
		name     string
		flags    []string
		expr     string
		wantCode int
		wantOut  string
	}{
		{
			name:     "readonly_caught_exit3",
			flags:    []string{"--readonly"},
			expr:     `try{db.users.drop()}catch(e){print("caught")}`,
			wantCode: 3,
			wantOut:  "caught",
		},
		{
			name:     "non_repl_destructive_caught_exit3",
			flags:    nil,
			expr:     `try{db.users.deleteMany({})}catch(e){print("caught")}`,
			wantCode: 3,
			wantOut:  "caught",
		},
		{
			name:     "dryrun_preview_caught_exit4",
			flags:    []string{"--dry-run"},
			expr:     `try{db.users.drop()}catch(e){}`,
			wantCode: 4,
		},
		{
			name:     "dryrun_unknown_caught_exit3",
			flags:    []string{"--dry-run"},
			expr:     `try{db.runCommand({customUnknown:1})}catch(e){}`,
			wantCode: 3,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var out, errOut bytes.Buffer
			eng := newCLIEngine(t, tc.flags, &out, &errOut)
			code, done := evalExprsTo(eng, []string{tc.expr}, &errOut)
			if done {
				t.Fatalf("caught SecurityError should not end with an uncaught error: code=%d stderr=%q", code, errOut.String())
			}
			if final := eng.FinalExitCode(); final != tc.wantCode {
				t.Fatalf("FinalExitCode = %d, want %d; stderr=%q", final, tc.wantCode, errOut.String())
			}
			if tc.wantOut != "" && !strings.Contains(out.String(), tc.wantOut) {
				t.Fatalf("stdout = %q, want %q", out.String(), tc.wantOut)
			}
		})
	}
}

func TestWriteGuardCLIDryRunAggregateCursorCompat(t *testing.T) {
	var out, errOut bytes.Buffer
	eng := newCLIEngine(t, []string{"--dry-run"}, &out, &errOut)
	expr := `db.users.aggregate([{$out:"bak"}]).toArray()`
	code, done := evalExprsTo(eng, []string{expr}, &errOut)
	if done {
		t.Fatalf("aggregate $out toArray under --dry-run returned uncaught error: code=%d stderr=%q", code, errOut.String())
	}
	if final := eng.FinalExitCode(); final != 4 {
		t.Fatalf("FinalExitCode = %d, want 4; stderr=%q", final, errOut.String())
	}
	if out.Len() != 0 {
		t.Fatalf("stdout must stay empty, got %q", out.String())
	}
	if !strings.Contains(errOut.String(), "[dry-run] NOT EXECUTED:") {
		t.Fatalf("stderr missing preview: %q", errOut.String())
	}

	var out2, errOut2 bytes.Buffer
	eng2 := newCLIEngine(t, []string{"--dry-run"}, &out2, &errOut2)
	script := `var res = db.users.aggregate([{$merge:"bak"}]);
print(res.acknowledged === false && res.dryRun === true);
print(res.toArray().length);
print(res.hasNext());`
	if _, err := eng2.Eval(script); err != nil {
		t.Fatalf("script threw: %v", err)
	}
	if got := strings.TrimSpace(out2.String()); got != "true\n0\nfalse" {
		t.Fatalf("stdout = %q", got)
	}
	if final := eng2.FinalExitCode(); final != 4 {
		t.Fatalf("FinalExitCode = %d, want 4", final)
	}
}
