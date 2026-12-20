package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/wgzhao/mongo-go/internal/client"
	"github.com/wgzhao/mongo-go/internal/engine"
)

const compatMarkerExpr = `var doc = EJSON.parse(EJSON.stringify({ _id: new ObjectId("507f1f77bcf86cd799439011"), big: NumberLong("9007199254740993"), dec: Decimal128("2.50") })); print("MARK=" + ObjectId.isValid(doc._id) + "|" + ObjectId.isValid("507f1f77bcf86cd79943901") + "|" + doc._id.toString() + "|" + doc.big.toString() + "|" + doc.dec.toString() + "|" + db.getMongo().getDB("shop").getName());`

const compatMarkerWant = "MARK=true|false|507f1f77bcf86cd799439011|9007199254740993|2.50|shop"

func TestMongoshCompatFourEntrypointsConsistency(t *testing.T) {
	t.Run("eval", func(t *testing.T) {
		_, eng, _, out, errOut := newShellTestSession(t)
		code, done := evalExprsTo(eng, []string{compatMarkerExpr}, errOut)
		if code != 0 || done {
			t.Fatalf("--eval = (code %d, done %v), stderr=%q", code, done, errOut.String())
		}
		if !strings.Contains(out.String(), compatMarkerWant) || errOut.Len() != 0 {
			t.Fatalf("--eval output=%q stderr=%q", out.String(), errOut.String())
		}
	})

	t.Run("script_file", func(t *testing.T) {
		_, eng, _, out, errOut := newShellTestSession(t)
		path := filepath.Join(t.TempDir(), "compat.js")
		if err := os.WriteFile(path, []byte(compatMarkerExpr+"\n"), 0600); err != nil {
			t.Fatalf("WriteFile: %v", err)
		}
		code, exited := evalFilesTo(eng, []string{path}, errOut)
		if code != 0 || exited {
			t.Fatalf("script file = (code %d, exited %v), stderr=%q", code, exited, errOut.String())
		}
		if !strings.Contains(out.String(), compatMarkerWant) || errOut.Len() != 0 {
			t.Fatalf("script file output=%q stderr=%q", out.String(), errOut.String())
		}
	})

	t.Run("stdin", func(t *testing.T) {
		_, eng, _, out, errOut := newShellTestSession(t)
		code := evalStdinTo(strings.NewReader(compatMarkerExpr+"\n"), eng, errOut)
		if code != 0 {
			t.Fatalf("stdin code = %d, stderr=%q", code, errOut.String())
		}
		if !strings.Contains(out.String(), compatMarkerWant) || errOut.Len() != 0 {
			t.Fatalf("stdin output=%q stderr=%q", out.String(), errOut.String())
		}
	})

	t.Run("repl_eval", func(t *testing.T) {
		_, eng, _, out, errOut := newShellTestSession(t)
		exit, err := eng.Eval(compatMarkerExpr)
		if err != nil || exit {
			t.Fatalf("REPL Eval = (exit %v, err %v), stderr=%q", exit, err, errOut.String())
		}
		if !strings.Contains(out.String(), compatMarkerWant) || errOut.Len() != 0 {
			t.Fatalf("REPL output=%q stderr=%q", out.String(), errOut.String())
		}
	})

	t.Run("shell_init_then_repl", func(t *testing.T) {
		sess, eng, opts, out, errOut := newShellTestSession(t, "--shell", "--eval", compatMarkerExpr)
		replCalled := false
		code := runSessionIO(sess, eng, opts, strings.NewReader(""), errOut, true, false, noopBanner,
			func(_ *client.Session, e *engine.Engine, _ bool) error {
				replCalled = true
				_, err := e.Eval(`print("REPL=" + ObjectId.isValid(new ObjectId()) + "|" + EJSON.stringify(EJSON.parse('{"$oid":"507f1f77bcf86cd799439011"}')))`)
				return err
			})
		if code != 0 || !replCalled {
			t.Fatalf("--shell code=%d replCalled=%v stderr=%q", code, replCalled, errOut.String())
		}
		if !strings.Contains(out.String(), compatMarkerWant) ||
			!strings.Contains(out.String(), `REPL=true|{"$oid":"507f1f77bcf86cd799439011"}`) {
			t.Fatalf("--shell output=%q stderr=%q", out.String(), errOut.String())
		}
		if errOut.Len() != 0 {
			t.Fatalf("--shell stderr=%q", errOut.String())
		}
	})
}

