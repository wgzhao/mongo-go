package hints

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestDefaultStatePathUnderUserConfigDir(t *testing.T) {
	dir := t.TempDir()
	if runtime.GOOS == "windows" {
		t.Setenv("AppData", dir)
	} else if runtime.GOOS == "darwin" {
		t.Setenv("HOME", dir)
	} else {
		t.Setenv("XDG_CONFIG_HOME", dir)
		t.Setenv("HOME", dir)
	}
	got := DefaultStatePath()
	if got == "" {
		t.Fatal("DefaultStatePath returned empty")
	}
	clean := filepath.ToSlash(got)
	if !strings.HasSuffix(clean, "mongo-go/seen-hints") {
		t.Fatalf("DefaultStatePath = %q, want suffix mongo-go/seen-hints", got)
	}
	if !strings.HasPrefix(got, dir) {
		t.Fatalf("DefaultStatePath = %q, want under config dir %q", got, dir)
	}
}

func TestClaimShowsOnceAndSetsPrivatePermissions(t *testing.T) {
	statePath := filepath.Join(t.TempDir(), "user-config", "mongo-go", "seen-hints")
	if !Claim(statePath) {
		t.Fatal("first Claim = false, want true")
	}
	if Claim(statePath) {
		t.Fatal("second Claim = true, want false")
	}
	info, err := os.Stat(statePath)
	if err != nil {
		t.Fatalf("Stat state file: %v", err)
	}
	if got := info.Mode().Perm(); got != 0600 {
		t.Fatalf("state file mode = %04o, want 0600", got)
	}
	dirInfo, err := os.Stat(filepath.Dir(statePath))
	if err != nil {
		t.Fatalf("Stat state dir: %v", err)
	}
	if got := dirInfo.Mode().Perm(); got != 0700 {
		t.Fatalf("state dir mode = %04o, want 0700", got)
	}
}

func TestClaimWriteFailureDegradesToShow(t *testing.T) {
	dir := t.TempDir()
	blocker := filepath.Join(dir, "not-a-dir")
	if err := os.WriteFile(blocker, []byte("x"), 0600); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	statePath := filepath.Join(blocker, "seen-hints")
	if !Claim(statePath) {
		t.Fatal("Claim with unwritable parent = false, want true (show and continue)")
	}
	if !Claim(statePath) {
		t.Fatal("second Claim with unwritable parent = false, want true (still degrades to show)")
	}
	if !Claim("") {
		t.Fatal("Claim(\"\") = false, want true")
	}
}
