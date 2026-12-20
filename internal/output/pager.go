package output

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

const (
	// DefaultPagerCommand is used when PAGER is unset and paging is enabled.
	// -S keeps wide tables on one line and -R preserves ANSI colors emitted by
	// the colored interactive formatter.
	DefaultPagerCommand = "less -SR"
	// DefaultPagerHeight is the fallback terminal height used to decide
	// whether output is long enough to invoke the pager.
	DefaultPagerHeight = 24
	// DefaultPagerWidth is the fallback terminal width used to decide
	// whether a wide table needs the pager.
	DefaultPagerWidth = 80
	// DefaultPagerStreamThreshold is the maximum number of bytes buffered in
	// memory before a streaming pager spawns the external pager process and
	// forwards subsequent writes directly to its stdin.
	DefaultPagerStreamThreshold = 64 * 1024
)

// PagerRunner runs command with data as its standard input. stdout/stderr are
// the terminal writers the pager should use. Tests inject a fake runner so
// pager behavior can be verified without a real terminal or external process.
type PagerRunner func(command string, data []byte, stdout, stderr io.Writer) error

// PagerContextRunner is the context-aware variant of PagerRunner used by
// commands (such as \watch) that must stop the pager when interrupted.
type PagerContextRunner func(ctx context.Context, command string, data []byte, stdout, stderr io.Writer) error

// EnvLookup matches os.LookupEnv so tests can inject PAGER/LINES/COLUMNS.
type EnvLookup func(key string) (string, bool)

// Pager manages interactive output pagination. It only activates when stdout
// is a terminal, the engine is in interactive mode, and paging has not been
// explicitly disabled.
type Pager struct {
	lookupEnv EnvLookup
	isTTY     bool

	enabled        bool
	initialEnabled bool
	always         bool
	command        string
	defaultCmd     string

	height int
	width  int

	runner       PagerRunner
	runnerSet    bool
	ctxRunner    PagerContextRunner
	ctxRunnerSet bool
}

// NewPager constructs a Pager honoring PAGER, LINES, and COLUMNS.
// Unset PAGER enables paging with DefaultPagerCommand on a TTY. A PAGER value
// that is empty or "off"/"none"/"false" disables paging. Any other non-empty
// value is kept verbatim as the pager command (arguments are split when run).
func NewPager(lookupEnv EnvLookup, isTTY bool) *Pager {
	if lookupEnv == nil {
		lookupEnv = os.LookupEnv
	}
	p := &Pager{
		lookupEnv:  lookupEnv,
		isTTY:      isTTY,
		enabled:    true,
		command:    DefaultPagerCommand,
		defaultCmd: DefaultPagerCommand,
		height:     DefaultPagerHeight,
		width:      DefaultPagerWidth,
		runner:     defaultPagerRunner,
		ctxRunner:  defaultPagerRunnerContext,
	}
	if val, ok := lookupEnv("PAGER"); ok {
		trimmed := strings.TrimSpace(val)
		switch strings.ToLower(trimmed) {
		case "", "off", "none", "false":
			p.enabled = false
		default:
			p.enabled = true
			p.command = trimmed
			p.defaultCmd = trimmed
		}
	}
	p.initialEnabled = p.enabled
	p.height = envPositiveInt(lookupEnv, "LINES", DefaultPagerHeight)
	p.width = envPositiveInt(lookupEnv, "COLUMNS", DefaultPagerWidth)
	return p
}

func envPositiveInt(lookupEnv EnvLookup, key string, fallback int) int {
	val, ok := lookupEnv(key)
	if !ok {
		return fallback
	}
	n, err := strconv.Atoi(strings.TrimSpace(val))
	if err != nil || n <= 0 {
		return fallback
	}
	return n
}

// SetSize overrides the terminal dimensions used for the paging threshold.
func (p *Pager) SetSize(height, width int) {
	if height > 0 {
		p.height = height
	}
	if width > 0 {
		p.width = width
	}
}

