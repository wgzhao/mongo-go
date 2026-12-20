package main

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"github.com/wgzhao/mongo-go/internal/client"
	"github.com/wgzhao/mongo-go/internal/config"
	"github.com/wgzhao/mongo-go/internal/engine"
	"github.com/wgzhao/mongo-go/internal/output"
	"github.com/wgzhao/mongo-go/internal/repl"
)

var (
	version   = "0.1.0-dev"
	commit    = "none"
	buildTime = "unknown"
)

func main() {
	os.Exit(run())
}

func run() int {
	opts, fs, err := config.Parse(os.Args[1:])
	if err != nil {
		fmt.Fprintf(os.Stderr, "Error: %s\n", config.RedactText(err.Error()))
		return 2
	}

	if opts.Help {
		fmt.Println("Usage: mongo-go [options] [connection string or db] [file.js ...]")
		fmt.Println("\nOptions:")
		fs.PrintDefaults()
		fmt.Println(`
Authentication & password priority:
  1. Explicit -p <value> / --password=<value>
  2. Bare -p (prompts for a password interactively)
  3. MONGO_GO_PASSWORD environment variable (when a profile/username needs a password)
  4. Interactive prompt on a TTY; non-TTY exits with code 1 without connecting

Profiles never store plaintext passwords. Use MONGO_GO_PASSWORD or -p when connecting.

Write safety (--readonly / --dry-run / --yes):
  --readonly   Block every write operation client-side (exit 3). This is a shell guard,
               not a substitute for a server-side read-only database user.
  --dry-run    Preview writes on stderr ("[dry-run] NOT EXECUTED: ..." and
               "DRY-RUN: nothing executed") without executing them; read queries run.
               JS write methods return {acknowledged:false, dryRun:true}.
               Unknown server commands are refused under --dry-run (exit 3).
  --yes, -y    Confirm destructive operations in non-interactive runs (-f/--eval/stdin);
               in the REPL, destructive operations prompt unless --yes is set.
  Priority: --readonly > --dry-run > destructive confirmation (--yes / REPL) > execute.
  SQL UPDATE/DELETE without WHERE or with a tautological WHERE (TRUE, 1, 1=1 and
  their AND combinations) are destructive: they need --yes outside the REPL, or
  confirmation inside the REPL, or --dry-run to preview.

Exit codes:
  0  success (including --dry-run runs that previewed no writes)
  1  query / syntax / runtime / unknown help topic / missing password error
  2  command-line usage error (unknown flag, invalid flag value)
  3  safety refusal (--readonly, unknown command under --dry-run, destructive without --yes)
  4  --dry-run previewed at least one write operation

Interactive help:
  help() / help("<topic>")     Show overview or topic help
  Topics: sql, find, format, crud, index, describe, cluster, shell`)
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

	// Scrub legacy plaintext credentials from the persistent history file before
	// any new commands are written.
	if histPath := repl.HistoryPath(); histPath != "" {
		if _, cerr := config.CleanHistoryFile(histPath); cerr != nil {
			fmt.Fprintf(os.Stderr, "Warning: failed to clean history file: %s\n", config.RedactText(cerr.Error()))
		}
	}

	if err := resolveAuth(opts, os.Getenv, promptPassword, isTerminal(os.Stdin)); err != nil {
		fmt.Fprintf(os.Stderr, "Error: %s\n", config.RedactText(err.Error()))
		return 1
	}

	nonInteractive := len(opts.Eval) > 0 || len(opts.Files) > 0 || !isTerminal(os.Stdin)

	ctx := context.Background()
	session, err := client.Connect(ctx, opts)
	if err != nil {
		fmt.Fprintf(os.Stderr, "Error: %s\n", config.RedactText(err.Error()))
		return 1
	}
	defer session.Close(context.Background())

	if !opts.Quiet && !nonInteractive {
		fmt.Printf("mongo-go %s (pure Go MongoDB Shell)\n", version)
		if session.Connected() {
			fmt.Printf("Connecting to:  %s\n", opts.RedactedURI())
			if info := session.ServerInfo(); info.Version != "" {
				fmt.Printf("Using MongoDB:  %s\n", info.Version)
			}
		} else {
			fmt.Println("Running in --nodb mode")
		}
		fmt.Println(`Type "help" for help, "exit" to quit.`)
	}

	useColor := shouldUseColor(opts.NoColor, isTerminal(os.Stdout), os.Getenv("NO_COLOR"))
	formatter := output.New(os.Stdout, opts.JSON, useColor)
	eng := engine.New(session, formatter)
	defer eng.Close()
	eng.SetSafetyPolicy(engine.SafetyPolicy{
		ReadOnly: opts.ReadOnly,
		DryRun:   opts.DryRun,
		Yes:      opts.Yes,
	})
	eng.SetInteractive(!nonInteractive)
	if opts.MaxRowsSet {
		eng.SetMaxRows(opts.MaxRows)
	} else if !nonInteractive {
		eng.SetMaxRows(engine.DefaultInteractiveMaxRows)
	}
	if opts.SlowQuery > 0 {
		eng.SetSlowThreshold(opts.SlowQuery)
	}

	if code, done := evalExprsTo(eng, opts.Eval, os.Stderr); done {
		return code
	}

	if len(opts.Files) > 0 {
		if code, ok := evalFilesTo(eng, opts.Files, os.Stderr); ok {
			return code
		}
	}
	if len(opts.Eval) > 0 || len(opts.Files) > 0 {
		return eng.FinalExitCode()
	}

	if !isTerminal(os.Stdin) {
		return evalStdin(os.Stdin, eng)
	}

	// Only the interactive REPL session may prompt for destructive confirmation.
	eng.SetREPL(true)
	if err := repl.Run(session, eng, useColor); err != nil {
		fmt.Fprintf(os.Stderr, "Error: %s\n", config.RedactText(err.Error()))
		return 1
	}
	return eng.FinalExitCode()
}

// exitCodeForError maps engine errors to the CLI exit-code contract:
// WriteGuard safety refusals return 3, all other errors return 1.
func exitCodeForError(err error) int {
	if engine.IsSecurityError(err) {
		return 3
	}
	return 1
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

func evalExprsTo(eng *engine.Engine, exprs []string, stderr io.Writer) (int, bool) {
	for _, expr := range exprs {
		exit, err := eng.Eval(expr)
		if err != nil {
			fmt.Fprintf(stderr, "Error: %s\n", config.RedactText(err.Error()))
			return exitCodeForError(err), true
		}
		if exit {
			return eng.FinalExitCode(), true
		}
	}
	return 0, false
}

func evalFilesTo(eng *engine.Engine, files []string, stderr io.Writer) (int, bool) {
	for _, path := range files {
		if err := eng.EvalFile(path); err != nil {
			fmt.Fprintf(stderr, "Error: %s\n", config.RedactText(err.Error()))
			return exitCodeForError(err), true
		}
		if eng.ExitRequested() {
			return eng.FinalExitCode(), true
		}
	}
	return eng.FinalExitCode(), false
}

func evalStdin(r io.Reader, eng *engine.Engine) int {
	return evalStdinTo(r, eng, os.Stderr)
}

func evalStdinTo(r io.Reader, eng *engine.Engine, stderr io.Writer) int {
	const sqlLookaheadTimeout = 20 * time.Millisecond

	type stdinLine struct {
		text string
		line int
		err  error
	}

	lineCh := make(chan stdinLine, 16)
	doneCh := make(chan struct{})
	readerDone := make(chan struct{})
	defer func() {
		close(doneCh)
		select {
		case <-readerDone:
		default:
			if c, ok := r.(io.Closer); ok {
				_ = c.Close()
				select {
				case <-readerDone:
				case <-time.After(100 * time.Millisecond):
				}
			}
		}
	}()
	go func() {
		defer close(readerDone)
		defer close(lineCh)
		br := bufio.NewReader(r)
		lineNo := 0
		for {
			line, err := br.ReadString('\n')
			if err != nil && err != io.EOF {
				select {
				case lineCh <- stdinLine{err: err}:
				case <-doneCh:
				}
				return
			}
			if len(line) > 0 {
				lineNo++
				line = strings.TrimSuffix(line, "\n")
				line = strings.TrimSuffix(line, "\r")
				select {
				case lineCh <- stdinLine{text: line, line: lineNo}:
				case <-doneCh:
					return
				}
			}
			if err == io.EOF {
				return
			}
		}
	}()

	type pendingLine struct {
		text string
		line int
	}
	var pending []pendingLine
	nextLine := func() (string, int, bool, error) {
		if len(pending) > 0 {
			l := pending[0]
			pending = pending[1:]
			return l.text, l.line, true, nil
		}
		item, ok := <-lineCh
		if !ok {
			return "", 0, false, nil
		}
		if item.err != nil {
			return "", 0, false, item.err
		}
		return item.text, item.line, true, nil
	}

	peekLine := func(timeout time.Duration) (string, int, bool, bool, error) {
		if len(pending) > 0 {
			l := pending[0]
			pending = pending[1:]
			return l.text, l.line, true, true, nil
		}
		timer := time.NewTimer(timeout)
		defer timer.Stop()
		select {
		case item, ok := <-lineCh:
			if !ok {
				return "", 0, false, true, nil
			}
			if item.err != nil {
				return "", 0, false, true, item.err
			}
			return item.text, item.line, true, true, nil
		case <-timer.C:
			return "", 0, false, false, nil
		}
	}

	var buf strings.Builder
	stmtLine := 0
	for {
		line, lineNo, ok, err := nextLine()
		if err != nil {
			fmt.Fprintf(stderr, "Error reading stdin: %v\n", err)
			return 1
		}
		if !ok {
			break
		}
		if buf.Len() == 0 && engine.IsSQLCommentOrBlank(line) {
			continue
		}
		if buf.Len() == 0 {
			stmtLine = lineNo
		} else {
			buf.WriteByte('\n')
		}
		buf.WriteString(line)

		if engine.IsIncomplete(buf.String()) {
			continue
		}

		if engine.NeedsSQLLookahead(buf.String()) {
			var skipped []string
			continued := false
			for {
				next, nextLineNo, hasNext, ready, perr := peekLine(sqlLookaheadTimeout)
				if perr != nil {
					fmt.Fprintf(stderr, "Error reading stdin: %v\n", perr)
					return 1
				}
				if !ready || !hasNext {
					break
				}
				if engine.IsSQLCommentOrBlank(next) {
					skipped = append(skipped, next)
					continue
				}
				if engine.IsSQLContinuation(buf.String(), next) {
					for _, s := range skipped {
						buf.WriteByte('\n')
						buf.WriteString(s)
					}
					buf.WriteByte('\n')
					buf.WriteString(next)
					continued = true
				} else {
					pending = append([]pendingLine{{text: next, line: nextLineNo}}, pending...)
				}
				break
			}
			if continued && (engine.IsIncomplete(buf.String()) || engine.NeedsSQLLookahead(buf.String())) {
				continue
			}
		}

		stmt := buf.String()
		buf.Reset()
		if engine.IsSQLCommentOrBlank(stmt) {
			stmtLine = 0
			continue
		}
		exit, err := eng.EvalAt(stmt, stmtLine, 1)
		stmtLine = 0
		if err != nil {
			fmt.Fprintf(stderr, "Error: %s\n", config.RedactText(err.Error()))
			return exitCodeForError(err)
		}
		if exit {
			return eng.FinalExitCode()
		}
	}

	if buf.Len() > 0 {
		stmt := buf.String()
		if !engine.IsSQLCommentOrBlank(stmt) {
			if stmtLine == 0 {
				stmtLine = 1
			}
			exit, err := eng.EvalAt(stmt, stmtLine, 1)
			if err != nil {
				fmt.Fprintf(stderr, "Error: %s\n", config.RedactText(err.Error()))
				return exitCodeForError(err)
			}
			if exit {
				return eng.FinalExitCode()
			}
		}
	}
	return eng.FinalExitCode()
}

func handleProfileActions(opts *config.Options) (bool, int) {
	return handleProfileActionsTo(opts, os.Stdout, os.Stderr)
}

func handleProfileActionsTo(opts *config.Options, stdout, stderr io.Writer) (bool, int) {
	if !opts.ListProfiles && opts.SaveProfile == "" && opts.DeleteProfile == "" {
		return false, 0
	}

	cfgPath, err := config.ResolveProfilePath(opts.ConfigFile)
	if err != nil {
		fmt.Fprintf(stderr, "Error: %s\n", config.RedactText(err.Error()))
		return true, 1
	}

	if opts.ListProfiles {
		store, err := config.LoadProfileStore(cfgPath)
		if err != nil {
			fmt.Fprintf(stderr, "Error: %s\n", config.RedactText(err.Error()))
			return true, 1
		}
		names := store.Names()
		if len(names) == 0 {
			fmt.Fprintf(stdout, "No saved profiles in %s\n", cfgPath)
			return true, 0
		}
		maxLen := 0
		for _, n := range names {
			if len(n) > maxLen {
				maxLen = len(n)
			}
		}
		for _, n := range names {
			fmt.Fprintf(stdout, "%-*s  %s\n", maxLen, n, store.Profiles[n].RedactedSummary())
		}
		return true, 0
	}

	if opts.SaveProfile != "" {
		if err := config.ValidateProfileName(opts.SaveProfile); err != nil {
			fmt.Fprintf(stderr, "Error: %s\n", config.RedactText(err.Error()))
			return true, 2
		}
		store, err := config.LoadProfileStore(cfgPath)
		if err != nil {
			fmt.Fprintf(stderr, "Error: %s\n", config.RedactText(err.Error()))
			return true, 1
		}
		p := config.ProfileFromOptions(opts)
		store.Profiles[opts.SaveProfile] = p
		if err := config.SaveProfileStore(cfgPath, store); err != nil {
			fmt.Fprintf(stderr, "Error: %s\n", config.RedactText(err.Error()))
			return true, 1
		}
		fmt.Fprintf(stdout, "Saved profile %q (%s) to %s\n", opts.SaveProfile, p.RedactedSummary(), cfgPath)
		if opts.HasPasswordToStrip() {
			fmt.Fprintln(stderr, "Warning: password was not saved to profile; set the MONGO_GO_PASSWORD environment variable or pass -p when connecting.")
		}
		return true, 0
	}

	if opts.DeleteProfile != "" {
		store, err := config.LoadProfileStore(cfgPath)
		if err != nil {
			fmt.Fprintf(stderr, "Error: %s\n", config.RedactText(err.Error()))
			return true, 1
		}
		if _, ok := store.Profiles[opts.DeleteProfile]; !ok {
			fmt.Fprintf(stderr, "Error: profile %q not found in %s\n", opts.DeleteProfile, cfgPath)
			return true, 1
		}
		delete(store.Profiles, opts.DeleteProfile)
		if err := config.SaveProfileStore(cfgPath, store); err != nil {
			fmt.Fprintf(stderr, "Error: %s\n", config.RedactText(err.Error()))
			return true, 1
		}
		fmt.Fprintf(stdout, "Deleted profile %q from %s\n", opts.DeleteProfile, cfgPath)
		return true, 0
	}

	return false, 0
}
