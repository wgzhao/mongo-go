package repl

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"

	"github.com/wgzhao/mongo-go/internal/client"
	"github.com/wgzhao/mongo-go/internal/config"
	"github.com/wgzhao/mongo-go/internal/engine"
	"github.com/wgzhao/mongo-go/internal/output"
	"sync/atomic"
	"time"
)

func TestRecordHistoryRedactsBeforeSaving(t *testing.T) {
	var saved []string
	saver := func(s string) error {
		saved = append(saved, s)
		return nil
	}
	for _, line := range []string{
		`db.auth("u","p@ss")`,
		`db.auth('u', 'p@ss')`,
		`db.getSiblingDB("admin").auth("root","Secret!")`,
		`connect("mongodb://u:p@h/db").auth("u","p")`,
		`connect("mongodb://alice:Secret123@db1:27017/shop")`,
		`\connect mongodb://alice:Secret123@db1:27017/shop`,
		`\connect "mongodb://bob:Hunter2@db2:27018/app?authSource=admin"`,
		`\connect mongodb://bob:Hunter2@db2:27018/app?password=QuerySecret&authSource=admin`,
		`mongo-go -u alice -p CliSecret --eval '1'`,
		`mongo-go --password CliSecret2 --nodb`,
		`mongo-go --password=CliSecret3 --nodb`,
		`MONGO_GO_PASSWORD=EnvSecret mongo-go`,
		`\connect`,
		`db.users.find()`,
	} {
		if err := recordHistory(saver, line); err != nil {
			t.Fatalf("recordHistory(%q): %v", line, err)
		}
	}
	want := []string{
		`db.auth("u","***")`,
		`db.auth('u', '***')`,
		`db.getSiblingDB("admin").auth("root","***")`,
		`connect("mongodb://u:***@h/db").auth("u","***")`,
		`connect("mongodb://alice:***@db1:27017/shop")`,
		`\connect mongodb://alice:***@db1:27017/shop`,
		`\connect "mongodb://bob:***@db2:27018/app?authSource=admin"`,
		`\connect mongodb://bob:***@db2:27018/app?password=***&authSource=admin`,
		`mongo-go -u alice -p *** --eval '1'`,
		`mongo-go --password *** --nodb`,
		`mongo-go --password=*** --nodb`,
		`MONGO_GO_PASSWORD=*** mongo-go`,
		`\connect`,
		`db.users.find()`,
	}
	if len(saved) != len(want) {
		t.Fatalf("saved %d lines, want %d", len(saved), len(want))
	}
	for i := range want {
		if saved[i] != want[i] {
			t.Fatalf("saved[%d] = %q, want %q", i, saved[i], want[i])
		}
	}
	for _, secret := range []string{"p@ss", "Secret!", "Secret123", "Hunter2", "QuerySecret", "CliSecret", "EnvSecret"} {
		for _, line := range saved {
			if strings.Contains(line, secret) {
				t.Fatalf("redacted history leaked %q in %q", secret, line)
			}
		}
	}
}

func TestHistoryPathDefaultAndEnvOverride(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("MONGO_GO_HISTORY", "")
	got := HistoryPath()
	if got == "" || !strings.HasSuffix(got, ".mongo-go_history") {
		t.Fatalf("HistoryPath() = %q", got)
	}

	custom := filepath.Join(t.TempDir(), "custom-history")
	t.Setenv("MONGO_GO_HISTORY", custom)
	if got := HistoryPath(); got != custom {
		t.Fatalf("HistoryPath() with env = %q, want %q", got, custom)
	}
}

func readHistoryFileRaw(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("ReadFile(%s): %v", path, err)
	}
	return string(b)
}

