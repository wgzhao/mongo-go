package main

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"unicode"

	"github.com/wgzhao/mongo-go/internal/completion"
	"github.com/wgzhao/mongo-go/internal/config"
)

func TestHistoryCLIHelperProcess(t *testing.T) {
	if os.Getenv("MONGO_GO_TEST_HISTORY_HELPER") != "1" {
		return
	}
	idx := -1
	for i, a := range os.Args {
		if a == "--" {
			idx = i
			break
		}
	}
	if idx < 0 {
		os.Exit(9)
	}
	os.Args = append([]string{"mongo-go"}, os.Args[idx+1:]...)
	os.Exit(run())
}

func runHistoryProcess(t *testing.T, stdin string, extraEnv []string, args ...string) (string, string, int) {
	t.Helper()
	cmdArgs := append([]string{"-test.run=^TestHistoryCLIHelperProcess$", "--"}, args...)
	cmd := exec.Command(os.Args[0], cmdArgs...)
	cmd.Env = append(os.Environ(), "MONGO_GO_TEST_HISTORY_HELPER=1")
	cmd.Env = append(cmd.Env, extraEnv...)
	cmd.Stdin = strings.NewReader(stdin)
	var out, errOut bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &errOut
	err := cmd.Run()
	code := 0
	if err != nil {
		exitErr, ok := err.(*exec.ExitError)
		if !ok {
			t.Fatalf("run helper %v: %v", args, err)
		}
		code = exitErr.ExitCode()
	}
	return out.String(), errOut.String(), code
}

func TestHistoryParseNoHistoryFlagAndCompletion(t *testing.T) {
	opts, _, err := config.Parse([]string{"--nodb", "--no-history"})
	if err != nil {
		t.Fatalf("config.Parse --no-history: %v", err)
	}
	if !opts.NoHistory {
		t.Fatal("--no-history did not set Options.NoHistory")
	}

	for _, shell := range completion.Shells() {
		script, err := completion.Generate(shell)
		if err != nil {
			t.Fatalf("Generate(%q): %v", shell, err)
		}
		if !strings.Contains(script, "--no-history") {
			t.Fatalf("%s completion missing --no-history", shell)
		}
	}
}

func TestHistoryNonInteractiveInputsDoNotWriteHistory(t *testing.T) {
	dir := t.TempDir()
	scriptPath := filepath.Join(dir, "init.js")
	if err := os.WriteFile(scriptPath, []byte("print('init');\n"), 0600); err != nil {
		t.Fatalf("WriteFile script: %v", err)
	}

	cases := []struct {
		name  string
		stdin string
		args  []string
	}{
		{"eval", "", []string{"--nodb", "--quiet", "--eval", `print("eval")`}},
		{"stdin_pipe", "print('pipe');\n", []string{"--nodb", "--quiet"}},
		{"script_file", "", []string{"--nodb", "--quiet", scriptPath}},
		{"shell_init_non_tty", "", []string{"--nodb", "--quiet", "--shell", scriptPath}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			histPath := filepath.Join(t.TempDir(), "nested", "history")
			home := t.TempDir()
			env := []string{"MONGO_GO_HISTORY=" + histPath, "HOME=" + home}
			_, errOut, code := runHistoryProcess(t, tc.stdin, env, tc.args...)
			if code != 0 {
				t.Fatalf("args %v exit code = %d, stderr=%q", tc.args, code, errOut)
			}
			if _, err := os.Stat(histPath); !os.IsNotExist(err) {
				t.Fatalf("non-interactive run created history file %s (stat err=%v)", histPath, err)
			}
			if _, err := os.Stat(filepath.Dir(histPath)); !os.IsNotExist(err) {
				t.Fatalf("non-interactive run created history directory (stat err=%v)", err)
			}
		})
	}
}

