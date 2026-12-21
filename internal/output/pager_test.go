package output

import (
	"bytes"
	"context"
	"errors"
	"io"
	"runtime"
	"strings"
	"testing"
)

func envLookup(values map[string]string) EnvLookup {
	return func(key string) (string, bool) {
		v, ok := values[key]
		return v, ok
	}
}

func TestNewPagerEnvAndDefaults(t *testing.T) {
	t.Run("unset_enables_default_on_tty", func(t *testing.T) {
		p := NewPager(envLookup(nil), true)
		if !p.Enabled() || p.Command() != DefaultPagerCommand {
			t.Fatalf("unset PAGER = enabled:%v command:%q, want enabled true command %q", p.Enabled(), p.Command(), DefaultPagerCommand)
		}
		if !p.CanPage(true) || p.CanPage(false) {
			t.Fatalf("CanPage must require both TTY and interactive")
		}
	})
	t.Run("pager_with_args_respected", func(t *testing.T) {
		p := NewPager(envLookup(map[string]string{"PAGER": "less -S -R"}), true)
		if !p.Enabled() || p.Command() != "less -S -R" {
			t.Fatalf("PAGER with args = enabled:%v command:%q", p.Enabled(), p.Command())
		}
	})
	t.Run("empty_pager_disables", func(t *testing.T) {
		p := NewPager(envLookup(map[string]string{"PAGER": ""}), true)
		if p.Enabled() || p.CanPage(true) {
			t.Fatalf("empty PAGER must disable paging, got enabled=%v canPage=%v", p.Enabled(), p.CanPage(true))
		}
		p.EnableAuto()
		if !p.Enabled() || p.Command() != DefaultPagerCommand {
			t.Fatalf("\\pset pager on after empty PAGER should enable default command, got %v %q", p.Enabled(), p.Command())
		}
	})
	t.Run("off_value_disables", func(t *testing.T) {
		for _, val := range []string{"off", "none", "false", "  "} {
			p := NewPager(envLookup(map[string]string{"PAGER": val}), true)
			if p.Enabled() {
				t.Fatalf("PAGER=%q should disable paging", val)
			}
		}
	})
	t.Run("non_tty_cannot_page_even_when_enabled", func(t *testing.T) {
		p := NewPager(envLookup(map[string]string{"PAGER": "less -S"}), false)
		p.EnableAlways()
		if p.CanPage(true) {
			t.Fatal("non-TTY pager must never page, even after explicit enable")
		}
	})
	t.Run("env_size_used", func(t *testing.T) {
		p := NewPager(envLookup(map[string]string{"LINES": "7", "COLUMNS": "33"}), true)
		if p.ShouldPage([]byte("1\n2\n3\n4\n5\n6\n")) {
			t.Fatal("6 lines should fit in LINES=7")
		}
		if !p.ShouldPage([]byte("1\n2\n3\n4\n5\n6\n7\n8\n")) {
			t.Fatal("8 lines should not fit in LINES=7")
		}
		if !p.ShouldPage([]byte("123456789012345678901234567890123456\nx\n")) {
			t.Fatal("wide table should trigger pager")
		}
	})
}

func TestDefaultPagerCommandPreservesColor(t *testing.T) {
	args, err := SplitPagerCommand(DefaultPagerCommand)
	if err != nil {
		t.Fatalf("SplitPagerCommand(%q): %v", DefaultPagerCommand, err)
	}
	hasFlag := func(flag rune) bool {
		for _, arg := range args[1:] {
			if strings.HasPrefix(arg, "-") && strings.ContainsRune(arg, flag) {
				return true
			}
		}
		return false
	}
	if !hasFlag('R') {
		t.Fatalf("DefaultPagerCommand = %q must enable -R to preserve ANSI colors", DefaultPagerCommand)
	}
	if !hasFlag('S') {
		t.Fatalf("DefaultPagerCommand = %q must include -S for wide tables", DefaultPagerCommand)
	}
}

