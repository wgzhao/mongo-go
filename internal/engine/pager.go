package engine

import (
	"context"
	"io"

	"github.com/wgzhao/mongo-go/internal/output"
)

// SetPager configures the interactive pager used to display long/wide output.
// A nil pager or a non-TTY pager leaves output unpaged.
func (e *Engine) SetPager(p *output.Pager) {
	if p == nil {
		p = output.NewPager(nil, false)
	}
	e.pager = p
	e.pagerConfigured = true
}

// Pager returns the engine's configured pager (never nil after New).
func (e *Engine) Pager() *output.Pager {
	return e.pager
}

type pagerScope struct {
	active bool
	stream *output.PagerStream

	savedFormatter    *output.Formatter
	savedOutFormatter *output.Formatter
	savedOut          io.Writer
	savedBaseOut      io.Writer
}

// beginPagerCapture redirects console output into a threshold-based streaming
// pager writer when paging is active. File exports through \out are never
// captured: they keep writing directly to the output file as pure data.
func (e *Engine) beginPagerCapture() pagerScope {
	return e.beginPagerCaptureContext(context.Background())
}

func (e *Engine) beginPagerCaptureContext(ctx context.Context) pagerScope {
	s := pagerScope{}
	if e.outFile != nil || e.pager == nil || !e.pager.CanPage(e.interactive) {
		return s
	}
	s.active = true
	s.savedFormatter = e.formatter
	s.savedOutFormatter = e.outFormatter
	s.savedOut = e.out
	s.savedBaseOut = e.baseOut
	s.stream = e.pager.NewStream(ctx, s.savedBaseOut, e.errWriter())

	capFormatter := &output.Formatter{
		Mode:  e.formatter.Mode,
		Color: e.formatter.Color,
		Out:   s.stream,
	}
	e.formatter = capFormatter
	e.outFormatter = capFormatter
	e.out = s.stream
	e.baseOut = s.stream
	return s
}

func (s *pagerScope) finish(e *Engine) {
	s.finishContext(e, context.Background())
}

func (s *pagerScope) finishContext(e *Engine, ctx context.Context) {
	if !s.active {
		return
	}
	outFileActive := e.outFile != nil

	// Restore the original formatter/console writer. If \out is active, keep
	// the file output/formatter attached so subsequent commands keep writing
	// pure data to the file.
	e.formatter = s.savedFormatter
	e.baseOut = s.savedBaseOut
	if !outFileActive {
		e.out = s.savedOut
		e.outFormatter = s.savedOutFormatter
	}

	if !outFileActive && e.pager != nil && e.pager.CanPage(e.interactive) {
		_ = s.stream.Close(ctx)
		return
	}
	_ = s.stream.FlushDirect()
}

func writeAllOutput(w io.Writer, data []byte) error {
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
