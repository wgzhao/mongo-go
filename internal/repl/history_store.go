package repl

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/wgzhao/mongo-go/internal/config"
)

const (
	// DefaultHistoryLimit is the maximum number of entries retained in the REPL
	// history file and in the in-memory history used by \history.
	DefaultHistoryLimit = 1000
	// MaxHistoryLineLength bounds a single history line accepted from disk.
	// Oversized/corrupt lines are skipped with a one-time warning.
	MaxHistoryLineLength = 64 * 1024

	historyLockTimeout = 10 * time.Second
	historyLockStale   = 30 * time.Second
)

// HistoryPath returns the persistent REPL history file path. It honors the
// MONGO_GO_HISTORY environment variable when set; otherwise it defaults to
// ~/.mongo-go_history. It returns "" when no path can be resolved.
func HistoryPath() string {
	if env := os.Getenv("MONGO_GO_HISTORY"); env != "" {
		return env
	}
	return defaultHistoryPath()
}

const (
	defaultHistoryName = ".mongo-go_history"
	legacyHistoryName  = ".mongo_go_history"
)

func defaultHistoryPath() string {
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return ""
	}
	return filepath.Join(home, defaultHistoryName)
}

func legacyHistoryPath() string {
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return ""
	}
	return filepath.Join(home, legacyHistoryName)
}

// recordHistory redacts a command line before forwarding it to the history
// writer. It is a separate helper so unit tests can inject a fake saver.
func recordHistory(save func(string) error, line string) error {
	return save(config.RedactCommand(line))
}

// recordHistoryIfNew records line in store, redacts it, and calls save (used to
// sync readline's in-memory history) only when the store accepted a new entry.
func recordHistoryIfNew(store *HistoryStore, save func(string) error, line string) error {
	recorded, err := store.RecordIfNew(line)
	if recorded && save != nil {
		_ = save(config.RedactCommand(line))
	}
	return err
}

// HistoryStore manages the in-memory REPL history and its persistent file.
// A store with an empty path keeps session history in memory only (used by
// --no-history), so reads/writes of the persistent file are disabled.
type HistoryStore struct {
	mu        sync.Mutex
	path      string
	limit     int
	entries   []string
	warnf     func(string)
	warnLoad  bool
	warnWrite bool

	resetHook func()
}

// NewHistoryStore opens (and when needed migrates/cleans) the persistent
// history file at path. A missing file is normal and created with mode 0600;
// corrupt/oversized lines are skipped, and load/write failures emit at most one
// warning through warnf and degrade gracefully instead of failing startup.
func NewHistoryStore(path string, limit int, warnf func(string)) *HistoryStore {
	if limit <= 0 {
		limit = DefaultHistoryLimit
	}
	s := &HistoryStore{
		path:  path,
		limit: limit,
		warnf: warnf,
	}
	if path == "" {
		return s
	}
	s.load()
	return s
}

// SetResetHook installs a callback invoked by Clear so the REPL line editor's
// in-memory history is cleared together with the store.
func (s *HistoryStore) SetResetHook(fn func()) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.resetHook = fn
}

// Entries returns a copy of all retained redacted entries (oldest first).
func (s *HistoryStore) Entries() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]string, len(s.entries))
	copy(out, s.entries)
	return out
}

// Recent returns the last n retained entries (oldest first), redacted.
func (s *HistoryStore) Recent(n int) []string {
	if n <= 0 {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.entries) == 0 {
		return nil
	}
	start := len(s.entries) - n
	if start < 0 {
		start = 0
	}
	out := make([]string, len(s.entries)-start)
	copy(out, s.entries[start:])
	return out
}

// Record redacts line, collapses a consecutive duplicate, appends it to the
// persistent file with O_APPEND + fsync, and trims the oldest entries when the
// limit is exceeded. Write failures warn once and keep session history usable.
func (s *HistoryStore) Record(line string) error {
	_, err := s.RecordIfNew(line)
	return err
}

