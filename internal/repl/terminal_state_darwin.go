//go:build darwin

package repl

import (
	"syscall"
	"unsafe"
)

type terminalState struct {
	termios syscall.Termios
}

func captureTerminalState(fd int) *terminalState {
	if fd < 0 {
		return nil
	}
	var st terminalState
	_, _, errno := syscall.Syscall(syscall.SYS_IOCTL, uintptr(fd), uintptr(syscall.TIOCGETA), uintptr(unsafe.Pointer(&st.termios)))
	if errno != 0 {
		return nil
	}
	return &st
}

func restoreTerminalState(fd int, st *terminalState) {
	if fd < 0 || st == nil {
		return
	}
	_, _, _ = syscall.Syscall(syscall.SYS_IOCTL, uintptr(fd), uintptr(syscall.TIOCSETA), uintptr(unsafe.Pointer(&st.termios)))
}
