package main

import (
	"context"
	"fmt"
	"io"
	"os"

	"github.com/wgzhao/mongo-go/internal/client"
	"github.com/wgzhao/mongo-go/internal/completion"
	"github.com/wgzhao/mongo-go/internal/config"
	"github.com/wgzhao/mongo-go/internal/engine"
	"github.com/wgzhao/mongo-go/internal/hints"
	"github.com/wgzhao/mongo-go/internal/output"
	"github.com/wgzhao/mongo-go/internal/repl"
)

var (
	version   = "1.0.0-rc1"
	commit    = "none"
	buildTime = "unknown"
)

func main() {
	os.Exit(run())
}

func run() int {
	if compArgs, ok := config.CompletionCommandArgs(os.Args[1:]); ok {
		return handleCompletionArgs(compArgs, os.Stdout, os.Stderr)
	}

	opts, fs, err := config.Parse(os.Args[1:])
	if err != nil {
		fmt.Fprintf(os.Stderr, "Error: %s\n", config.RedactText(err.Error()))
		return 2
	}

	if opts.Help {
		printUsage(fs)
		return 0
	}

	if opts.Version {
		fmt.Printf("mongo-go %s (commit %s, built %s)\n", version, commit, buildTime)
		return 0
	}

	for _, warning := range opts.SecurityWarnings {
		fmt.Fprintf(os.Stderr, "Warning: %s\n", warning)
	}

	if handled, code := handleProfileActions(opts); handled {
		return code
	}

	if err := resolveAuth(opts, os.Getenv, promptPassword, isTerminal(os.Stdin)); err != nil {
		fmt.Fprintf(os.Stderr, "Error: %s\n", config.RedactText(err.Error()))
		return 1
	}

	stdinTTY := isTerminal(os.Stdin)
	ctx := context.Background()
	session, err := client.Connect(ctx, opts)
	if err != nil {
		fmt.Fprintf(os.Stderr, "Error: %s\n", config.RedactText(err.Error()))
		return 1
	}
	defer session.Close(context.Background())

	stdoutTTY := isTerminal(os.Stdout)
	useColor := shouldUseColor(opts.NoColor, stdoutTTY, os.Getenv("NO_COLOR"))
	formatter := output.New(os.Stdout, opts.JSON, useColor)
	eng := engine.New(session, formatter)
	defer eng.Close()
	eng.SetErrOut(os.Stderr)
	eng.SetPager(output.NewPager(os.LookupEnv, stdoutTTY))
	eng.SetStdoutTTY(stdoutTTY)
	eng.SetConnectBase(opts)
	eng.SetConnector(func(ctx context.Context, connectOpts *config.Options) (*client.Session, error) {
		if err := resolveAuth(connectOpts, os.Getenv, promptPassword, isTerminal(os.Stdin)); err != nil {
			return nil, err
		}
		return client.Connect(ctx, connectOpts)
	})

	printBanner := func() {
		writeBanner(os.Stdout, version, opts, session)
	}
	runREPL := func(s *client.Session, e *engine.Engine, useColor bool) error {
		return repl.RunWithOptions(s, e, repl.RunOptions{
			UseColor:  useColor,
			NoHistory: opts.NoHistory,
			Stdin:     os.Stdin,
			Stdout:    os.Stdout,
			Stderr:    os.Stderr,
		})
	}
	return runSessionIOWithHints(session, eng, opts, os.Stdin, os.Stderr, stdinTTY, useColor, printBanner, runREPL, startupHints{
		Enabled:   true,
		StatePath: hints.DefaultStatePath(),
		Out:       os.Stdout,
	})
}

// startupHints configures the one-time first-run REPL hints printed after the
// banner and before the prompt. The zero value disables automatic hints (used
// by tests that call runSessionIO directly). Out defaults to os.Stdout.
type startupHints struct {
	Enabled   bool
	StatePath string
	Out       io.Writer
}

