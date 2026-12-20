package repl

import (
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"runtime"
	"strings"

	"github.com/ergochat/readline"

	"github.com/wgzhao/mongo-go/internal/client"
	"github.com/wgzhao/mongo-go/internal/config"
	"github.com/wgzhao/mongo-go/internal/engine"
)

// filterInputRune maps macOS Option-key composed characters to GNU Readline
// Meta editing commands so Option+F/B/D/H work even when Terminal.app or
// iTerm2 is not configured to send Esc+ for the Option key.
func filterInputRune(r rune) (rune, bool) {
	switch r {
	case 'ƒ': // macOS Option+F -> forward-word
		return readline.MetaForward, true
	case '∫': // macOS Option+B -> backward-word
		return readline.MetaBackward, true
	case '∂': // macOS Option+D -> kill-word
		return readline.MetaDelete, true
	case '˙': // macOS Option+H -> backward-kill-word
		return readline.MetaBackspace, true
	default:
		return r, true
	}
}

func startInterruptHandler(sigCh <-chan os.Signal, session *client.Session, errOut io.Writer, engines ...*engine.Engine) func() {
	done := make(chan struct{})
	exited := make(chan struct{})
	var eng *engine.Engine
	if len(engines) > 0 {
		eng = engines[0]
	}
	go func() {
		defer close(exited)
		for {
			select {
			case <-done:
				return
			case <-sigCh:
				var cancelled bool
				if eng != nil {
					eng.InterruptWatch()
					if eng.InterruptJS() {
						cancelled = true
					}
				}
				if session.CancelActiveOp() {
					cancelled = true
				}
				if cancelled {
					fmt.Fprintln(errOut, "\nOperation cancelled.")
				}
			}
		}
	}()
	return func() {
		close(done)
		<-exited
	}
}

// RunOptions configures the interactive REPL. Zero values preserve the
// default terminal, os.Stdin/Stdout/Stderr, and persistent history behavior.
type RunOptions struct {
	UseColor bool
	// NoHistory disables loading and saving the persistent history file while
	// keeping in-session (in-memory) history usable.
	NoHistory bool
	// HistoryPath overrides the default/MONGO_GO_HISTORY path when non-empty.
	HistoryPath string
	// HistoryLimit overrides the default 1000-entry limit when > 0.
	HistoryLimit int

	Stdin  io.Reader
	Stdout io.Writer
	Stderr io.Writer

	// Optional terminal/test hooks. When nil, readline uses its defaults.
	IsTerminal func() bool
	MakeRaw    func() error
	ExitRaw    func() error

	// completionProvider overrides the metadata provider used by Tab
	// completion in tests; nil uses the engine.
	completionProvider completionProvider

	// ExternalEditor overrides the external editor executor, temp directory,
	// and environment lookup used by the REPL \e meta-command. Nil uses the
	// production defaults (os/exec, os.TempDir, os.LookupEnv, os.Stdin/out/err).
	ExternalEditor *ExternalEditorOptions
}

func replIsInteractive(opts RunOptions) bool {
	if opts.IsTerminal != nil {
		return opts.IsTerminal()
	}
	return stdioIsInteractive()
}

func stdioIsInteractive() bool {
	charDevice := func(f *os.File) bool {
		fi, err := f.Stat()
		if err != nil {
			return false
		}
		if fi.Mode()&os.ModeCharDevice == 0 {
			return false
		}
		if devNull, err := os.Stat(os.DevNull); err == nil && os.SameFile(fi, devNull) {
			return false
		}
		return true
	}
	return charDevice(os.Stdin) && (charDevice(os.Stdout) || charDevice(os.Stderr))
}

// Run starts the interactive REPL with default options.
func Run(session *client.Session, eng *engine.Engine, useColor bool) error {
	return RunWithOptions(session, eng, RunOptions{UseColor: useColor})
}

