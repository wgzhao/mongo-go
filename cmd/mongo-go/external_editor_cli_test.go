package main

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func writeMarkerEditorScript(t *testing.T, marker string) string {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("marker editor script uses POSIX sh")
	}
	script := filepath.Join(t.TempDir(), "marker-editor.sh")
	body := "#!/bin/sh\n" +
		"printf 'LAUNCHED:%s\\n' \"$*\" >> '" + strings.ReplaceAll(marker, "'", "'\\''") + "'\n" +
		"printf 'print(\"SHOULD_NOT_RUN\")\\n' > \"$1\"\n"
	if err := os.WriteFile(script, []byte(body), 0700); err != nil {
		t.Fatalf("WriteFile editor script: %v", err)
	}
	return script
}

func TestExternalEditorNonInteractiveRejectsWithoutLaunching(t *testing.T) {
	dir := t.TempDir()
	marker := filepath.Join(dir, "editor-launched")
	editorScript := writeMarkerEditorScript(t, marker)
	env := []string{
		"HOME=" + t.TempDir(),
		"MONGO_GO_HISTORY=" + filepath.Join(dir, "history"),
		"VISUAL=",
		"EDITOR=" + editorScript,
	}
	scriptPath := filepath.Join(dir, "script.js")
	if err := os.WriteFile(scriptPath, []byte("print(\"BEFORE\"); \\e\n"), 0600); err != nil {
		t.Fatalf("WriteFile script: %v", err)
	}
	sqlScriptPath := filepath.Join(dir, "script.sql")
	if err := os.WriteFile(sqlScriptPath, []byte("\\e\n"), 0600); err != nil {
		t.Fatalf("WriteFile sql script: %v", err)
	}

	cases := []struct {
		name        string
		stdin       string
		args        []string
		wantContain string
	}{
		{"eval", "", []string{"--nodb", "--quiet", "--eval", `\e`}, "interactive REPL"},
		{"eval_with_args", "", []string{"--nodb", "--quiet", "--eval", `\e file.js`}, `usage: \e`},
		{"stdin_pipe", "\\e\n", []string{"--nodb", "--quiet"}, "interactive REPL"},
		{"js_script", "", []string{"--nodb", "--quiet", scriptPath}, "interactive REPL"},
		{"sql_script", "", []string{"--nodb", "--quiet", sqlScriptPath}, "interactive REPL"},
		{"shell_init", "", []string{"--nodb", "--quiet", "--shell", scriptPath}, "interactive REPL"},
		{"shell_eval", "", []string{"--nodb", "--quiet", "--shell", "--eval", `\e`}, "interactive REPL"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_ = os.Remove(marker)
			out, errOut, code := runHistoryProcess(t, tc.stdin, env, tc.args...)
			if code == 0 {
				t.Fatalf("args %v exit code = 0, want non-zero; stdout=%q stderr=%q", tc.args, out, errOut)
			}
			if !strings.Contains(errOut, tc.wantContain) {
				t.Fatalf("args %v stderr = %q, want %q", tc.args, errOut, tc.wantContain)
			}
			if _, err := os.Stat(marker); !os.IsNotExist(err) {
				t.Fatalf("non-interactive \\e launched external editor (marker exists, err=%v)", err)
			}
		})
	}
}
