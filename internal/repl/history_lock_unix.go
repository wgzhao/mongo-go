//go:build unix

package repl

import (
	"errors"
	"os"
	"syscall"
	"time"
)

// acquireHistoryLock serializes mutating history-file operations across
// processes using advisory flock(2) on lockPath. Unlike create-and-unlink lock
// files, flock locks are released automatically by the kernel on process crash
// and never suffer from check-then-delete stale-lock races.
func acquireHistoryLock(lockPath string) (func(), error) {
	f, err := os.OpenFile(lockPath, os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return nil, err
	}
	deadline := time.Now().Add(historyLockTimeout)
	for {
		err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
		if err == nil {
			return func() {
				_ = syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
				_ = f.Close()
			}, nil
		}
		if errors.Is(err, syscall.EINTR) {
			continue
		}
		if !errors.Is(err, syscall.EWOULDBLOCK) && !errors.Is(err, syscall.EAGAIN) {
			_ = f.Close()
			return nil, err
		}
		if time.Now().After(deadline) {
			_ = f.Close()
			return nil, &historyLockTimeoutError{path: lockPath}
		}
		time.Sleep(2 * time.Millisecond)
	}
}
