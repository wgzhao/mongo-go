package main

import (
	"bufio"
	"context"
	"fmt"
	"os"
	"strings"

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
		scanner := bufio.NewScanner(os.Stdin)
		var lines []string
		for scanner.Scan() {
			lines = append(lines, scanner.Text())
		}
		var buf strings.Builder
		for i, line := range lines {
			if buf.Len() > 0 {
				buf.WriteByte('\n')
			}
			buf.WriteString(line)
			if engine.IsIncomplete(buf.String()) {
				continue
			}
			if i+1 < len(lines) && engine.IsSQLContinuation(buf.String(), lines[i+1]) {
				continue
			}
			exit, err := eng.Eval(buf.String())
			buf.Reset()
			if err != nil {
				fmt.Fprintf(os.Stderr, "Error: %v\n", err)
				return 1
			}
			if exit {
				return eng.ExitCode()
			}
		}
		if buf.Len() > 0 {
			exit, err := eng.Eval(buf.String())
			if err != nil {
				fmt.Fprintf(os.Stderr, "Error: %v\n", err)
				return 1
			}
			if exit {
				return eng.ExitCode()
			}
		}
		return eng.ExitCode()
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