// SetRunner overrides how pager commands are executed (used by tests).
func (p *Pager) SetRunner(r PagerRunner) {
	if r != nil {
		p.runner = r
		p.runnerSet = true
	}
}

// SetContextRunner overrides the context-aware pager runner (used by tests).
func (p *Pager) SetContextRunner(r PagerContextRunner) {
	if r != nil {
		p.ctxRunner = r
		p.ctxRunnerSet = true
	}
}

// IsTTY reports whether the pager output target is a terminal.
func (p *Pager) IsTTY() bool {
	return p.isTTY
}

// Enabled reports whether pagination is currently enabled (regardless of TTY).
func (p *Pager) Enabled() bool {
	return p.enabled
}

// Always reports whether paging is forced for short output too.
func (p *Pager) Always() bool {
	return p.always
}

// Command returns the configured pager command string.
func (p *Pager) Command() string {
	return p.command
}

// CanPage reports whether pagination may run for the current session.
func (p *Pager) CanPage(interactive bool) bool {
	return interactive && p.isTTY && p.enabled && strings.TrimSpace(p.command) != ""
}

// EnableAuto turns paging on with the configured/default command.
func (p *Pager) EnableAuto() {
	p.enabled = true
	p.always = false
	if strings.TrimSpace(p.command) == "" {
		p.command = p.defaultCmd
	}
}

// EnableAlways turns paging on even when output fits on one screen.
func (p *Pager) EnableAlways() {
	p.enabled = true
	p.always = true
	if strings.TrimSpace(p.command) == "" {
		p.command = p.defaultCmd
	}
}

// Disable turns paging off; the configured command is retained for re-enabling.
func (p *Pager) Disable() {
	p.enabled = false
	p.always = false
}

// ResetDefault restores the initial PAGER-derived command, enabled state, and
// auto mode (so PAGER="" or PAGER=off resets to disabled).
func (p *Pager) ResetDefault() {
	p.enabled = p.initialEnabled
	p.always = false
	p.command = p.defaultCmd
}

// SetCommand enables paging using command (arguments allowed).
func (p *Pager) SetCommand(command string) {
	p.command = strings.TrimSpace(command)
	p.enabled = p.command != ""
	p.always = false
}

// Describe returns a concise status string for \pset output.
func (p *Pager) Describe() string {
	state := "off"
	if p.enabled {
		state = "on"
		if p.always {
			state = "always"
		}
	}
	cmd := strings.TrimSpace(p.command)
	if cmd == "" {
		cmd = "(none)"
	}
	return fmt.Sprintf("%s (command: %s)", state, cmd)
}

func (p *Pager) effectiveDimensions() (height, width int) {
	height = p.height
	if height <= 0 {
		height = DefaultPagerHeight
	}
	width = p.width
	if width <= 0 {
		width = DefaultPagerWidth
	}
	return height, width
}

// ShouldPage decides whether data is long or wide enough to need a pager.
func (p *Pager) ShouldPage(data []byte) bool {
	if len(data) == 0 {
		return false
	}
	if p.always {
		return true
	}
	height, width := p.effectiveDimensions()
	return shouldPageBytes(data, height, width)
}

// shouldPageBytes scans data in-place without allocating a [][]byte split or
// copying lines to strings, short-circuiting as soon as the line-count or
// wide-line threshold is exceeded.
func shouldPageBytes(data []byte, height, width int) bool {
	if len(data) == 0 {
		return false
	}
	lines := 0
	hasWideLine := false
	rest := data
	for len(rest) > 0 {
		var line []byte
		if idx := bytes.IndexByte(rest, '\n'); idx >= 0 {
			line = rest[:idx]
			rest = rest[idx+1:]
		} else {
			line = rest
			rest = nil
		}
		lines++
		if lines > height {
			return true
		}
		if !hasWideLine && visibleWidthBytes(line) > width {
			hasWideLine = true
		}
		if hasWideLine && lines > 1 {
			return true
		}
	}
	return false
}

