package engine

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/wgzhao/mongo-go/internal/client"
	"github.com/wgzhao/mongo-go/internal/config"
)

// Connector establishes a new MongoDB session for \connect. It is injectable
// so failure, cancellation, and state-transition tests never need real network
// access. The default connector calls client.Connect.
type Connector func(ctx context.Context, opts *config.Options) (*client.Session, error)

// SetConnectBase records the process-level CLI options used as defaults for
// \connect URI parsing (timeouts and TLS flags not overridden by the URI).
// Safety switches (--readonly/--dry-run/--yes) and session preferences stay on
// the Engine and are never taken from the new URI.
func (e *Engine) SetConnectBase(opts *config.Options) {
	e.connectBase = opts
}

// SetConnector replaces the connection factory used by \connect.
func (e *Engine) SetConnector(fn Connector) {
	e.connector = fn
}

type staleConnectionError struct{}

func (staleConnectionError) Error() string {
	return "connection switched/closed (连接已切换/已关闭): this handle or cursor belongs to a previous connection; re-acquire it from db after reconnecting"
}

func staleConnectionErr() error { return staleConnectionError{} }

func (e *Engine) handleConnectCommand(raw string) error {
	if e.outFile != nil {
		return fmt.Errorf(`\connect cannot run while \out is active; close the output file first with \out (请先关闭 \out 导出)`)
	}
	rest := strings.TrimSpace(raw)
	if rest == "" {
		e.printConnectionSummary()
		return nil
	}
	if len(strings.Fields(rest)) != 1 {
		return fmt.Errorf(`usage: \connect <mongodb-uri>  (or \connect with no arguments to show the current connection)`)
	}
	uri := rest
	if len(uri) >= 2 && ((uri[0] == '"' && uri[len(uri)-1] == '"') || (uri[0] == '\'' && uri[len(uri)-1] == '\'')) {
		uri = strings.TrimSpace(uri[1 : len(uri)-1])
	}

	opts, err := config.ParseConnectURI(uri, e.connectBase)
	if err != nil {
		return err
	}

	ctx, cancel := e.session.OpContextWithTimeout(opts.ConnTimeout)
	defer cancel()

	connector := e.connector
	if connector == nil {
		connector = func(ctx context.Context, opts *config.Options) (*client.Session, error) {
			return client.Connect(ctx, opts)
		}
	}
	next, err := connector(ctx, opts)
	if err != nil {
		e.closeUnusedSession(next)
		if ctx.Err() == context.Canceled {
			return fmt.Errorf(`\connect cancelled; existing connection preserved`)
		}
		return fmt.Errorf(`\connect failed; existing connection preserved: %w`, err)
	}
	if next == nil {
		return fmt.Errorf(`\connect failed; existing connection preserved: connector returned no session`)
	}
	if ctx.Err() != nil {
		e.closeUnusedSession(next)
		if ctx.Err() == context.Canceled {
			return fmt.Errorf(`\connect cancelled; existing connection preserved`)
		}
		return fmt.Errorf(`\connect failed; existing connection preserved: connection attempt timed out`)
	}

	oldClient := e.session.Adopt(next)
	e.resetConnectionState()
	if oldClient != nil {
		dctx, dcancel := context.WithTimeout(context.Background(), 5*time.Second)
		_ = oldClient.Disconnect(dctx)
		dcancel()
	}

	fmt.Fprintf(e.baseOut, "Connected to %s (database: %s)\n", config.RedactURI(uri), e.session.CurrentDB())
	return nil
}

func (e *Engine) closeUnusedSession(s *client.Session) {
	if s == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_ = s.Close(ctx)
}

func (e *Engine) resetConnectionState() {
	e.closeActiveCursors()
	e.closeAllTrackedCursors()
	clear(e.collCache)
	e.invalidateCache()
	e.lastQuery = ""
	e.lastQueryState = watchRecordNone
	e.queryProbe = nil
	e.mongoObj = nil
	e.mongoObjGen = 0
}

func (e *Engine) printConnectionSummary() {
	if !e.session.Connected() {
		fmt.Fprintln(e.baseOut, "Current connection: not connected (--nodb mode; use \\connect <mongodb-uri> to attach a connection)")
		return
	}
	info := e.session.ConnectionInfo()
	db := e.session.CurrentDB()
	username := info.Username
	if username == "" {
		username = "(none)"
	}
	password := "(none)"
	if info.HasPassword {
		password = config.RedactedPassword
	}
	scheme := info.Scheme
	if scheme == "" {
		scheme = "mongodb"
	}
	host := info.Host
	if host == "" {
		host = "(unknown)"
	}
	fmt.Fprintln(e.baseOut, "Current connection:")
	fmt.Fprintf(e.baseOut, "  scheme:   %s\n", scheme)
	fmt.Fprintf(e.baseOut, "  host:     %s\n", host)
	fmt.Fprintf(e.baseOut, "  database: %s\n", db)
	fmt.Fprintf(e.baseOut, "  username: %s\n", username)
	fmt.Fprintf(e.baseOut, "  password: %s\n", password)
	if info.RedactedURI != "" {
		fmt.Fprintf(e.baseOut, "  uri:      %s\n", info.RedactedURI)
	}
}

func isConnectStatement(stmt string) bool {
	s := strings.TrimSpace(stmt)
	for strings.HasSuffix(s, ";") {
		s = strings.TrimSpace(strings.TrimSuffix(s, ";"))
	}
	fields := strings.Fields(s)
	return len(fields) > 0 && strings.EqualFold(fields[0], "\\connect")
}