// resolveRunMode determines whether the initial script/eval phase is
// non-interactive and whether the session should enter the interactive REPL.
// stdinIsTTY is injected so unit tests do not depend on a real terminal.
func resolveRunMode(opts *config.Options, stdinIsTTY bool) (nonInteractive, enterREPL bool) {
	hasInit := len(opts.Eval) > 0 || len(opts.Files) > 0
	nonInteractive = hasInit || !stdinIsTTY
	enterREPL = stdinIsTTY && (opts.Shell || !hasInit)
	return nonInteractive, enterREPL
}

// runSessionIO executes optional --eval / file init inputs, optional stdin, and
// the interactive REPL with injectable input, terminal state, banner, and REPL
// runner. It returns the process exit code.
func runSessionIO(
	session *client.Session,
	eng *engine.Engine,
	opts *config.Options,
	stdin io.Reader,
	stderr io.Writer,
	stdinIsTTY bool,
	useColor bool,
	printBanner func(),
	runREPL func(*client.Session, *engine.Engine, bool) error,
) int {
	return runSessionIOWithHints(session, eng, opts, stdin, stderr, stdinIsTTY, useColor, printBanner, runREPL, startupHints{})
}

// runSessionIOWithHints is runSessionIO with configurable first-run hints
// state/output so tests can inject a temporary state path without touching the
// real user config directory.
func runSessionIOWithHints(
	session *client.Session,
	eng *engine.Engine,
	opts *config.Options,
	stdin io.Reader,
	stderr io.Writer,
	stdinIsTTY bool,
	useColor bool,
	printBanner func(),
	runREPL func(*client.Session, *engine.Engine, bool) error,
	startup startupHints,
) int {
	nonInteractive, enterREPL := resolveRunMode(opts, stdinIsTTY)
	hasInit := len(opts.Eval) > 0 || len(opts.Files) > 0

	eng.SetErrOut(stderr)
	eng.SetConnectBase(opts)
	eng.SetSafetyPolicy(engine.SafetyPolicy{
		ReadOnly: opts.ReadOnly,
		DryRun:   opts.DryRun,
		Yes:      opts.Yes,
	})
	eng.SetInteractive(!nonInteractive)
	eng.SetTrackJSVars(enterREPL)
	eng.SetREPL(false)
	if opts.MaxRowsSet {
		eng.SetMaxRows(opts.MaxRows)
	}
	if opts.SlowQuery > 0 {
		eng.SetSlowThreshold(opts.SlowQuery)
	}

	if code, done := evalExprsTo(eng, opts.Eval, stderr); done {
		return code
	}

	if len(opts.Files) > 0 {
		if code, done := evalFilesTo(eng, opts.Files, stderr); done {
			return code
		}
	}
	if hasInit {
		if !enterREPL || eng.SecurityBlocked() || eng.DryRunPreviewed() {
			return eng.FinalExitCode()
		}
	}

	if !enterREPL {
		if !hasInit && !stdinIsTTY {
			return evalStdinTo(stdin, eng, stderr)
		}
		return eng.FinalExitCode()
	}

	// Init scripts run with normal non-REPL defaults (unlimited SELECT rows
	// unless --max-rows or a script \limit set it). Apply the interactive
	// default only once the REPL is actually entered, and never overwrite an
	// explicit --max-rows or script \limit value.
	if !opts.MaxRowsSet && !eng.MaxRowsExplicit() {
		eng.SetMaxRows(engine.DefaultInteractiveMaxRows)
	}
	if hasInit {
		eng.SetInteractive(true)
	}
	// Init-script leftovers transition before the REPL starts: a \out export
	// is flushed and closed so REPL output returns to stdout, and the
	// previous-query record is cleared so \watch cannot replay init queries.
	if path, closed, err := eng.CloseOutForREPL(); closed {
		if err != nil {
			fmt.Fprintf(stderr, "Warning: failed to close \\out output file from init script before entering REPL: %s\n", config.RedactText(err.Error()))
		} else {
			fmt.Fprintf(stderr, "Note: closed \\out output file from init script before entering REPL (%s)\n", config.RedactText(path))
		}
	}
	eng.ResetPreviousQueryForREPL()
	if printBanner != nil {
		printBanner()
	}
	if startup.Enabled && !opts.Quiet && hints.Claim(startup.StatePath) {
		hintOut := startup.Out
		if hintOut == nil {
			hintOut = os.Stdout
		}
		fmt.Fprint(hintOut, engine.HintsText(session != nil && session.Connected()))
	}
	// Only the interactive REPL session may prompt for destructive confirmation.
	eng.SetREPL(true)
	if err := runREPL(session, eng, useColor); err != nil {
		fmt.Fprintf(stderr, "Error: %s\n", config.RedactText(err.Error()))
		return 1
	}
	return eng.FinalExitCode()
}