func TestPagerResetDefaultRestoresInitialState(t *testing.T) {
	t.Run("empty_pager_stays_disabled", func(t *testing.T) {
		p := NewPager(envLookup(map[string]string{"PAGER": ""}), true)
		p.EnableAuto()
		if !p.Enabled() {
			t.Fatal("EnableAuto should enable paging")
		}
		p.SetCommand("mypager -X")
		p.ResetDefault()
		if p.Enabled() {
			t.Fatal("ResetDefault after PAGER=\"\" must restore disabled state")
		}
		if p.Command() != DefaultPagerCommand {
			t.Fatalf("ResetDefault command = %q, want %q", p.Command(), DefaultPagerCommand)
		}
	})
	t.Run("off_pager_stays_disabled", func(t *testing.T) {
		p := NewPager(envLookup(map[string]string{"PAGER": "off"}), true)
		p.EnableAuto()
		p.ResetDefault()
		if p.Enabled() {
			t.Fatal("ResetDefault after PAGER=off must restore disabled state")
		}
	})
	t.Run("custom_pager_restored", func(t *testing.T) {
		p := NewPager(envLookup(map[string]string{"PAGER": "cat -n"}), true)
		p.Disable()
		p.SetCommand("other")
		p.ResetDefault()
		if !p.Enabled() || p.Command() != "cat -n" {
			t.Fatalf("ResetDefault = enabled:%v command:%q, want enabled true command cat -n", p.Enabled(), p.Command())
		}
	})
	t.Run("unset_pager_restored", func(t *testing.T) {
		p := NewPager(envLookup(nil), true)
		p.Disable()
		p.ResetDefault()
		if !p.Enabled() || p.Command() != DefaultPagerCommand {
			t.Fatalf("ResetDefault = enabled:%v command:%q, want enabled true command %q", p.Enabled(), p.Command(), DefaultPagerCommand)
		}
	})
}

func TestPagerShouldPageThresholds(t *testing.T) {
	p := NewPager(envLookup(map[string]string{"PAGER": "less -S"}), true)
	p.SetSize(5, 20)

	if p.ShouldPage([]byte("short\n")) {
		t.Fatal("short output should not page")
	}
	if p.ShouldPage([]byte("123456789012345678901234567890\n")) {
		t.Fatal("single long line (not a table/long doc) should not page")
	}
	if !p.ShouldPage([]byte("a\nb\nc\nd\ne\nf\n")) {
		t.Fatal("6 lines should exceed height 5")
	}
	if !p.ShouldPage([]byte("header\n123456789012345678901234\n")) {
		t.Fatal("wide table should page")
	}
	p.EnableAlways()
	if !p.ShouldPage([]byte("short\n")) {
		t.Fatal("always mode should page short output")
	}
}

func TestSplitPagerCommandArgsAndQuotes(t *testing.T) {
	cases := []struct {
		in   string
		want []string
	}{
		{"less -S", []string{"less", "-S"}},
		{`less  -S -R`, []string{"less", "-S", "-R"}},
		{`sh -c 'cat'`, []string{"sh", "-c", "cat"}},
		{`sh -c "exit 1"`, []string{"sh", "-c", "exit 1"}},
	}
	for _, tc := range cases {
		got, err := SplitPagerCommand(tc.in)
		if err != nil {
			t.Fatalf("SplitPagerCommand(%q): %v", tc.in, err)
		}
		if strings.Join(got, "\x00") != strings.Join(tc.want, "\x00") {
			t.Fatalf("SplitPagerCommand(%q) = %#v, want %#v", tc.in, got, tc.want)
		}
	}
	if _, err := SplitPagerCommand(`less 'unterminated`); err == nil {
		t.Fatal("expected quote error")
	}
}

