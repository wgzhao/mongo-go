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

	useColor := !opts.NoColor && isTerminal(os.Stdout)
	formatter := output.New(os.Stdout, opts.JSON, useColor)
	eng := engine.New(session, formatter)
	defer eng.Close()

	for _, expr := range opts.Eval {
		exit, err := eng.Eval(expr)
		if err != nil {
			fmt.Fprintf(os.Stderr, "Error: %v\n", err)
			return 1
		}
		if exit {
			return eng.ExitCode()
		}
	}

	for _, path := range opts.Files {
		if err := eng.EvalFile(path); err != nil {
			fmt.Fprintf(os.Stderr, "Error: %v\n", err)
			return 1
		}
		if eng.ExitCode() != 0 {
			return eng.ExitCode()
		}
	}
	if len(opts.Eval) > 0 || len(opts.Files) > 0 {
		return eng.ExitCode()
	}

	if !isTerminal(os.Stdin) {
		return evalStdin(os.Stdin, eng)
	}

	if err := repl.Run(session, eng); err != nil {
		fmt.Fprintf(os.Stderr, "Error: %v\n", err)
		return 1
	}
	return eng.ExitCode()
}

func isTerminal(f *os.File) bool {
	fi, err := f.Stat()
	if err != nil {
		return false
	}
	return (fi.Mode() & os.ModeCharDevice) != 0
}

func evalStdin(r io.Reader, eng *engine.Engine) int {
	const sqlLookaheadTimeout = 20 * time.Millisecond

	lineCh := make(chan string, 16)
	go func() {
		scanner := bufio.NewScanner(r)
		for scanner.Scan() {
			lineCh <- scanner.Text()
		}
		close(lineCh)
	}()

	var pending []string
	nextLine := func() (string, bool) {
		if len(pending) > 0 {
			l := pending[0]
			pending = pending[1:]
			return l, true
		}
		l, ok := <-lineCh
		return l, ok
	}

	peekLine := func(timeout time.Duration) (string, bool, bool) {
		if len(pending) > 0 {
			l := pending[0]
			pending = pending[1:]
			return l, true, true
		}
		timer := time.NewTimer(timeout)
		defer timer.Stop()
		select {
		case l, ok := <-lineCh:
			return l, ok, true
		case <-timer.C:
			return "", false, false
		}
	}

	var buf strings.Builder
	for {
		line, ok := nextLine()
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
				next, hasNext, ready := peekLine(sqlLookaheadTimeout)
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
			fmt.Fprintf(os.Stderr, "Error: %v\n", err)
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
				fmt.Fprintf(os.Stderr, "Error: %v\n", err)
				return 1
			}
			if exit {
				return eng.ExitCode()
			}
		}
	}
	return eng.ExitCode()
}