// writeBanner prints the startup banner using the session's final connection
// state (after any --shell init scripts have run, including \connect switches).
// Passwords are always redacted; host, database, and username remain visible.
func writeBanner(w io.Writer, ver string, opts *config.Options, session *client.Session) {
	if opts != nil && opts.Quiet {
		return
	}
	fmt.Fprintf(w, "mongo-go %s (pure Go MongoDB Shell)\n", ver)
	if session != nil && session.Connected() {
		info := session.ConnectionInfo()
		uri := info.RedactedURI
		if uri == "" && opts != nil {
			uri = opts.RedactedURI()
		}
		fmt.Fprintf(w, "Connecting to:  %s\n", config.RedactText(uri))
		host := info.Host
		if host == "" && opts != nil {
			host = opts.Host
		}
		if host != "" {
			fmt.Fprintf(w, "Host:           %s\n", config.RedactText(host))
		}
		fmt.Fprintf(w, "Database:       %s\n", config.RedactText(session.CurrentDB()))
		username := info.Username
		if username == "" {
			username = "(none)"
		}
		fmt.Fprintf(w, "Username:       %s\n", config.RedactText(username))
		if sinfo := session.ServerInfo(); sinfo.Version != "" {
			fmt.Fprintf(w, "Using MongoDB:  %s\n", sinfo.Version)
		}
	} else {
		fmt.Fprintln(w, "Running in --nodb mode")
	}
	fmt.Fprintln(w, `Type "help" for help, "exit" to quit.`)
}

// exitCodeForError maps engine errors to the CLI exit-code contract:
// WriteGuard safety refusals return 3, all other errors return 1.
func exitCodeForError(err error) int {
	if engine.IsSecurityError(err) {
		return 3
	}
	return 1
}

func handleCompletionArgs(args []string, stdout, stderr io.Writer) int {
	if len(args) != 1 {
		fmt.Fprintln(stderr, "Error: usage: mongo-go completion <bash|zsh|fish>")
		return 2
	}
	script, err := completion.Generate(args[0])
	if err != nil {
		fmt.Fprintf(stderr, "Error: %s\n", err.Error())
		fmt.Fprintln(stderr, "Usage: mongo-go completion <bash|zsh|fish>")
		return 2
	}
	if _, err := io.WriteString(stdout, script); err != nil {
		fmt.Fprintf(stderr, "Error: failed to write completion script: %s\n", err.Error())
		return 1
	}
	return 0
}

func shouldUseColor(noColorFlag bool, stdoutIsTTY bool, noColorEnv string) bool {
	if noColorFlag || !stdoutIsTTY {
		return false
	}
	return noColorEnv == ""
}

func isTerminal(f *os.File) bool {
	fi, err := f.Stat()
	if err != nil {
		return false
	}
	if (fi.Mode() & os.ModeCharDevice) == 0 {
		return false
	}
	// /dev/null (and the Windows NUL device) is a character device but is not
	// an interactive terminal; treat it as non-TTY so redirected/empty stdin
	// never hangs waiting for a password prompt.
	if devNull, err := os.Stat(os.DevNull); err == nil && os.SameFile(fi, devNull) {
		return false
	}
	return true
}