// RecordIfNew behaves like Record and also reports whether the entry was
// actually recorded (false for blank lines and consecutive duplicates). REPL
// callers use this to keep readline's in-memory history in sync without adding
// duplicate up-arrow entries.
func (s *HistoryStore) RecordIfNew(line string) (bool, error) {
	redacted := config.RedactCommand(line)
	if strings.TrimSpace(redacted) == "" {
		return false, nil
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	if len(s.entries) > 0 && s.entries[len(s.entries)-1] == redacted {
		return false, nil
	}

	s.entries = append(s.entries, redacted)
	trimmed := false
	if len(s.entries) > s.limit {
		s.entries = append([]string(nil), s.entries[len(s.entries)-s.limit:]...)
		trimmed = true
	}
	if s.path == "" {
		return true, nil
	}

	if err := s.ensureDir(); err != nil {
		s.warnWriteErr(err)
		return true, err
	}
	unlock, lockErr := acquireHistoryLock(s.path + ".lock")
	if lockErr == nil {
		defer unlock()
	} else if !isHistoryLockTimeout(lockErr) {
		// A read-only/unwritable directory cannot create the lock file: treat
		// it as a write failure so the shell degrades to in-memory history.
		s.warnWriteErr(lockErr)
		return true, lockErr
	}
	// On lock timeout fall back to O_APPEND; a single small append stays
	// atomic on common platforms.

	if err := appendHistoryLine(s.path, redacted); err != nil {
		s.warnWriteErr(err)
		return true, err
	}

	if trimmed || len(s.entries) >= s.limit {
		// At or over the limit, re-read and normalize the file under the lock
		// so entries appended by concurrent sessions are preserved while the
		// oldest are evicted and the on-disk count never exceeds the limit.
		entries, changed, _, readErr := readHistoryFile(s.path, s.limit)
		if readErr == nil {
			if changed || len(entries) != len(s.entries) {
				if err := rewriteHistoryFile(s.path, entries); err != nil {
					s.warnWriteErr(err)
					return true, err
				}
			}
			s.entries = entries
		} else if trimmed {
			// Best-effort trim from known entries if rereading failed.
			if err := rewriteHistoryFile(s.path, s.entries); err != nil {
				s.warnWriteErr(err)
				return true, err
			}
		}
	}
	return true, nil
}

// Clear empties both the in-memory history (including the REPL editor via the
// reset hook) and the persistent history file (truncated to 0 bytes, 0600).
func (s *HistoryStore) Clear() error {
	s.mu.Lock()
	defer s.mu.Unlock()

	s.entries = nil
	if s.resetHook != nil {
		s.resetHook()
	}
	if s.path == "" {
		return nil
	}
	if err := s.ensureDir(); err != nil {
		s.warnWriteErr(err)
		return err
	}
	unlock, lockErr := acquireHistoryLock(s.path + ".lock")
	if lockErr == nil {
		defer unlock()
	} else if !isHistoryLockTimeout(lockErr) {
		s.warnWriteErr(lockErr)
		return lockErr
	}
	f, err := os.OpenFile(s.path, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0600)
	if err != nil {
		s.warnWriteErr(err)
		return err
	}
	_ = f.Chmod(0600)
	err = f.Sync()
	closeErr := f.Close()
	if err == nil {
		err = closeErr
	}
	if err != nil {
		s.warnWriteErr(err)
		return err
	}
	return nil
}

func (s *HistoryStore) load() {
	if err := s.ensureDir(); err != nil {
		s.warnWriteErr(err)
		return
	}

	unlock, lockErr := acquireHistoryLock(s.path + ".lock")
	if lockErr == nil {
		defer unlock()
	}

	// Migrate the legacy ~/.mongo_go_history file once when the new default
	// path does not exist yet. Custom MONGO_GO_HISTORY paths are never mixed
	// with the legacy default.
	if s.path == defaultHistoryPath() {
		if _, statErr := os.Stat(s.path); errors.Is(statErr, os.ErrNotExist) {
			if s.migrateLegacyLocked() {
				return
			}
		} else if statErr == nil {
			// New history already exists: never overwrite it, but still scrub
			// any legacy plaintext credentials so they do not linger on disk.
			s.scrubLegacyLocked()
		}
	}

	entries, changed, corrupt, err := readHistoryFile(s.path, s.limit)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			// Create an empty history file eagerly with restrictive permissions.
			if cerr := ensureHistoryFile(s.path); cerr != nil {
				s.warnWriteErr(cerr)
			}
			return
		}
		s.warnLoadErr(err)
		return
	}
	if fi, statErr := os.Stat(s.path); statErr == nil && fi.Mode().Perm()&0200 != 0 && fi.Mode().Perm() != 0600 {
		_ = os.Chmod(s.path, 0600)
	}
	if corrupt {
		s.warnLoadf("history file %s contains malformed or oversized entries; skipped them", s.path)
	}
	if changed {
		if werr := rewriteHistoryFile(s.path, entries); werr != nil {
			// Keep the loaded in-memory history even if rewriting fails.
			s.warnWriteErr(werr)
		}
	}
	s.entries = entries
}

