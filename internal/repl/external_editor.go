package repl

import (
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"unicode"

	"github.com/wgzhao/mongo-go/internal/sql"
)

const (
	// MaxExternalEditorBytes bounds the edited file read back after the editor
	// exits. Oversized files are rejected before execution rather than being
	// loaded into memory.
	MaxExternalEditorBytes = 1 << 20 // 1 MiB

	defaultEditorTempPattern    = "mongo-go-edit-*.js"
	defaultEditorTempSQLPattern = "mongo-go-edit-*.sql"
)

// EditorRunner executes the external editor with argv (editor command and
// arguments, followed by the temporary file path). It returns the editor's
// exit status and an error only when the process could not be started or
// waited on. Tests inject a fake runner; nil uses the real OS process runner.
type EditorRunner func(argv []string) (exitCode int, err error)

// ExternalEditorOptions makes the external editor executor, temporary
// directory, and environment lookup injectable for tests. Zero values use
// production defaults (os/exec, os.TempDir, os.LookupEnv, runtime.GOOS, and the
// user's terminal stdio).
type ExternalEditorOptions struct {
	LookupEnv func(string) (string, bool)
	LookPath  func(string) (string, error)
	Run       EditorRunner
	TempDir   string
	GOOS      string
	Stdin     io.Reader
	Stdout    io.Writer
	Stderr    io.Writer
}

// EditResult describes the outcome of an external editor session.
type EditResult struct {
	// Content is the normalized edited text when the editor succeeded and the
	// file was non-empty.
	Content string
	// Canceled is true when the editor left the file empty/whitespace-only or
	// deleted it.
	Canceled bool
	// ExitStatus is the editor's non-zero exit status (0 means success).
	ExitStatus int
}

type externalEditorConfig struct {
	lookupEnv func(string) (string, bool)
	lookPath  func(string) (string, error)
	run       EditorRunner
	tempDir   string
	goos      string
	stdin     io.Reader
	stdout    io.Writer
	stderr    io.Writer
}

func newExternalEditorConfig(opts *ExternalEditorOptions) externalEditorConfig {
	cfg := externalEditorConfig{
		lookupEnv: os.LookupEnv,
		lookPath:  exec.LookPath,
		goos:      runtime.GOOS,
		stdin:     os.Stdin,
		stdout:    os.Stdout,
		stderr:    os.Stderr,
	}
	if opts != nil {
		if opts.LookupEnv != nil {
			cfg.lookupEnv = opts.LookupEnv
		}
		if opts.LookPath != nil {
			cfg.lookPath = opts.LookPath
		}
		if opts.Run != nil {
			cfg.run = opts.Run
		}
		if opts.TempDir != "" {
			cfg.tempDir = opts.TempDir
		}
		if opts.GOOS != "" {
			cfg.goos = opts.GOOS
		}
		if opts.Stdin != nil {
			cfg.stdin = opts.Stdin
		}
		if opts.Stdout != nil {
			cfg.stdout = opts.Stdout
		}
		if opts.Stderr != nil {
			cfg.stderr = opts.Stderr
		}
	}
	if cfg.tempDir == "" {
		cfg.tempDir = os.TempDir()
	}
	if cfg.run == nil {
		stdin, stdout, stderr := cfg.stdin, cfg.stdout, cfg.stderr
		cfg.run = func(argv []string) (int, error) {
			return defaultEditorRunner(argv, stdin, stdout, stderr)
		}
	}
	return cfg
}

// defaultEditorRunner launches the editor directly without a shell, reusing
// the user's terminal stdin/stdout/stderr and inheriting the process
// environment (so TERM and friends are unchanged).
func defaultEditorRunner(argv []string, stdin io.Reader, stdout, stderr io.Writer) (int, error) {
	cmd := exec.Command(argv[0], argv[1:]...)
	cmd.Stdin = stdin
	cmd.Stdout = stdout
	cmd.Stderr = stderr
	err := cmd.Run()
	if err == nil {
		return 0, nil
	}
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) {
		code := exitErr.ExitCode()
		if code < 0 {
			// Terminated by a signal (for example Ctrl-C). Report a non-zero
			// status so the REPL prints the standard nothing-executed note.
			code = 1
		}
		return code, nil
	}
	return 1, err
}

// SelectExternalEditor returns the configured editor command in priority order:
// $VISUAL, $EDITOR, then the platform default (vi on Unix-like systems,
// notepad on Windows). Empty or whitespace-only values are treated as unset.
func SelectExternalEditor(lookupEnv func(string) (string, bool), goos string) string {
	if lookupEnv == nil {
		lookupEnv = os.LookupEnv
	}
	if v, ok := lookupEnv("VISUAL"); ok && strings.TrimSpace(v) != "" {
		return strings.TrimSpace(v)
	}
	if v, ok := lookupEnv("EDITOR"); ok && strings.TrimSpace(v) != "" {
		return strings.TrimSpace(v)
	}
	if strings.EqualFold(goos, "windows") {
		return "notepad"
	}
	return "vi"
}

