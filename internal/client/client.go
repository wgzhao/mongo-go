package client

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"fmt"
	"net/url"
	"os"
	"strings"
	"sync"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/mongo/options"
	"go.mongodb.org/mongo-driver/v2/mongo/readpref"

	"github.com/wgzhao/mongo-go/internal/config"
)

type ServerInfo struct {
	Version        string
	ReplicaSetName string
	Role           string // "primary", "secondary", "mongos", "direct", ""
}

type Session struct {
	mu            sync.RWMutex
	client        *mongo.Client
	currentDB     string
	timeout       time.Duration
	serverInfo    ServerInfo
	activeCancels map[uint64]context.CancelFunc
	nextCancelID  uint64
}

func Connect(ctx context.Context, opts *config.Options) (*Session, error) {
	if opts.NoDB {
		return &Session{
			currentDB: opts.Database,
			timeout:   opts.Timeout,
		}, nil
	}

	clientOpts, err := buildClientOptions(opts)
	if err != nil {
		return nil, redactConnectError(err)
	}

	mc, err := mongo.Connect(clientOpts)
	if err != nil {
		return nil, redactConnectError(fmt.Errorf("failed to create MongoDB client: %w", err))
	}

	pingCtx, cancel := context.WithTimeout(ctx, opts.ConnTimeout)
	defer cancel()
	if err := mc.Ping(pingCtx, readpref.Primary()); err != nil {
		if err2 := mc.Ping(pingCtx, readpref.SecondaryPreferred()); err2 != nil {
			_ = mc.Disconnect(context.Background())
			return nil, redactConnectError(fmt.Errorf("failed to connect to MongoDB: %w", err))
		}
	}

	s := &Session{
		client:    mc,
		currentDB: opts.Database,
		timeout:   opts.Timeout,
	}
	if s.currentDB == "" {
		s.currentDB = "test"
	}
	s.discoverServerInfo(pingCtx)
	return s, nil
}

func buildClientOptions(opts *config.Options) (*options.ClientOptions, error) {
	clientOpts := options.Client().
		ApplyURI(opts.URI).
		SetConnectTimeout(opts.ConnTimeout).
		SetServerSelectionTimeout(opts.ConnTimeout)

	if opts.DirectConnection != nil {
		clientOpts.SetDirect(*opts.DirectConnection)
	} else if clientOpts.Direct == nil &&
		clientOpts.ReplicaSet == nil &&
		len(clientOpts.Hosts) == 1 &&
		!strings.HasPrefix(opts.URI, "mongodb+srv://") {
		// Align with mongosh: default to directConnection=true for single-host seeds.
		clientOpts.SetDirect(true)
	}

	if opts.Username != "" {
		cred := options.Credential{
			Username:      opts.Username,
			Password:      opts.Password,
			PasswordSet:   opts.Password != "",
			AuthSource:    opts.AuthDB,
			AuthMechanism: opts.AuthMech,
		}
		if cred.AuthSource == "" {
			cred.AuthSource = "admin"
		}
		clientOpts.SetAuth(cred)
	}

	uriAllowCerts, uriAllowHostnames := parseURITLSFlags(opts.URI)
	needsTLS := clientOpts.TLSConfig != nil ||
		opts.TLS ||
		opts.TLSCAFile != "" ||
		opts.TLSCertKeyFile != "" ||
		opts.TLSAllowInvalidCerts ||
		opts.TLSAllowInvalidHostnames
	if needsTLS {
		tlsCfg, err := buildTLSConfig(clientOpts.TLSConfig, opts, uriAllowCerts, uriAllowHostnames)
		if err != nil {
			return nil, fmt.Errorf("tls configuration error: %w", err)
		}
		clientOpts.SetTLSConfig(tlsCfg)
	}

	return clientOpts, nil
}

func parseURITLSFlags(rawURI string) (allowInvalidCerts, allowInvalidHostnames bool) {
	u, err := url.Parse(rawURI)
	if err != nil {
		return false, false
	}
	for k, vals := range u.Query() {
		if len(vals) == 0 {
			continue
		}
		last := strings.ToLower(vals[len(vals)-1])
		switch strings.ToLower(k) {
		case "tlsallowinvalidcertificates":
			allowInvalidCerts = last == "true"
		case "tlsallowinvalidhostnames":
			allowInvalidHostnames = last == "true"
		}
	}
	return allowInvalidCerts, allowInvalidHostnames
}

func buildTLSConfig(base *tls.Config, opts *config.Options, uriAllowInvalidCerts, uriAllowInvalidHostnames bool) (*tls.Config, error) {
	var cfg *tls.Config
	if base != nil {
		cfg = base.Clone()
	} else {
		cfg = &tls.Config{}
	}
	if cfg.MinVersion == 0 {
		cfg.MinVersion = tls.VersionTLS12
	}
	if opts.TLSCAFile != "" {
		pemBytes, err := os.ReadFile(opts.TLSCAFile)
		if err != nil {
			return nil, fmt.Errorf("read tlsCAFile: %w", err)
		}
		pool := x509.NewCertPool()
		if !pool.AppendCertsFromPEM(pemBytes) {
			return nil, fmt.Errorf("failed to parse CA certificates from %s", opts.TLSCAFile)
		}
		cfg.RootCAs = pool
	}
	if opts.TLSCertKeyFile != "" {
		cert, err := tls.LoadX509KeyPair(opts.TLSCertKeyFile, opts.TLSCertKeyFile)
		if err != nil {
			return nil, fmt.Errorf("load tlsCertificateKeyFile: %w", err)
		}
		cfg.Certificates = []tls.Certificate{cert}
	}

	allowInvalidCerts := cfg.InsecureSkipVerify || opts.TLSAllowInvalidCerts || uriAllowInvalidCerts
	allowInvalidHostnames := opts.TLSAllowInvalidHostnames || uriAllowInvalidHostnames
	if allowInvalidCerts {
		cfg.InsecureSkipVerify = true
		cfg.VerifyConnection = nil
	} else if allowInvalidHostnames {
		// Validate the certificate chain against RootCAs (or system roots) while
		// omitting DNSName so mismatched hostnames are permitted.
		rootCAs := cfg.RootCAs
		cfg.InsecureSkipVerify = true
		cfg.VerifyConnection = func(cs tls.ConnectionState) error {
			if len(cs.PeerCertificates) == 0 {
				return fmt.Errorf("no peer certificates presented")
			}
			intermediates := x509.NewCertPool()
			for _, cert := range cs.PeerCertificates[1:] {
				intermediates.AddCert(cert)
			}
			_, err := cs.PeerCertificates[0].Verify(x509.VerifyOptions{
				Roots:         rootCAs,
				Intermediates: intermediates,
			})
			return err
		}
	}
	return cfg, nil
}

