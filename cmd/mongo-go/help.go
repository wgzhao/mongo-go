package main

import (
	"fmt"
)

func printUsage(fs interface{ FlagUsages() string }) {
	fmt.Println(`Usage:
  mongo-go [options] [connection string or db] [file.js ...]
  mongo-go completion bash|zsh|fish

Options:`)
	fmt.Print(fs.FlagUsages())
	fmt.Println(`
Commands:
  completion bash|zsh|fish   Print shell completion script for CLI arguments

Environment:
  MONGO_GO_PASSWORD          Password used when authentication requires one
  MONGO_GO_HISTORY           REPL history file path (default ~/.mongo-go_history)
  PAGER                      Pager command for REPL output (default "less -SR"; empty/off disables)
  VISUAL, EDITOR             External editor for \e in the interactive REPL
  NO_COLOR                   Disable ANSI colors when set

Exit codes:
  0  Success
  1  Query, syntax, runtime, or connection error
  2  Command-line usage error
  3  Write blocked by safety guard (--readonly, --dry-run, or missing --yes)
  4  --dry-run previewed at least one write operation

More help:
  Interactive shell:  help() or \? [topic]  (\history, \e, \connect, \watch, \pset, \hints)
  Documentation:      docs/guides/, docs/sql-support.md, docs/mongosh-compat.md`)
}
