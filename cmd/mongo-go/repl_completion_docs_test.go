package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode"

	"github.com/wgzhao/mongo-go/internal/client"
	"github.com/wgzhao/mongo-go/internal/engine"
)

func TestREPLCompletionHelpAndDocumentation(t *testing.T) {
	_, eng, _, out, _ := newShellTestSession(t)
	for _, expr := range []string{`\?`, `help("shell")`} {
		out.Reset()
		if _, err := eng.Eval(expr); err != nil {
			t.Fatalf("Eval(%q): %v", expr, err)
		}
		got := out.String()
		for _, want := range []string{
			"Tab completion", "\\connect", "\\watch", "\\history", "\\pset", "\\format", "\\out",
			"\\limit", "\\timing", "\\?", "200ms", "30s", "listIndexes", "--readonly",
			"20 documents", "maxTimeMS", "system.*", "never cached", "no queries at all",
			"outer-shell", "mongo-go completion", "50", "common prefix",
		} {
			if !strings.Contains(got, want) {
				t.Fatalf("%s output missing %q", expr, want)
			}
		}
		checkNoControlChars(t, expr, got)
	}

	root := filepath.Join("..", "..")
	docs := map[string][]string{
		"README.md": {
			"REPL Tab Completion", "Tab", "\\connect", "\\watch", "\\history", "\\pset",
			"\\format", "\\out", "\\limit", "\\timing", "\\?", "FROM", "JOIN", "fields",
			"db.", "use ", "show ", "listDatabases", "listCollections", "listIndexes",
			"30 seconds", "successful `use`", "failed `\\connect`", "200ms", "degrades",
			"at most 20 documents", "maxTimeMS", "system.*", "never cached",
			"prefers `listIndexes` index keys", "triggers no queries at all",
			"common prefix", "50", "non-TTY", "--eval", "--shell", "pager", "\\watch",
			"--readonly", "mongo-go completion", "outer CLI arguments",
		},
		"README_zh.md": {
			"REPL 内 Tab 补全", "Tab", "\\connect", "\\watch", "\\history", "\\pset",
			"\\format", "\\out", "\\limit", "\\timing", "\\?", "FROM", "JOIN", "字段名",
			"db.", "use ", "show ", "listDatabases", "listCollections", "listIndexes",
			"30 秒", "`use`", "`\\connect` 失败", "200ms", "静默降级",
			"最多 20 条", "maxTimeMS", "system.*", "不缓存文档本体",
			"优先使用 `listIndexes` 的索引键", "不触发任何查询",
			"公共前缀", "50", "非 TTY", "--eval", "--shell", "分页器", "\\watch",
			"--readonly", "mongo-go completion", "外层 shell 补全",
		},
		"CHANGELOG.md": {
			"REPL Tab Completion Enhancement", "Tab", "\\connect", "\\watch", "\\history",
			"\\pset", "\\format", "\\out", "\\limit", "\\timing", "listIndexes",
			"30s", "200ms", "--readonly", "50", "common prefix", "non-TTY", "--eval",
			"--shell", "pager", "mongo-go completion", "at most 20 documents", "maxTimeMS",
			"system.*", "never cached", "no queries at all",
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
		checkNoControlChars(t, name, text)
	}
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

func checkNoControlChars(t *testing.T, name, text string) {
	t.Helper()
	for i, r := range text {
		if r == '\n' || r == '\r' || r == '\t' {
			continue
		}
		if unicode.IsControl(r) {
			t.Fatalf("%s contains control character %U at byte %d", name, r, i)
		}
	}
}
