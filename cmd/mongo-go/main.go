package main

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"github.com/ergochat/readline"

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
		fmt.Fprintf(os.Stderr, "Error: %v\n", err)
		return 2
	}

	if opts.Help {
		fmt.Println("Usage: mongo-go [options] [connection string or db] [file.js ...]")
		fmt.Println("\nOptions:")
		fs.PrintDefaults()
		return 0
	}

	if opts.Version {
		fmt.Printf("mongo-go %s (commit %s, built %s)\n", version, commit, buildTime)
		return 0
	}

	if handled, code := handleProfileActions(opts); handled {
		return code
	}

	if !opts.NoDB && opts.PromptPassword && isTerminal(os.Stdin) {
		rl, err := readline.New("")
		if err == nil {
			pw, perr := rl.ReadPassword("Enter password: ")
			_ = rl.Close()
			if perr != nil {
				fmt.Fprintf(os.Stderr, "Error reading password: %v\n", perr)
				return 1
			}
			opts.Password = string(pw)
		}
	}

	nonInteractive := len(opts.Eval) > 0 || len(opts.Files) > 0 || !isTerminal(os.Stdin)

	ctx := context.Background()
	session, err := client.Connect(ctx, opts)
	if err != nil {
		fmt.Fprintf(os.Stderr, "Error: %v\n", err)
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
		return eng.ExitCode()
	}

	if !isTerminal(os.Stdin) {
		return evalStdin(os.Stdin, eng)
	}

	if err := repl.Run(session, eng, useColor); err != nil {
		fmt.Fprintf(os.Stderr, "Error: %v\n", err)
		return 1
	}
	return eng.ExitCode()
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
	return (fi.Mode() & os.ModeCharDevice) != 0
}

func evalExprsTo(eng *engine.Engine, exprs []string, stderr io.Writer) (int, bool) {
	for _, expr := range exprs {
		exit, err := eng.Eval(expr)
		if err != nil {
			fmt.Fprintf(stderr, "Error: %v\n", err)
			return 1, true
		}
		if exit {
			return eng.ExitCode(), true
		}
	}
	return 0, false
}

func evalFilesTo(eng *engine.Engine, files []string, stderr io.Writer) (int, bool) {
	for _, path := range files {
		if err := eng.EvalFile(path); err != nil {
			fmt.Fprintf(stderr, "Error: %v\n", err)
			return 1, true
		}
		if eng.ExitRequested() {
			return eng.ExitCode(), true
		}
	}
	return eng.ExitCode(), false
}

func evalStdin(r io.Reader, eng *engine.Engine) int {
	return evalStdinTo(r, eng, os.Stderr)
}

func evalStdinTo(r io.Reader, eng *engine.Engine, stderr io.Writer) int {
	const sqlLookaheadTimeout = 20 * time.Millisecond

	type stdinLine struct {
		text string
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
				line = strings.TrimSuffix(line, "\n")
				line = strings.TrimSuffix(line, "\r")
				select {
				case lineCh <- stdinLine{text: line}:
				case <-doneCh:
					return
				}
			}
			if err == io.EOF {
				return
			}
		}
	}()

	var pending []string
	nextLine := func() (string, bool, error) {
		if len(pending) > 0 {
			l := pending[0]
			pending = pending[1:]
			return l, true, nil
		}
		item, ok := <-lineCh
		if !ok {
			return "", false, nil
		}
		if item.err != nil {
			return "", false, item.err
		}
		return item.text, true, nil
	}

	peekLine := func(timeout time.Duration) (string, bool, bool, error) {
		if len(pending) > 0 {
			l := pending[0]
			pending = pending[1:]
			return l, true, true, nil
		}
		timer := time.NewTimer(timeout)
		defer timer.Stop()
		select {
		case item, ok := <-lineCh:
			if !ok {
				return "", false, true, nil
			}
			if item.err != nil {
				return "", false, true, item.err
			}
			return item.text, true, true, nil
		case <-timer.C:
			return "", false, false, nil
		}
	}

	var buf strings.Builder
	for {
		line, ok, err := nextLine()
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
		if buf.Len() > 0 {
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
				next, hasNext, ready, perr := peekLine(sqlLookaheadTimeout)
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
					pending = append([]string{next}, pending...)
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
			continue
		}
		exit, err := eng.Eval(stmt)
		if err != nil {
			fmt.Fprintf(stderr, "Error: %v\n", err)
			return 1
		}
		if exit {
			return eng.ExitCode()
		}
	}

	if buf.Len() > 0 {
		stmt := buf.String()
		if !engine.IsSQLCommentOrBlank(stmt) {
			exit, err := eng.Eval(stmt)
			if err != nil {
				fmt.Fprintf(stderr, "Error: %v\n", err)
				return 1
			}
			if exit {
				return eng.ExitCode()
			}
		}
	}
	return eng.ExitCode()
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
		fmt.Fprintf(stderr, "Error: %v\n", err)
		return true, 1
	}

	if opts.ListProfiles {
		store, err := config.LoadProfileStore(cfgPath)
		if err != nil {
			fmt.Fprintf(stderr, "Error: %v\n", err)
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
			fmt.Fprintf(stderr, "Error: %v\n", err)
			return true, 2
		}
		store, err := config.LoadProfileStore(cfgPath)
		if err != nil {
			fmt.Fprintf(stderr, "Error: %v\n", err)
			return true, 1
		}
		p := config.ProfileFromOptions(opts)
		store.Profiles[opts.SaveProfile] = p
		if err := config.SaveProfileStore(cfgPath, store); err != nil {
			fmt.Fprintf(stderr, "Error: %v\n", err)
			return true, 1
		}
		fmt.Fprintf(stdout, "Saved profile %q (%s) to %s\n", opts.SaveProfile, p.RedactedSummary(), cfgPath)
		return true, 0
	}

	if opts.DeleteProfile != "" {
		store, err := config.LoadProfileStore(cfgPath)
		if err != nil {
			fmt.Fprintf(stderr, "Error: %v\n", err)
			return true, 1
		}
		if _, ok := store.Profiles[opts.DeleteProfile]; !ok {
			fmt.Fprintf(stderr, "Error: profile %q not found in %s\n", opts.DeleteProfile, cfgPath)
			return true, 1
		}
		delete(store.Profiles, opts.DeleteProfile)
		if err := config.SaveProfileStore(cfgPath, store); err != nil {
			fmt.Fprintf(stderr, "Error: %v\n", err)
			return true, 1
		}
		fmt.Fprintf(stdout, "Deleted profile %q from %s\n", opts.DeleteProfile, cfgPath)
		return true, 0
	}

	return false, 0
}
