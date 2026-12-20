package main

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"unicode"

	"github.com/wgzhao/mongo-go/internal/completion"
)

// TestCompletionHelperProcess runs the real CLI run() with arguments after
// "--" in a subprocess so stdout, stderr, and exit codes are observed exactly
// as in the built binary.
func TestCompletionHelperProcess(t *testing.T) {
	if os.Getenv("MONGO_GO_TEST_COMPLETION_HELPER") != "1" {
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

func runCompletionProcess(t *testing.T, args ...string) (string, string, int) {
	t.Helper()
	cmdArgs := append([]string{"-test.run=^TestCompletionHelperProcess$", "--"}, args...)
	cmd := exec.Command(os.Args[0], cmdArgs...)
	cmd.Env = append(os.Environ(), "MONGO_GO_TEST_COMPLETION_HELPER=1")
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

func TestCompletionCLIStdoutPureAndDeterministic(t *testing.T) {
	tmpHome := t.TempDir()
	badConfig := filepath.Join(tmpHome, "profiles.json")
	if err := os.WriteFile(badConfig, []byte("{not-json"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("MONGO_GO_PASSWORD", "secret-should-not-be-used")
	t.Setenv("MONGO_GO_CONFIG", badConfig)
	t.Setenv("HOME", tmpHome)
	t.Setenv("PAGER", "less -SR")
	t.Setenv("MONGODB_URI", "mongodb://127.0.0.1:1/should-not-connect")

	for _, shell := range completion.Shells() {
		want, err := completion.Generate(shell)
		if err != nil {
			t.Fatalf("Generate(%q): %v", shell, err)
		}
		out, errOut, code := runCompletionProcess(t, "completion", shell)
		if code != 0 {
			t.Fatalf("completion %s exit code = %d, want 0; stderr=%q", shell, code, errOut)
		}
		if errOut != "" {
			t.Fatalf("completion %s writes to stderr: %q", shell, errOut)
		}
		if out != want {
			t.Fatalf("completion %s stdout does not match pure generated script (len %d vs %d)", shell, len(out), len(want))
		}
		for _, noise := range []string{"pure Go MongoDB Shell", "Connecting to:", "Type \"help\"", "Error:", "Warning:"} {
			if strings.Contains(out, noise) {
				t.Fatalf("completion %s stdout contains non-script noise %q", shell, noise)
			}
		}
		again, errOut2, code2 := runCompletionProcess(t, "completion", shell)
		if code2 != 0 || errOut2 != "" || again != out {
			t.Fatalf("completion %s is not deterministic/repeatable: code=%d stderr=%q", shell, code2, errOut2)
		}
	}
}

func TestCompletionCLILeadingGlobalFlagsDoNotInterfere(t *testing.T) {
	tmpHome := t.TempDir()
	t.Setenv("HOME", tmpHome)
	t.Setenv("MONGO_GO_CONFIG", filepath.Join(tmpHome, "missing", "profiles.json"))
	t.Setenv("MONGO_GO_PASSWORD", "secret")

	cases := []struct {
		name  string
		args  []string
		shell string
	}{
		{"nodb_before", []string{"--nodb", "completion", "bash"}, "bash"},
		{"connection_flags_before", []string{"--host", "127.0.0.1", "--port", "1", "completion", "zsh"}, "zsh"},
		{"missing_profile_before", []string{"--profile", "does-not-exist", "completion", "fish"}, "fish"},
		{"nodb_after", []string{"completion", "bash", "--nodb"}, "bash"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			want, err := completion.Generate(tc.shell)
			if err != nil {
				t.Fatal(err)
			}
			out, errOut, code := runCompletionProcess(t, tc.args...)
			if code != 0 || errOut != "" {
				t.Fatalf("args %v: code=%d stderr=%q, want 0/empty", tc.args, code, errOut)
			}
			if out != want {
				t.Fatalf("args %v did not output %s script", tc.args, tc.shell)
			}
		})
	}
}

func TestCompletionCLIUsageErrors(t *testing.T) {
	cases := []struct {
		name        string
		args        []string
		wantMessage []string
	}{
		{"missing_shell", []string{"completion"}, []string{"usage", "bash", "zsh", "fish"}},
		{"unsupported_powershell", []string{"completion", "powershell"}, []string{"powershell", "usage"}},
		{"unsupported_fishh", []string{"completion", "fishh"}, []string{"fishh", "usage"}},
		{"extra_arg", []string{"completion", "bash", "extra"}, []string{"usage"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			out, errOut, code := runCompletionProcess(t, tc.args...)
			if code == 0 {
				t.Fatalf("args %v exited 0, want non-zero usage error", tc.args)
			}
			if code != 2 {
				t.Fatalf("args %v exit code = %d, want 2; stderr=%q", tc.args, code, errOut)
			}
			if out != "" {
				t.Fatalf("args %v wrote to stdout on usage error: %q", tc.args, out)
			}
			lower := strings.ToLower(errOut)
			for _, want := range tc.wantMessage {
				if !strings.Contains(lower, want) {
					t.Fatalf("args %v stderr = %q, missing %q", tc.args, errOut, want)
				}
			}
		})
	}
}

func TestCompletionDirectHandler(t *testing.T) {
	var out, errOut bytes.Buffer
	code := handleCompletionArgs([]string{"zsh"}, &out, &errOut)
	want, _ := completion.Generate("zsh")
	if code != 0 || errOut.String() != "" || out.String() != want {
		t.Fatalf("handleCompletionArgs(zsh) = code %d out-len %d stderr %q", code, out.Len(), errOut.String())
	}
	out.Reset()
	errOut.Reset()
	if code := handleCompletionArgs(nil, &out, &errOut); code != 2 || out.Len() != 0 || errOut.Len() == 0 {
		t.Fatalf("handleCompletionArgs(nil) = code %d out %q stderr %q", code, out.String(), errOut.String())
	}
}

func TestCompletionHelpAndFlagDrift(t *testing.T) {
	helpOut, helpErr, code := runCompletionProcess(t, "--help")
	if code != 0 {
		t.Fatalf("--help exit code = %d, stderr=%q", code, helpErr)
	}
	help := helpOut + helpErr
	for _, want := range []string{
		"completion bash|zsh|fish",
		"source <(mongo-go completion bash)",
		"source <(mongo-go completion zsh)",
		"mongo-go completion fish | source",
		"~/.local/share/bash-completion/completions/mongo-go",
		"~/.zsh/completions/_mongo-go",
		"~/.config/fish/completions/mongo-go.fish",
		"without loading profiles",
	} {
		if !strings.Contains(help, want) {
			t.Fatalf("--help missing %q", want)
		}
	}

	flagRe := regexp.MustCompile(`--[A-Za-z][A-Za-z0-9-]*`)
	flags := flagRe.FindAllString(help, -1)
	if len(flags) == 0 {
		t.Fatal("--help did not contain any --flags")
	}
	unique := make(map[string]bool)
	for _, f := range flags {
		unique[f] = true
	}
	for _, shell := range completion.Shells() {
		script, err := completion.Generate(shell)
		if err != nil {
			t.Fatalf("Generate(%q): %v", shell, err)
		}
		for flag := range unique {
			if !strings.Contains(script, flag) {
				t.Fatalf("--help flag %q missing from %s completion script", flag, shell)
			}
		}
	}

	// The help output itself must stay free of raw control characters.
	for i, r := range help {
		if r == '\n' || r == '\r' || r == '\t' {
			continue
		}
		if unicode.IsControl(r) {
			t.Fatalf("--help contains control character %U at byte %d", r, i)
		}
	}
}

func TestCompletionDocumentationAndControlChars(t *testing.T) {
	root := filepath.Join("..", "..")
	docs := map[string][]string{
		"README.md": {
			"completion bash|zsh|fish",
			"source <(mongo-go completion bash)",
			"source <(mongo-go completion zsh)",
			"mongo-go completion fish | source",
			"docs/guides/en/shell-completion.md",
		},
		"README_zh.md": {
			"completion bash|zsh|fish",
			"source <(mongo-go completion bash)",
			"source <(mongo-go completion zsh)",
			"mongo-go completion fish | source",
			"docs/guides/zh/shell-completion.md",
		},
		"docs/guides/en/shell-completion.md": {
			"completion bash|zsh|fish",
			"source <(mongo-go completion bash)",
			"source <(mongo-go completion zsh)",
			"mongo-go completion fish | source",
			"~/.local/share/bash-completion/completions/mongo-go",
			"~/.zsh/completions/_mongo-go",
			"~/.config/fish/completions/mongo-go.fish",
			"offline", "stdout", "stderr", "never edits", "REPL",
			"--flag=value", "--flag value", "tlsCAFile", "relaxed", "canonical",
			"mongodb://", "mongodb+srv://",
		},
		"docs/guides/zh/shell-completion.md": {
			"completion bash|zsh|fish",
			"source <(mongo-go completion bash)",
			"source <(mongo-go completion zsh)",
			"mongo-go completion fish | source",
			"~/.local/share/bash-completion/completions/mongo-go",
			"~/.zsh/completions/_mongo-go",
			"~/.config/fish/completions/mongo-go.fish",
			"离线", "stdout", "stderr", "REPL",
			"--flag=value", "--flag value", "tlsCAFile", "relaxed", "canonical",
			"mongodb://", "mongodb+srv://",
		},
		"CHANGELOG.md": {
			"mongo-go completion bash|zsh|fish",
			"stdout", "stderr", "offline", "deterministic",
			"--flag=value", "--flag value", "tlsCAFile", "bash", "zsh", "fish",
			"REPL", "README",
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
}
