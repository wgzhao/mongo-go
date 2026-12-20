//go:build !darwin && !linux

package repl

type terminalState struct{}

func captureTerminalState(fd int) *terminalState {
	return nil
}

func restoreTerminalState(fd int, st *terminalState) {}