// SplitEditorCommand splits an editor command string on whitespace while
// respecting single/double quotes and simple backslash escapes. It never
// invokes a shell. Backslashes that do not escape whitespace, quotes, or
// another backslash are preserved so Windows paths work when quoted.
func SplitEditorCommand(command string) ([]string, error) {
	var (
		args     []string
		cur      strings.Builder
		started  bool
		inSingle bool
		inDouble bool
		escaped  bool
	)
	flush := func() {
		if started {
			args = append(args, cur.String())
			cur.Reset()
			started = false
		}
	}
	runes := []rune(command)
	for i := 0; i < len(runes); i++ {
		r := runes[i]
		if escaped {
			cur.WriteRune(r)
			started = true
			escaped = false
			continue
		}
		if inSingle {
			if r == '\'' {
				inSingle = false
			} else {
				cur.WriteRune(r)
			}
			started = true
			continue
		}
		if inDouble {
			if r == '"' {
				inDouble = false
				started = true
				continue
			}
			if r == '\\' && i+1 < len(runes) {
				next := runes[i+1]
				if next == '"' || next == '\\' || next == '$' || next == '`' || unicode.IsSpace(next) {
					cur.WriteRune(next)
					started = true
					i++
					continue
				}
			}
			cur.WriteRune(r)
			started = true
			continue
		}
		switch {
		case r == '\\':
			if i+1 < len(runes) {
				next := runes[i+1]
				if unicode.IsSpace(next) || next == '\'' || next == '"' || next == '\\' {
					cur.WriteRune(next)
					started = true
					i++
					continue
				}
			}
			cur.WriteRune(r)
			started = true
		case r == '\'':
			inSingle = true
			started = true
		case r == '"':
			inDouble = true
			started = true
		case unicode.IsSpace(r):
			flush()
		default:
			cur.WriteRune(r)
			started = true
		}
	}
	if escaped || inSingle || inDouble {
		return nil, fmt.Errorf("unterminated quote or escape")
	}
	flush()
	return args, nil
}

func editorTempPattern(initial string) string {
	if strings.TrimSpace(initial) != "" && sql.IsSQLQuery(initial) {
		return defaultEditorTempSQLPattern
	}
	return defaultEditorTempPattern
}

func normalizeEditedNewlines(content string) string {
	content = strings.ReplaceAll(content, "\r\n", "\n")
	content = strings.ReplaceAll(content, "\r", "\n")
	return content
}

func editorLimitError() error {
	return fmt.Errorf("edited buffer exceeds the 1 MiB (1048576-byte) limit; refusing to execute")
}

func readEditedFile(path string, limit int64) ([]byte, bool, error) {
	fi, err := os.Stat(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			// The editor deleted the file: treat as cancel.
			return nil, true, nil
		}
		return nil, false, fmt.Errorf("read edited file: %w", err)
	}
	if fi.IsDir() {
		return nil, false, fmt.Errorf("edited path is a directory")
	}
	if fi.Mode().IsRegular() && fi.Size() > limit {
		return nil, false, editorLimitError()
	}
	f, err := os.Open(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, true, nil
		}
		return nil, false, fmt.Errorf("read edited file: %w", err)
	}
	defer f.Close()
	if fi, err = f.Stat(); err == nil && fi.Mode().IsRegular() && fi.Size() > limit {
		return nil, false, editorLimitError()
	}
	data, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil {
		return nil, false, fmt.Errorf("read edited file: %w", err)
	}
	if int64(len(data)) > limit {
		return nil, false, editorLimitError()
	}
	return data, false, nil
}

// EditBuffer opens initial in a temporary file, launches the configured
// external editor, reads the result back with a 1 MiB cap, and always removes
// the temporary file. A 0600 temporary file is created in the configured/system
// temp directory with a recognizable mongo-go-edit-*.js/.sql name.
func EditBuffer(initial string, opts *ExternalEditorOptions) (EditResult, error) {
	cfg := newExternalEditorConfig(opts)
	command := SelectExternalEditor(cfg.lookupEnv, cfg.goos)
	argv, err := SplitEditorCommand(command)
	if err != nil {
		return EditResult{}, fmt.Errorf("invalid external editor command %q: %w", command, err)
	}
	if len(argv) == 0 || strings.TrimSpace(argv[0]) == "" {
		return EditResult{}, fmt.Errorf("invalid external editor command %q: empty command", command)
	}
	if _, err := cfg.lookPath(argv[0]); err != nil {
		return EditResult{}, fmt.Errorf("external editor %q not found: set VISUAL or EDITOR to an installed editor (for example export EDITOR=\"vim\" or export EDITOR=\"code --wait\")", argv[0])
	}

	tmp, err := os.CreateTemp(cfg.tempDir, editorTempPattern(initial))
	if err != nil {
		return EditResult{}, fmt.Errorf("create editor temp file: %w", err)
	}
	tmpPath := tmp.Name()
	defer func() { _ = os.Remove(tmpPath) }()

	if err := tmp.Chmod(0600); err != nil {
		_ = tmp.Close()
		return EditResult{}, fmt.Errorf("set editor temp file permissions: %w", err)
	}
	if _, err := io.WriteString(tmp, initial); err != nil {
		_ = tmp.Close()
		return EditResult{}, fmt.Errorf("write editor temp file: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return EditResult{}, fmt.Errorf("close editor temp file: %w", err)
	}

	fullArgv := append(append([]string(nil), argv...), tmpPath)
	status, runErr := cfg.run(fullArgv)
	if runErr != nil {
		return EditResult{}, fmt.Errorf("failed to start external editor %q: %w", argv[0], runErr)
	}
	if status != 0 {
		return EditResult{ExitStatus: status}, nil
	}

	data, canceled, err := readEditedFile(tmpPath, MaxExternalEditorBytes)
	if err != nil {
		return EditResult{}, err
	}
	if canceled {
		return EditResult{Canceled: true}, nil
	}
	content := normalizeEditedNewlines(string(data))
	if strings.TrimSpace(content) == "" {
		return EditResult{Canceled: true}, nil
	}
	return EditResult{Content: content}, nil
}

func suspendREPLTerminal(exitRaw func() error) func() {
	if exitRaw != nil {
		_ = exitRaw()
	}
	fd := int(os.Stdin.Fd())
	state := captureTerminalState(fd)
	return func() {
		restoreTerminalState(fd, state)
	}
}