// RunWithOptions starts the interactive REPL. Persistent history is loaded only
// here (interactive REPL entry), never for pipes, scripts, --eval, or --shell
// init inputs. --no-history (NoHistory) skips loading and writing the file.
func RunWithOptions(session *client.Session, eng *engine.Engine, opts RunOptions) error {
	stdin := opts.Stdin
	if stdin == nil {
		stdin = os.Stdin
	}
	stdout := opts.Stdout
	if stdout == nil {
		stdout = os.Stdout
	}
	stderr := opts.Stderr
	if stderr == nil {
		stderr = os.Stderr
	}

	var store *HistoryStore
	if opts.NoHistory {
		store = NewHistoryStore("", opts.HistoryLimit, nil)
	} else {
		histFile := opts.HistoryPath
		if histFile == "" {
			histFile = HistoryPath()
		}
		store = NewHistoryStore(histFile, opts.HistoryLimit, func(msg string) {
			fmt.Fprintln(stderr, msg)
		})
	}
	eng.SetHistory(store)

	var cachedHighlight atomicHighlightState

	var comp completionProvider = eng
	if opts.completionProvider != nil {
		comp = opts.completionProvider
	}
	cfg := &readline.Config{
		Prompt:                 session.Prompt(),
		HistoryFile:            "",
		HistoryLimit:           1000,
		HistorySearchFold:      true,
		DisableAutoSaveHistory: true,
		Undo:                   true,
		InterruptPrompt:        "^C",
		EOFPrompt:              "exit",
		Stdin:                  stdin,
		Stdout:                 stdout,
		Stderr:                 stderr,
	}
	if opts.HistoryLimit > 0 {
		cfg.HistoryLimit = opts.HistoryLimit
	}
	if replIsInteractive(opts) {
		// Tab completion is enabled only in the interactive REPL prompt. Pipes,
		// scripts, --eval, --shell init, the pager, and \watch never read from
		// this prompt and therefore never trigger completion.
		cfg.AutoComplete = newCompleter(comp)
	}
	if opts.IsTerminal != nil {
		cfg.FuncIsTerminal = opts.IsTerminal
	}
	if opts.MakeRaw != nil {
		cfg.FuncMakeRaw = opts.MakeRaw
	}
	if opts.ExitRaw != nil {
		cfg.FuncExitRaw = opts.ExitRaw
	}
	if opts.UseColor {
		cfg.Painter = func(line []rune, _ int) []rune {
			return highlightLine(line, cachedHighlight.Load())
		}
		cfg.Listener = repaintOnInsertListener
	}
	if runtime.GOOS == "darwin" {
		cfg.FuncFilterInputRune = filterInputRune
	}

	rl, err := readline.NewFromConfig(cfg)
	if err != nil {
		return fmt.Errorf("init readline: %w", err)
	}
	defer rl.Close()

	// Seed readline's in-memory history from the validated/redacted store so
	// arrow-up and Ctrl+R work without readline touching the history file.
	for _, entry := range store.Entries() {
		_ = rl.SaveToHistory(entry)
	}
	store.SetResetHook(func() { rl.ResetHistory() })

	// Ctrl+C during an active database operation cancels only that operation.
	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, os.Interrupt)
	stopSig := startInterruptHandler(sigCh, session, stderr, eng)
	defer func() {
		signal.Stop(sigCh)
		stopSig()
	}()

	loopCfg := replLoopConfig{
		session:         session,
		eng:             eng,
		store:           store,
		stderr:          stderr,
		interactive:     replIsInteractive(opts),
		useColor:        opts.UseColor,
		editor:          opts.ExternalEditor,
		highlight:       &cachedHighlight,
		suspendTerminal: func() func() { return suspendREPLTerminal(cfg.FuncExitRaw) },
	}
	return runREPLLoop(rl, loopCfg)
}

type replLineEditor interface {
	ReadLine() (string, error)
	SetPrompt(string)
	SaveToHistory(string) error
}

type replLoopConfig struct {
	session         *client.Session
	eng             *engine.Engine
	store           *HistoryStore
	stderr          io.Writer
	interactive     bool
	useColor        bool
	editor          *ExternalEditorOptions
	highlight       *atomicHighlightState
	suspendTerminal func() func()
}

func runREPLLoop(le replLineEditor, cfg replLoopConfig) (retErr error) {
	defer func() {
		if r := recover(); r != nil {
			msg := config.RedactText(fmt.Sprintf("%v", r))
			if cfg.stderr != nil {
				fmt.Fprintf(cfg.stderr, "Error: internal error (recovered from panic): %s\n", msg)
			}
			retErr = fmt.Errorf("internal error (recovered from panic): %s", msg)
		}
	}()

	var buf strings.Builder
	cachedHighlight := cfg.highlight
	if cachedHighlight == nil {
		cachedHighlight = &atomicHighlightState{}
	}

	suspendTerminal := cfg.suspendTerminal
	if suspendTerminal == nil {
		suspendTerminal = func() func() { return suspendREPLTerminal(nil) }
	}

	for {
		if buf.Len() == 0 {
			le.SetPrompt(cfg.session.Prompt())
		} else {
			le.SetPrompt("... ")
		}

		line, err := le.ReadLine()
		if err != nil {
			if errors.Is(err, readline.ErrInterrupt) {
				buf.Reset()
				cachedHighlight.Store(highlightState{})
				continue
			}
			if errors.Is(err, io.EOF) {
				return nil
			}
			return err
		}

		if cfg.interactive {
			if args, matched := parseEditCommandLine(line); matched {
				if exit := handleEditCommandLine(le, cfg, &buf, cachedHighlight, args, suspendTerminal); exit {
					return nil
				}
				continue
			}
		}

		// Redact credentials before recording in memory/persistent history.
		// Keep readline's in-memory history in sync only when the store
		// actually recorded the line (so consecutive duplicates do not appear
		// twice in up-arrow history).
		_ = recordHistoryIfNew(cfg.store, le.SaveToHistory, line)

		if buf.Len() > 0 {
			buf.WriteByte('\n')
		}
		buf.WriteString(line)

		code := buf.String()
		if engine.IsIncomplete(code) {
			if cfg.useColor {
				cachedHighlight.Store(scanHighlightState(code))
			}
			continue
		}
		buf.Reset()
		cachedHighlight.Store(highlightState{})

		shouldExit, evalErr := safeEval(cfg.eng, code)
		if evalErr != nil {
			fmt.Fprintf(cfg.stderr, "Error: %s\n", config.RedactText(evalErr.Error()))
		}
		if shouldExit {
			return nil
		}
	}
}