func TestUnsupportedFeatureHintsStderrAndNonZero(t *testing.T) {
	const expr = `sh.addShard("rs0/host:27017")`
	check := func(t *testing.T, code int, out, errOut string) {
		t.Helper()
		if code != 1 {
			t.Fatalf("exit code = %d, want 1; stderr=%q", code, errOut)
		}
		if out != "" {
			t.Fatalf("stdout must stay clean, got %q", out)
		}
		for _, want := range []string{
			"Error:", "sh.addShard", "not supported yet", "暂不支持",
			"docs/mongosh-compat.md", "sharding administration is not available",
		} {
			if !strings.Contains(errOut, want) {
				t.Fatalf("stderr = %q, want substring %q", errOut, want)
			}
		}
		for _, bad := range []string{"ReferenceError", "undefined", " at <eval>:", "github.com/"} {
			if strings.Contains(errOut, bad) {
				t.Fatalf("stderr leaked %q: %q", bad, errOut)
			}
		}
	}

	t.Run("eval", func(t *testing.T) {
		_, eng, _, out, errOut := newShellTestSession(t)
		code, done := evalExprsTo(eng, []string{expr}, errOut)
		if !done {
			t.Fatal("expected eval to stop on error")
		}
		check(t, code, out.String(), errOut.String())
	})

	t.Run("script_file", func(t *testing.T) {
		_, eng, _, out, errOut := newShellTestSession(t)
		path := filepath.Join(t.TempDir(), "unsupported.js")
		if err := os.WriteFile(path, []byte(expr+"\n"), 0600); err != nil {
			t.Fatalf("WriteFile: %v", err)
		}
		code, exited := evalFilesTo(eng, []string{path}, errOut)
		if !exited {
			t.Fatal("expected script to fail")
		}
		check(t, code, out.String(), errOut.String())
	})

	t.Run("stdin", func(t *testing.T) {
		_, eng, _, out, errOut := newShellTestSession(t)
		code := evalStdinTo(strings.NewReader(expr+"\n"), eng, errOut)
		check(t, code, out.String(), errOut.String())
	})

	t.Run("shell_init", func(t *testing.T) {
		sess, eng, opts, out, errOut := newShellTestSession(t, "--shell", "--eval", expr)
		replCalled := false
		code := runSessionIO(sess, eng, opts, strings.NewReader(""), errOut, true, false, noopBanner,
			func(*client.Session, *engine.Engine, bool) error {
				replCalled = true
				return nil
			})
		if replCalled {
			t.Fatal("REPL must not run after failed --shell init")
		}
		check(t, code, out.String(), errOut.String())
	})
}

func TestMongoshCompatHelpAndDocsLinks(t *testing.T) {
	var out bytes.Buffer
	eng := newTestNoDBEngine(t, &out)
	defer eng.Close()
	if _, err := eng.Eval(`help()`); err != nil {
		t.Fatalf("help(): %v", err)
	}
	for _, want := range []string{"ObjectId.isValid", "db.getMongo()", "getDBNames", "EJSON.stringify/parse", "docs/mongosh-compat.md"} {
		if !strings.Contains(out.String(), want) {
			t.Fatalf("help() missing %q:\n%s", want, out.String())
		}
	}
	out.Reset()
	if _, err := eng.Eval(`help("shell")`); err != nil {
		t.Fatalf("help(\"shell\"): %v", err)
	}
	for _, want := range []string{"ObjectId.isValid", "db.getMongo()", "EJSON.stringify", "docs/mongosh-compat.md"} {
		if !strings.Contains(out.String(), want) {
			t.Fatalf("help(\"shell\") missing %q:\n%s", want, out.String())
		}
	}

	root := filepath.Join("..", "..")
	doc, err := os.ReadFile(filepath.Join(root, "docs", "mongosh-compat.md"))
	if err != nil {
		t.Fatalf("read docs/mongosh-compat.md: %v", err)
	}
	for _, want := range []string{"ObjectId.isValid", "db.getMongo", "EJSON.stringify", "EJSON.parse", "已支持", "不支持", "替代"} {
		if !strings.Contains(string(doc), want) {
			t.Fatalf("docs/mongosh-compat.md missing %q", want)
		}
	}
	for _, name := range []string{"README.md", "README_zh.md", "CHANGELOG.md"} {
		b, err := os.ReadFile(filepath.Join(root, name))
		if err != nil {
			t.Fatalf("read %s: %v", name, err)
		}
		if !strings.Contains(string(b), "docs/mongosh-compat.md") {
			t.Fatalf("%s does not link docs/mongosh-compat.md", name)
		}
	}
}
