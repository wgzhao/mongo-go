//go:build linux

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
	_, _, errno := syscall.Syscall(syscall.SYS_IOCTL, uintptr(fd), uintptr(syscall.TCGETS), uintptr(unsafe.Pointer(&st.termios)))
	if errno != 0 {
		return nil
	}
	return &st
}

func restoreTerminalState(fd int, st *terminalState) {
	if fd < 0 || st == nil {
		return
	}
	_, _, _ = syscall.Syscall(syscall.SYS_IOCTL, uintptr(fd), uintptr(syscall.TCSETS), uintptr(unsafe.Pointer(&st.termios)))
}