// migrateLegacyLocked reads the legacy ~/.mongo_go_history file, normalizes
// it with the same redaction/dedupe/limit rules, writes that content to the new
// history file, and rewrites the legacy file redacted (mode 0600) so no
// plaintext credentials remain. It returns true when legacy content existed
// and was handled (the caller can skip reading the newly written file again).
func (s *HistoryStore) migrateLegacyLocked() bool {
	legacy := legacyHistoryPath()
	if legacy == "" || legacy == s.path {
		return false
	}
	entries, _, corrupt, err := readHistoryFile(legacy, s.limit)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return false
		}
		s.warnLoadErr(err)
		return false
	}
	if corrupt {
		s.warnLoadf("legacy history file %s contains malformed or oversized entries; skipped them", legacy)
	}
	if werr := rewriteHistoryFile(s.path, entries); werr != nil {
		s.warnWriteErr(werr)
	}
	// Always scrub the legacy file (redacted/0600). If atomic rewriting is not
	// possible, remove it so plaintext credentials cannot remain.
	if werr := rewriteHistoryFile(legacy, entries); werr != nil {
		if rerr := os.Remove(legacy); rerr != nil {
			s.warnWriteErr(werr)
		}
	}
	s.entries = entries
	return true
}

// scrubLegacyLocked redacts credentials in an existing legacy history file
// without migrating it, used when the new history file already exists.
func (s *HistoryStore) scrubLegacyLocked() {
	legacy := legacyHistoryPath()
	if legacy == "" || legacy == s.path {
		return
	}
	if _, err := os.Stat(legacy); err != nil {
		return
	}
	if _, err := config.CleanHistoryFile(legacy); err != nil {
		s.warnLoadErr(err)
	}
}

func (s *HistoryStore) ensureDir() error {
	dir := filepath.Dir(s.path)
	if dir == "" || dir == "." {
		return nil
	}
	fi, err := os.Stat(dir)
	if err == nil {
		if !fi.IsDir() {
			return fmt.Errorf("history directory %s is not a directory", dir)
		}
		return nil
	}
	if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	return os.Chmod(dir, 0700)
}

func ensureHistoryFile(path string) error {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0600)
	if err != nil {
		return err
	}
	cerr := f.Close()
	if cerr != nil {
		return cerr
	}
	return nil
}

func appendHistoryLine(path, line string) error {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0600)
	if err != nil {
		return err
	}
	if _, err := io.WriteString(f, line+"\n"); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		return err
	}
	return f.Close()
}

func rewriteHistoryFile(path string, entries []string) error {
	dir := filepath.Dir(path)
	tmp, err := os.CreateTemp(dir, ".mongo-go_history-*.tmp")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpPath)
		}
	}()
	if err := tmp.Chmod(0600); err != nil {
		_ = tmp.Close()
		return err
	}
	for _, entry := range entries {
		if _, err := io.WriteString(tmp, entry+"\n"); err != nil {
			_ = tmp.Close()
			return err
		}
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpPath, path); err != nil {
		return err
	}
	cleanup = false
	return os.Chmod(path, 0600)
}

