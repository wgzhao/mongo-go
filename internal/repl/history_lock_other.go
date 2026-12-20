//go:build !unix

package repl

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"time"
)

// acquireHistoryLock serializes mutating history-file operations on non-Unix
// platforms using an exclusive lock file tagged with a unique owner token.
// Unlock verifies token ownership before removing the file, and stale lock
// reclamation atomically renames the stale file before deletion to avoid
// racing with a newly acquired lock.
func acquireHistoryLock(lockPath string) (func(), error) {
	token := newHistoryLockToken()
	deadline := time.Now().Add(historyLockTimeout)
	for {
		f, err := os.OpenFile(lockPath, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
		if err == nil {
			_, _ = f.WriteString(token)
			_ = f.Close()
			return func() {
				if data, rerr := os.ReadFile(lockPath); rerr == nil && string(data) == token {
					_ = os.Remove(lockPath)
				}
			}, nil
		}
		if !errors.Is(err, os.ErrExist) {
			return nil, err
		}
		if fi, statErr := os.Stat(lockPath); statErr == nil && time.Since(fi.ModTime()) > historyLockStale {
			reclaimPath := fmt.Sprintf("%s.stale.%s", lockPath, newHistoryLockToken())
			if rerr := os.Rename(lockPath, reclaimPath); rerr == nil {
				_ = os.Remove(reclaimPath)
			}
			continue
		}
		if time.Now().After(deadline) {
			return nil, &historyLockTimeoutError{path: lockPath}
		}
		time.Sleep(2 * time.Millisecond)
	}
}

func newHistoryLockToken() string {
	var b [16]byte
	if _, err := rand.Read(b[:]); err == nil {
		return fmt.Sprintf("%d-%s", os.Getpid(), hex.EncodeToString(b[:]))
	}
	return fmt.Sprintf("%d-%d", os.Getpid(), time.Now().UnixNano())
}