func (s *Session) discoverServerInfo(ctx context.Context) {
	if s.client == nil {
		return
	}
	admin := s.client.Database("admin")

	var buildInfo struct {
		Version string `bson:"version"`
	}
	if err := admin.RunCommand(ctx, bson.D{{Key: "buildInfo", Value: 1}}).Decode(&buildInfo); err == nil {
		s.serverInfo.Version = buildInfo.Version
	}

	var hello struct {
		IsWritablePrimary bool   `bson:"isWritablePrimary"`
		IsMaster          bool   `bson:"ismaster"`
		Secondary         bool   `bson:"secondary"`
		SetName           string `bson:"setName"`
		Msg               string `bson:"msg"`
	}
	if err := admin.RunCommand(ctx, bson.D{{Key: "hello", Value: 1}}).Decode(&hello); err != nil {
		_ = admin.RunCommand(ctx, bson.D{{Key: "isMaster", Value: 1}}).Decode(&hello)
	}
	s.serverInfo.ReplicaSetName = hello.SetName
	switch {
	case hello.Msg == "isdbgrid":
		s.serverInfo.Role = "mongos"
	case hello.SetName != "" && (hello.IsWritablePrimary || hello.IsMaster):
		s.serverInfo.Role = "primary"
	case hello.SetName != "" && hello.Secondary:
		s.serverInfo.Role = "secondary"
	case hello.SetName != "":
		s.serverInfo.Role = "direct"
	}
}

func (s *Session) Client() *mongo.Client                 { return s.client }
func (s *Session) Connected() bool                       { return s.client != nil }
func (s *Session) ServerInfo() ServerInfo                { return s.serverInfo }
func (s *Session) Database() *mongo.Database             { return s.client.Database(s.CurrentDB()) }
func (s *Session) SiblingDB(name string) *mongo.Database { return s.client.Database(name) }

func (s *Session) CurrentDB() string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.currentDB
}

func (s *Session) UseDB(name string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.currentDB = name
}

func (s *Session) Timeout() time.Duration {
	if s.timeout <= 0 {
		return 30 * time.Second
	}
	return s.timeout
}

// OpContext returns a cancellable context registered as an active operation,
// allowing Ctrl+C in the REPL to abort an in-flight query without exiting.
func (s *Session) OpContext() (context.Context, context.CancelFunc) {
	return s.OpContextWithTimeout(s.Timeout())
}

// OpContextWithTimeout returns a cancellable context with the requested timeout
// (falling back to s.Timeout() when timeout <= 0) registered as an active
// operation so Ctrl+C can cancel it even with custom maxTimeMS timeouts or nested calls.
func (s *Session) OpContextWithTimeout(timeout time.Duration) (context.Context, context.CancelFunc) {
	if timeout <= 0 {
		timeout = s.Timeout()
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	s.mu.Lock()
	s.nextCancelID++
	id := s.nextCancelID
	if s.activeCancels == nil {
		s.activeCancels = make(map[uint64]context.CancelFunc)
	}
	s.activeCancels[id] = cancel
	s.mu.Unlock()
	return ctx, func() {
		s.mu.Lock()
		delete(s.activeCancels, id)
		s.mu.Unlock()
		cancel()
	}
}

// CancelActiveOp cancels all currently running database operations, if any.
func (s *Session) CancelActiveOp() bool {
	s.mu.RLock()
	if len(s.activeCancels) == 0 {
		s.mu.RUnlock()
		return false
	}
	cancels := make([]context.CancelFunc, 0, len(s.activeCancels))
	for _, cancel := range s.activeCancels {
		cancels = append(cancels, cancel)
	}
	s.mu.RUnlock()
	for _, cancel := range cancels {
		cancel()
	}
	return true
}

func (s *Session) Prompt() string {
	if !s.Connected() {
		return "> "
	}
	db := s.CurrentDB()
	info := s.serverInfo
	if info.ReplicaSetName != "" {
		if info.Role != "" {
			return fmt.Sprintf("%s [%s] %s> ", info.ReplicaSetName, info.Role, db)
		}
		return fmt.Sprintf("%s %s> ", info.ReplicaSetName, db)
	}
	if info.Role == "mongos" {
		return fmt.Sprintf("[mongos] %s> ", db)
	}
	return fmt.Sprintf("%s> ", db)
}

func (s *Session) Close(ctx context.Context) error {
	if s.client == nil {
		return nil
	}
	return s.client.Disconnect(ctx)
}

func redactConnectError(err error) error {
	if err == nil {
		return nil
	}
	msg := config.RedactText(err.Error())
	if msg == err.Error() {
		return err
	}
	return fmt.Errorf("%s", msg)
}
