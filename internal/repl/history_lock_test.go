package repl

import (
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestAcquireHistoryLockMutualExclusion(t *testing.T) {
	lockPath := filepath.Join(t.TempDir(), "history.lock")

	var active atomic.Int32
	var overlap atomic.Bool
	var wg sync.WaitGroup

	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 5; j++ {
				unlock, err := acquireHistoryLock(lockPath)
				if err != nil {
					t.Errorf("acquireHistoryLock: %v", err)
					return
				}
				if active.Add(1) > 1 {
					overlap.Store(true)
				}
				time.Sleep(time.Millisecond)
				active.Add(-1)
				unlock()
			}
		}()
	}
	wg.Wait()
	if overlap.Load() {
		t.Fatal("detected overlapping critical sections under acquireHistoryLock")
	}
}

func TestAcquireHistoryLockUnwritableDirFailsImmediately(t *testing.T) {
	badPath := filepath.Join(t.TempDir(), "no-such-dir", "history.lock")
	unlock, err := acquireHistoryLock(badPath)
	if err == nil {
		unlock()
		t.Fatal("expected error for nonexistent directory")
	}
	if isHistoryLockTimeout(err) {
		t.Fatalf("expected non-timeout error, got %v", err)
	}
}