func TestPagerPageInvokesRunnerWithArgsAndData(t *testing.T) {
	p := NewPager(envLookup(map[string]string{"PAGER": "less -S"}), true)
	p.SetSize(2, 20)
	var gotCmd string
	var gotData []byte
	p.SetRunner(func(command string, data []byte, stdout, stderr io.Writer) error {
		gotCmd = command
		gotData = append([]byte(nil), data...)
		_, _ = stdout.Write(data)
		return nil
	})
	var out, errOut bytes.Buffer
	data := []byte("line1\nline2\nline3\n")
	if err := p.Page(data, &out, &errOut); err != nil {
		t.Fatalf("Page: %v", err)
	}
	if gotCmd != "less -S" {
		t.Fatalf("runner command = %q, want %q", gotCmd, "less -S")
	}
	if string(gotData) != string(data) {
		t.Fatalf("runner data = %q, want %q", gotData, data)
	}
	if out.String() != string(data) {
		t.Fatalf("stdout = %q, want pager-controlled content", out.String())
	}

	// Short output must not invoke the pager and must be written directly.
	gotCmd = ""
	out.Reset()
	short := []byte("short\n")
	if err := p.Page(short, &out, &errOut); err != nil {
		t.Fatalf("Page short: %v", err)
	}
	if gotCmd != "" {
		t.Fatalf("short output unexpectedly invoked pager %q", gotCmd)
	}
	if out.String() != string(short) {
		t.Fatalf("short direct output = %q, want %q", out.String(), short)
	}
}

func TestPagerFailureFallsBackToDirectOutput(t *testing.T) {
	p := NewPager(envLookup(map[string]string{"PAGER": "broken -S"}), true)
	p.SetSize(1, 10)
	p.SetRunner(func(string, []byte, io.Writer, io.Writer) error {
		return errors.New("pager start failed")
	})
	data := []byte("row1\nrow2\nrow3\n")
	var out bytes.Buffer
	if err := p.Page(data, &out, nil); err != nil {
		t.Fatalf("Page should fall back without returning error, got %v", err)
	}
	if out.String() != string(data) {
		t.Fatalf("fallback output = %q, want %q", out.String(), data)
	}
}

func TestPagerDefaultRunnerSplitsArgsAndFallsBack(t *testing.T) {
	data := []byte("row1\nrow2\n")

	t.Run("command_with_args_runs", func(t *testing.T) {
		p := NewPager(envLookup(map[string]string{"PAGER": "sh -c cat"}), true)
		p.SetSize(1, 10)
		var out bytes.Buffer
		if err := p.Page(data, &out, nil); err != nil {
			t.Fatalf("Page: %v", err)
		}
		if out.String() != string(data) {
			t.Fatalf("cat pager output = %q, want %q", out.String(), data)
		}
	})

	t.Run("missing_command_falls_back_direct", func(t *testing.T) {
		p := NewPager(envLookup(map[string]string{"PAGER": "definitely-not-a-pager-cmd-xyz -S"}), true)
		p.SetSize(1, 10)
		var out bytes.Buffer
		if err := p.Page(data, &out, nil); err != nil {
			t.Fatalf("Page fallback: %v", err)
		}
		if out.String() != string(data) {
			t.Fatalf("fallback output = %q, want %q", out.String(), data)
		}
	})

	t.Run("nonzero_exit_falls_back_direct", func(t *testing.T) {
		p := NewPager(envLookup(map[string]string{"PAGER": `sh -c "exit 1"`}), true)
		p.SetSize(1, 10)
		var out bytes.Buffer
		if err := p.Page(data, &out, nil); err != nil {
			t.Fatalf("Page fallback: %v", err)
		}
		if out.String() != string(data) {
			t.Fatalf("fallback output = %q, want %q", out.String(), data)
		}
	})
}

func TestPagerPageContextCancellationDoesNotDumpOutput(t *testing.T) {
	p := NewPager(envLookup(map[string]string{"PAGER": "less -S"}), true)
	p.SetSize(1, 10)
	ctx, cancel := context.WithCancel(context.Background())
	p.SetContextRunner(func(runCtx context.Context, command string, data []byte, stdout, stderr io.Writer) error {
		cancel()
		return runCtx.Err()
	})
	data := []byte("row1\nrow2\nrow3\n")
	var out bytes.Buffer
	if err := p.PageContext(ctx, data, &out, nil); !errors.Is(err, context.Canceled) {
		t.Fatalf("PageContext error = %v, want context.Canceled", err)
	}
	if out.Len() != 0 {
		t.Fatalf("cancelled pager must not fall back to direct output, got %q", out.String())
	}
}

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
