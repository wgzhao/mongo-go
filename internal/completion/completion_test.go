package completion_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"unicode"

	"github.com/spf13/pflag"

	"github.com/wgzhao/mongo-go/internal/completion"
	"github.com/wgzhao/mongo-go/internal/config"
)

func TestSupportedShells(t *testing.T) {
	want := []string{"bash", "zsh", "fish"}
	got := completion.Shells()
	if len(got) != len(want) {
		t.Fatalf("Shells() = %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("Shells() = %v, want %v", got, want)
		}
		if !completion.Supported(want[i]) {
			t.Fatalf("Supported(%q) = false", want[i])
		}
	}
	if completion.Supported("powershell") || completion.Supported("fishh") || completion.Supported("") {
		t.Fatal("Supported accepted an unsupported shell")
	}
	if _, err := completion.Generate("powershell"); err == nil {
		t.Fatal("Generate(powershell) succeeded, want error")
	}
}

func TestGenerateStructureDeterminismAndMarkers(t *testing.T) {
	markers := map[string][]string{
		"bash": {
			"# bash completion for mongo-go",
			"_mongo_go_completion()",
			"complete -F _mongo_go_completion mongo-go",
			"_mongo_go_complete_files",
		},
		"zsh": {
			"#compdef mongo-go",
			"_mongo_go()",
			"compdef _mongo_go mongo-go",
			"_mongo_go_complete_files",
		},
		"fish": {
			"# fish completion for mongo-go",
			"function __mongo_go_complete",
			"complete -c mongo-go -f -a '(__mongo_go_complete)'",
			"__fish_complete_path",
		},
	}

	scripts := make(map[string]string)
	for _, shell := range completion.Shells() {
		first, err := completion.Generate(shell)
		if err != nil {
			t.Fatalf("Generate(%q): %v", shell, err)
		}
		second, err := completion.Generate(shell)
		if err != nil {
			t.Fatalf("Generate(%q) second: %v", shell, err)
		}
		if first != second {
			t.Fatalf("Generate(%q) is not deterministic", shell)
		}
		if strings.TrimSpace(first) == "" {
			t.Fatalf("Generate(%q) returned empty script", shell)
		}
		for _, marker := range markers[shell] {
			if !strings.Contains(first, marker) {
				t.Fatalf("%s script missing marker %q", shell, marker)
			}
		}
		for name, forbidden := range map[string]string{
			"alias wrapper":       "alias mongo-go",
			"function wrapper":    "function mongo-go",
			"call wrapper":        "mongo-go()",
			"pager side effect":   "PAGER=",
			"--shell side effect": "mongo-go --shell",
		} {
			if strings.Contains(first, forbidden) {
				t.Fatalf("%s script contains forbidden %s (%q)", shell, name, forbidden)
			}
		}
		for i, r := range first {
			if r == '\n' || r == '\r' || r == '\t' {
				continue
			}
			if unicode.IsControl(r) {
				t.Fatalf("%s script contains control character %U at byte %d", shell, r, i)
			}
		}
		// Every script must complete flag=value and flag value forms, and
		// static enum choices plus file completion paths.
		for _, want := range []string{
			"relaxed", "canonical",
			"SCRAM-SHA-256", "SCRAM-SHA-1", "MONGODB-X509", "PLAIN",
			"tlsCAFile", "tlsCertificateKeyFile",
		} {
			if !strings.Contains(first, want) {
				t.Fatalf("%s script missing completion data %q", shell, want)
			}
		}
		scripts[shell] = first
	}

	names := completion.Shells()
	for i := 0; i < len(names); i++ {
		for j := i + 1; j < len(names); j++ {
			if scripts[names[i]] == scripts[names[j]] {
				t.Fatalf("%s and %s scripts are identical", names[i], names[j])
			}
		}
	}
}