func TestHistoryStorePermissionsAndCrossSessionPersistence(t *testing.T) {
	base := t.TempDir()
	dir := filepath.Join(base, "nested", "state")
	path := filepath.Join(dir, "history.txt")
	store := NewHistoryStore(path, DefaultHistoryLimit, func(msg string) { t.Fatalf("unexpected warning: %s", msg) })

	fi, err := os.Stat(dir)
	if err != nil {
		t.Fatalf("Stat(dir): %v", err)
	}
	if perm := fi.Mode().Perm(); perm != 0700 {
		t.Fatalf("history dir mode = %o, want 0700", perm)
	}
	fi, err = os.Stat(path)
	if err != nil {
		t.Fatalf("Stat(file): %v", err)
	}
	if perm := fi.Mode().Perm(); perm != 0600 {
		t.Fatalf("history file mode = %o, want 0600", perm)
	}

	for _, line := range []string{"db.users.find()", `use shop`, `db.orders.countDocuments()`} {
		if err := store.Record(line); err != nil {
			t.Fatalf("Record(%q): %v", line, err)
		}
	}
	if got := readHistoryFileRaw(t, path); got != "db.users.find()\nuse shop\ndb.orders.countDocuments()\n" {
		t.Fatalf("history file = %q", got)
	}
	fi, err = os.Stat(path)
	if err != nil {
		t.Fatalf("Stat(file after write): %v", err)
	}
	if perm := fi.Mode().Perm(); perm != 0600 {
		t.Fatalf("history file mode after write = %o, want 0600", perm)
	}

	// A second session loads the persisted entries and appends more.
	store2 := NewHistoryStore(path, DefaultHistoryLimit, func(msg string) { t.Fatalf("unexpected warning: %s", msg) })
	wantLoaded := []string{"db.users.find()", "use shop", "db.orders.countDocuments()"}
	gotLoaded := store2.Entries()
	if len(gotLoaded) != len(wantLoaded) {
		t.Fatalf("second session loaded %#v, want %#v", gotLoaded, wantLoaded)
	}
	for i := range wantLoaded {
		if gotLoaded[i] != wantLoaded[i] {
			t.Fatalf("loaded[%d] = %q, want %q", i, gotLoaded[i], wantLoaded[i])
		}
	}
	if err := store2.Record("db.users.findOne()"); err != nil {
		t.Fatalf("Record second session: %v", err)
	}
	if got := readHistoryFileRaw(t, path); !strings.Contains(got, "db.users.findOne()\n") {
		t.Fatalf("second session command not persisted: %q", got)
	}
}

func TestHistoryStoreConsecutiveDedupeAndLimit(t *testing.T) {
	path := filepath.Join(t.TempDir(), "history")
	store := NewHistoryStore(path, 5, func(msg string) { t.Fatalf("unexpected warning: %s", msg) })
	for _, line := range []string{"a", "a", "b", "c", "c", "d", "e", "f", "f"} {
		if err := store.Record(line); err != nil {
			t.Fatalf("Record(%q): %v", line, err)
		}
	}
	want := []string{"b", "c", "d", "e", "f"}
	got := store.Entries()
	if len(got) != len(want) {
		t.Fatalf("entries = %#v, want %#v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("entries[%d] = %q, want %q (%#v)", i, got[i], want[i], got)
		}
	}
	if fileGot := readHistoryFileRaw(t, path); fileGot != strings.Join(want, "\n")+"\n" {
		t.Fatalf("file after trim = %q, want %q", fileGot, strings.Join(want, "\n")+"\n")
	}

	// Reloaded session collapses a consecutive duplicate matching the last line.
	store2 := NewHistoryStore(path, 5, func(msg string) { t.Fatalf("unexpected warning: %s", msg) })
	if err := store2.Record("f"); err != nil {
		t.Fatalf("Record duplicate after reload: %v", err)
	}
	if got := readHistoryFileRaw(t, path); got != strings.Join(want, "\n")+"\n" {
		t.Fatalf("consecutive duplicate was persisted: %q", got)
	}
}

func TestHistoryStoreCorruptAndOversizedDegradeWithOneWarning(t *testing.T) {
	path := filepath.Join(t.TempDir(), "history")
	oversized := strings.Repeat("x", MaxHistoryLineLength+100)
	content := strings.Join([]string{
		"db.users.find()",
		string([]byte{0xff, 0xfe, 0xfd}),
		oversized,
		"line\x00with-nul",
		"",
		"use shop",
	}, "\n") + "\n"
	if err := os.WriteFile(path, []byte(content), 0600); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	var warnings []string
	store := NewHistoryStore(path, DefaultHistoryLimit, func(msg string) { warnings = append(warnings, msg) })
	if len(warnings) != 1 || !strings.Contains(warnings[0], "Warning:") {
		t.Fatalf("warnings = %#v, want exactly one warning", warnings)
	}
	got := store.Entries()
	if len(got) != 2 || got[0] != "db.users.find()" || got[1] != "use shop" {
		t.Fatalf("entries after corrupt load = %#v", got)
	}
	// The rewritten file must be clean and usable afterwards.
	if err := store.Record("db.orders.find()"); err != nil {
		t.Fatalf("Record after corrupt load: %v", err)
	}
	if got := readHistoryFileRaw(t, path); got != "db.users.find()\nuse shop\ndb.orders.find()\n" {
		t.Fatalf("cleaned history file = %q", got)
	}
}

func TestHistoryStoreUnreadableFileDegrades(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX file permission semantics")
	}
	if os.Geteuid() == 0 {
		t.Skip("root bypasses file permission checks")
	}
	path := filepath.Join(t.TempDir(), "history")
	if err := os.WriteFile(path, []byte("db.users.find()\n"), 0600); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	if err := os.Chmod(path, 0000); err != nil {
		t.Fatalf("Chmod: %v", err)
	}
	t.Cleanup(func() { _ = os.Chmod(path, 0600) })
	var warnings []string
	store := NewHistoryStore(path, DefaultHistoryLimit, func(msg string) { warnings = append(warnings, msg) })
	if len(warnings) != 1 || !strings.Contains(warnings[0], "Warning:") {
		t.Fatalf("warnings = %#v, want exactly one warning", warnings)
	}
	if got := store.Entries(); len(got) != 0 {
		t.Fatalf("entries on unreadable file = %#v, want empty", got)
	}
}