// acquireHistoryLock serializes mutating history-file operations across
// processes using an exclusive lock file. Stale locks older than
// historyLockStale are reclaimed.
func acquireHistoryLock(lockPath string) (func(), error) {
	deadline := time.Now().Add(historyLockTimeout)
	for {
		f, err := os.OpenFile(lockPath, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
		if err == nil {
			_ = f.Close()
			return func() { _ = os.Remove(lockPath) }, nil
		}
		if !errors.Is(err, os.ErrExist) {
			return nil, err
		}
		if fi, statErr := os.Stat(lockPath); statErr == nil && time.Since(fi.ModTime()) > historyLockStale {
			_ = os.Remove(lockPath)
			continue
		}
		if time.Now().After(deadline) {
			return nil, &historyLockTimeoutError{path: lockPath}
		}
		time.Sleep(2 * time.Millisecond)
	}
}

type historyLockTimeoutError struct{ path string }

func (e *historyLockTimeoutError) Error() string {
	return fmt.Sprintf("timed out waiting for history lock %s", e.path)
}

func isHistoryLockTimeout(err error) bool {
	var target *historyLockTimeoutError
	return errors.As(err, &target)
}

// readHistoryFile reads path with bounded line lengths, redacts credentials,
// collapses consecutive duplicates, and keeps the last limit entries. changed
// reports whether the normalized content differs from disk; corrupt reports
// malformed (invalid UTF-8/NUL) or oversized lines that were skipped.
func readHistoryFile(path string, limit int) (entries []string, changed bool, corrupt bool, err error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, false, false, err
	}
	defer f.Close()

	br := bufio.NewReaderSize(f, 4096)
	appendLine := func(raw string) {
		raw = strings.TrimSuffix(raw, "\r")
		if strings.TrimSpace(raw) == "" {
			if raw != "" {
				changed = true
			}
			return
		}
		if !validHistoryLine(raw) {
			corrupt = true
			changed = true
			return
		}
		redacted := config.RedactCommand(raw)
		if redacted != raw {
			changed = true
		}
		if len(entries) > 0 && entries[len(entries)-1] == redacted {
			changed = true
			return
		}
		entries = append(entries, redacted)
	}

	for {
		var buf []byte
		tooLong := false
		for {
			chunk, isPrefix, rerr := br.ReadLine()
			if len(chunk) > 0 && !tooLong {
				if len(buf)+len(chunk) > MaxHistoryLineLength {
					tooLong = true
					buf = nil
				} else {
					buf = append(buf, chunk...)
				}
			}
			if rerr != nil {
				if errors.Is(rerr, io.EOF) {
					if tooLong {
						corrupt = true
						changed = true
					} else if len(buf) > 0 {
						appendLine(string(buf))
					}
					goto done
				}
				return nil, false, false, rerr
			}
			if !isPrefix {
				break
			}
		}
		if tooLong {
			corrupt = true
			changed = true
		} else if len(buf) > 0 {
			appendLine(string(buf))
		}
	}
done:
	if limit > 0 && len(entries) > limit {
		entries = append([]string(nil), entries[len(entries)-limit:]...)
		changed = true
	}
	return entries, changed, corrupt, nil
}

func validHistoryLine(line string) bool {
	if !utf8.ValidString(line) {
		return false
	}
	for _, r := range line {
		if r == '\t' {
			continue
		}
		if r < 0x20 || r == 0x7f {
			return false
		}
	}
	return true
}

func (s *HistoryStore) warnfOnce(flag *bool, format string, args ...interface{}) {
	if *flag || s.warnf == nil {
		return
	}
	*flag = true
	s.warnf(fmt.Sprintf(format, args...))
}

func (s *HistoryStore) warnWriteErr(err error) {
	s.warnfOnce(&s.warnWrite, "Warning: failed to write history file %s: %s; continuing with in-memory history", s.path, config.RedactText(err.Error()))
}

func (s *HistoryStore) warnLoadErr(err error) {
	s.warnfOnce(&s.warnLoad, "Warning: failed to read history file %s: %s; continuing with empty history", s.path, config.RedactText(err.Error()))
}

func (s *HistoryStore) warnLoadf(format string, args ...interface{}) {
	if s.warnLoad || s.warnf == nil {
		return
	}
	s.warnLoad = true
	s.warnf("Warning: " + fmt.Sprintf(format, args...))
}