func TestHistoryHelpAndDocumentation(t *testing.T) {
	home := t.TempDir()
	env := []string{"HOME=" + home, "MONGO_GO_HISTORY="}
	helpOut, helpErr, code := runHistoryProcess(t, "", env, "--help")
	if code != 0 {
		t.Fatalf("--help exit code = %d, stderr=%q", code, helpErr)
	}
	help := helpOut + helpErr
	helpWants := []string{
		"--no-history",
		"~/.mongo-go_history",
		"MONGO_GO_HISTORY",
		"0700",
		"0600",
		"1000",
		`\history [n]`,
		`\history clear`,
		"***",
		"?password=",
		"--password",
		"-p",
		"MONGO_GO_PASSWORD",
		"~/.mongo_go_history",
		"legacy",
		"migrat",
		"corrupt",
		"concurrent",
		"Only interactive REPL inputs",
	}
	for _, want := range helpWants {
		if !strings.Contains(help, want) {
			t.Fatalf("--help missing %q", want)
		}
	}

	root := filepath.Join("..", "..")
	docs := map[string][]string{
		"README.md": {
			"~/.mongo-go_history", "MONGO_GO_HISTORY", "--no-history", `\history`, "docs/guides/en/repl-efficiency.md",
		},
		"README_zh.md": {
			"~/.mongo-go_history", "MONGO_GO_HISTORY", "--no-history", `\history`, "docs/guides/zh/repl-efficiency.md",
		},
		"docs/guides/en/repl-efficiency.md": {
			"~/.mongo-go_history", "~/.mongo_go_history", "MONGO_GO_HISTORY", "0700", "0600", "1000",
			"Legacy migration", "migrated", "never overwritten",
			"--no-history", `\history [n]`, `\history clear`, "***", "?password=", "--password", "-p",
			"O_APPEND", "fsync", "lock", "consecutive duplicate", "corrupt", "64 KiB", "one-time warning",
			"non-TTY", "--eval", "--shell", "watch", "pager",
		},
		"docs/guides/zh/repl-efficiency.md": {
			"~/.mongo-go_history", "~/.mongo_go_history", "MONGO_GO_HISTORY", "0700", "0600", "1000",
			"旧路径迁移", "绝不覆盖", "MONGO_GO_HISTORY",
			"--no-history", `\history [n]`, `\history clear`, "***", "?password=", "--password", "-p",
			"O_APPEND", "fsync", "锁", "连续重复", "损坏", "64 KiB", "一次警告",
			"非 TTY", "--eval", "--shell", "watch", "pager",
		},
		"CHANGELOG.md": {
			"~/.mongo-go_history", "~/.mongo_go_history", "MONGO_GO_HISTORY", "0700", "0600", "1000",
			"migrated", "never overwritten",
			"--no-history", `\history [n]`, `\history clear`, "***", "?password=", "--password", "-p",
			"O_APPEND", "fsync", "concurrent", "corrupt", "non-TTY", "--eval", "--shell",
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
		for i, r := range text {
			if r == '\n' || r == '\r' || r == '\t' {
				continue
			}
			if unicode.IsControl(r) {
				t.Fatalf("%s contains control character %U at byte %d", name, r, i)
			}
		}
	}
	for name, text := range map[string]string{"--help": help} {
		for i, r := range text {
			if r == '\n' || r == '\r' || r == '\t' {
				continue
			}
			if unicode.IsControl(r) {
				t.Fatalf("%s contains control character %U at byte %d", name, r, i)
			}
		}
	}

	// --help must document the legacy path migration without old-path drift.
	if !strings.Contains(help, "~/.mongo_go_history") || !strings.Contains(help, "migrated") {
		t.Fatalf("--help missing legacy migration documentation")
	}
	if strings.Contains(help, "color/format") {
		t.Fatalf("--help still claims \\history follows color/format")
	}
}

func TestHistoryEvalMixedStatement(t *testing.T) {
	home := t.TempDir()
	histPath := filepath.Join(t.TempDir(), "history")
	env := []string{"HOME=" + home, "MONGO_GO_HISTORY=" + histPath}
	out, errOut, code := runHistoryProcess(t, "", env, "--nodb", "--quiet", "--eval", `print("PRE"); \history`)
	if code != 0 {
		t.Fatalf("mixed --eval exit code = %d, stderr=%q", code, errOut)
	}
	if !strings.Contains(out, "PRE") || !strings.Contains(out, "History is empty.") {
		t.Fatalf("mixed --eval output = %q", out)
	}
	if _, err := os.Stat(histPath); !os.IsNotExist(err) {
		t.Fatalf("non-interactive mixed --eval created history file: %v", err)
	}
}