func TestHistoryStoreWriteFailureWarnsOnceAndKeepsMemory(t *testing.T) {
	dir := t.TempDir()
	notADir := filepath.Join(dir, "plain-file")
	if err := os.WriteFile(notADir, []byte("x"), 0600); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	path := filepath.Join(notADir, "history")
	var warnings []string
	store := NewHistoryStore(path, DefaultHistoryLimit, func(msg string) { warnings = append(warnings, msg) })
	if err := store.Record("first"); err == nil {
		t.Fatal("expected write error for path under regular file")
	}
	if err := store.Record("second"); err == nil {
		t.Fatal("expected write error on second record")
	}
	if err := store.Record("second"); err != nil {
		t.Fatalf("consecutive duplicate should be ignored without error: %v", err)
	}
	if len(warnings) != 1 || !strings.Contains(warnings[0], "Warning:") {
		t.Fatalf("warnings = %#v, want exactly one warning", warnings)
	}
	got := store.Entries()
	if len(got) != 2 || got[0] != "first" || got[1] != "second" {
		t.Fatalf("in-memory history unusable after write failure: %#v", got)
	}
}

func TestHistoryStorePersistsNoPlaintextCredentials(t *testing.T) {
	path := filepath.Join(t.TempDir(), "history")
	store := NewHistoryStore(path, DefaultHistoryLimit, func(msg string) { t.Fatalf("unexpected warning: %s", msg) })
	lines := []string{
		`\connect mongodb://alice:UriSecret@db1:27017/shop?authSource=admin`,
		`\connect mongodb://bob:OtherSecret@db2:27018/app?password=QuerySecret&authSource=admin`,
		`db.auth("carol","AuthSecret")`,
		`mongo-go --password FlagSecret --nodb`,
		`mongo-go -p ShortSecret --nodb`,
		`MONGO_GO_PASSWORD=EnvSecret mongo-go`,
	}
	for _, line := range lines {
		if err := store.Record(line); err != nil {
			t.Fatalf("Record(%q): %v", line, err)
		}
	}
	raw := readHistoryFileRaw(t, path)
	for _, secret := range []string{"UriSecret", "OtherSecret", "QuerySecret", "AuthSecret", "FlagSecret", "ShortSecret", "EnvSecret"} {
		if strings.Contains(raw, secret) {
			t.Fatalf("history file leaked %q: %q", secret, raw)
		}
	}
	if strings.Count(raw, "***") < 6 {
		t.Fatalf("expected masked entries, got %q", raw)
	}
	for _, entry := range store.Entries() {
		if !strings.Contains(entry, "***") {
			t.Fatalf("displayed entry not redacted: %q", entry)
		}
	}

	// Legacy plaintext history is scrubbed on load without a warning.
	legacy := filepath.Join(t.TempDir(), "legacy")
	legacyContent := "\\connect mongodb://alice:LegacySecret@db1:27017/shop\n"
	if err := os.WriteFile(legacy, []byte(legacyContent), 0644); err != nil {
		t.Fatalf("WriteFile legacy: %v", err)
	}
	loaded := NewHistoryStore(legacy, DefaultHistoryLimit, func(msg string) { t.Fatalf("unexpected warning: %s", msg) })
	if raw := readHistoryFileRaw(t, legacy); strings.Contains(raw, "LegacySecret") || !strings.Contains(raw, "alice:***@") {
		t.Fatalf("legacy history not scrubbed: %q", raw)
	}
	if len(loaded.Entries()) != 1 || strings.Contains(loaded.Entries()[0], "LegacySecret") {
		t.Fatalf("legacy entries = %#v", loaded.Entries())
	}
	if fi, err := os.Stat(legacy); err != nil || fi.Mode().Perm() != 0600 {
		t.Fatalf("legacy history mode = %v err=%v, want 0600", fi, err)
	}
}