func TestEveryFlagFromConfigAppearsInAllScripts(t *testing.T) {
	var longs, shorts []string
	config.FlagSet().VisitAll(func(f *pflag.Flag) {
		longs = append(longs, "--"+f.Name)
		if f.Shorthand != "" {
			shorts = append(shorts, "-"+f.Shorthand)
		}
	})
	if len(longs) == 0 {
		t.Fatal("config.FlagSet() returned no flags")
	}
	for _, shell := range completion.Shells() {
		script, err := completion.Generate(shell)
		if err != nil {
			t.Fatalf("Generate(%q): %v", shell, err)
		}
		for _, flag := range append(append([]string{}, longs...), shorts...) {
			if !strings.Contains(script, flag) {
				t.Fatalf("%s script missing flag %q", shell, flag)
			}
		}
		// completion subcommand and its shells must be registered.
		for _, want := range []string{"completion", "bash", "zsh", "fish", "mongodb://", "mongodb+srv://"} {
			if !strings.Contains(script, want) {
				t.Fatalf("%s script missing %q", shell, want)
			}
		}
	}
}

func writeScript(t *testing.T, shell, script string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "mongo-go."+shell)
	if err := os.WriteFile(path, []byte(script), 0o600); err != nil {
		t.Fatalf("write %s script: %v", shell, err)
	}
	return path
}

func TestGeneratedScriptSyntax(t *testing.T) {
	for _, shell := range []string{"bash", "zsh", "fish"} {
		path := writeScript(t, shell, mustGenerate(t, shell))
		bin, err := exec.LookPath(shell)
		if err != nil {
			if shell == "bash" {
				t.Fatalf("bash not found, cannot verify bash -n: %v", err)
			}
			t.Logf("%s not installed; skipping -n syntax check", shell)
			continue
		}
		out, err := exec.Command(bin, "-n", path).CombinedOutput()
		if err != nil {
			t.Fatalf("%s -n failed: %v\n%s", shell, err, string(out))
		}
	}
}

func mustGenerate(t *testing.T, shell string) string {
	t.Helper()
	script, err := completion.Generate(shell)
	if err != nil {
		t.Fatalf("Generate(%q): %v", shell, err)
	}
	return script
}

func bashCandidates(t *testing.T, scriptPath, dir string, words ...string) []string {
	t.Helper()
	bash, err := exec.LookPath("bash")
	if err != nil {
		t.Skip("bash not installed")
	}
	runner := `source "$1"; shift
COMP_WORDS=("$@")
COMP_CWORD=$(( ${#COMP_WORDS[@]} - 1 ))
_mongo_go_completion
for c in "${COMPREPLY[@]}"; do printf '%s\n' "$c"; done`
	args := append([]string{"--noprofile", "--norc", "-c", runner, "_", scriptPath}, words...)
	cmd := exec.Command(bash, args...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("bash completion helper failed: %v\n%s", err, string(out))
	}
	return splitLines(string(out))
}

func splitLines(s string) []string {
	var out []string
	for _, line := range strings.Split(strings.ReplaceAll(s, "\r\n", "\n"), "\n") {
		if line != "" {
			out = append(out, line)
		}
	}
	return out
}

func assertContainsAll(t *testing.T, label string, got []string, want ...string) {
	t.Helper()
	seen := make(map[string]bool, len(got))
	for _, g := range got {
		seen[g] = true
	}
	for _, w := range want {
		if !seen[w] {
			sort.Strings(got)
			t.Fatalf("%s missing %q; got %v", label, w, got)
		}
	}
}

func assertNotContains(t *testing.T, label string, got []string, forbidden string) {
	t.Helper()
	for _, g := range got {
		if g == forbidden {
			t.Fatalf("%s unexpectedly contains %q", label, forbidden)
		}
	}
}

