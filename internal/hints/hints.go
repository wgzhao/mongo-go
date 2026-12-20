// Package hints tracks whether the one-time first-run REPL hints have already
// been shown for this user.
package hints

import (
	"errors"
	"os"
	"path/filepath"
)

const (
	stateDirName  = "mongo-go"
	stateFileName = "seen-hints"
)

// DefaultStatePath returns the per-user first-run marker path under
// os.UserConfigDir (mongo-go/seen-hints). It returns "" when no user config
// directory can be resolved.
func DefaultStatePath() string {
	dir, err := os.UserConfigDir()
	if err != nil || dir == "" {
		return ""
	}
	return filepath.Join(dir, stateDirName, stateFileName)
}

// Claim reports whether first-run hints should be shown and, when possible,
// records that they have been shown at path. A missing marker (or an
// unreadable/unwritable location) returns true so startup still shows the
// hints; failures are silent and never block startup. An existing marker
// returns false. The marker directory is created with mode 0700 and the marker
// file with mode 0600.
func Claim(path string) bool {
	if path == "" {
		return true
	}
	if _, err := os.Stat(path); err == nil {
		return false
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return true
	}
	_ = os.Chmod(dir, 0700)
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_EXCL, 0600)
	if err != nil {
		if errors.Is(err, os.ErrExist) {
			return false
		}
		return true
	}
	_ = f.Chmod(0600)
	_, _ = f.WriteString("1\n")
	_ = f.Close()
	return true
}