func TestHistoryStoreConcurrentAppendsDoNotCorrupt(t *testing.T) {
	path := filepath.Join(t.TempDir(), "history")
	const workers = 6
	const perWorker = 25
	stores := make([]*HistoryStore, workers)
	for i := range stores {
		stores[i] = NewHistoryStore(path, 1000, func(msg string) { t.Errorf("unexpected warning: %s", msg) })
	}
	var wg sync.WaitGroup
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			for j := 0; j < perWorker; j++ {
				line := "print(\"" + string(rune('a'+id)) + "-" + itoa(j) + "\")"
				if err := stores[id].Record(line); err != nil {
					t.Errorf("Record(%q): %v", line, err)
				}
			}
		}(i)
	}
	wg.Wait()

	reloaded := NewHistoryStore(path, 1000, func(msg string) { t.Errorf("unexpected warning: %s", msg) })
	entries := reloaded.Entries()
	if len(entries) != workers*perWorker {
		t.Fatalf("concurrent append entries = %d, want %d; file=%q", len(entries), workers*perWorker, readHistoryFileRaw(t, path))
	}
	seen := make(map[string]bool)
	for _, e := range entries {
		if !strings.HasPrefix(e, "print(\"") || !strings.HasSuffix(e, "\")") {
			t.Fatalf("corrupted concurrent history line: %q", e)
		}
		if seen[e] {
			t.Fatalf("duplicate line after concurrent append: %q", e)
		}
		seen[e] = true
	}
	// Verify the advisory lock is cleanly released (acquiring it immediately succeeds).
	unlock, err := acquireHistoryLock(path + ".lock")
	if err != nil {
		t.Fatalf("history lock still held after concurrent appends: %v", err)
	}
	unlock()
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	var b [20]byte
	i := len(b)
	for n > 0 {
		i--
		b[i] = byte('0' + n%10)
		n /= 10
	}
	return string(b[i:])
}

func newHistoryRunFixture(t *testing.T, out *bytes.Buffer) (*client.Session, *engine.Engine) {
	t.Helper()
	opts, _, err := config.Parse([]string{"--nodb", "--quiet"})
	if err != nil {
		t.Fatalf("config.Parse: %v", err)
	}
	sess, err := client.Connect(context.Background(), opts)
	if err != nil {
		t.Fatalf("Connect: %v", err)
	}
	eng := engine.New(sess, output.New(out, "", false))
	t.Cleanup(func() {
		_ = eng.Close()
		_ = sess.Close(context.Background())
	})
	return sess, eng
}