func TestRuntimeBashCompletion(t *testing.T) {
	if _, err := exec.LookPath("bash"); err != nil {
		t.Skip("bash not installed")
	}
	script := writeScript(t, "bash", mustGenerate(t, "bash"))
	dir := t.TempDir()
	for _, name := range []string{"sample.js", "sample.sql", "notes.txt"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Mkdir(filepath.Join(dir, "nested"), 0o700); err != nil {
		t.Fatal(err)
	}

	assertContainsAll(t, "completion shells",
		bashCandidates(t, script, dir, "mongo-go", "completion", ""),
		"bash", "zsh", "fish")
	assertContainsAll(t, "long flag prefix",
		bashCandidates(t, script, dir, "mongo-go", "--js"),
		"--json")
	assertContainsAll(t, "inline enum values",
		bashCandidates(t, script, dir, "mongo-go", "--json="),
		"--json=relaxed", "--json=canonical")
	assertContainsAll(t, "space enum values",
		bashCandidates(t, script, dir, "mongo-go", "--json", ""),
		"relaxed", "canonical")
	assertContainsAll(t, "auth mechanisms",
		bashCandidates(t, script, dir, "mongo-go", "--authenticationMechanism", ""),
		"SCRAM-SHA-256", "SCRAM-SHA-1", "MONGODB-X509", "PLAIN")
	assertContainsAll(t, "inline bool values",
		bashCandidates(t, script, dir, "mongo-go", "--tls="),
		"--tls=true", "--tls=false")
	assertContainsAll(t, "file flag values",
		bashCandidates(t, script, dir, "mongo-go", "--file", ""),
		"sample.js", "sample.sql", "notes.txt")

	first := bashCandidates(t, script, dir, "mongo-go", "")
	assertContainsAll(t, "first positional", first,
		"sample.js", "sample.sql", "nested/", "completion", "mongodb://", "mongodb+srv://")
	assertNotContains(t, "first positional", first, "notes.txt")
}

func fishCandidates(t *testing.T, scriptPath, dir, cmdline string) []string {
	t.Helper()
	fish, err := exec.LookPath("fish")
	if err != nil {
		t.Skip("fish not installed")
	}
	cmd := exec.Command(fish, "--no-config", "-c",
		`source $MONGO_GO_COMPLETION_SCRIPT; complete -C $MONGO_GO_COMPLETION_CMD`)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(),
		"MONGO_GO_COMPLETION_SCRIPT="+scriptPath,
		"MONGO_GO_COMPLETION_CMD="+cmdline,
	)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("fish completion helper failed: %v\n%s", err, string(out))
	}
	return splitLines(string(out))
}

func TestRuntimeFishCompletion(t *testing.T) {
	if _, err := exec.LookPath("fish"); err != nil {
		t.Skip("fish not installed")
	}
	script := writeScript(t, "fish", mustGenerate(t, "fish"))
	dir := t.TempDir()
	for _, name := range []string{"sample.js", "notes.txt"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	assertContainsAll(t, "completion shells",
		fishCandidates(t, script, dir, "mongo-go completion "),
		"bash", "zsh", "fish")
	assertContainsAll(t, "inline enum values",
		fishCandidates(t, script, dir, "mongo-go --json="),
		"--json=relaxed", "--json=canonical")
	assertContainsAll(t, "space enum values",
		fishCandidates(t, script, dir, "mongo-go --json "),
		"relaxed", "canonical")
	assertContainsAll(t, "auth mechanisms",
		fishCandidates(t, script, dir, "mongo-go --authenticationMechanism "),
		"SCRAM-SHA-256", "SCRAM-SHA-1", "MONGODB-X509", "PLAIN")
	assertContainsAll(t, "inline bool values",
		fishCandidates(t, script, dir, "mongo-go --tls="),
		"--tls=true", "--tls=false")
	assertContainsAll(t, "file flag values",
		fishCandidates(t, script, dir, "mongo-go --file "),
		"sample.js", "notes.txt")

	first := fishCandidates(t, script, dir, "mongo-go ")
	assertContainsAll(t, "first positional", first,
		"sample.js", "completion", "mongodb://", "mongodb+srv://")
	assertNotContains(t, "first positional", first, "notes.txt")
}

func TestRuntimeZshRegistration(t *testing.T) {
	zsh, err := exec.LookPath("zsh")
	if err != nil {
		t.Skip("zsh not installed")
	}
	script := writeScript(t, "zsh", mustGenerate(t, "zsh"))
	dump := filepath.Join(t.TempDir(), "zcompdump")
	cmd := exec.Command(zsh, "-fc",
		`autoload -Uz compinit; compinit -d "$1" >/dev/null 2>&1; source "$2"; print -r -- ${_comps[mongo-go]}`,
		"_", dump, script)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("zsh source/registration failed: %v\n%s", err, string(out))
	}
	if strings.TrimSpace(string(out)) != "_mongo_go" {
		t.Fatalf("zsh completion registration = %q, want _mongo_go", strings.TrimSpace(string(out)))
	}
}