func outputMetrics(data []byte) (lines, maxWidth int) {
	if len(data) == 0 {
		return 0, 0
	}
	rest := data
	for len(rest) > 0 {
		var line []byte
		if idx := bytes.IndexByte(rest, '\n'); idx >= 0 {
			line = rest[:idx]
			rest = rest[idx+1:]
		} else {
			line = rest
			rest = nil
		}
		lines++
		if w := visibleWidthBytes(line); w > maxWidth {
			maxWidth = w
		}
	}
	return lines, maxWidth
}

// visibleWidthBytes computes terminal display width on a byte slice while
// ignoring ANSI CSI escape sequences, avoiding string allocation.
func visibleWidthBytes(b []byte) int {
	w := 0
	for i := 0; i < len(b); {
		if b[i] == '\x1b' && i+1 < len(b) && b[i+1] == '[' {
			i += 2
			for i < len(b) && !(b[i] >= 0x40 && b[i] <= 0x7E) {
				i++
			}
			if i < len(b) {
				i++
			}
			continue
		}
		r, size := utf8.DecodeRune(b[i:])
		i += size
		if isWideRune(r) {
			w += 2
		} else {
			w++
		}
	}
	return w
}

// PagerStream is a threshold-based streaming io.Writer for Pager. It buffers
// only up to the paging threshold (terminal height, wide-line threshold, or
// DefaultPagerStreamThreshold bytes) before spawning the external pager
// process and streaming all subsequent writes directly to its stdin. When a
// custom test runner is installed, it buffers and delegates to PageContext so
// test hooks see the full payload.
type PagerStream struct {
	pager  *Pager
	ctx    context.Context
	stdout io.Writer
	stderr io.Writer

	buf              bytes.Buffer
	thresholdBytes   int
	completedLines   int
	curLineStart     int
	hasWideLine      bool
	height           int
	width            int
	canStreamDirect  bool
	streaming        bool
	directMode       bool
	pagerStdinClosed bool

	cmd   *exec.Cmd
	stdin io.WriteCloser
}

// NewStream creates a PagerStream bound to ctx and the target stdout/stderr.
func (p *Pager) NewStream(ctx context.Context, stdout, stderr io.Writer) *PagerStream {
	if ctx == nil {
		ctx = context.Background()
	}
	height, width := p.effectiveDimensions()
	return &PagerStream{
		pager:           p,
		ctx:             ctx,
		stdout:          stdout,
		stderr:          stderr,
		thresholdBytes:  DefaultPagerStreamThreshold,
		height:          height,
		width:           width,
		canStreamDirect: !p.runnerSet && !p.ctxRunnerSet,
	}
}

// Write appends data to the pre-buffer or streams it directly to the active
// pager process (or stdout in direct fallback mode).
func (s *PagerStream) Write(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	if s.streaming {
		if s.pagerStdinClosed {
			return len(p), nil
		}
		if err := writeAll(s.stdin, p); err != nil {
			// A pager such as less exits early on "q", closing its stdin pipe.
			s.pagerStdinClosed = true
		}
		return len(p), nil
	}
	if s.directMode {
		if err := writeAll(s.stdout, p); err != nil {
			return 0, err
		}
		return len(p), nil
	}

	_, _ = s.buf.Write(p)
	if !s.canStreamDirect {
		return len(p), nil
	}

	if s.exceededThreshold() {
		s.startStreaming()
	}
	return len(p), nil
}