func TestRunWithOptionsRecordsOnlyInteractiveInputAndHistoryCommands(t *testing.T) {
	path := filepath.Join(t.TempDir(), "repl-history")
	var out, errOut bytes.Buffer
	sess, eng := newHistoryRunFixture(t, &out)
	opts := RunOptions{
		HistoryPath: path,
		Stdin:       strings.NewReader("print(\"one\")\nprint(\"one\")\nprint(\"two\")\nquit\n"),
		Stdout:      &out,
		Stderr:      &errOut,
		IsTerminal:  func() bool { return false },
		MakeRaw:     func() error { return nil },
		ExitRaw:     func() error { return nil },
	}
	if err := RunWithOptions(sess, eng, opts); err != nil {
		t.Fatalf("RunWithOptions: %v", err)
	}
	if got := readHistoryFileRaw(t, path); got != "print(\"one\")\nprint(\"two\")\nquit\n" {
		t.Fatalf("history after REPL session = %q", got)
	}

	// New REPL session sees persisted history; \history displays redacted entries.
	var out2, errOut2 bytes.Buffer
	sess2, eng2 := newHistoryRunFixture(t, &out2)
	opts2 := opts
	opts2.Stdin = strings.NewReader("\\history 10\nquit\n")
	opts2.Stdout = &out2
	opts2.Stderr = &errOut2
	if err := RunWithOptions(sess2, eng2, opts2); err != nil {
		t.Fatalf("RunWithOptions second session: %v", err)
	}
	text2 := out2.String()
	if !strings.Contains(text2, `print("one")`) || !strings.Contains(text2, `print("two")`) {
		t.Fatalf("\\history did not show persisted entries: %q", text2)
	}

	// \history clear empties both memory and file.
	var out3, errOut3 bytes.Buffer
	sess3, eng3 := newHistoryRunFixture(t, &out3)
	opts3 := opts
	opts3.Stdin = strings.NewReader("\\history clear\n")
	opts3.Stdout = &out3
	opts3.Stderr = &errOut3
	if err := RunWithOptions(sess3, eng3, opts3); err != nil {
		t.Fatalf("RunWithOptions clear: %v", err)
	}
	if !strings.Contains(out3.String(), "History cleared.") {
		t.Fatalf("clear confirmation missing: %q", out3.String())
	}
	if got := readHistoryFileRaw(t, path); got != "" {
		t.Fatalf("history file after clear = %q, want empty", got)
	}
}

func TestRunWithOptionsNoHistoryDisablesReadAndWrite(t *testing.T) {
	path := filepath.Join(t.TempDir(), "repl-history")
	if err := os.WriteFile(path, []byte("print(\"old\")\n"), 0600); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	var out, errOut bytes.Buffer
	sess, eng := newHistoryRunFixture(t, &out)
	opts := RunOptions{
		NoHistory:   true,
		HistoryPath: path,
		Stdin:       strings.NewReader("print(\"new\")\n\\history 10\nquit\n"),
		Stdout:      &out,
		Stderr:      &errOut,
		IsTerminal:  func() bool { return false },
		MakeRaw:     func() error { return nil },
		ExitRaw:     func() error { return nil },
	}
	if err := RunWithOptions(sess, eng, opts); err != nil {
		t.Fatalf("RunWithOptions NoHistory: %v", err)
	}
	if got := readHistoryFileRaw(t, path); got != "print(\"old\")\n" {
		t.Fatalf("--no-history modified file: %q", got)
	}
	if strings.Contains(out.String(), `print("old")`) {
		t.Fatalf("--no-history loaded existing history: %q", out.String())
	}
	if !strings.Contains(out.String(), `print("new")`) {
		t.Fatalf("--no-history should keep in-session memory history: %q", out.String())
	}
}

func TestRunWithOptionsRecordsMetaCommandsAndRedactsFailedConnect(t *testing.T) {
	path := filepath.Join(t.TempDir(), "repl-history")
	outFile := filepath.Join(t.TempDir(), "out.txt")
	var out, errOut bytes.Buffer
	sess, eng := newHistoryRunFixture(t, &out)
	opts := RunOptions{
		HistoryPath: path,
		Stdin: strings.NewReader(strings.Join([]string{
			`\connect mongodb://alice:SecretPass@db:notaport/app`,
			`\watch 1 1`,
			`\history 10`,
			`\out ` + outFile,
			`\out`,
		}, "\n") + "\n"),
		Stdout:     &out,
		Stderr:     &errOut,
		IsTerminal: func() bool { return false },
		MakeRaw:    func() error { return nil },
		ExitRaw:    func() error { return nil },
	}
	if err := RunWithOptions(sess, eng, opts); err != nil {
		t.Fatalf("RunWithOptions: %v", err)
	}
	raw := readHistoryFileRaw(t, path)
	for _, want := range []string{`\out ` + outFile, "\n\\out\n", `\connect mongodb://alice:***@db:notaport/app`, `\watch 1 1`} {
		if !strings.Contains(raw, want) {
			t.Fatalf("history missing meta command %q:\n%s", want, raw)
		}
	}
	if strings.Contains(raw, "SecretPass") {
		t.Fatalf("failed \\connect persisted plaintext secret: %q", raw)
	}
	if strings.Count(raw, `\watch 1 1`) != 1 {
		t.Fatalf("\\watch recorded more than once: %q", raw)
	}
	if !strings.Contains(out.String(), `\connect mongodb://alice:***@db:notaport/app`) {
		t.Fatalf("\\history output did not keep failed \\connect redacted: %q", out.String())
	}
}

