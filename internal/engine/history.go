package engine

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/wgzhao/mongo-go/internal/config"
)

// HistoryProvider exposes the REPL history store to the \history meta-command.
// The REPL package implements it; nil means no history is attached (for
// example --eval/script runs), in which case \history behaves as empty.
type HistoryProvider interface {
	Recent(n int) []string
	Clear() error
}

// SetHistory attaches the REPL history provider used by \history.
func (e *Engine) SetHistory(h HistoryProvider) {
	e.history = h
}

func (e *Engine) handleHistoryCommand(args []string) error {
	if len(args) > 0 && strings.EqualFold(args[0], "clear") {
		if len(args) > 1 {
			return fmt.Errorf("usage: \\history [n] | \\history clear")
		}
		if e.history != nil {
			if err := e.history.Clear(); err != nil {
				return fmt.Errorf("failed to clear history: %w", err)
			}
		}
		fmt.Fprintln(e.baseOut, "History cleared.")
		return nil
	}

	n := 20
	if len(args) > 1 {
		return fmt.Errorf("usage: \\history [n] | \\history clear")
	}
	if len(args) == 1 {
		parsed, err := strconv.Atoi(args[0])
		if err != nil || parsed <= 0 {
			return fmt.Errorf("usage: \\history [n] | \\history clear (n must be a positive integer)")
		}
		n = parsed
	}

	if e.history == nil {
		fmt.Fprintln(e.baseOut, "History is empty.")
		return nil
	}
	entries := e.history.Recent(n)
	if len(entries) == 0 {
		fmt.Fprintln(e.baseOut, "History is empty.")
		return nil
	}
	for _, entry := range entries {
		fmt.Fprintln(e.baseOut, config.RedactCommand(entry))
	}
	return nil
}