func (s *PagerStream) exceededThreshold() bool {
	if s.pager.always {
		return true
	}
	if s.buf.Len() > s.thresholdBytes {
		return true
	}
	data := s.buf.Bytes()
	for s.curLineStart < len(data) {
		idx := bytes.IndexByte(data[s.curLineStart:], '\n')
		if idx < 0 {
			break
		}
		line := data[s.curLineStart : s.curLineStart+idx]
		s.curLineStart += idx + 1
		s.completedLines++
		if !s.hasWideLine && visibleWidthBytes(line) > s.width {
			s.hasWideLine = true
		}
	}
	totalLines := s.completedLines
	if s.curLineStart < len(data) {
		totalLines++
	}
	if totalLines > s.height {
		return true
	}
	if totalLines > 1 {
		if s.hasWideLine {
			return true
		}
		if s.curLineStart < len(data) && visibleWidthBytes(data[s.curLineStart:]) > s.width {
			s.hasWideLine = true
			return true
		}
	}
	return false
}

func (s *PagerStream) startStreaming() {
	parts, err := SplitPagerCommand(s.pager.command)
	if err != nil || len(parts) == 0 {
		s.fallbackDirect()
		return
	}
	cmd := exec.CommandContext(s.ctx, parts[0], parts[1:]...)
	cmd.Stdout = s.stdout
	if s.stderr != nil {
		cmd.Stderr = s.stderr
	}
	stdin, err := cmd.StdinPipe()
	if err != nil {
		s.fallbackDirect()
		return
	}
	if err := cmd.Start(); err != nil {
		s.fallbackDirect()
		return
	}
	s.cmd = cmd
	s.stdin = stdin
	s.streaming = true

	if s.buf.Len() > 0 {
		if err := writeAll(s.stdin, s.buf.Bytes()); err != nil {
			s.pagerStdinClosed = true
		}
		s.buf = bytes.Buffer{}
	}
}

func (s *PagerStream) fallbackDirect() {
	s.directMode = true
	if s.buf.Len() > 0 {
		_ = writeAll(s.stdout, s.buf.Bytes())
		s.buf = bytes.Buffer{}
	}
}

// Close flushes any remaining buffered output through PageContext or waits for
// the already-spawned streaming pager process to exit.
func (s *PagerStream) Close(ctx context.Context) error {
	if ctx == nil {
		ctx = s.ctx
	}
	if s.streaming {
		if s.stdin != nil {
			_ = s.stdin.Close()
		}
		waitErr := s.cmd.Wait()
		if cerr := ctx.Err(); cerr != nil {
			return cerr
		}
		if waitErr != nil {
			return waitErr
		}
		return nil
	}
	if s.directMode {
		return nil
	}
	data := s.buf.Bytes()
	if len(data) == 0 {
		return nil
	}
	return s.pager.PageContext(ctx, data, s.stdout, s.stderr)
}

// FlushDirect writes any pre-buffered output directly to stdout without
// invoking the pager (used when paging is disabled mid-command, e.g. \pset off
// or \out). If streaming already started, it finishes the active pager cleanly.
func (s *PagerStream) FlushDirect() error {
	if s.streaming {
		return s.Close(s.ctx)
	}
	if s.directMode {
		return nil
	}
	data := s.buf.Bytes()
	if len(data) == 0 {
		return nil
	}
	err := writeAll(s.stdout, data)
	s.buf = bytes.Buffer{}
	return err
}

// Page writes data directly when it fits, otherwise through the configured
// pager. Pager startup/exit failures fall back to writing data directly so
// output is never lost and the shell never crashes.
func (p *Pager) Page(data []byte, stdout, stderr io.Writer) error {
	if len(data) == 0 {
		return nil
	}
	if !p.ShouldPage(data) {
		return writeAll(stdout, data)
	}
	if err := p.runner(p.command, data, stdout, stderr); err != nil {
		return writeAll(stdout, data)
	}
	return nil
}