func TestRunWithOptionsUnwritableHistoryDegradesWithOneWarning(t *testing.T) {
	dir := t.TempDir()
	blocker := filepath.Join(dir, "not-a-dir")
	if err := os.WriteFile(blocker, []byte("x"), 0600); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	histPath := filepath.Join(blocker, "history")
	var out, errOut bytes.Buffer
	sess, eng := newHistoryRunFixture(t, &out)
	opts := RunOptions{
		HistoryPath: histPath,
		Stdin:       strings.NewReader("print(\"first\")\nprint(\"second\")\n\\history 10\n"),
		Stdout:      &out,
		Stderr:      &errOut,
		IsTerminal:  func() bool { return false },
		MakeRaw:     func() error { return nil },
		ExitRaw:     func() error { return nil },
	}
	if err := RunWithOptions(sess, eng, opts); err != nil {
		t.Fatalf("RunWithOptions with unwritable history: %v", err)
	}
	if got := strings.Count(errOut.String(), "Warning:"); got != 1 {
		t.Fatalf("warnings = %d, want 1; stderr=%q", got, errOut.String())
	}
	if !strings.Contains(out.String(), `print("first")`) || !strings.Contains(out.String(), `print("second")`) {
		t.Fatalf("in-memory history unavailable after write failure: %q", out.String())
	}
}

func TestHistoryStoreMigratesLegacyDefaultPath(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("MONGO_GO_HISTORY", "")
	newPath := HistoryPath()
	oldPath := filepath.Join(home, ".mongo_go_history")
	if !strings.HasSuffix(newPath, ".mongo-go_history") {
		t.Fatalf("default HistoryPath = %q", newPath)
	}
	oldContent := strings.Join([]string{
		"old1",
		`\connect mongodb://alice:LegacySecret@db1/shop`,
		"old2",
		"old2",
		"old3",
		"old4",
	}, "\n") + "\n"
	if err := os.WriteFile(oldPath, []byte(oldContent), 0644); err != nil {
		t.Fatalf("WriteFile legacy: %v", err)
	}
	var warnings []string
	store := NewHistoryStore(newPath, 4, func(msg string) { warnings = append(warnings, msg) })
	if len(warnings) != 0 {
		t.Fatalf("unexpected migration warnings: %#v", warnings)
	}
	wantEntries := []string{`\connect mongodb://alice:***@db1/shop`, "old2", "old3", "old4"}
	gotEntries := store.Entries()
	if len(gotEntries) != len(wantEntries) {
		t.Fatalf("migrated entries = %#v, want %#v", gotEntries, wantEntries)
	}
	for i := range wantEntries {
		if gotEntries[i] != wantEntries[i] {
			t.Fatalf("migrated entries[%d] = %q, want %q", i, gotEntries[i], wantEntries[i])
		}
	}
	for _, path := range []string{newPath, oldPath} {
		raw := readHistoryFileRaw(t, path)
		if strings.Contains(raw, "LegacySecret") {
			t.Fatalf("%s still contains plaintext secret: %q", path, raw)
		}
		if strings.Contains(raw, "old2\nold2") {
			t.Fatalf("%s still contains consecutive duplicates: %q", path, raw)
		}
		if raw != strings.Join(wantEntries, "\n")+"\n" {
			t.Fatalf("%s content = %q, want %q", path, raw, strings.Join(wantEntries, "\n")+"\n")
		}
		fi, err := os.Stat(path)
		if err != nil {
			t.Fatalf("Stat(%s): %v", path, err)
		}
		if fi.Mode().Perm() != 0600 {
			t.Fatalf("%s mode = %o, want 0600", path, fi.Mode().Perm())
		}
	}
}

func TestHistoryStoreMigrationDoesNotOverwriteExistingNewFile(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("MONGO_GO_HISTORY", "")
	newPath := HistoryPath()
	oldPath := filepath.Join(home, ".mongo_go_history")
	if err := os.WriteFile(newPath, []byte("newcmd\n"), 0600); err != nil {
		t.Fatalf("WriteFile new: %v", err)
	}
	if err := os.WriteFile(oldPath, []byte("oldcmd\n\\connect mongodb://alice:OldSecret@db1/shop\n"), 0644); err != nil {
		t.Fatalf("WriteFile legacy: %v", err)
	}
	store := NewHistoryStore(newPath, DefaultHistoryLimit, func(msg string) { t.Fatalf("unexpected warning: %s", msg) })
	if got := readHistoryFileRaw(t, newPath); got != "newcmd\n" {
		t.Fatalf("existing new history overwritten: %q", got)
	}
	if got := store.Entries(); len(got) != 1 || got[0] != "newcmd" {
		t.Fatalf("loaded entries = %#v, want [newcmd]", got)
	}
	rawOld := readHistoryFileRaw(t, oldPath)
	if strings.Contains(rawOld, "OldSecret") {
		t.Fatalf("legacy plaintext credential not scrubbed: %q", rawOld)
	}
	if fi, err := os.Stat(oldPath); err != nil || fi.Mode().Perm() != 0600 {
		t.Fatalf("legacy mode = %v err=%v, want 0600", fi, err)
	}
}