func safeEval(eng *engine.Engine, code string) (shouldExit bool, err error) {
	return evalWithRecover(func() (bool, error) {
		return eng.Eval(code)
	})
}

func evalWithRecover(fn func() (bool, error)) (shouldExit bool, err error) {
	defer func() {
		if r := recover(); r != nil {
			msg := config.RedactText(fmt.Sprintf("%v", r))
			shouldExit = false
			err = fmt.Errorf("internal error (recovered from panic): %s", msg)
		}
	}()
	return fn()
}

// parseEditCommandLine recognizes a standalone \e meta-command (optionally
// with trailing semicolons) and returns any extra arguments so callers can
// report a usage error without launching an editor.
func parseEditCommandLine(line string) ([]string, bool) {
	clean := strings.TrimRight(strings.TrimSpace(line), "; ")
	if clean == "" {
		return nil, false
	}
	fields := strings.Fields(clean)
	if len(fields) == 0 || !strings.EqualFold(fields[0], `\e`) {
		return nil, false
	}
	return fields[1:], true
}

func handleEditCommandLine(
	le replLineEditor,
	cfg replLoopConfig,
	buf *strings.Builder,
	cachedHighlight *atomicHighlightState,
	args []string,
	suspendTerminal func() func(),
) bool {
	if len(args) > 0 {
		fmt.Fprintln(cfg.stderr, `Error: usage: \e (opens the current input buffer in an external editor; no arguments are accepted)`)
		return false
	}
	initial := buf.String()
	restoreTerminal := suspendTerminal()
	var (
		result EditResult
		err    error
	)
	func() {
		defer func() {
			if restoreTerminal != nil {
				restoreTerminal()
			}
		}()
		result, err = EditBuffer(initial, cfg.editor)
	}()
	if err != nil {
		fmt.Fprintf(cfg.stderr, "Error: %s\n", config.RedactText(err.Error()))
		return false
	}
	if result.ExitStatus != 0 {
		fmt.Fprintf(cfg.stderr, "Editor exited with status %d; nothing executed.\n", result.ExitStatus)
		return false
	}
	if result.Canceled {
		return false
	}

	// Clear the accumulated buffer only after the editor produced executable
	// content; failures and cancellation above preserve it for retry.
	buf.Reset()
	cachedHighlight.Store(highlightState{})

	// The \e command itself is never recorded; the edited content enters
	// history (redacted) like ordinary REPL input lines.
	for _, line := range strings.Split(result.Content, "\n") {
		if strings.TrimSpace(line) == "" {
			continue
		}
		_ = recordHistoryIfNew(cfg.store, le.SaveToHistory, line)
	}

	shouldExit, pending := evalEditedInput(cfg.eng, result.Content, cfg.stderr)
	if pending != "" {
		// Match ordinary REPL input behavior: an edited block that still ends
		// in an incomplete statement (unclosed JS block, open quote, multi-line
		// SQL without its terminating semicolon) stays in the continuation
		// buffer for the "... " prompt (or another \e edit) instead of
		// reporting a syntax error and discarding it.
		buf.WriteString(pending)
		cachedHighlight.Store(scanHighlightState(pending))
	}
	return shouldExit
}

func evalEditedInput(eng *engine.Engine, content string, stderr io.Writer) (bool, string) {
	var buf strings.Builder
	for _, line := range strings.Split(content, "\n") {
		if buf.Len() > 0 {
			buf.WriteByte('\n')
		}
		buf.WriteString(line)
		code := buf.String()
		if engine.IsIncomplete(code) {
			continue
		}
		buf.Reset()
		if strings.TrimSpace(code) == "" {
			continue
		}
		shouldExit, evalErr := safeEval(eng, code)
		if evalErr != nil {
			fmt.Fprintf(stderr, "Error: %s\n", config.RedactText(evalErr.Error()))
		}
		if shouldExit {
			return true, ""
		}
	}
	if buf.Len() > 0 {
		code := buf.String()
		if strings.TrimSpace(code) != "" {
			if engine.IsIncomplete(code) {
				return false, code
			}
			shouldExit, evalErr := safeEval(eng, code)
			if evalErr != nil {
				fmt.Fprintf(stderr, "Error: %s\n", config.RedactText(evalErr.Error()))
			}
			if shouldExit {
				return true, ""
			}
		}
	}
	return false, ""
}
