package main

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/wgzhao/mongo-go/internal/client"
	"github.com/wgzhao/mongo-go/internal/config"
	"github.com/wgzhao/mongo-go/internal/engine"
	"github.com/wgzhao/mongo-go/internal/output"
)

type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (s *syncBuffer) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.buf.Write(p)
}

func (s *syncBuffer) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.buf.String()
}

func newTestNoDBEngine(t *testing.T, out io.Writer) *engine.Engine {
	t.Helper()
	opts, _, err := config.Parse([]string{"--nodb"})
	if err != nil {
		t.Fatalf("config.Parse: %v", err)
	}
	sess, err := client.Connect(context.Background(), opts)
	if err != nil {
		t.Fatalf("client.Connect: %v", err)
	}
	return engine.New(sess, output.New(out, "", false))
}

func TestEvalStdinStreamingIncremental(t *testing.T) {
	var out syncBuffer
	eng := newTestNoDBEngine(t, &out)

	pr, pw := io.Pipe()
	done := make(chan int, 1)
	go func() {
		done <- evalStdin(pr, eng)
	}()

	// Write a complete single-line SQL statement without closing the pipe.
	if _, err := io.WriteString(pw, "EXPLAIN SELECT COUNT(*) AS c FROM users\n"); err != nil {
		t.Fatalf("WriteString: %v", err)
	}

	// Output must arrive incrementally before stdin reaches EOF.
	deadline := time.Now().Add(500 * time.Millisecond)
	for time.Now().Before(deadline) {
		if strings.Contains(out.String(), "db.users.aggregate([") {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if !strings.Contains(out.String(), "db.users.aggregate([") {
		_ = pw.Close()
		t.Fatalf("expected incremental output before EOF, got: %q", out.String())
	}

	_ = pw.Close()
	if code := <-done; code != 0 {
		t.Fatalf("expected exit code 0, got %d", code)
	}
}

func TestEvalStdinMultiLineSQLWithComments(t *testing.T) {
	var out bytes.Buffer
	eng := newTestNoDBEngine(t, &out)

	input := strings.Join([]string{
		"EXPLAIN SELECT name FROM users",
		"-- filter",
		"WHERE age > 25;",
		"-- trailing note",
		"",
	}, "\n")

	if code := evalStdin(strings.NewReader(input), eng); code != 0 {
		t.Fatalf("expected exit code 0, got %d; output:\n%s", code, out.String())
	}
	got := out.String()
	if !strings.Contains(got, `db.users.find({"age":{"$gt":25}}`) {
		t.Fatalf("expected compiled multi-line SQL with comment skipped, got:\n%s", got)
	}
}

func TestEvalStdinTrailingCommentAfterSemicolon(t *testing.T) {
	var out bytes.Buffer
	eng := newTestNoDBEngine(t, &out)

	input := "EXPLAIN SELECT name FROM users WHERE _id = 1; -- trailing note\n"
	if code := evalStdin(strings.NewReader(input), eng); code != 0 {
		t.Fatalf("expected exit code 0, got %d; output:\n%s", code, out.String())
	}
	if !strings.Contains(out.String(), `db.users.find({"_id":1}`) {
		t.Fatalf("unexpected output:\n%s", out.String())
	}
}

type failingReader struct {
	data string
	sent bool
	err  error
}

func (f *failingReader) Read(p []byte) (int, error) {
	if !f.sent && len(f.data) > 0 {
		f.sent = true
		n := copy(p, f.data)
		return n, nil
	}
	return 0, f.err
}

func TestEvalStdinLargeLineAndReadError(t *testing.T) {
	t.Run("line_exceeding_64kb", func(t *testing.T) {
		var out, errOut bytes.Buffer
		eng := newTestNoDBEngine(t, &out)

		// Single line > 100KB (exceeds bufio.Scanner's default 64KB token limit).
		bigPayload := strings.Repeat("a", 100*1024)
		input := `print("` + bigPayload + `".length)` + "\n"

		if code := evalStdinTo(strings.NewReader(input), eng, &errOut); code != 0 {
			t.Fatalf("expected exit code 0 for >64KB line, got %d; stderr=%q", code, errOut.String())
		}
		if strings.TrimSpace(out.String()) != "102400" {
			t.Fatalf("expected length 102400, got %q", out.String())
		}
	})

	t.Run("read_error_propagated", func(t *testing.T) {
		var out, errOut bytes.Buffer
		eng := newTestNoDBEngine(t, &out)

		r := &failingReader{
			data: `print("ok")` + "\n",
			err:  errors.New("simulated broken pipe"),
		}
		code := evalStdinTo(r, eng, &errOut)
		if code != 1 {
			t.Fatalf("expected exit code 1 on stdin read error, got %d; stderr=%q", code, errOut.String())
		}
		if !strings.Contains(errOut.String(), "simulated broken pipe") {
			t.Fatalf("expected error message on stderr, got %q", errOut.String())
		}
	})

	t.Run("early_exit_closes_blocking_reader", func(t *testing.T) {
		var out, errOut bytes.Buffer
		eng := newTestNoDBEngine(t, &out)

		pr, pw := io.Pipe()
		defer pw.Close()

		writeErr := make(chan error, 1)
		go func() {
			_, err := io.WriteString(pw, "quit(0)\n")
			writeErr <- err
		}()

		if code := evalStdinTo(pr, eng, &errOut); code != 0 {
			t.Fatalf("expected exit code 0 on quit(0), got %d; stderr=%q", code, errOut.String())
		}
		if err := <-writeErr; err != nil {
			t.Fatalf("WriteString: %v", err)
		}
		// Writing again to pw must fail with ErrClosedPipe because evalStdinTo closed pr on early exit.
		if _, err := io.WriteString(pw, "print(1)\n"); !errors.Is(err, io.ErrClosedPipe) {
			t.Fatalf("expected io.ErrClosedPipe after early exit teardown, got %v", err)
		}
	})
}

func TestHandleProfileActions(t *testing.T) {
	cfgPath := t.TempDir() + "/profiles.json"

	// Save profile
	opts, _, err := config.Parse([]string{
		"--config", cfgPath,
		"--save-profile", "prod",
		"mongodb://alice:topsecret@db.example.com:27017/app",
	})
	if err != nil {
		t.Fatalf("config.Parse save: %v", err)
	}
	var out, errOut bytes.Buffer
	if handled, code := handleProfileActionsTo(opts, &out, &errOut); !handled || code != 0 {
		t.Fatalf("save profile failed: handled=%v code=%d stderr=%q", handled, code, errOut.String())
	}
	if strings.Contains(out.String(), "topsecret") || !strings.Contains(out.String(), "mongodb://alice@") {
		t.Fatalf("save output leaked password or missing stripped URI: %q", out.String())
	}
	if !strings.Contains(errOut.String(), "MONGO_GO_PASSWORD") || !strings.Contains(errOut.String(), "-p") {
		t.Fatalf("save profile should warn about password policy on stderr: %q", errOut.String())
	}

	// List profiles
	out.Reset()
	errOut.Reset()
	opts, _, err = config.Parse([]string{"--config", cfgPath, "--list-profiles"})
	if err != nil {
		t.Fatalf("config.Parse list: %v", err)
	}
	if handled, code := handleProfileActionsTo(opts, &out, &errOut); !handled || code != 0 {
		t.Fatalf("list profiles failed: handled=%v code=%d stderr=%q", handled, code, errOut.String())
	}
	if !strings.Contains(out.String(), "prod") || strings.Contains(out.String(), "topsecret") {
		t.Fatalf("unexpected list output: %q", out.String())
	}

	// Delete profile
	out.Reset()
	errOut.Reset()
	opts, _, err = config.Parse([]string{"--config", cfgPath, "--delete-profile", "prod"})
	if err != nil {
		t.Fatalf("config.Parse delete: %v", err)
	}
	if handled, code := handleProfileActionsTo(opts, &out, &errOut); !handled || code != 0 {
		t.Fatalf("delete profile failed: handled=%v code=%d stderr=%q", handled, code, errOut.String())
	}
	if !strings.Contains(out.String(), `Deleted profile "prod"`) {
		t.Fatalf("unexpected delete output: %q", out.String())
	}
}

func TestEvalFilesStopsOnQuitZero(t *testing.T) {
	dir := t.TempDir()
	f1 := filepath.Join(dir, "first.js")
	f2 := filepath.Join(dir, "second.js")
	if err := os.WriteFile(f1, []byte("print('FIRST');\nquit(0);\n"), 0600); err != nil {
		t.Fatalf("WriteFile f1: %v", err)
	}
	if err := os.WriteFile(f2, []byte("print('SECOND_SHOULD_NOT_RUN');\n"), 0600); err != nil {
		t.Fatalf("WriteFile f2: %v", err)
	}

	var out, errOut bytes.Buffer
	eng := newTestNoDBEngine(t, &out)
	defer eng.Close()

	code, exited := evalFilesTo(eng, []string{f1, f2}, &errOut)
	if !exited || code != 0 {
		t.Fatalf("expected exited=true code=0 on quit(0), got exited=%v code=%d stderr=%q", exited, code, errOut.String())
	}
	if !strings.Contains(out.String(), "FIRST") || strings.Contains(out.String(), "SECOND_SHOULD_NOT_RUN") {
		t.Fatalf("quit(0) in first.js must stop execution of second.js; output:\n%s", out.String())
	}

	// Non-zero quit(3) also stops subsequent files and propagates exit code 3.
	f3 := filepath.Join(dir, "exit3.js")
	if err := os.WriteFile(f3, []byte("exit(3);\n"), 0600); err != nil {
		t.Fatalf("WriteFile f3: %v", err)
	}
	out.Reset()
	errOut.Reset()
	eng2 := newTestNoDBEngine(t, &out)
	defer eng2.Close()
	code2, exited2 := evalFilesTo(eng2, []string{f3, f2}, &errOut)
	if !exited2 || code2 != 3 || strings.Contains(out.String(), "SECOND_SHOULD_NOT_RUN") {
		t.Fatalf("expected exited=true code=3 without running f2; got exited=%v code=%d out=%q", exited2, code2, out.String())
	}
}

func TestShouldUseColor(t *testing.T) {
	t.Run("tty_default_enabled", func(t *testing.T) {
		if !shouldUseColor(false, true, "") {
			t.Fatal("expected color enabled for TTY without --no-color or NO_COLOR")
		}
	})

	t.Run("non_tty_disabled", func(t *testing.T) {
		if shouldUseColor(false, false, "") {
			t.Fatal("expected color disabled when stdout is not a TTY")
		}
	})

	t.Run("flag_disabled", func(t *testing.T) {
		if shouldUseColor(true, true, "") {
			t.Fatal("expected color disabled when --no-color is set")
		}
	})

	t.Run("no_color_env_disabled", func(t *testing.T) {
		if shouldUseColor(false, true, "1") {
			t.Fatal("expected color disabled when NO_COLOR is non-empty")
		}
	})
}