func TestHistoryStoreCustomPathDoesNotMigrateLegacyDefault(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	oldPath := filepath.Join(home, ".mongo_go_history")
	if err := os.WriteFile(oldPath, []byte("legacycmd\n"), 0600); err != nil {
		t.Fatalf("WriteFile legacy: %v", err)
	}
	custom := filepath.Join(t.TempDir(), "custom-history")
	t.Setenv("MONGO_GO_HISTORY", custom)
	store := NewHistoryStore(HistoryPath(), DefaultHistoryLimit, func(msg string) { t.Fatalf("unexpected warning: %s", msg) })
	if got := store.Entries(); len(got) != 0 {
		t.Fatalf("custom path migrated legacy entries: %#v", got)
	}
	if got := readHistoryFileRaw(t, oldPath); got != "legacycmd\n" {
		t.Fatalf("custom path touched legacy file: %q", got)
	}
	if got := readHistoryFileRaw(t, custom); got != "" {
		t.Fatalf("custom history = %q, want empty", got)
	}
}

func TestRecordHistoryIfNewSkipsReadlineDuplicateSync(t *testing.T) {
	path := filepath.Join(t.TempDir(), "history")
	store := NewHistoryStore(path, DefaultHistoryLimit, func(msg string) { t.Fatalf("unexpected warning: %s", msg) })
	var saved []string
	save := func(line string) error {
		saved = append(saved, line)
		return nil
	}
	for _, line := range []string{
		"print(1)",
		"print(1)",
		"",
		"   ",
		`\connect mongodb://alice:SyncSecret@db1/shop`,
		`\connect mongodb://alice:SyncSecret@db1/shop`,
		"print(2)",
		"print(2)",
	} {
		if err := recordHistoryIfNew(store, save, line); err != nil {
			t.Fatalf("recordHistoryIfNew(%q): %v", line, err)
		}
	}
	want := []string{"print(1)", `\connect mongodb://alice:***@db1/shop`, "print(2)"}
	if len(saved) != len(want) {
		t.Fatalf("readline synced %d entries %#v, want %#v", len(saved), saved, want)
	}
	for i := range want {
		if saved[i] != want[i] {
			t.Fatalf("saved[%d] = %q, want %q", i, saved[i], want[i])
		}
	}
}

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

func TestHintsCommandRecordsOnlyCommandInHistory(t *testing.T) {
	path := t.TempDir() + "/repl-history"
	var out, errOut bytes.Buffer
	sess, eng := newHistoryRunFixture(t, &out)
	opts := RunOptions{
		HistoryPath: path,
		Stdin:       strings.NewReader("\\hints\nquit\n"),
		Stdout:      &out,
		Stderr:      &errOut,
		IsTerminal:  func() bool { return false },
		MakeRaw:     func() error { return nil },
		ExitRaw:     func() error { return nil },
	}
	if err := RunWithOptions(sess, eng, opts); err != nil {
		t.Fatalf("RunWithOptions: %v", err)
	}
	text := out.String()
	if !strings.Contains(text, "Next steps") || !strings.Contains(text, `\connect <uri>`) {
		t.Fatalf("\\hints REPL output missing guide:\n%s", text)
	}
	if strings.Contains(text, "\x1b") {
		t.Fatalf("\\hints output contains ANSI escapes: %q", text)
	}
	raw := readHistoryFileRaw(t, path)
	if raw != "\\hints\nquit\n" {
		t.Fatalf("history = %q, want only executed commands", raw)
	}
	if strings.Contains(raw, "Next steps") || strings.Contains(raw, "SELECT * FROM users") {
		t.Fatalf("hint text leaked into history file: %q", raw)
	}
}
