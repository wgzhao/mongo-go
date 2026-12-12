package main

import (
	"bytes"
	"context"
	"io"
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
