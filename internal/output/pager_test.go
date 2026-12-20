package output

import (
	"bytes"
	"context"
	"errors"
	"io"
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
