package main

import (
	"bufio"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"github.com/wgzhao/mongo-go/internal/config"
	"github.com/wgzhao/mongo-go/internal/engine"
)

func evalExprsTo(eng *engine.Engine, exprs []string, stderr io.Writer) (int, bool) {
	for _, expr := range exprs {
		exit, err := eng.Eval(expr)
		if err != nil {
			fmt.Fprintf(stderr, "Error: %s\n", config.RedactText(err.Error()))
			return exitCodeForError(err), true
		}
		if exit {
			return eng.FinalExitCode(), true
		}
	}
	return 0, false
}

func evalFilesTo(eng *engine.Engine, files []string, stderr io.Writer) (int, bool) {
	for _, path := range files {
		if err := eng.EvalFile(path); err != nil {
			fmt.Fprintf(stderr, "Error: %s\n", config.RedactText(err.Error()))
			return exitCodeForError(err), true
		}
		if eng.ExitRequested() {
			return eng.FinalExitCode(), true
		}
	}
	return eng.FinalExitCode(), false
}

func evalStdin(r io.Reader, eng *engine.Engine) int {
	return evalStdinTo(r, eng, os.Stderr)
}

func evalStdinTo(r io.Reader, eng *engine.Engine, stderr io.Writer) int {
	const sqlLookaheadTimeout = 20 * time.Millisecond

	type stdinLine struct {
		text string
		line int
		err  error
	}

	lineCh := make(chan stdinLine, 16)
	doneCh := make(chan struct{})
	readerDone := make(chan struct{})
	defer func() {
		close(doneCh)
		select {
		case <-readerDone:
		default:
			if c, ok := r.(io.Closer); ok {
				_ = c.Close()
				select {
				case <-readerDone:
				case <-time.After(100 * time.Millisecond):
				}
			}
		}
	}()
	go func() {
		defer close(readerDone)
		defer close(lineCh)
		br := bufio.NewReader(r)
		lineNo := 0
		for {
			line, err := br.ReadString('\n')
			if err != nil && err != io.EOF {
				select {
				case lineCh <- stdinLine{err: err}:
				case <-doneCh:
				}
				return
			}
			if len(line) > 0 {
				lineNo++
				line = strings.TrimSuffix(line, "\n")
				line = strings.TrimSuffix(line, "\r")
				select {
				case lineCh <- stdinLine{text: line, line: lineNo}:
				case <-doneCh:
					return
				}
			}
			if err == io.EOF {
				return
			}
		}
	}()

	type pendingLine struct {
		text string
		line int
	}
	var pending []pendingLine
	nextLine := func() (string, int, bool, error) {
		if len(pending) > 0 {
			l := pending[0]
			pending = pending[1:]
			return l.text, l.line, true, nil
		}
		item, ok := <-lineCh
		if !ok {
			return "", 0, false, nil
		}
		if item.err != nil {
			return "", 0, false, item.err
		}
		return item.text, item.line, true, nil
	}

	peekLine := func(timeout time.Duration) (string, int, bool, bool, error) {
		if len(pending) > 0 {
			l := pending[0]
			pending = pending[1:]
			return l.text, l.line, true, true, nil
		}
		timer := time.NewTimer(timeout)
		defer timer.Stop()
		select {
		case item, ok := <-lineCh:
			if !ok {
				return "", 0, false, true, nil
			}
			if item.err != nil {
				return "", 0, false, true, item.err
			}
			return item.text, item.line, true, true, nil
		case <-timer.C:
			return "", 0, false, false, nil
		}
	}

	var buf strings.Builder
	stmtLine := 0
	for {
		line, lineNo, ok, err := nextLine()
		if err != nil {
			fmt.Fprintf(stderr, "Error reading stdin: %v\n", err)
			return 1
		}
		if !ok {
			break
		}
		if buf.Len() == 0 && engine.IsSQLCommentOrBlank(line) {
			continue
		}
		if buf.Len() == 0 {
			stmtLine = lineNo
		} else {
			buf.WriteByte('\n')
		}
		buf.WriteString(line)

		if engine.IsIncomplete(buf.String()) {
			continue
		}

		if engine.NeedsSQLLookahead(buf.String()) {
			var skipped []string
			continued := false
			for {
				next, nextLineNo, hasNext, ready, perr := peekLine(sqlLookaheadTimeout)
				if perr != nil {
					fmt.Fprintf(stderr, "Error reading stdin: %v\n", perr)
					return 1
				}
				if !ready || !hasNext {
					break
				}
				if engine.IsSQLCommentOrBlank(next) {
					skipped = append(skipped, next)
					continue
				}
				if engine.IsSQLContinuation(buf.String(), next) {
					for _, s := range skipped {
						buf.WriteByte('\n')
						buf.WriteString(s)
					}
					buf.WriteByte('\n')
					buf.WriteString(next)
					continued = true
				} else {
					pending = append([]pendingLine{{text: next, line: nextLineNo}}, pending...)
				}
				break
			}
			if continued && (engine.IsIncomplete(buf.String()) || engine.NeedsSQLLookahead(buf.String())) {
				continue
			}
		}

		stmt := buf.String()
		buf.Reset()
		if engine.IsSQLCommentOrBlank(stmt) {
			stmtLine = 0
			continue
		}
		exit, err := eng.EvalAt(stmt, stmtLine, 1)
		stmtLine = 0
		if err != nil {
			fmt.Fprintf(stderr, "Error: %s\n", config.RedactText(err.Error()))
			return exitCodeForError(err)
		}
		if exit {
			return eng.FinalExitCode()
		}
	}

	if buf.Len() > 0 {
		stmt := buf.String()
		if !engine.IsSQLCommentOrBlank(stmt) {
			if stmtLine == 0 {
				stmtLine = 1
			}
			exit, err := eng.EvalAt(stmt, stmtLine, 1)
			if err != nil {
				fmt.Fprintf(stderr, "Error: %s\n", config.RedactText(err.Error()))
				return exitCodeForError(err)
			}
			if exit {
				return eng.FinalExitCode()
			}
		}
	}
	return eng.FinalExitCode()
}