// PageContext is Page with cancellation support. When ctx is cancelled while
// the pager is running, the pager process is stopped and no direct-output
// fallback is performed (so Ctrl-C does not dump buffered rows).
func (p *Pager) PageContext(ctx context.Context, data []byte, stdout, stderr io.Writer) error {
	if len(data) == 0 {
		return nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if !p.ShouldPage(data) {
		return writeAll(stdout, data)
	}
	var err error
	switch {
	case p.runnerSet:
		err = p.runner(p.command, data, stdout, stderr)
	case p.ctxRunner != nil:
		err = p.ctxRunner(ctx, p.command, data, stdout, stderr)
	default:
		err = p.runner(p.command, data, stdout, stderr)
	}
	if cerr := ctx.Err(); cerr != nil {
		return cerr
	}
	if err != nil {
		if errors.Is(err, context.Canceled) {
			return err
		}
		return writeAll(stdout, data)
	}
	return nil
}

func writeAll(w io.Writer, data []byte) error {
	for len(data) > 0 {
		n, err := w.Write(data)
		if err != nil {
			return err
		}
		if n <= 0 {
			return io.ErrShortWrite
		}
		data = data[n:]
	}
	return nil
}

// SplitPagerCommand splits a pager command string into argv, respecting simple
// single/double quotes and backslash escapes. It intentionally does not invoke
// a shell, so PAGER="less -S" runs less with -S and an unknown executable
// reports a start error that triggers direct-output fallback.
func SplitPagerCommand(command string) ([]string, error) {
	var (
		args     []string
		cur      strings.Builder
		started  bool
		inSingle bool
		inDouble bool
		escaped  bool
	)
	flush := func() {
		if started {
			args = append(args, cur.String())
			cur.Reset()
			started = false
		}
	}
	for _, r := range command {
		if escaped {
			cur.WriteRune(r)
			started = true
			escaped = false
			continue
		}
		if r == '\\' && !inSingle {
			escaped = true
			started = true
			continue
		}
		if r == '\'' && !inDouble {
			inSingle = !inSingle
			started = true
			continue
		}
		if r == '"' && !inSingle {
			inDouble = !inDouble
			started = true
			continue
		}
		if unicode.IsSpace(r) && !inSingle && !inDouble {
			flush()
			continue
		}
		cur.WriteRune(r)
		started = true
	}
	if escaped || inSingle || inDouble {
		return nil, fmt.Errorf("unterminated quote or escape in pager command %q", command)
	}
	flush()
	return args, nil
}

func defaultPagerRunner(command string, data []byte, stdout, stderr io.Writer) error {
	parts, err := SplitPagerCommand(command)
	if err != nil {
		return err
	}
	if len(parts) == 0 {
		return fmt.Errorf("empty pager command")
	}
	cmd := exec.Command(parts[0], parts[1:]...)
	cmd.Stdout = stdout
	if stderr != nil {
		cmd.Stderr = stderr
	}
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return err
	}
	if err := cmd.Start(); err != nil {
		return err
	}
	// A pager such as less exits on "q" before consuming all input, which
	// closes its stdin early; that is normal, so stop writing on error and let
	// the wait status decide whether the pager succeeded.
	writeErr := writeAll(stdin, data)
	_ = stdin.Close()
	waitErr := cmd.Wait()
	if waitErr != nil {
		return waitErr
	}
	// Exit 0 with an early close (e.g. user pressed q) is success.
	_ = writeErr
	return nil
}

func defaultPagerRunnerContext(ctx context.Context, command string, data []byte, stdout, stderr io.Writer) error {
	parts, err := SplitPagerCommand(command)
	if err != nil {
		return err
	}
	if len(parts) == 0 {
		return fmt.Errorf("empty pager command")
	}
	cmd := exec.CommandContext(ctx, parts[0], parts[1:]...)
	cmd.Stdout = stdout
	if stderr != nil {
		cmd.Stderr = stderr
	}
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return err
	}
	if err := cmd.Start(); err != nil {
		return err
	}
	writeErr := writeAll(stdin, data)
	_ = stdin.Close()
	waitErr := cmd.Wait()
	if waitErr != nil {
		return waitErr
	}
	_ = writeErr
	return nil
}
