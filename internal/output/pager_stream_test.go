package output

import (
	"bytes"
	"context"
	"io"
	"runtime"
	"strings"
	"testing"
)

func TestOutputMetricsAndShouldPageBytes(t *testing.T) {
	if lines, maxW := outputMetrics(nil); lines != 0 || maxW != 0 {
		t.Fatalf("empty outputMetrics = (%d, %d), want (0, 0)", lines, maxW)
	}
	if shouldPageBytes(nil, 24, 80) {
		t.Fatal("empty should not page")
	}

	// Single wide line should not trigger horizontal paging (only multi-line tables do).
	singleWide := []byte(strings.Repeat("x", 120) + "\n")
	if lines, maxW := outputMetrics(singleWide); lines != 1 || maxW != 120 {
		t.Fatalf("singleWide metrics = (%d, %d), want (1, 120)", lines, maxW)
	}
	if shouldPageBytes(singleWide, 24, 80) {
		t.Fatal("single wide line should not page")
	}

	// Multi-line wide output triggers paging.
	twoWide := []byte(strings.Repeat("x", 100) + "\nshort\n")
	if !shouldPageBytes(twoWide, 24, 80) {
		t.Fatal("multi-line wide output should page")
	}

	// ANSI escape codes should not count toward visible width.
	ansiLine := []byte("\x1b[32m" + strings.Repeat("a", 50) + "\x1b[0m\nrow2\n")
	if _, maxW := outputMetrics(ansiLine); maxW != 50 {
		t.Fatalf("ansi maxW = %d, want 50", maxW)
	}
	if shouldPageBytes(ansiLine, 24, 80) {
		t.Fatal("short ANSI lines should not page")
	}

	// Tall output exceeding height triggers paging.
	tall := []byte(strings.Repeat("line\n", 25))
	if !shouldPageBytes(tall, 24, 80) {
		t.Fatal("25 lines should page for height 24")
	}
}

func TestPagerStreamBelowThresholdWritesDirect(t *testing.T) {
	p := NewPager(func(string) (string, bool) { return "", false }, true)
	p.SetSize(10, 80)
	p.SetCommand("nonexistent-pager-binary-should-not-run")

	var stdout, stderr bytes.Buffer
	s := p.NewStream(context.Background(), &stdout, &stderr)
	if _, err := s.Write([]byte("line1\nline2\n")); err != nil {
		t.Fatalf("Write: %v", err)
	}
	if s.streaming {
		t.Fatal("expected pre-buffer mode below threshold")
	}
	if err := s.Close(context.Background()); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if stdout.String() != "line1\nline2\n" {
		t.Fatalf("stdout = %q, want line1\\nline2\\n", stdout.String())
	}
}

func TestPagerStreamSpawnsAndStreamsAboveLineThreshold(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses POSIX cat command")
	}
	p := NewPager(func(string) (string, bool) { return "", false }, true)
	p.SetSize(3, 80)
	p.SetCommand("cat")

	var stdout, stderr bytes.Buffer
	s := p.NewStream(context.Background(), &stdout, &stderr)

	var expected strings.Builder
	for i := 0; i < 10; i++ {
		line := "row-content\n"
		expected.WriteString(line)
		if _, err := s.Write([]byte(line)); err != nil {
			t.Fatalf("Write %d: %v", i, err)
		}
	}
	if !s.streaming {
		t.Fatal("expected streaming mode to activate once line threshold was exceeded")
	}
	if s.buf.Len() != 0 {
		t.Fatalf("pre-buffer should be released after streaming starts, got %d bytes", s.buf.Len())
	}
	if err := s.Close(context.Background()); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if stdout.String() != expected.String() {
		t.Fatalf("streamed output mismatch: got %d bytes, want %d bytes", stdout.Len(), expected.Len())
	}
}

func TestPagerStreamByteThresholdAndFallbackDirect(t *testing.T) {
	p := NewPager(func(string) (string, bool) { return "", false }, true)
	p.SetSize(1000, 100000)
	p.SetCommand("nonexistent-mongo-go-pager-xyz")

	var stdout, stderr bytes.Buffer
	s := p.NewStream(context.Background(), &stdout, &stderr)
	s.thresholdBytes = 64

	chunk1 := strings.Repeat("a", 80)
	chunk2 := strings.Repeat("b", 40)
	if _, err := s.Write([]byte(chunk1)); err != nil {
		t.Fatalf("Write chunk1: %v", err)
	}
	if !s.directMode {
		t.Fatal("expected direct fallback mode when pager binary fails to start")
	}
	if _, err := s.Write([]byte(chunk2)); err != nil {
		t.Fatalf("Write chunk2: %v", err)
	}
	if err := s.Close(context.Background()); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if stdout.String() != chunk1+chunk2 {
		t.Fatalf("fallback output mismatch: got %q", stdout.String())
	}
}

func TestPagerStreamCustomRunnerPreserved(t *testing.T) {
	p := NewPager(func(string) (string, bool) { return "", false }, true)
	p.SetSize(2, 80)

	var captured string
	p.SetRunner(func(_ string, data []byte, _ io.Writer, _ io.Writer) error {
		captured = string(data)
		return nil
	})

	var stdout, stderr bytes.Buffer
	s := p.NewStream(context.Background(), &stdout, &stderr)
	_, _ = s.Write([]byte("1\n2\n3\n"))
	if s.streaming {
		t.Fatal("custom runner should buffer for runner hook instead of spawning external process")
	}
	if err := s.Close(context.Background()); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if captured != "1\n2\n3\n" {
		t.Fatalf("runner captured %q, want 1\\n2\\n3\\n", captured)
	}
}
